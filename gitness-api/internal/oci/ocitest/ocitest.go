// Package ocitest is a small container registry in memory, for the tests.
package ocitest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gitness-api/internal/oci"
)

// Server has the blobs and the manifests by the name of their image.
type Server struct {
	URL            string
	User, Password string
	// Bearer makes the registry ask for a token, as most of them do. Else it takes the password itself.
	Bearer bool
	// ByDigest refuses to delete a tag alone.
	ByDigest bool
	// Elsewhere is where the blobs are read, when it isn't in the registry.
	Elsewhere string
	// Tokens counts the ones which were given.
	Tokens int
	// Mounted are the images whose layers were reused.
	Mounted []string

	mu     sync.Mutex
	blobs  map[string][]byte
	kinds  map[string]string
	tags   map[string]string
	upload map[string][]byte
}

// New starts a registry, until the end of the test.
func New(t *testing.T, user, password string) *Server {
	s := &Server{User: user, Password: password, blobs: map[string][]byte{}, kinds: map[string]string{}, tags: map[string]string{}, upload: map[string][]byte{}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

// Tags are the ones of an image.
func (s *Server) Tags(image string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names(image)
}

// Images are the ones which have a tag.
func (s *Server) Images() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for k := range s.tags {
		name, _, _ := strings.Cut(k, ":")
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Server) names(image string) []string {
	out := []string{}
	for k := range s.tags {
		if name, tag, _ := strings.Cut(k, ":"); name == image {
			out = append(out, tag)
		}
	}
	slices.Sort(out)
	return out
}

var route = regexp.MustCompile(`^/v2/(.+)/(manifests|blobs/uploads|blobs|tags)/([^/]*)$`)

func (s *Server) allowed(w http.ResponseWriter, r *http.Request, image string) bool {
	user, password, basic := r.BasicAuth()
	need := "pull"
	if r.Method == http.MethodDelete {
		need = "delete"
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
		need = "push"
	}
	if !s.Bearer {
		if basic && user == s.User && password == s.Password {
			return true
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
	} else {
		scope, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer for:")
		if ok && (image == "" || strings.HasPrefix(scope, "repository:"+image+":") && strings.Contains(scope, need)) {
			return true
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+s.URL+`/token",service="test"`)
	}
	w.WriteHeader(http.StatusUnauthorized)
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path == "/token" {
		if user, password, _ := r.BasicAuth(); user != s.User || password != s.Password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.Tokens++
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "for:" + r.URL.Query().Get("scope"), "expires_in": 300})
		return
	}
	m := route.FindStringSubmatch(r.URL.Path)
	if m == nil {
		if s.allowed(w, r, "") {
			w.WriteHeader(http.StatusOK)
		}
		return
	}
	image, kind, ref := m[1], m[2], m[3]
	if !s.allowed(w, r, image) {
		return
	}
	body, _ := io.ReadAll(r.Body)
	q := r.URL.Query()
	h := w.Header()
	switch {
	case kind == "tags":
		all := s.names(image)
		if len(all) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		from := 0
		if last := q.Get("last"); last != "" {
			from = slices.Index(all, last) + 1
		}
		to := len(all)
		if n, _ := strconv.Atoi(q.Get("n")); n > 0 && from+min(n, 2) < to { // two a page
			to = from + min(n, 2)
			h.Set("Link", fmt.Sprintf(`</v2/%s/tags/list?last=%s&n=%d>; rel="next"`, image, all[to-1], n))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": image, "tags": all[from:to]})
	case kind == "blobs/uploads" && r.Method == http.MethodPost:
		if d, from := q.Get("mount"), q.Get("from"); d != "" && from != "" && s.blobs[from+"@"+d] != nil {
			s.blobs[image+"@"+d] = s.blobs[from+"@"+d]
			s.Mounted = append(s.Mounted, from)
			h.Set("Location", "/v2/"+image+"/blobs/"+d)
			h.Set("Docker-Content-Digest", d)
			w.WriteHeader(http.StatusCreated)
			return
		}
		id := strconv.Itoa(len(s.upload) + 1)
		s.upload[id] = []byte{}
		h.Set("Location", "/v2/"+image+"/blobs/uploads/"+id+"?state=secret%2Fstate")
		w.WriteHeader(http.StatusAccepted)
	case kind == "blobs/uploads":
		if s.upload[ref] == nil || q.Get("state") != "secret/state" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.upload[ref] = append(s.upload[ref], body...)
		if r.Method == http.MethodPatch {
			h.Set("Location", s.URL+r.URL.String())
			h.Set("Range", fmt.Sprintf("0-%d", len(s.upload[ref])-1))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		d := q.Get("digest")
		if oci.Digest(s.upload[ref]) != d {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.blobs[image+"@"+d] = s.upload[ref]
		h.Set("Location", "/v2/"+image+"/blobs/"+d)
		h.Set("Docker-Content-Digest", d)
		w.WriteHeader(http.StatusCreated)
	case kind == "manifests" && r.Method == http.MethodPut:
		d := oci.Digest(body)
		s.blobs[image+"@"+d], s.kinds[d] = body, r.Header.Get("Content-Type")
		if ref != d {
			s.tags[image+":"+ref] = d
		}
		h.Set("Location", "/v2/"+image+"/manifests/"+d)
		h.Set("Docker-Content-Digest", d)
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete:
		if _, tag := s.tags[image+":"+ref]; tag {
			if s.ByDigest {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			delete(s.tags, image+":"+ref)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if s.blobs[image+"@"+ref] == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(s.blobs, image+"@"+ref)
		for k, d := range s.tags {
			if d == ref && strings.HasPrefix(k, image+":") {
				delete(s.tags, k)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		if d, ok := s.tags[image+":"+ref]; ok {
			ref = d
		}
		b, ok := s.blobs[image+"@"+ref]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if kind == "blobs" && s.Elsewhere != "" {
			h.Set("Location", s.Elsewhere+"/"+ref)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		h.Set("Docker-Content-Digest", ref)
		h.Set("Content-Type", s.kinds[ref])
		h.Set("Content-Length", strconv.Itoa(len(b)))
		_, _ = w.Write(b)
	}
}
