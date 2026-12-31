package ocibucket

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
	"gitness-api/internal/oci"
)

const imageType = "application/vnd.oci.image.manifest.v1+json"

type bench struct {
	*testing.T
	s3 *s3test.Server
	r  *Registry
}

func newBench(t *testing.T) *bench {
	t.Helper()
	s3 := s3test.New(t)
	s3.Modified = time.Now()
	b, err := files.Remote(config.S3{Endpoint: s3.URL, Region: "here", AccessKey: "a", SecretKey: "b", PathStyle: "true"}, "test/artifacts", http.DefaultTransport)
	if err != nil {
		t.Fatal(err)
	}
	return &bench{t, s3, New(b)}
}

func (b *bench) send(status int, method, path string, body []byte, header ...string) (http.Header, []byte) {
	b.Helper()
	if !strings.HasPrefix(path, "https://") {
		path = Endpoint + "/v2/" + path
	}
	q, err := http.NewRequestWithContext(context.Background(), method, path, bytes.NewReader(body))
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		q.Header.Set(header[i], header[i+1])
	}
	a, err := b.r.RoundTrip(q)
	if err != nil {
		b.Fatal(err)
	}
	raw, err := io.ReadAll(a.Body)
	if err != nil || a.StatusCode != status {
		b.Fatalf("%s %s: %d instead of %d: %s %v", method, path, a.StatusCode, status, raw, err)
	}
	return a.Header, raw
}

func with(at, digest string) string { return at + "&digest=" + url.QueryEscape(digest) }

// blob sends a layer in several parts.
func (b *bench) blob(image string, parts ...[]byte) descriptor {
	b.Helper()
	h, _ := b.send(202, "POST", image+"/blobs/uploads/", nil)
	all := []byte{}
	for _, p := range parts {
		h, _ = b.send(202, "PATCH", h.Get("Location"), p, "Content-Range", fmt.Sprintf("%d-%d", len(all), len(all)+len(p)-1))
		all = append(all, p...)
	}
	d := oci.Digest(all)
	b.send(201, "PUT", with(h.Get("Location"), d), nil)
	return descriptor{MediaType: binary, Digest: d, Size: int64(len(all))}
}

func (b *bench) image(image, ref string, more map[string]any, layers ...string) string {
	b.Helper()
	m := map[string]any{"schemaVersion": 2, "mediaType": imageType, "config": b.blob(image, []byte("{}"))}
	l := []descriptor{}
	for _, x := range layers {
		l = append(l, b.blob(image, []byte(x)))
	}
	m["layers"] = l
	for k, v := range more {
		m[k] = v
	}
	raw, _ := json.Marshal(m)
	if ref == "" {
		ref = oci.Digest(raw)
	}
	b.send(201, "PUT", image+"/manifests/"+ref, raw, "Content-Type", imageType)
	return oci.Digest(raw)
}

func (b *bench) sweep(image string) {
	b.Helper()
	if err := b.r.Sweep(context.Background(), image, func(f func(context.Context) error) error { return f(context.Background()) }); err != nil {
		b.Fatal(err)
	}
}

func (b *bench) has(part string) bool {
	return slices.ContainsFunc(b.s3.Keys(), func(k string) bool { return strings.Contains(k, part) })
}

func TestUploads(t *testing.T) {
	b := newBench(t)
	big := make([]byte, 17<<20+12345) // more than one part in S3
	r := rand.NewChaCha8([32]byte{1})
	_, _ = r.Read(big)
	for name, d := range map[string]descriptor{
		"one part": b.blob("a", big), "several parts": b.blob("b", big[:7], big[7:1<<20+9], big[1<<20+9:]), "nothing": b.blob("c", []byte{}),
	} {
		image := map[string]string{"one part": "a", "several parts": "b", "nothing": "c"}[name]
		if _, raw := b.send(200, "GET", image+"/blobs/"+d.Digest, nil); oci.Digest(raw) != d.Digest {
			t.Errorf("%s: another content", name)
		}
		if h, raw := b.send(200, "HEAD", image+"/blobs/"+d.Digest, nil); h.Get("Content-Length") != fmt.Sprint(d.Size) || len(raw) != 0 {
			t.Errorf("%s: %v", name, h)
		}
	}
	if b.has("/uploads/") {
		t.Errorf("parts are left: %v", b.s3.Keys())
	}
	small, d := []byte("small"), oci.Digest([]byte("small"))
	// At once, with a POST alone or followed by a PUT.
	b.send(201, "POST", "d/blobs/uploads/?digest="+url.QueryEscape(d), small)
	h, _ := b.send(202, "POST", "e/blobs/uploads/", nil)
	b.send(201, "PUT", with(h.Get("Location"), d), small)
	// The layer of another image.
	b.send(201, "POST", "f/blobs/uploads/?mount="+url.QueryEscape(d)+"&from=e", nil)
	b.send(200, "GET", "f/blobs/"+d, nil)
	b.send(202, "POST", "f/blobs/uploads/?mount="+url.QueryEscape(oci.Digest(nil))+"&from=e", nil)
	// Another content than the one of its digest is never kept.
	h, _ = b.send(202, "POST", "g/blobs/uploads/", nil)
	b.send(400, "PUT", with(h.Get("Location"), d), []byte("other"))
	h, _ = b.send(202, "PATCH", h.Get("Location"), []byte("other"))
	b.send(416, "PATCH", h.Get("Location"), []byte("x"), "Content-Range", "9-9")
	if s, _ := b.send(204, "GET", h.Get("Location"), nil); s.Get("Range") != "0-4" {
		t.Errorf("%v", s)
	}
	b.send(400, "PUT", with(h.Get("Location"), d), nil)
	b.send(404, "GET", "g/blobs/"+d, nil)
	// A given up one.
	h, _ = b.send(202, "POST", "g/blobs/uploads/", nil)
	h, _ = b.send(202, "PATCH", h.Get("Location"), small)
	b.send(204, "DELETE", h.Get("Location"), nil)
	b.send(404, "PUT", with(h.Get("Location"), d), nil)
	if b.has("images/g/") {
		t.Errorf("%v", b.s3.Keys())
	}
	b.send(404, "PATCH", "g/blobs/uploads/abcdefghijkl?state=x", small)
}

func TestRanges(t *testing.T) {
	b := newBench(t)
	at := "a/blobs/" + b.blob("a", []byte("0123456789")).Digest
	for asked, want := range map[string]string{"bytes=2-4": "234", "bytes=7-": "789", "bytes=-3": "789", "bytes=8-99": "89", "bytes=-99": "0123456789"} {
		if h, raw := b.send(206, "GET", at, nil, "Range", asked); string(raw) != want || h.Get("Content-Length") != fmt.Sprint(len(want)) {
			t.Errorf("%s: %s, %v", asked, raw, h)
		}
	}
	b.send(416, "GET", at, nil, "Range", "bytes=10-")
	b.send(416, "GET", at, nil, "Range", "bytes=4-2")
	b.send(200, "GET", at, nil, "Range", "bytes=0-1,3-4") // several ones aren't supported
}

func TestManifests(t *testing.T) {
	b := newBench(t)
	d := b.image("a", "1.0", nil, "x")
	for _, ref := range []string{"1.0", d} {
		if h, raw := b.send(200, "GET", "a/manifests/"+ref, nil); h.Get("Content-Type") != imageType || h.Get("Docker-Content-Digest") != d || oci.Digest(raw) != d {
			t.Errorf("%s: %v", ref, h)
		}
	}
	_, raw := b.send(200, "GET", "a/manifests/1.0", nil)
	b.send(400, "PUT", "b/manifests/1.0", raw, "Content-Type", imageType) // b has none of its layers
	b.send(400, "PUT", "a/manifests/"+oci.Digest(nil), raw, "Content-Type", imageType)
	b.send(400, "PUT", "a/manifests/2.0", []byte("{"), "Content-Type", imageType)
	b.send(400, "PUT", "a/manifests/2.0", raw, "Content-Type", "text/html")
	b.send(400, "PUT", "a/manifests/-bad", raw, "Content-Type", imageType)
	b.send(413, "PUT", "a/manifests/2.0", bytes.Repeat([]byte(" "), maxManifest+1), "Content-Type", imageType)
	b.send(404, "GET", "a/manifests/3.0", nil)

	for _, tag := range []string{"1.1", "2.0", "latest"} {
		b.send(201, "PUT", "a/manifests/"+tag, raw, "Content-Type", imageType)
	}
	h, body := b.send(200, "GET", "a/tags/list?n=2", nil)
	if string(body) != `{"name":"a","tags":["1.0","1.1"]}` || !strings.Contains(h.Get("Link"), "/v2/a/tags/list?last=1.1&n=2") {
		t.Errorf("%s %v", body, h)
	}
	if h, body := b.send(200, "GET", "a/tags/list?n=2&last=1.1", nil); string(body) != `{"name":"a","tags":["2.0","latest"]}` || h.Get("Link") != "" {
		t.Errorf("%s %v", body, h)
	}
	// By its digest, all its tags go with it.
	b.send(202, "DELETE", "a/manifests/"+d, nil)
	if _, body := b.send(200, "GET", "a/tags/list", nil); string(body) != `{"name":"a","tags":[]}` {
		t.Errorf("%s", body)
	}
}

func TestReferrers(t *testing.T) {
	b := newBench(t)
	d := b.image("a", "1.0", nil, "x")
	about := map[string]any{"subject": descriptor{MediaType: imageType, Digest: d, Size: 1}}
	signed := b.image("a", "", map[string]any{"subject": about["subject"], "artifactType": "test/signature"}, "s")
	b.image("a", "", map[string]any{"subject": about["subject"], "artifactType": "test/sbom"}, "t")
	list := func(query string) (l []descriptor) {
		_, raw := b.send(200, "GET", "a/referrers/"+d+query, nil)
		var x struct{ Manifests []descriptor }
		if err := json.Unmarshal(raw, &x); err != nil {
			t.Fatal(err)
		}
		return x.Manifests
	}
	if l := list(""); len(l) != 2 {
		t.Errorf("%v", l)
	}
	if l := list("?artifactType=test/signature"); len(l) != 1 || l[0].Digest != signed {
		t.Errorf("%v", l)
	}
	b.send(202, "DELETE", "a/manifests/1.0", nil) // the signatures go with the image
	b.sweep("a")
	if l := list(""); len(l) != 0 || b.has(hexOf(signed)) {
		t.Errorf("%v %v", l, b.s3.Keys())
	}
}

func TestSweep(t *testing.T) {
	b := newBench(t)
	hex := func(x string) string { return hexOf(oci.Digest([]byte(x))) }
	amd, arm := b.image("a", "", nil, "amd", "shared"), b.image("a", "", nil, "arm")
	raw, _ := json.Marshal(manifest{SchemaVersion: 2, MediaType: index, Manifests: []descriptor{{Digest: amd}, {Digest: arm}}})
	b.send(201, "PUT", "a/manifests/multi", raw, "Content-Type", index)
	b.image("a", "one", nil, "shared", "own")
	former := b.image("a", "latest", nil, "former")
	b.image("a", "latest", nil, "newer")
	b.blob("a", []byte("alone"))
	b.sweep("a")
	if !b.has(hex("alone")) {
		t.Error("a push which has just begun lost its layer")
	}
	b.s3.Modified = time.Now().Add(-2 * grace)
	b.sweep("a")
	for _, x := range []string{"amd", "arm", "shared", "own", "former", "newer"} {
		if !b.has(hex(x)) {
			t.Errorf("%s was deleted", x)
		}
	}
	if b.has(hex("alone")) {
		t.Error("a layer which nothing uses stays")
	}
	b.send(200, "GET", "a/manifests/"+former, nil) // still used by its digest
	b.send(202, "DELETE", "a/manifests/multi", nil)
	b.sweep("a")
	for x, want := range map[string]bool{"amd": false, "arm": false, "shared": true, "own": true} {
		if b.has(hex(x)) != want {
			t.Errorf("%s: %v", x, !want)
		}
	}
	if err := b.r.Erase(context.Background(), "a"); err != nil || b.has("images/a/") {
		t.Errorf("%v %v", err, b.s3.Keys())
	}
}
