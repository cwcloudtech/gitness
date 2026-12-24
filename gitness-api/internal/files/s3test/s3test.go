// Package s3test is a small object storage in memory, for the tests.
package s3test

import (
	"bufio"
	"bytes"
	"crypto/md5" // #nosec G501 -- what an ETag is
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitness-api/internal/config"
)

// Server has the objects by their bucket and key: bucket/key.
type Server struct {
	mu       sync.Mutex
	objects  map[string][]byte
	requests int
	URL      string
}

// New starts a server, until the end of the test.
func New(t *testing.T) *Server {
	s := &Server{objects: map[string][]byte{}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

// Config is the one of a bucket named test.
func (s *Server) Config() config.S3 {
	return config.S3{Endpoint: s.URL, Region: "us-east-1", AccessKey: "a", SecretKey: "b", PathStyle: "true", Write: true,
		Artifacts: "test/artifacts", Uploads: "test/uploads", LFS: "test/lfs", Backups: "test/backups"}
}

// Set writes an object.
func (s *Server) Set(key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = data
}

// Keys are the names of the objects, in order.
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []string{}
	for k := range s.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Requests is how many there were.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.Trim(r.URL.Path, "/")
	if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "" {
		s.send(w, r, key)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	switch {
	case r.Method == http.MethodPut:
		data, err := body(r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.objects[key] = data
		w.Header().Set("ETag", etag(data))
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Query().Get("list-type") == "2":
		s.list(w, key, r.URL.Query().Get("prefix"))
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// send doesn't hold the others: a client may read it slowly, or never.
func (s *Server) send(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	s.requests++
	data, ok := s.objects[key]
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		return
	}
	w.Header().Set("ETag", etag(data))
	http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(data))
}

func (s *Server) list(w io.Writer, bucket, prefix string) {
	type object struct {
		Key          string
		Size         int
		LastModified string
	}
	var out struct {
		XMLName  xml.Name `xml:"ListBucketResult"`
		Contents []object
	}
	for name, data := range s.objects {
		if key, ok := strings.CutPrefix(name, bucket+"/"); ok && strings.HasPrefix(key, prefix) {
			out.Contents = append(out.Contents, object{key, len(data), "2026-01-01T00:00:00Z"})
		}
	}
	slices.SortFunc(out.Contents, func(a, b object) int { return strings.Compare(a.Key, b.Key) })
	_ = xml.NewEncoder(w).Encode(out)
}

func etag(data []byte) string {
	sum := md5.Sum(data) // #nosec G401 -- what an ETag is
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// body reads what was sent, in the signed chunks of S3 or not.
func body(r *http.Request) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		return io.ReadAll(r.Body)
	}
	in, out := bufio.NewReader(r.Body), []byte{}
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		size, _, _ := strings.Cut(strings.TrimSpace(line), ";")
		n, err := strconv.ParseInt(size, 16, 64)
		if err != nil || n == 0 {
			return out, err
		}
		part := make([]byte, n+2)
		if _, err := io.ReadFull(in, part); err != nil {
			return nil, err
		}
		out = append(out, part[:n]...)
	}
}
