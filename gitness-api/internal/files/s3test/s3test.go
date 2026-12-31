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
	"net/url"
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
	types    map[string]string
	parts    map[string]map[int][]byte // of the uploads in several parts
	requests int
	URL      string
	// Modified is the date of all the objects, 2026-01-01 without it.
	Modified time.Time
}

// New starts a server, until the end of the test.
func New(t *testing.T) *Server {
	s := &Server{objects: map[string][]byte{}, types: map[string]string{}, parts: map[string]map[int][]byte{}}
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
	q := r.URL.Query()
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && q.Get("list-type") == "" {
		s.send(w, r, key)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	id := q.Get("uploadId")
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		id = strconv.Itoa(s.requests)
		s.parts[id], s.types[key] = map[int][]byte{}, r.Header.Get("Content-Type")
		_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>"+id+"</UploadId></InitiateMultipartUploadResult>")
	case r.Method == http.MethodPost && id != "":
		all := []byte{}
		for n := 1; n <= len(s.parts[id]); n++ {
			all = append(all, s.parts[id][n]...)
		}
		s.objects[key] = all
		delete(s.parts, id)
		_, _ = io.WriteString(w, "<CompleteMultipartUploadResult><Bucket>test</Bucket><ETag>"+etag(all)+"</ETag></CompleteMultipartUploadResult>")
	case r.Method == http.MethodDelete && id != "":
		delete(s.parts, id)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
		from, _ := url.PathUnescape(strings.Trim(r.Header.Get("X-Amz-Copy-Source"), "/"))
		s.objects[key], s.types[key] = s.objects[from], s.types[from]
		_, _ = io.WriteString(w, "<CopyObjectResult><ETag>"+etag(s.objects[key])+"</ETag></CopyObjectResult>")
	case r.Method == http.MethodPut:
		data, err := body(r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if id != "" {
			n, _ := strconv.Atoi(q.Get("partNumber"))
			s.parts[id][n] = data
		} else {
			s.objects[key], s.types[key] = data, r.Header.Get("Content-Type")
		}
		w.Header().Set("ETag", etag(data))
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case q.Get("list-type") == "2":
		s.list(w, key, q.Get("prefix"), q.Get("start-after"))
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// send doesn't hold the others: a client may read it slowly, or never.
func (s *Server) send(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	s.requests++
	data, ok := s.objects[key]
	kind := s.types[key]
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		return
	}
	w.Header().Set("ETag", etag(data))
	if kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	http.ServeContent(w, r, "", s.modified(), bytes.NewReader(data))
}

func (s *Server) modified() time.Time {
	if s.Modified.IsZero() {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return s.Modified
}

func (s *Server) list(w io.Writer, bucket, prefix, after string) {
	type object struct {
		Key          string
		Size         int
		ETag         string
		LastModified string
	}
	var out struct {
		XMLName  xml.Name `xml:"ListBucketResult"`
		Contents []object
	}
	for name, data := range s.objects {
		if key, ok := strings.CutPrefix(name, bucket+"/"); ok && strings.HasPrefix(key, prefix) && key > after {
			out.Contents = append(out.Contents, object{key, len(data), etag(data), s.modified().UTC().Format(time.RFC3339)})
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
