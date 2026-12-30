package oci_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"gitness-api/internal/oci"
	"gitness-api/internal/oci/ocitest"
)

// push sends an image with a layer, and gives its digest.
func push(t *testing.T, r *oci.Registry, image, tag, layer string) string {
	t.Helper()
	ctx := context.Background()
	send := func(b []byte) map[string]any {
		res, err := r.Do(ctx, http.MethodPost, r.URL(image, "blobs/uploads/", nil), image, http.NoBody, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		at, err := res.Location()
		if err != nil {
			t.Fatal(err)
		}
		q := at.Query()
		q.Set("digest", oci.Digest(b))
		at.RawQuery = q.Encode()
		if res, err = r.Do(ctx, http.MethodPut, at, image, bytes.NewReader(b), int64(len(b)), nil); err != nil || res.StatusCode != 201 {
			t.Fatal(res, err)
		}
		_ = res.Body.Close()
		return map[string]any{"digest": oci.Digest(b), "size": len(b), "mediaType": "application/octet-stream"}
	}
	config := send([]byte(`{"created":"2026-03-04T05:06:07.5Z"}`))
	raw, _ := json.Marshal(map[string]any{"schemaVersion": 2, "config": config, "layers": []any{send([]byte(layer))}})
	return manifest(t, r, image, tag, "application/vnd.oci.image.manifest.v1+json", raw)
}

func manifest(t *testing.T, r *oci.Registry, image, ref, kind string, raw []byte) string {
	t.Helper()
	res, err := r.Do(context.Background(), http.MethodPut, r.URL(image, "manifests/"+ref, nil), image, bytes.NewReader(raw), int64(len(raw)), http.Header{"Content-Type": {kind}})
	if err != nil || res.StatusCode != 201 {
		t.Fatal(res, err)
	}
	_ = res.Body.Close()
	return oci.Digest(raw)
}

func open(t *testing.T, s *ocitest.Server, password string) *oci.Registry {
	t.Helper()
	r, err := oci.Open(s.URL+"/shop-abc", "robot", password, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistry(t *testing.T) {
	ctx := context.Background()
	for _, bearer := range []bool{true, false} {
		s := ocitest.New(t, "robot", "key")
		s.Bearer = bearer
		if err := open(t, s, "wrong").Check(ctx); !errors.Is(err, oci.ErrRefused) {
			t.Errorf("a wrong key: %v", err)
		}
		r := open(t, s, "key")
		if err := r.Check(ctx); err != nil {
			t.Fatal(err)
		}
		if l, err := r.Tags(ctx, "api"); err != nil || len(l) != 0 {
			t.Errorf("never pushed: %v, %v", l, err)
		}
		digest := push(t, r, "api", "1.0", "layer")
		for _, tag := range []string{"1.1", "1.2", "latest"} {
			push(t, r, "api", tag, "layer")
		}
		if l, err := r.Tags(ctx, "api"); err != nil || !slices.Equal(l, []string{"1.0", "1.1", "1.2", "latest"}) {
			t.Errorf("the tags of all the pages: %v, %v", l, err)
		}
		if !slices.Equal(s.Images(), []string{"shop-abc/api"}) {
			t.Errorf("the folder of the registry: %v", s.Images())
		}
		v, err := r.Tag(ctx, "api", "1.0")
		if err != nil {
			t.Fatal(err)
		}
		if v.Digest != digest || v.Size != int64(len(`{"created":"2026-03-04T05:06:07.5Z"}`)+len("layer")) || v.CreatedAt == nil || v.CreatedAt.Day() != 4 || v.Chart() {
			t.Errorf("%+v", v)
		}
		if _, err := r.Tag(ctx, "api", "none"); !errors.Is(err, oci.ErrNotFound) {
			t.Errorf("%v", err)
		}
	}
}

func TestTokensAreKept(t *testing.T) {
	s := ocitest.New(t, "robot", "key")
	s.Bearer = true
	r := open(t, s, "key")
	push(t, r, "api", "1.0", "layer")
	given := s.Tokens
	for range 5 {
		if _, err := r.Tags(context.Background(), "api"); err != nil {
			t.Fatal(err)
		}
	}
	if s.Tokens != given+1 { // the one to read
		t.Errorf("%d tokens for five reads", s.Tokens-given)
	}
}

func TestSeveralPlatforms(t *testing.T) {
	ctx, s := context.Background(), ocitest.New(t, "robot", "key")
	r := open(t, s, "key")
	digest := push(t, r, "api", "amd", "layer")
	raw, _ := json.Marshal(map[string]any{"manifests": []any{
		map[string]any{"digest": "sha256:none", "platform": map[string]any{"os": "unknown", "architecture": "unknown"}},
		map[string]any{"digest": digest, "platform": map[string]any{"os": "linux", "architecture": "amd64"}},
		map[string]any{"digest": digest, "platform": map[string]any{"os": "linux", "architecture": "arm64", "variant": "v8"}}}})
	list := manifest(t, r, "api", "all", "application/vnd.oci.image.index.v1+json", raw)
	v, err := r.Tag(ctx, "api", "all")
	if err != nil || v.Digest != list || !slices.Equal(v.Platforms, []string{"linux/amd64", "linux/arm64/v8"}) || v.Size == 0 {
		t.Errorf("%+v, %v", v, err)
	}
}

func TestDeleteTagKeepsTheOthers(t *testing.T) {
	ctx := context.Background()
	for _, byDigest := range []bool{false, true} {
		s := ocitest.New(t, "robot", "key")
		s.ByDigest = byDigest
		r := open(t, s, "key")
		push(t, r, "api", "1.0", "layer")
		push(t, r, "api", "latest", "layer") // the same image
		if err := r.DeleteTag(ctx, "api", "1.0"); err != nil {
			t.Fatal(err)
		}
		if l := s.Tags("shop-abc/api"); !slices.Equal(l, []string{"latest"}) {
			t.Errorf("by digest %v: %v", byDigest, l)
		}
		if _, err := r.Tag(ctx, "api", "latest"); err != nil {
			t.Errorf("by digest %v: %v", byDigest, err)
		}
		if err := r.DeleteImage(ctx, "api"); err != nil {
			t.Fatal(err)
		}
		if l := s.Images(); len(l) != 0 {
			t.Errorf("%v", l)
		}
	}
}

func TestTheKeyStaysHome(t *testing.T) {
	r, err := oci.Open("registry.example.com/shop", "robot", "key", nil)
	if err != nil {
		t.Fatal(err)
	}
	for at, own := range map[string]bool{"https://registry.example.com/v2/x": true, "http://registry.example.com/v2/x": false, "https://storage.example.com/x": false} {
		u, _ := url.Parse(at)
		if r.Own(u) != own {
			t.Error(at)
		}
	}
	for _, bad := range []string{"", "ftp://registry.example.com", "https://a:b@registry.example.com", "https://registry.example.com?x=1"} {
		if _, err := oci.Open(bad, "a", "b", nil); err == nil {
			t.Errorf("%q", bad)
		}
	}
}
