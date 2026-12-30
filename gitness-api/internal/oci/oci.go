// Package oci talks to a container registry with the protocol of the OCI Distribution Specification, which docker,
// helm and the others use.
package oci

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxAnswer    = 1 << 20
	maxManifest  = 4 << 20
	maxTags      = 10000
	maxRedirects = 3
	margin       = 20 * time.Second

	manifestList = "application/vnd.docker.distribution.manifest.list.v2+json"
	index        = "application/vnd.oci.image.index.v1+json"
	docker       = "application/vnd.docker.distribution.manifest.v2+json"
	oci          = "application/vnd.oci.image.manifest.v1+json"
)

// Accept are the manifests which are understood.
var Accept = strings.Join([]string{index, manifestList, oci, docker}, ", ")

var (
	// ErrNotFound is an image, a tag or a manifest which the registry doesn't have.
	ErrNotFound = errors.New("not found in the registry")
	// ErrRefused is a registry which refuses the user and the password.
	ErrRefused = errors.New("the registry refuses the key")
	// ErrKeep is a registry which doesn't let its images be deleted.
	ErrKeep = errors.New("the registry doesn't allow to delete")
)

type token struct {
	header string
	until  time.Time
}

// Registry is a place for images: a server, or a folder in it.
type Registry struct {
	base           url.URL
	folder         string
	user, password string
	http           *http.Client

	mu        sync.Mutex
	challenge *challenge
	tokens    map[string]token
}

// challenge is what the registry asks for: a token of its server, or the password itself without any realm.
type challenge struct{ realm, service string }

// Open prepares the connection. The endpoint is what the names of the images begin with, without a scheme but for a
// registry without TLS: registry.example.com/shop.
func Open(endpoint, user, password string, transport http.RoundTripper) (*Registry, error) {
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("the address of the registry isn't valid")
	}
	return &Registry{base: url.URL{Scheme: u.Scheme, Host: u.Host}, folder: strings.Trim(u.Path, "/"), user: user, password: password, tokens: map[string]token{},
		http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// URL is an address of the registry about an image: manifests/latest.
func (r *Registry) URL(image, rest string, query url.Values) *url.URL {
	u := r.base
	u.Path, u.RawQuery = "/v2/"+r.Name(image)+"/"+rest, query.Encode()
	return &u
}

// Name is the whole name of an image, with its folder.
func (r *Registry) Name(image string) string { return strings.TrimPrefix(r.folder+"/"+image, "/") }

// Own tells whether an address is one of this server: the others never get the key.
func (r *Registry) Own(u *url.URL) bool { return u.Scheme == r.base.Scheme && u.Host == r.base.Host }

var asked = regexp.MustCompile(`(\w+)="([^"]*)"`)

func read(header string) *challenge {
	kind, rest, _ := strings.Cut(header, " ")
	c := &challenge{}
	if strings.EqualFold(kind, "Bearer") {
		for _, m := range asked.FindAllStringSubmatch(rest, -1) {
			switch m[1] {
			case "realm":
				c.realm = m[2]
			case "service":
				c.service = m[2]
			}
		}
	}
	return c
}

func (r *Registry) small(ctx context.Context, u *url.URL, basic bool) (*http.Response, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	if basic {
		q.SetBasicAuth(r.user, r.password)
	}
	res, err := r.http.Do(q)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	return res, raw, err
}

// authorization is the header for an image, "" for the server itself.
func (r *Registry) authorization(ctx context.Context, image, actions string, again bool) (string, error) {
	r.mu.Lock()
	c := r.challenge
	t := r.tokens[image+" "+actions]
	r.mu.Unlock()
	if c == nil {
		root := r.base
		root.Path = "/v2/"
		res, _, err := r.small(ctx, &root, false)
		if err != nil {
			return "", err
		}
		if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusUnauthorized {
			return "", fmt.Errorf("the registry answered %d", res.StatusCode)
		}
		c = read(res.Header.Get("WWW-Authenticate"))
		r.mu.Lock()
		r.challenge = c
		r.mu.Unlock()
	}
	if c.realm == "" {
		q := http.Request{Header: http.Header{}}
		q.SetBasicAuth(r.user, r.password)
		return q.Header.Get("Authorization"), nil
	}
	if !again && time.Now().Before(t.until) {
		return t.header, nil
	}
	u, err := url.Parse(c.realm)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != r.base.Scheme {
		return "", errors.New("the registry gives an address for its tokens which can't be used")
	}
	q := u.Query()
	if c.service != "" {
		q.Set("service", c.service)
	}
	if image != "" {
		q.Set("scope", "repository:"+r.Name(image)+":"+actions)
	}
	u.RawQuery = q.Encode()
	res, raw, err := r.small(ctx, u, true)
	switch {
	case err != nil:
		return "", err
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return "", ErrRefused
	case res.StatusCode != http.StatusOK:
		return "", fmt.Errorf("the server of the tokens answered %d", res.StatusCode)
	}
	var x struct {
		Token   string
		Access  string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &x); err != nil {
		return "", errors.New("the server of the tokens gave an answer which can't be read")
	}
	if x.Token == "" {
		x.Token = x.Access
	}
	if x.Expires <= 0 {
		x.Expires = 60 // the default of the specification
	}
	t = token{"Bearer " + x.Token, time.Now().Add(time.Duration(x.Expires)*time.Second - margin)}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, old := range r.tokens {
		if time.Now().After(old.until) {
			delete(r.tokens, k)
		}
	}
	r.tokens[image+" "+actions] = t
	return t.header, nil
}

// Check tells whether the user and the password are accepted.
func (r *Registry) Check(ctx context.Context) error {
	root := r.base
	root.Path = "/v2/"
	res, err := r.Do(ctx, http.MethodGet, &root, "", nil, 0, nil)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrRefused
	}
	return fmt.Errorf("the registry answered %d", res.StatusCode)
}

// Do sends a request about an image, with the rights it needs. A body can only be sent once: its token is asked for
// first. The redirections are given back.
func (r *Registry) Do(ctx context.Context, method string, u *url.URL, image string, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	actions := "pull"
	switch method {
	case http.MethodGet, http.MethodHead:
	case http.MethodDelete:
		actions = "pull,push,delete"
	default:
		actions = "pull,push"
	}
	for again := false; ; again = true {
		q, err := http.NewRequestWithContext(ctx, method, u.String(), body)
		if err != nil {
			return nil, err
		}
		if body != nil {
			q.ContentLength = size
		}
		for k, v := range header {
			q.Header[k] = v
		}
		if r.Own(u) {
			a, err := r.authorization(ctx, image, actions, again)
			if err != nil {
				return nil, err
			}
			q.Header.Set("Authorization", a)
		}
		res, err := r.http.Do(q)
		if err != nil || res.StatusCode != http.StatusUnauthorized || again || body != nil {
			return res, err
		}
		_ = res.Body.Close()
	}
}

// get reads a small object, wherever the registry has it.
func (r *Registry) get(ctx context.Context, image, rest string, query url.Values, header http.Header) (http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u := r.URL(image, rest, query)
	for range maxRedirects {
		res, err := r.Do(ctx, http.MethodGet, u, image, nil, 0, header)
		if err != nil {
			return nil, nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxManifest+1))
		_ = res.Body.Close()
		if err != nil {
			return nil, nil, err
		}
		switch at, _ := res.Location(); {
		case res.StatusCode == http.StatusOK && len(raw) <= maxManifest:
			return res.Header, raw, nil
		case res.StatusCode == http.StatusOK:
			return nil, nil, errors.New("the registry gave an answer which is too large")
		case res.StatusCode/100 == 3 && at != nil:
			u = at
		default:
			return nil, nil, status(res.StatusCode)
		}
	}
	return nil, nil, errors.New("the registry redirects without an end")
}

func status(code int) error {
	switch code {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrRefused
	}
	return fmt.Errorf("the registry answered %d", code)
}

var next = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)

// Tags are the names of the tags of an image.
func (r *Registry) Tags(ctx context.Context, image string) ([]string, error) {
	out, query := []string{}, url.Values{"n": {"1000"}}
	for {
		h, raw, err := r.get(ctx, image, "tags/list", query, nil)
		if errors.Is(err, ErrNotFound) {
			return out, nil // never pushed, or without any tag left
		}
		if err != nil {
			return nil, err
		}
		var x struct{ Tags []string }
		if err := json.Unmarshal(raw, &x); err != nil {
			return nil, errors.New("the registry gave a list of tags which can't be read")
		}
		out = append(out, x.Tags...)
		m := next.FindStringSubmatch(h.Get("Link"))
		if m == nil || len(x.Tags) == 0 || len(out) >= maxTags {
			slices.Sort(out)
			return slices.Compact(out), nil
		}
		u, err := url.Parse(m[1])
		if err != nil {
			return nil, err
		}
		query = u.Query()
	}
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	Platform  *struct{ OS, Architecture, Variant string }
}

type manifest struct {
	MediaType    string `json:"mediaType"`
	ArtifactType string `json:"artifactType"`
	Config       descriptor
	Layers       []descriptor
	Manifests    []descriptor
	Annotations  map[string]string
}

// Tag is what a tag points at.
type Tag struct {
	Digest, MediaType, Revision string
	Size                        int64
	CreatedAt                   *time.Time
	Platforms                   []string
}

// helm is the configuration of a chart.
const helm = "application/vnd.cncf.helm.config.v1+json"

// Chart tells whether the tag is a Helm chart.
func (t *Tag) Chart() bool { return t.MediaType == helm }

func (r *Registry) manifest(ctx context.Context, image, ref string) (digest string, m *manifest, err error) {
	h, raw, err := r.get(ctx, image, "manifests/"+ref, nil, http.Header{"Accept": {Accept}})
	if err != nil {
		return "", nil, err
	}
	m = &manifest{}
	if err := json.Unmarshal(raw, m); err != nil {
		return "", nil, errors.New("the registry gave a manifest which can't be read")
	}
	return h.Get("Docker-Content-Digest"), m, nil
}

// Tag reads a tag. An image for several platforms has the size and the date of the first one.
func (r *Registry) Tag(ctx context.Context, image, name string) (*Tag, error) {
	digest, m, err := r.manifest(ctx, image, name)
	if err != nil {
		return nil, err
	}
	t := &Tag{Digest: digest}
	if len(m.Manifests) > 0 {
		first := ""
		for _, d := range m.Manifests {
			p := d.Platform
			if p == nil || p.OS == "unknown" { // an attestation of buildx
				continue
			}
			t.Platforms = append(t.Platforms, strings.Trim(p.OS+"/"+p.Architecture+"/"+p.Variant, "/"))
			if first == "" {
				first = d.Digest
			}
		}
		if first == "" {
			first = m.Manifests[0].Digest
		}
		if _, m, err = r.manifest(ctx, image, first); err != nil {
			return nil, err
		}
	}
	t.MediaType, t.Revision, t.Size = m.Config.MediaType, strings.TrimPrefix(m.Config.Digest, "sha256:"), m.Config.Size
	for _, l := range m.Layers {
		t.Size += l.Size
	}
	created := m.Annotations["org.opencontainers.image.created"]
	if created == "" && m.Config.Digest != "" && m.Config.Size < maxManifest {
		if _, raw, err := r.get(ctx, image, "blobs/"+m.Config.Digest, nil, nil); err == nil {
			var c struct{ Created string }
			_ = json.Unmarshal(raw, &c)
			created = c.Created
		}
	}
	if at, err := time.Parse(time.RFC3339Nano, created); err == nil && at.Year() > 1980 { // the reproducible builds have none
		t.CreatedAt = &at
	}
	return t, nil
}

func (r *Registry) remove(ctx context.Context, image, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := r.Do(ctx, http.MethodDelete, r.URL(image, "manifests/"+ref, nil), image, nil, 0, nil)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
		return nil
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return ErrKeep
	}
	return status(res.StatusCode)
}

// put sends a small object.
func (r *Registry) put(ctx context.Context, method string, u *url.URL, image, kind string, body []byte) (*http.Response, error) {
	res, err := r.Do(ctx, method, u, image, bytes.NewReader(body), int64(len(body)), http.Header{"Content-Type": {kind}})
	if err != nil {
		return nil, err
	}
	_ = res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, status(res.StatusCode)
	}
	return res, nil
}

// DeleteTag deletes a tag alone: the others which point at the same manifest stay. Many registries only delete a
// manifest with all its tags: the tag is then first moved to an empty image.
func (r *Registry) DeleteTag(ctx context.Context, image, name string) error {
	err := r.remove(ctx, image, name)
	if !errors.Is(err, ErrKeep) {
		return err
	}
	config := []byte(`{"gitness":"` + rand.Text() + `"}`)
	res, err := r.put(ctx, http.MethodPost, r.URL(image, "blobs/uploads/", nil), image, "application/octet-stream", nil)
	if err != nil {
		return err
	}
	at, err := res.Location()
	if err != nil {
		return err
	}
	q := at.Query()
	q.Set("digest", Digest(config))
	at.RawQuery = q.Encode()
	if _, err := r.put(ctx, http.MethodPut, at, image, "application/octet-stream", config); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": docker, "layers": []any{},
		"config": map[string]any{"mediaType": "application/vnd.docker.container.image.v1+json", "size": len(config), "digest": Digest(config)}})
	if err != nil {
		return err
	}
	if _, err := r.put(ctx, http.MethodPut, r.URL(image, "manifests/"+name, nil), image, docker, raw); err != nil {
		return err
	}
	return r.remove(ctx, image, Digest(raw))
}

// DeleteImage deletes all the manifests which have a tag.
func (r *Registry) DeleteImage(ctx context.Context, image string) error {
	tags, err := r.Tags(ctx, image)
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, name := range tags {
		digest, _, err := r.manifest(ctx, image, name)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !gone[digest] {
			if err := r.remove(ctx, image, digest); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			gone[digest] = true
		}
	}
	return nil
}
