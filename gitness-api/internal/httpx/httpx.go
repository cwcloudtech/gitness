// Package httpx holds the request and response conventions of GitLab's REST API:
// the parameters (query, form or JSON), the errors and the pagination.
package httpx

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// M is a JSON object.
type M = map[string]any

// Error is an answer other than a success.
type Error struct {
	Status int
	Body   any
}

func (e *Error) Error() string { return fmt.Sprintf("%d %v", e.Status, e.Body) }

func message(status int, text string) *Error {
	return &Error{status, M{"message": text}}
}

func NotFound(what string) error {
	if what == "" {
		return message(404, "404 Not Found")
	}
	return message(404, "404 "+what+" Not Found")
}
func Unauthorized() error        { return message(401, "401 Unauthorized") }
func Forbidden(why string) error { return message(403, strings.TrimSpace("403 Forbidden "+dash(why))) }
func BadRequest(why string) error {
	return message(400, strings.TrimSpace("400 Bad request "+dash(why)))
}
func Conflict(why string) error   { return message(409, why) }
func Unprocessable(why any) error { return &Error{422, M{"message": why}} }
func Invalid(why any) error       { return &Error{400, M{"message": why}} }
func Fail(status int, why string) error {
	return message(status, why)
}

// Missing is the error of a required parameter, written like Grape does.
func Missing(name string) error { return &Error{400, M{"error": name + " is missing"}} }

func dash(s string) string {
	if s == "" {
		return ""
	}
	return "- " + s
}

// C is a request being answered.
type C struct {
	W http.ResponseWriter
	R *http.Request
	P Params
	// CID is the correlation id, given back in X-Cid.
	CID string
	// Auth is set by the authentication layer.
	Auth any
}

// Handler answers a request, or returns an *Error. Any other error is a 500.
type Handler func(c *C) error

// OnServerError is told about the 5xx (logs, Discord). The client only gets the id.
type OnServerError func(c *C, status int, err error)

// Progress is a ResponseWriter which knows whether the answer has begun, and whether the client is gone.
type Progress interface {
	Progress() (started, gone bool)
}

// Adapt makes a net/http handler.
func Adapt(h Handler, onError OnServerError, before ...func(c *C) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &C{W: w, R: r, CID: w.Header().Get("X-Cid")}
		err := func() (err error) {
			defer func() {
				if v := recover(); v != nil {
					if v == http.ErrAbortHandler {
						panic(v)
					}
					err = fmt.Errorf("panic: %v", v)
				}
			}()
			if c.P, err = ReadParams(r); err != nil {
				return err
			}
			for _, b := range before {
				if err := b(c); err != nil {
					return err
				}
			}
			return h(c)
		}()
		if err == nil {
			return
		}
		var e *Error
		// 501 tells a client to do without something, such as a runner which looks for a job router: nothing is broken.
		if errors.As(err, &e) && (e.Status < 500 || e.Status == http.StatusNotImplemented) {
			if e.Status == 401 && r.Header.Get("Authorization") == "" && strings.HasSuffix(r.URL.Path, ".git/info/refs") {
				w.Header().Set("WWW-Authenticate", `Basic realm="gitness"`)
			}
			_ = c.JSON(e.Status, withCID(e.Body, c.CID))
			return
		}
		status := 500
		if e != nil {
			status = e.Status
		}
		var started, gone bool
		if p, ok := w.(Progress); ok {
			started, gone = p.Progress()
		}
		if r.Context().Err() == nil && !gone {
			onError(c, status, err)
		}
		if started { // cut the connection: the client would take what it has for the whole file
			panic(http.ErrAbortHandler)
		}
		_ = c.JSON(status, M{"message": fmt.Sprintf("%d %s", status, http.StatusText(status)), "cid": c.CID})
	}
}

// withCID adds the correlation id to the body of an error, like cwcloud. The body may be shared
// between the requests: it's copied.
func withCID(body any, cid string) any {
	m, ok := body.(M)
	if !ok || cid == "" {
		return body
	}
	out := maps.Clone(m)
	out["cid"] = cid
	return out
}

// NewID is a random correlation id.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Param is a parameter of the path, decoded (GitLab's clients send group%2Fproject).
func (c *C) Param(name string) string {
	v := chi.URLParam(c.R, name)
	if u, err := url.PathUnescape(v); err == nil {
		return u
	}
	return v
}

// ID is a numeric parameter of the path.
func (c *C) ID(name string) (int64, error) {
	n, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil {
		return 0, &Error{400, M{"error": name + " is invalid"}}
	}
	return n, nil
}

// JSON writes the answer.
func (c *C) JSON(status int, v any) error {
	h := c.W.Header()
	h.Set("Content-Type", "application/json")
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "max-age=0, private, must-revalidate")
	}
	c.W.WriteHeader(status)
	if status == http.StatusNoContent {
		return nil
	}
	enc := json.NewEncoder(c.W)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		slog.Debug("answer not sent", "error", err, "cid", c.CID)
	}
	return nil
}

func (c *C) OK(v any) error      { return c.JSON(200, v) }
func (c *C) Created(v any) error { return c.JSON(201, v) }
func (c *C) NoContent() error {
	c.W.WriteHeader(204)
	return nil
}

// ClientIP is the address of the client, behind the reverse proxy.
func (c *C) ClientIP() string { return ClientIP(c.R) }

// TrustedProxies are believed when they tell the address of the client, like the loopback and
// the private networks. To set before the first request.
var TrustedProxies []netip.Prefix

// ClientIP is the address of the client. X-Real-Ip only counts when it comes from a proxy:
// anyone else could write the address of someone else, or avoid a ban.
func ClientIP(r *http.Request) string {
	peer := PeerIP(r.RemoteAddr)
	if ip := NormalIP(r.Header.Get("X-Real-Ip")); ip != "" && trusted(peer) {
		return ip
	}
	return peer
}

func trusted(peer string) bool {
	a, err := netip.ParseAddr(peer)
	if err != nil {
		return false
	}
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || slices.ContainsFunc(TrustedProxies, func(p netip.Prefix) bool { return p.Contains(a) })
}

// PeerIP is the address of the other end of a connection, "" when it isn't one.
func PeerIP(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	return NormalIP(host)
}

// NormalIP writes an address in its usual form, so that it's compared as a text. "" when it isn't one.
func NormalIP(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return a.Unmap().WithZone("").String()
}

// Page is the pagination asked by the client.
type Page struct{ Page, PerPage int }

func (c *C) Page() Page {
	p := Page{Page: c.P.Int("page", 1), PerPage: c.P.Int("per_page", 20)}
	p.Page = max(p.Page, 1)
	p.PerPage = min(max(p.PerPage, 1), 100)
	return p
}

func (p Page) Offset() int { return (p.Page - 1) * p.PerPage }

// Paginated writes the headers of GitLab's pagination, then the list.
func (c *C) Paginated(p Page, total int, v any) error {
	h := c.W.Header()
	pages := max((total+p.PerPage-1)/p.PerPage, 1)
	set := func(k string, n int, ok bool) {
		if ok {
			h.Set(k, strconv.Itoa(n))
		} else {
			h.Set(k, "")
		}
	}
	set("X-Total", total, true)
	set("X-Total-Pages", pages, true)
	set("X-Page", p.Page, true)
	set("X-Per-Page", p.PerPage, true)
	set("X-Next-Page", p.Page+1, p.Page < pages)
	set("X-Prev-Page", p.Page-1, p.Page > 1)
	link := func(page int, rel string) string {
		q := c.R.URL.Query()
		q.Set("page", strconv.Itoa(page))
		q.Set("per_page", strconv.Itoa(p.PerPage))
		q.Del("private_token")
		return fmt.Sprintf(`<%s%s?%s>; rel="%s"`, BaseURL(c.R), c.R.URL.EscapedPath(), q.Encode(), rel)
	}
	var links []string
	if p.Page > 1 {
		links = append(links, link(p.Page-1, "prev"))
	}
	if p.Page < pages {
		links = append(links, link(p.Page+1, "next"))
	}
	h.Set("Link", strings.Join(append(links, link(1, "first"), link(pages, "last")), ", "))
	return c.OK(v)
}

// Slice pages a list held in memory.
func Slice[T any](c *C, list []T) error {
	p := c.Page()
	from, to := min(p.Offset(), len(list)), min(p.Offset()+p.PerPage, len(list))
	out := list[from:to]
	if out == nil {
		out = []T{}
	}
	return c.Paginated(p, len(list), out)
}

// BaseURL is the address the client used.
func BaseURL(r *http.Request) string {
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme == "" {
		if scheme = "http"; r.TLS != nil {
			scheme = "https"
		}
	}
	return scheme + "://" + r.Host
}

// Params are the parameters of the query and of the body, with a[b] and a[] unfolded.
type Params map[string]any

// File is an uploaded file.
type File struct{ *multipart.FileHeader }

// The files of the jobs have the limit of their project instead.
const maxJSON, maxForm = 100 << 20, 200 << 20

// maxGuess is the size of a body which is looked at when its type isn't said.
const maxGuess = 10 << 20

// looksJSON reports a JSON body without its type: none at all, or the one of a form, which curl -d gives by itself. Only for
// the routes of gitness: the ones of GitLab do as GitLab. The body can still be read after that.
func looksJSON(r *http.Request, ct string) bool {
	if !strings.HasPrefix(r.URL.Path, "/v1/") || ct != "" && ct != "application/x-www-form-urlencoded" {
		return false
	}
	type body struct {
		io.Reader
		io.Closer
	}
	b := bufio.NewReader(r.Body)
	r.Body = body{b, r.Body}
	first, _ := b.Peek(1)
	if len(first) == 0 || !strings.Contains("{[ \t\r\n", string(first)) {
		return false
	}
	start, err := io.ReadAll(io.LimitReader(b, maxGuess))
	r.Body = body{io.MultiReader(bytes.NewReader(start), b), r.Body}
	text := bytes.TrimSpace(start)
	return err == nil && len(text) > 0 && (text[0] == '{' || text[0] == '[') && (json.Valid(text) || ct != "")
}

// ReadParams merges the query and the body, which is in JSON or a form. The raw bodies (packages, traces) are left alone.
func ReadParams(r *http.Request) (Params, error) {
	p := Params{}
	add := func(values url.Values) {
		for k, vs := range values {
			for _, v := range vs {
				p.set(k, v)
			}
		}
	}
	add(r.URL.Query())
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case r.Body == nil || r.Method == http.MethodGet && r.ContentLength <= 0 || Late(r):
	case ct == "application/json" || looksJSON(r, ct):
		body, err := io.ReadAll(io.LimitReader(r.Body, maxJSON))
		if err != nil {
			return nil, BadRequest("the body can't be read")
		}
		if ct == "" { // it may still be a file which is sent as it is
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			return p, nil
		}
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, &Error{400, M{"error": "The provided JSON is invalid"}}
		}
		if obj, ok := v.(map[string]any); ok {
			for k, x := range obj {
				p[k] = x
			}
		} else {
			p["_body"] = v
		}
	case ct == "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(nil, r.Body, maxJSON)
		if err := r.ParseForm(); err != nil {
			return nil, BadRequest("the form can't be read")
		}
		add(r.PostForm)
	case ct == "multipart/form-data":
		if err := p.readForm(r, maxForm); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// packageFile are the packages which are sent as they are, whatever their type is.
var packageFile = regexp.MustCompile(`^/api/v4/projects/[^/]+/packages/(generic|maven|terraform|pypi|nuget)(/|$)`)

// Late reports the files of a job and the packages: they may be huge, and are only read by ReadForm, once the
// token is checked.
func Late(r *http.Request) bool {
	if packageFile.MatchString(r.URL.Path) && r.Method != http.MethodGet {
		return true
	}
	return r.Header.Get("Job-Token") != "" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/artifacts")
}

// ReadForm adds the fields and the files of a multipart body, up to a size.
func (c *C) ReadForm(limit int64) error { return c.P.readForm(c.R, limit) }

func (p Params) readForm(r *http.Request, limit int64) error {
	r.Body = http.MaxBytesReader(nil, r.Body, limit)
	if err := r.ParseMultipartForm(8 << 20); err != nil { // #nosec G120 -- bounded just above
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return Fail(413, "413 Request Entity Too Large")
		}
		return BadRequest("the form can't be read")
	}
	for k, vs := range r.MultipartForm.Value {
		for _, v := range vs {
			p.set(k, v)
		}
	}
	for k, fs := range r.MultipartForm.File {
		p[k] = File{fs[0]}
	}
	return nil
}

var keyParts = regexp.MustCompile(`\[([^\]]*)\]`)

func (p Params) set(key, value string) {
	i := strings.IndexByte(key, '[')
	if i <= 0 {
		p[key] = value
		return
	}
	root := key[:i]
	parts := keyParts.FindAllStringSubmatch(key[i:], -1)
	p[root] = nest(p[root], parts, value)
}

func nest(cur any, parts [][]string, value string) any {
	if len(parts) == 0 {
		return value
	}
	k := parts[0][1]
	if k == "" { // a[]=x or a[][k]=x
		list, _ := cur.([]any)
		if len(parts) > 1 {
			if n := len(list); n > 0 {
				if m, ok := list[n-1].(map[string]any); ok {
					if _, dup := m[parts[1][1]]; !dup {
						list[n-1] = nest(m, parts[1:], value)
						return list
					}
				}
			}
		}
		return append(list, nest(nil, parts[1:], value))
	}
	m, _ := cur.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	m[k] = nest(m[k], parts[1:], value)
	return m
}

// Has reports a parameter which was given, even empty.
func (p Params) Has(k string) bool { _, ok := p[k]; return ok }

// Str is a parameter as a text.
func (p Params) Str(k string) string { return text(p[k]) }

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// StrPtr is nil when the parameter is absent.
func (p Params) StrPtr(k string) *string {
	if !p.Has(k) {
		return nil
	}
	s := p.Str(k)
	return &s
}

func (p Params) Int(k string, fallback int) int { return int(p.Int64(k, int64(fallback))) }
func (p Params) Int64(k string, fallback int64) int64 {
	if n, err := strconv.ParseInt(p.Str(k), 10, 64); err == nil {
		return n
	}
	return fallback
}

// IntPtr is nil when the parameter is absent, empty or 0 (GitLab's "none").
func (p Params) IntPtr(k string) *int64 {
	if n := p.Int64(k, 0); n != 0 {
		return &n
	}
	return nil
}

func (p Params) Bool(k string, fallback bool) bool {
	switch strings.ToLower(p.Str(k)) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	return fallback
}

// List is an array, or a comma-separated text.
func (p Params) List(k string) []string {
	switch v := p[k].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, x := range v {
			if s := strings.TrimSpace(text(x)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case nil:
		return nil
	default:
		var out []string
		for _, s := range strings.Split(text(v), ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
}

// Ints is List for numbers.
func (p Params) Ints(k string) []int64 {
	out := []int64{}
	for _, s := range p.List(k) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n != 0 {
			out = append(out, n)
		}
	}
	return out
}

// Map is a nested object.
func (p Params) Map(k string) Params {
	m, _ := p[k].(map[string]any)
	return m
}

// Maps is an array of objects.
func (p Params) Maps(k string) []Params {
	list, _ := p[k].([]any)
	var out []Params
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// File is an uploaded file, nil when there's none.
func (p Params) File(k string) *multipart.FileHeader {
	f, _ := p[k].(File)
	return f.FileHeader
}

// Time writes a date like Rails: UTC, with milliseconds. nil when it's empty.
func Time(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// Date writes a day.
func Date(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.Format(time.DateOnly)
}

// ParseTime reads the dates accepted by the API.
func ParseTime(s string) *time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", time.DateOnly} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}
