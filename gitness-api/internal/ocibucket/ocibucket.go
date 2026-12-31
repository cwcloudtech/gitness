// Package ocibucket is a container registry in a bucket: it answers the protocol of the OCI Distribution Specification,
// which docker, helm and the others use, and keeps what they push in S3. It's the transport of an oci.Registry, which
// then speaks to it as to the registry of a provider.
//
// Everything of an image is in its folder:
//
//	images/<image>/blobs/sha256/<hex>          the layers and the configurations
//	images/<image>/manifests/sha256/<hex>      the manifests, whose Content-Type is their media type
//	images/<image>/tags/<tag>                  the digest of its manifest
//	images/<image>/referrers/<hex>/<hex>       the manifests which are about another one: signatures, SBOM
//	images/<image>/deleted/<hex>               the manifests whose tag was deleted, for Sweep
//	images/<image>/uploads/<id>/<n>            the layers which are being received
//
// Two images never share a layer, so that deleting one can't break another.
package ocibucket

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sync/errgroup"

	"gitness-api/internal/files"
	"gitness-api/internal/oci"
)

const (
	// Endpoint is the address of the registry for an oci.Registry. It exists nowhere.
	Endpoint = "https://bucket.invalid"

	maxManifest = 4 << 20
	maxTag      = 1 << 10
	together    = 16

	index  = "application/vnd.oci.image.index.v1+json"
	binary = "application/octet-stream"
)

// Registry keeps the images in a bucket.
type Registry struct {
	files files.Objects
}

// New opens the registry of a bucket.
func New(b files.Objects) *Registry { return &Registry{b} }

// failure is what the client did wrong.
type failure struct {
	status        int
	code, message string
	header        http.Header
}

func (f *failure) Error() string { return f.message }

func fail(status int, code, message string) error {
	return &failure{status: status, code: code, message: message}
}

var (
	errDigest       = fail(http.StatusBadRequest, "DIGEST_INVALID", "provided digest did not match uploaded content")
	errNoUpload     = fail(http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "blob upload unknown to registry")
	errNoBlob       = fail(http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
	errNoManifest   = fail(http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
	errUnsupported  = fail(http.StatusMethodNotAllowed, "UNSUPPORTED", "The operation is unsupported")
	errBadManifest  = fail(http.StatusBadRequest, "MANIFEST_INVALID", "manifest invalid")
	errCut          = fail(http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "the content was cut")
	errBigManifest  = fail(http.StatusRequestEntityTooLarge, "MANIFEST_INVALID", "the manifest is too large")
	errNotSupported = fail(http.StatusBadRequest, "DIGEST_INVALID", "the digest must be a sha256")
)

var (
	route     = regexp.MustCompile(`^/v2/([a-z0-9][a-z0-9._-]*)/(manifests|blobs/uploads|blobs|tags|referrers)/([^/]*)$`)
	digested  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	tagName   = regexp.MustCompile(`^\w[\w.-]{0,127}$`)
	uploadID  = regexp.MustCompile(`^[a-z0-9]{10,64}$`)
	oneRange  = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)
	sentRange = regexp.MustCompile(`^(?:bytes[ =])?(\d+)-(\d+)`)
)

// request is one about an image.
type request struct {
	*http.Request
	image, ref string
	query      url.Values
}

func (q *request) at(parts ...string) string { return at(q.image, parts...) }

func at(image string, parts ...string) string {
	return path.Join(append([]string{"images", image}, parts...)...)
}

func hexOf(digest string) string { return strings.TrimPrefix(digest, "sha256:") }

func blobAt(image, digest string) string     { return at(image, "blobs/sha256", hexOf(digest)) }
func manifestAt(image, digest string) string { return at(image, "manifests/sha256", hexOf(digest)) }

// answer is a response being made.
type answer struct {
	status int
	header http.Header
	body   io.ReadCloser
}

func reply(status int, header map[string]string, body []byte) *answer {
	a := &answer{status: status, header: http.Header{}, body: http.NoBody}
	for k, v := range header {
		a.header.Set(k, v)
	}
	if body != nil {
		a.header.Set("Content-Length", strconv.Itoa(len(body)))
		a.body = io.NopCloser(bytes.NewReader(body))
	}
	return a
}

// RoundTrip answers a request, as the registry of a provider would.
func (r *Registry) RoundTrip(q *http.Request) (*http.Response, error) {
	if q.Body != nil {
		defer func() { _ = q.Body.Close() }()
	}
	a, err := r.serve(q)
	var f *failure
	switch {
	case errors.As(err, &f):
		raw, _ := json.Marshal(map[string]any{"errors": []any{map[string]any{"code": f.code, "message": f.message, "detail": nil}}})
		a = reply(f.status, map[string]string{"Content-Type": "application/json"}, raw)
		for k, v := range f.header {
			a.header[k] = v
		}
	case errors.Is(err, files.ErrRefused):
		return nil, fmt.Errorf("%w: %w", oci.ErrRefused, err)
	case err != nil:
		return nil, err
	}
	if q.Method == http.MethodHead {
		_ = a.body.Close()
		a.body = http.NoBody
	}
	size, err := strconv.ParseInt(a.header.Get("Content-Length"), 10, 64)
	if err != nil {
		size = -1
	}
	return &http.Response{Status: strconv.Itoa(a.status) + " " + http.StatusText(a.status), StatusCode: a.status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: a.header, Body: a.body, ContentLength: size, Request: q}, nil
}

func (r *Registry) serve(h *http.Request) (*answer, error) {
	if h.URL.Path == "/v2/" {
		return reply(http.StatusOK, nil, []byte("{}")), nil
	}
	m := route.FindStringSubmatch(h.URL.Path)
	if m == nil {
		return nil, fail(http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
	}
	q := &request{h, m[1], m[3], h.URL.Query()}
	read := h.Method == http.MethodGet || h.Method == http.MethodHead
	switch kind := m[2]; {
	case kind == "tags" && q.ref == "list" && read:
		return r.tags(q)
	case kind == "referrers" && read:
		return r.referrers(q)
	case kind == "manifests" && read:
		return r.manifest(q)
	case kind == "manifests" && h.Method == http.MethodPut:
		return r.putManifest(q)
	case kind == "manifests" && h.Method == http.MethodDelete:
		return r.deleteManifest(q)
	case kind == "blobs" && read:
		return r.blob(q)
	case kind == "blobs/uploads" && q.ref == "" && h.Method == http.MethodPost:
		return r.begin(q)
	case kind == "blobs/uploads" && q.ref != "":
		return r.upload(q)
	}
	return nil, errUnsupported
}

// blob gives a layer, or a part of it. It goes through gitness: the clients may have no way to the bucket.
func (r *Registry) blob(q *request) (*answer, error) {
	if !digested.MatchString(q.ref) {
		return nil, errNotSupported
	}
	ctx, key := q.Context(), blobAt(q.image, q.ref)
	o, err := r.files.Stat(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoBlob
	}
	if err != nil {
		return nil, err
	}
	h := map[string]string{"Content-Type": binary, "Docker-Content-Digest": q.ref, "Accept-Ranges": "bytes"}
	if q.Method == http.MethodHead {
		h["Content-Length"] = strconv.FormatInt(o.Size, 10)
		return reply(http.StatusOK, h, nil), nil
	}
	from, to, part := int64(0), o.Size, false
	if m := oneRange.FindStringSubmatch(q.Header.Get("Range")); m != nil && m[1]+m[2] != "" {
		if from, to, part = span(m[1], m[2], o.Size); !part {
			return nil, &failure{status: http.StatusRequestedRangeNotSatisfiable, code: "SIZE_INVALID", message: "range not satisfiable", header: http.Header{"Content-Range": {fmt.Sprintf("bytes */%d", o.Size)}}}
		}
	}
	f, err := r.files.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	h["Content-Length"] = strconv.FormatInt(to-from, 10)
	a := reply(http.StatusOK, h, nil)
	if part {
		a.status = http.StatusPartialContent
		a.header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to-1, o.Size))
	}
	a.body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(f, to-from), f}
	return a, nil
}

// span reads a range: from-to, from- or -last. The end isn't in it.
func span(a, b string, size int64) (from, to int64, ok bool) {
	x, errA := strconv.ParseInt(a, 10, 64)
	y, errB := strconv.ParseInt(b, 10, 64)
	switch {
	case a == "":
		return max(0, size-y), size, errB == nil && y > 0 && size > 0
	case b == "":
		return x, size, errA == nil && x < size
	}
	return x, min(y+1, size), errA == nil && errB == nil && x <= y && x < size
}

// state is how far an upload is. The client gives it back with the address of the upload, which the API has sealed: the
// next part can then be received by another server.
type state struct {
	Parts int
	Size  int64
	Hash  []byte `json:",omitempty"`
}

func (u *state) hash() (hash.Hash, error) {
	h := sha256.New()
	if u.Hash == nil {
		return h, nil
	}
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(u.Hash); err != nil {
		return nil, errNoUpload
	}
	return h, nil
}

func (q *request) uploading(status int, id string, u *state) (*answer, error) {
	raw, err := json.Marshal(u)
	if err != nil {
		return nil, err
	}
	return reply(status, map[string]string{"Location": Endpoint + "/v2/" + q.image + "/blobs/uploads/" + id + "?state=" + base64.RawURLEncoding.EncodeToString(raw),
		"Docker-Upload-Uuid": id, "Range": fmt.Sprintf("0-%d", max(0, u.Size-1)), "Content-Length": "0"}, nil), nil
}

func (q *request) stored(kind, digest string) *answer {
	return reply(http.StatusCreated, map[string]string{"Location": Endpoint + "/v2/" + q.image + "/" + kind + "/" + digest, "Docker-Content-Digest": digest, "Content-Length": "0"}, nil)
}

// begin starts an upload, or takes the layer of another image.
func (r *Registry) begin(q *request) (*answer, error) {
	ctx := q.Context()
	if d, from := q.query.Get("mount"), q.query.Get("from"); digested.MatchString(d) && from != "" && !strings.Contains(from, "/") {
		err := r.files.Copy(ctx, blobAt(from, d), blobAt(q.image, d))
		if err == nil {
			return q.stored("blobs", d), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if q.query.Get("digest") != "" {
		return r.finish(q, "", &state{})
	}
	return q.uploading(http.StatusAccepted, strings.ToLower(rand.Text()), &state{})
}

func (r *Registry) upload(q *request) (*answer, error) {
	raw, err := base64.RawURLEncoding.DecodeString(q.query.Get("state"))
	u := &state{}
	if err != nil || json.Unmarshal(raw, u) != nil || !uploadID.MatchString(q.ref) {
		return nil, errNoUpload
	}
	switch q.Method {
	case http.MethodGet, http.MethodHead:
		return q.uploading(http.StatusNoContent, q.ref, u)
	case http.MethodDelete:
		return reply(http.StatusNoContent, nil, nil), r.files.RemoveAll(q.Context(), q.at("uploads", q.ref))
	case http.MethodPatch:
		if m := sentRange.FindStringSubmatch(q.Header.Get("Content-Range")); m != nil && m[1] != strconv.FormatInt(u.Size, 10) {
			return q.uploading(http.StatusRequestedRangeNotSatisfiable, q.ref, u)
		}
		if err := r.receive(q, u); err != nil {
			return nil, err
		}
		return q.uploading(http.StatusAccepted, q.ref, u)
	case http.MethodPut:
		return r.finish(q, q.ref, u)
	}
	return nil, errUnsupported
}

func (q *request) part(id string, n int) string { return q.at("uploads", id, fmt.Sprintf("%06d", n)) }

// receive writes a part of a layer. The digest isn't known yet: it's counted on the way.
func (r *Registry) receive(q *request, u *state) error {
	h, err := u.hash()
	if err != nil {
		return err
	}
	n := &counted{r: q.Body}
	if err := r.files.Stream(q.Context(), q.part(q.ref, u.Parts), io.TeeReader(n, h), binary); err != nil {
		return cut(err)
	}
	u.Parts, u.Size = u.Parts+1, u.Size+n.n
	u.Hash, err = h.(encoding.BinaryMarshaler).MarshalBinary()
	return err
}

func cut(err error) error {
	if errors.Is(err, files.ErrCut) {
		return errCut
	}
	return err
}

type counted struct {
	r io.Reader
	n int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// checked fails at the end of a content which isn't the one of its digest: nothing is then written.
type checked struct {
	r    io.Reader
	h    hash.Hash
	want string
}

func (c *checked) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	_, _ = c.h.Write(p[:n])
	if err == io.EOF && hex.EncodeToString(c.h.Sum(nil)) != c.want {
		err = errDigest
	}
	return n, err
}

// finish gives a layer its name, once its digest is the right one.
func (r *Registry) finish(q *request, id string, u *state) (*answer, error) {
	ctx, digest := q.Context(), q.query.Get("digest")
	if !digested.MatchString(digest) {
		return nil, errNotSupported
	}
	key := blobAt(q.image, digest)
	last := q.Body != nil && q.Body != http.NoBody && q.ContentLength != 0
	if u.Parts == 0 { // the whole layer at once, as containerd and helm do
		body := io.Reader(http.NoBody)
		if last {
			body = q.Body
		}
		if err := r.files.Stream(ctx, key, &checked{body, sha256.New(), hexOf(digest)}, binary); err != nil {
			return nil, cut(err)
		}
		return q.stored("blobs", digest), nil
	}
	if last {
		if err := r.receive(q, u); err != nil {
			return nil, err
		}
	}
	h, err := u.hash()
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) != hexOf(digest) {
		_ = r.files.RemoveAll(ctx, q.at("uploads", id))
		return nil, errDigest
	}
	if u.Parts == 1 {
		err = r.files.Copy(ctx, q.part(id, 0), key)
	} else {
		all := &parts{r: r, q: q, id: id, count: u.Parts}
		err = r.files.Stream(ctx, key, &checked{all, sha256.New(), hexOf(digest)}, binary)
		all.close()
	}
	if errors.Is(err, fs.ErrNotExist) { // the client asks again after an answer which it didn't get
		if _, e := r.files.Stat(ctx, key); e == nil {
			return q.stored("blobs", digest), nil
		}
		return nil, errNoUpload
	}
	if err != nil {
		return nil, err
	}
	_ = r.files.RemoveAll(ctx, q.at("uploads", id)) // else Sweep does it
	return q.stored("blobs", digest), nil
}

// parts reads the parts of a layer, one after the other.
type parts struct {
	r        *Registry
	q        *request
	id       string
	n, count int
	open     files.File
}

func (p *parts) Read(b []byte) (int, error) {
	for {
		if p.open == nil {
			if p.n == p.count {
				return 0, io.EOF
			}
			f, err := p.r.files.Open(p.q.Context(), p.q.part(p.id, p.n))
			if err != nil {
				return 0, err
			}
			p.open, p.n = f, p.n+1
		}
		n, err := p.open.Read(b)
		if err != io.EOF {
			return n, err
		}
		p.close()
		if n > 0 {
			return n, nil
		}
	}
}

func (p *parts) close() {
	if p.open != nil {
		_ = p.open.Close()
		p.open = nil
	}
}

type descriptor struct {
	MediaType    string            `json:"mediaType"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	URLs         []string          `json:"urls,omitempty"`
}

type manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        *descriptor       `json:"config"`
	Layers        []descriptor      `json:"layers"`
	Manifests     []descriptor      `json:"manifests"`
	Subject       *descriptor       `json:"subject"`
	Annotations   map[string]string `json:"annotations"`
}

// blobs are the ones which the manifest needs. A layer with an address of its own may not be there.
func (m *manifest) blobs() (needed []string, all []string) {
	l := m.Layers
	if m.Config != nil {
		l = append([]descriptor{*m.Config}, l...)
	}
	for _, d := range l {
		all = append(all, d.Digest)
		if len(d.URLs) == 0 {
			needed = append(needed, d.Digest)
		}
	}
	return needed, all
}

// resolve gives the digest of a tag.
func (r *Registry) resolve(ctx context.Context, image, ref string) (string, error) {
	if digested.MatchString(ref) {
		return ref, nil
	}
	if !tagName.MatchString(ref) {
		return "", errNoManifest
	}
	raw, _, err := r.files.Read(ctx, at(image, "tags", ref), maxTag)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errNoManifest
	}
	return string(raw), err
}

func (r *Registry) manifest(q *request) (*answer, error) {
	ctx := q.Context()
	digest, err := r.resolve(ctx, q.image, q.ref)
	if err != nil {
		return nil, err
	}
	raw, o, err := r.files.Read(ctx, manifestAt(q.image, digest), maxManifest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoManifest
	}
	if err != nil {
		return nil, err
	}
	return reply(http.StatusOK, map[string]string{"Content-Type": o.Type, "Docker-Content-Digest": digest, "Etag": `"` + digest + `"`}, raw), nil
}

func (r *Registry) write(ctx context.Context, key, kind string, raw []byte) error {
	return r.files.Stream(ctx, key, bytes.NewReader(raw), kind)
}

// putManifest writes a manifest, once everything it needs is there.
func (r *Registry) putManifest(q *request) (*answer, error) {
	ctx := q.Context()
	raw, err := io.ReadAll(io.LimitReader(q.Body, maxManifest+1))
	if err != nil {
		return nil, errCut
	}
	if len(raw) > maxManifest {
		return nil, errBigManifest
	}
	digest, isTag := oci.Digest(raw), !strings.Contains(q.ref, ":")
	if isTag && !tagName.MatchString(q.ref) {
		return nil, fail(http.StatusBadRequest, "TAG_INVALID", "manifest tag did not match URI")
	}
	if !isTag && q.ref != digest {
		return nil, errDigest
	}
	var m manifest
	if json.Unmarshal(raw, &m) != nil || m.SchemaVersion != 2 {
		return nil, errBadManifest
	}
	kind, _, _ := strings.Cut(q.Header.Get("Content-Type"), ";")
	if kind = strings.TrimSpace(kind); kind == "" {
		kind = m.MediaType
	}
	if kind == "" || m.MediaType != "" && m.MediaType != kind {
		return nil, errBadManifest
	}
	needed, _ := m.blobs()
	g, inside := errgroup.WithContext(ctx)
	g.SetLimit(together)
	has := func(key, digest string) {
		g.Go(func() error {
			_, err := r.files.Stat(inside, key)
			if errors.Is(err, fs.ErrNotExist) {
				return fail(http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN", "blob unknown to registry: "+digest)
			}
			return err
		})
	}
	for _, d := range needed {
		if !digested.MatchString(d) {
			return nil, errNotSupported
		}
		has(blobAt(q.image, d), d)
	}
	for _, d := range m.Manifests {
		if !digested.MatchString(d.Digest) {
			return nil, errNotSupported
		}
		has(manifestAt(q.image, d.Digest), d.Digest)
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if m.Subject != nil && !digested.MatchString(m.Subject.Digest) {
		return nil, errNotSupported
	}
	if err := r.write(ctx, manifestAt(q.image, digest), kind, raw); err != nil {
		return nil, err
	}
	a := q.stored("manifests", digest)
	if m.Subject != nil {
		d := descriptor{MediaType: kind, Digest: digest, Size: int64(len(raw)), ArtifactType: m.ArtifactType, Annotations: m.Annotations}
		if d.ArtifactType == "" && m.Config != nil {
			d.ArtifactType = m.Config.MediaType
		}
		about, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		if err := r.write(ctx, q.at("referrers", hexOf(m.Subject.Digest), hexOf(digest)), "application/json", about); err != nil {
			return nil, err
		}
		a.header.Set("OCI-Subject", m.Subject.Digest)
	}
	if isTag {
		err = r.write(ctx, q.at("tags", q.ref), "text/plain", []byte(digest))
	}
	return a, err
}

// tags lists the tags, in the order of their names.
func (r *Registry) tags(q *request) (*answer, error) {
	most, err := strconv.Atoi(q.query.Get("n"))
	if err != nil || most < 0 || most > 10000 {
		most = 10000
	}
	enough := errors.New("enough")
	names, more, dir, after := []string{}, false, q.at("tags"), ""
	if last := q.query.Get("last"); tagName.MatchString(last) {
		after = dir + "/" + last
	}
	err = r.files.List(q.Context(), dir, after, func(o files.Object) error {
		if len(names) == most {
			more = true
			return enough
		}
		names = append(names, path.Base(o.Key))
		return nil
	})
	if err != nil && err != enough {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{"name": q.image, "tags": names})
	if err != nil {
		return nil, err
	}
	a := reply(http.StatusOK, map[string]string{"Content-Type": "application/json"}, raw)
	if more && most > 0 {
		a.header.Set("Link", fmt.Sprintf(`</v2/%s/tags/list?%s>; rel="next"`, q.image, url.Values{"last": {names[most-1]}, "n": {strconv.Itoa(most)}}.Encode()))
	}
	return a, nil
}

// referrers lists what is about a manifest. There may be nothing: it isn't an error.
func (r *Registry) referrers(q *request) (*answer, error) {
	if !digested.MatchString(q.ref) {
		return nil, errNotSupported
	}
	found, err := gather(q.Context(), r, q.at("referrers", hexOf(q.ref)), func(raw []byte) (d descriptor, err error) {
		return d, json.Unmarshal(raw, &d)
	}, nil)
	if err != nil {
		return nil, err
	}
	h, kind, list := map[string]string{"Content-Type": index}, q.query.Get("artifactType"), []descriptor{}
	for _, d := range found {
		if kind == "" || d.value.ArtifactType == kind {
			list = append(list, d.value)
		}
	}
	if kind != "" {
		h["OCI-Filters-Applied"] = "artifactType"
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": index, "manifests": list})
	return reply(http.StatusOK, h, raw), err
}

// deleteManifest deletes a tag alone, or a manifest with all its tags. Sweep deletes what nothing uses anymore.
func (r *Registry) deleteManifest(q *request) (*answer, error) {
	ctx := q.Context()
	digest, err := r.resolve(ctx, q.image, q.ref)
	if err != nil {
		return nil, err
	}
	if digest != q.ref {
		if err := r.write(ctx, q.at("deleted", hexOf(digest)), "text/plain", []byte(digest)); err != nil {
			return nil, err
		}
		return reply(http.StatusAccepted, nil, nil), r.files.Remove(ctx, q.at("tags", q.ref))
	}
	if _, err := r.files.Stat(ctx, manifestAt(q.image, digest)); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoManifest
	} else if err != nil {
		return nil, err
	}
	tags, err := gather(ctx, r, q.at("tags"), text, nil)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		if t.value == digest {
			if err := r.files.Remove(ctx, t.Key); err != nil {
				return nil, err
			}
		}
	}
	// It goes now, even when it's a part of an image for several platforms: it was asked for.
	return reply(http.StatusAccepted, nil, nil), r.drop(ctx, q.image, digest)
}
