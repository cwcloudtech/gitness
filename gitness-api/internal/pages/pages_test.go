package pages

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitness-api/internal/config"
	"gitness-api/internal/files"
)

// archive makes the archive of a job. A name which begins with @ is a link, one with ! isn't compressed.
func archive(t *testing.T, content map[string]string) *zip.Reader {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, text := range content {
		h := &zip.FileHeader{Name: strings.TrimLeft(name, "@!"), Method: zip.Deflate}
		h.SetMode(0o644)
		switch name[0] {
		case '@':
			h.SetMode(0o777 | os.ModeSymlink)
		case '!':
			h.Method = zip.Store
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func site(t *testing.T, content map[string]string) *Site {
	t.Helper()
	dir := t.TempDir()
	stored, err := files.New(config.Config{ArtifactsPath: dir + "/a", UploadsPath: dir + "/u", LFSPath: dir + "/l", BackupPath: dir + "/b"})
	if err != nil {
		t.Fatal(err)
	}
	store := stored.Artifacts.In(1)
	var b bytes.Buffer
	x, err := Pack(archive(t, content), "public", 0, &b)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{Archive: b.Bytes(), Contents: raw} {
		src := filepath.Join(dir, name)
		if err := os.WriteFile(src, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.Put(context.Background(), "pages/1/2/"+name, src); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(context.Background(), store, "pages/1/2", "x")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s *Site, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(context.Background(), "GET", path, nil)
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	if err := s.Serve(w, r, "/shop"); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestPack(t *testing.T) {
	in := map[string]string{"public/index.html": "home", "secret.txt": "not published", "public/../secret2.txt": "neither", "publicity/a": "nor this", "@public/link.html": "index.html", "@public/out": "../secret.txt", "@public/etc": "/etc/passwd", "@public/loop": "loop"}
	var b bytes.Buffer
	x, err := Pack(archive(t, in), "./public/", 0, &b)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Files) != 2 || x.Files["link.html"] != x.Files["index.html"] {
		t.Errorf("%v", x.Files)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len())) // it's still an archive which anyone can open
	if err != nil || len(z.File) != 1 || z.File[0].Name != "index.html" {
		t.Errorf("%v", err)
	}
	for _, c := range []struct {
		root string
		max  int64
	}{{"dist", 0}, {"public", 3}} {
		if _, err := Pack(archive(t, in), c.root, c.max, io.Discard); err == nil {
			t.Errorf("%v is published", c)
		} else if _, ok := err.(Problem); !ok {
			t.Error(err)
		}
	}
}

func TestServe(t *testing.T) {
	long := strings.Repeat("a long text which is compressed. ", 60_000) // more than one part
	s := site(t, map[string]string{"public/index.html": "home", "public/404.html": "lost", "public/about.html": "about", "public/docs/index.html": "docs", "public/long.txt": long, "!public/raw.bin": "0123456789"})
	for _, c := range []struct {
		path     string
		status   int
		body, to string
	}{
		{"/shop", 302, "", "/shop/"}, {"/shop?a=1", 302, "", "/shop/?a=1"}, {"/shop/", 200, "home", ""}, {"/shop/about", 200, "about", ""}, {"/shop/about.html", 200, "about", ""}, {"/shop/docs", 302, "", "/shop/docs/"},
		{"/shop/docs/", 200, "docs", ""}, {"/shop/nothing", 404, "lost", ""}, {"/shop/about/", 404, "lost", ""}, {"/shop/long.txt", 200, long, ""}, {"/shop/raw.bin", 200, "0123456789", ""},
	} {
		w := get(t, s, c.path)
		if w.Code != c.status || c.body != w.Body.String() || w.Header().Get("Location") != c.to {
			t.Errorf("%s: %d %.40q %s", c.path, w.Code, w.Body, w.Header().Get("Location"))
		}
	}
	w := get(t, s, "/shop/long.txt", "Accept-Encoding", "br, gzip")
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := io.ReadAll(z); err != nil || string(raw) != long || w.Header().Get("Content-Encoding") != "gzip" { // the reader checks the sum and the size
		t.Errorf("%v, %d bytes", err, len(raw))
	}
	if again := get(t, s, "/shop/long.txt", "Accept-Encoding", "gzip", "If-None-Match", w.Header().Get("ETag")); again.Code != 304 || again.Body.Len() != 0 {
		t.Errorf("%d", again.Code)
	}
	for path, want := range map[string]string{"/shop/raw.bin": "345", "/shop/long.txt": long[3:6]} {
		if w := get(t, s, path, "Range", "bytes=3-5", "Accept-Encoding", "gzip"); w.Code != http.StatusPartialContent || w.Body.String() != want {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	if w := get(t, s, "/shop/about", "Accept-Encoding", "gzip;q=0"); w.Header().Get("Content-Encoding") != "" || w.Body.String() != "about" {
		t.Errorf("%v", w.Header())
	}
}

func TestRedirects(t *testing.T) {
	s := site(t, map[string]string{"public/index.html": "app", "public/real.html": "real", "public/_redirects": `# comment
/shop/old /shop/new
/shop/real /shop/never
/shop/blog/:year/:y /shop/news?y=:y&year=:year 302
/shop/docs/* https://docs.example.com/:splat 308
/shop/away/* /:splat 302
/shop/app/* /shop/index.html 200
/shop/bad javascript:alert(1)
/shop/*/x /shop/y
`})
	for _, c := range []struct {
		path     string
		status   int
		body, to string
	}{
		{"/shop/old", 301, "", "/shop/new"}, {"/shop/old/?q=1", 301, "", "/shop/new?q=1"}, {"/shop/real", 200, "real", ""}, {"/shop/blog/2026/a%26b", 302, "", "/shop/news?y=a%26b&year=2026"},
		{"/shop/docs/a/b", 308, "", "https://docs.example.com/a/b"}, {"/shop/away//evil.example.com", 302, "", "/evil.example.com"}, {"/shop/app/deep/link", 200, "app", ""}, {"/shop/bad", 404, "", ""}, {"/shop/a/x", 404, "", ""},
	} {
		w := get(t, s, c.path)
		if w.Code != c.status || w.Header().Get("Location") != c.to || c.body != "" && w.Body.String() != c.body {
			t.Errorf("%s: %d %q %s", c.path, w.Code, w.Body, w.Header().Get("Location"))
		}
	}
}
