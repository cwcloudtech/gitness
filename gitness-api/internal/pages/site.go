package pages

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/files"
)

const (
	// Archive and Contents are the names of the two files of a site in its folder.
	Archive  = "site.zip"
	Contents = "index.json"
	maxIndex = 64 << 20
)

// Site is a website in a bucket.
type Site struct {
	index *Index
	rules []rule
	store files.Store
	key   string
	// id is new at each deployment: the browsers ask again for what they kept.
	id string
}

// Open reads the list of the files of a site, in the folder key.
func Open(ctx context.Context, store files.Store, key, id string) (*Site, error) {
	f, err := store.Open(ctx, path.Join(key, Contents))
	if err != nil {
		return nil, err
	}
	x := &Index{}
	err = json.NewDecoder(io.LimitReader(f, maxIndex)).Decode(x)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, fmt.Errorf("the index of the site %s: %w", key, err)
	}
	return &Site{index: x, rules: parseRules(x.Redirects), store: store, key: path.Join(key, Archive), id: id}, nil
}

// Files is how many files the site has.
func (s *Site) Files() int { return len(s.index.Files) }

// find gives the file of a path, or tells that it's a directory whose address ends with a slash.
func (s *Site) find(p string) (name string, dir bool) {
	p = strings.TrimPrefix(p, "/")
	has := func(name string) bool { _, ok := s.index.Files[name]; return ok }
	switch {
	case p == "" || strings.HasSuffix(p, "/"):
		if has(p + "index.html") {
			return p + "index.html", false
		}
	case has(p):
		return p, false
	case has(p + ".html"):
		return p + ".html", false
	case has(p + "/index.html"):
		return "", true
	}
	return "", false
}

// Serve answers a request. base is the path of the site in its host, without a slash at the end.
func (s *Site) Serve(w http.ResponseWriter, r *http.Request, base string) error {
	rest := strings.TrimPrefix(r.URL.Path, base)
	if rest == "" {
		redirect(w, &url.URL{Path: base + "/", RawQuery: r.URL.RawQuery}, 302)
		return nil
	}
	name, dir := s.find(rest)
	if name != "" {
		return s.send(w, r, name, 200)
	}
	if dir {
		redirect(w, &url.URL{Path: r.URL.Path + "/", RawQuery: r.URL.RawQuery}, 302)
		return nil
	}
	for i := range s.rules {
		x := &s.rules[i]
		to, ok := x.match(r.URL.Path)
		if !ok {
			continue
		}
		if x.status != 200 {
			if to.RawQuery == "" {
				to.RawQuery = r.URL.RawQuery
			}
			redirect(w, to, x.status)
			return nil
		}
		if name, _ := s.find(strings.TrimPrefix(to.Path, base)); name != "" {
			return s.send(w, r, name, 200)
		}
	}
	if _, ok := s.index.Files["404.html"]; ok {
		return s.send(w, r, "404.html", 404)
	}
	NotFound(w)
	return nil
}

func redirect(w http.ResponseWriter, to *url.URL, status int) {
	if to.Host == "" {
		to.Path = "/" + strings.TrimLeft(to.Path, "/")
	}
	w.Header().Set("Location", to.String())
	w.WriteHeader(status)
}

// NotFound is the page of what doesn't exist, or isn't told.
func NotFound(w http.ResponseWriter) {
	const page = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Page not found</title>` +
		`<style>body{font:16px system-ui,sans-serif;display:grid;place-content:center;min-height:90vh;text-align:center;color-scheme:light dark}</style><h1>404</h1><p>There's no page here, or you can't see it.</p></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(404)
	_, _ = io.WriteString(w, page)
}

// types are the ones which the image of the API doesn't know: it has no table of them.
var types = map[string]string{".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf", ".ico": "image/x-icon", ".map": "application/json", ".webmanifest": "application/manifest+json",
	".txt": "text/plain; charset=utf-8", ".md": "text/markdown; charset=utf-8", ".csv": "text/csv; charset=utf-8", ".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".zip": "application/zip",
	".xsl": "text/xsl; charset=utf-8", ".atom": "application/atom+xml", ".rss": "application/rss+xml", ".yml": "text/plain; charset=utf-8", ".yaml": "text/plain; charset=utf-8", "": "text/plain; charset=utf-8"}

func typeOf(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t, ok := types[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

func (s *Site) send(w http.ResponseWriter, r *http.Request, name string, status int) error {
	f := s.index.Files[name]
	h := w.Header()
	h.Set("Content-Type", typeOf(name))
	h.Add("Vary", "Accept-Encoding")
	tag := fmt.Sprintf("%s-%08x", s.id, f.CRC)
	// What is compressed in the archive goes as it is: gzip is the same with a head and an end.
	zipped := f.Deflated && f.Size < 1<<32 && r.Header.Get("Range") == "" && gzips(r.Header.Get("Accept-Encoding"))
	if !zipped && status == 200 {
		h.Set("ETag", `"`+tag+`"`)
		http.ServeContent(w, r, "", time.Time{}, &content{ctx: r.Context(), site: s, file: f})
		return nil
	}
	var body io.Reader = &content{ctx: r.Context(), site: s, file: f}
	size := f.Size
	if zipped {
		tag += "-gz"
		h.Set("Content-Encoding", "gzip")
		var end [8]byte
		binary.LittleEndian.PutUint32(end[:4], f.CRC)
		binary.LittleEndian.PutUint32(end[4:], uint32(f.Size)) // #nosec G115 -- checked above
		head := []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff}
		body = io.MultiReader(bytes.NewReader(head), s.read(r.Context(), f.At, f.Packed), bytes.NewReader(end[:]))
		size = f.Packed + int64(len(head)+len(end))
	}
	if status == 200 {
		h.Set("ETag", `"`+tag+`"`)
		if same(r.Header.Get("If-None-Match"), tag) {
			h.Del("Content-Encoding")
			h.Del("Content-Type")
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	if r.Method != http.MethodHead {
		// The first bytes before the status: the bucket may not answer.
		first := make([]byte, min(size, 512))
		if _, err := io.ReadFull(body, first); err != nil {
			h.Del("Content-Encoding")
			h.Del("ETag")
			return err
		}
		body = io.MultiReader(bytes.NewReader(first), body)
	}
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.CopyN(w, body, size)
	}
	return nil
}

func gzips(accept string) bool {
	for _, x := range strings.Split(accept, ",") {
		name, q, _ := strings.Cut(strings.ReplaceAll(x, " ", ""), ";")
		if strings.EqualFold(name, "gzip") {
			v, err := strconv.ParseFloat(strings.TrimPrefix(q, "q="), 64)
			return err != nil || v > 0
		}
	}
	return false
}

func same(header, tag string) bool {
	for _, x := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(x), "W/") == `"`+tag+`"` {
			return true
		}
	}
	return false
}

const (
	firstPart = 512 << 10
	largest   = 4 << 20
)

// read gives a part of the archive. A small file takes one request, a large one never is in memory.
func (s *Site) read(ctx context.Context, at, size int64) io.Reader {
	return &span{ctx: ctx, site: s, at: at, left: size, next: firstPart}
}

type span struct {
	ctx            context.Context
	site           *Site
	at, left, next int64
	have           []byte
}

func (p *span) Read(b []byte) (int, error) {
	if len(p.have) == 0 {
		if p.left <= 0 {
			return 0, io.EOF
		}
		n := min(p.left, p.next)
		raw, err := p.site.store.Range(p.ctx, p.site.key, p.at, n)
		if err != nil {
			return 0, err
		}
		p.have, p.at, p.left, p.next = raw, p.at+n, p.left-n, min(p.next*2, largest)
	}
	n := copy(b, p.have)
	p.have = p.have[n:]
	return n, nil
}

// content is a file once unpacked, from any position.
type content struct {
	ctx  context.Context
	site *Site
	file File
	pos  int64
	r    io.Reader // reads from pos, nil when it moved
}

func (c *content) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += c.pos
	case io.SeekEnd:
		offset += c.file.Size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	if offset != c.pos {
		c.pos, c.r = offset, nil
	}
	return offset, nil
}

func (c *content) Read(b []byte) (int, error) {
	if c.pos >= c.file.Size {
		return 0, io.EOF
	}
	if c.r == nil {
		if !c.file.Deflated {
			c.r = c.site.read(c.ctx, c.file.At+c.pos, c.file.Packed-c.pos)
		} else {
			c.r = flate.NewReader(c.site.read(c.ctx, c.file.At, c.file.Packed))
			if _, err := io.CopyN(io.Discard, c.r, c.pos); err != nil {
				return 0, err
			}
		}
	}
	n, err := c.r.Read(b[:min(int64(len(b)), c.file.Size-c.pos)])
	c.pos += int64(n)
	return n, err
}
