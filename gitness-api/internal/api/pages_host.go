package api

import (
	"context"
	"crypto/sha256"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/pages"
)

// The sites are served on their own domain: their scripts never run on the one of gitness, where the sessions are. A
// private site asks gitness who the visitor is, and keeps the answer in a cookie of its own host.

type digest struct {
	w io.Writer
	h hash.Hash
}

func newDigest(w io.Writer) *digest {
	d := &digest{h: sha256.New()}
	d.w = io.MultiWriter(w, d.h)
	return d
}

func (d *digest) Write(p []byte) (int, error) { return d.w.Write(p) }

const (
	pagesSignIn  = "/-/pages/session"
	pagesTicket  = time.Minute
	pagesVisit   = 12 * time.Hour
	domainsEvery = 15 * time.Second
	maxSites     = 200
	maxSiteFiles = 500_000
	pagesDepth   = 22 // GitLab has 20 levels of groups
)

// pagesState keeps the lists of the files of the sites, and the domains of the users.
type pagesState struct {
	mu      sync.Mutex
	sites   map[int64]*openSite
	files   int
	domains map[string]int64
	read    time.Time
}

type openSite struct {
	site *pages.Site
	at   time.Time // the one of the key of its bucket
	used time.Time
}

// openedSite opens the site of a deployment, whose files never change.
func (s *API) openedSite(ctx context.Context, d *siteRow) (*pages.Site, error) {
	m := &s.pages
	m.mu.Lock()
	if o := m.sites[d.ID]; o != nil && o.at.Equal(d.StoreAt) {
		o.used = time.Now()
		m.mu.Unlock()
		return o.site, nil
	}
	m.mu.Unlock()
	a, err := s.storeByID(ctx, d.StoreID)
	if err != nil {
		return nil, err
	}
	o, err := s.connection(a)
	if err != nil {
		return nil, err
	}
	site, err := pages.Open(ctx, o.files, d.Key, strconv.FormatInt(d.ID, 36))
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sites == nil {
		m.sites = map[int64]*openSite{}
	}
	if m.sites[d.ID] == nil {
		m.files += site.Files()
	}
	m.sites[d.ID] = &openSite{site, d.StoreAt, time.Now()}
	for len(m.sites) > 1 && (len(m.sites) > maxSites || m.files > maxSiteFiles) {
		oldest := int64(0)
		for id, x := range m.sites {
			if id != d.ID && (oldest == 0 || x.used.Before(m.sites[oldest].used)) {
				oldest = id
			}
		}
		m.files -= m.sites[oldest].site.Files()
		delete(m.sites, oldest)
	}
	return site, nil
}

const domainInUse = `(d.enabled_until > now() OR NOT coalesce((SELECT a.pages_domain_verification_enabled FROM application_settings a ORDER BY a.id DESC LIMIT 1), true))`

// domainProject is the project of a domain which a user brought, 0 without any.
func (s *API) domainProject(ctx context.Context, host string) (int64, error) {
	m := &s.pages
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.read) > domainsEvery {
		type row struct {
			Domain    string
			ProjectID int64
		}
		l, err := core.Rows[row](ctx, s.Pool, `SELECT lower(d.domain) AS domain, d.project_id FROM pages_domains d WHERE d.domain IS NOT NULL AND d.project_id IS NOT NULL AND `+domainInUse)
		if err != nil {
			return 0, err
		}
		m.domains, m.read = map[string]int64{}, time.Now()
		for _, x := range l {
			m.domains[x.Domain] = x.ProjectID
		}
	}
	return m.domains[host], nil
}

// pagesHost is what a host serves: the sites of the instance, or the one of a project which has its own domain.
type pagesHost struct {
	name    string // without its port
	top     string // the group, when each has its own host
	project int64  // of a domain
}

func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// pagesHostOf tells whether a host is one of the sites. nil: it's gitness.
func (s *API) pagesHostOf(ctx context.Context, host string) (*pagesHost, error) {
	if s.Cfg.PagesURL == "" {
		return nil, nil
	}
	name := hostOnly(host)
	root, err := url.Parse(s.Cfg.PagesURL)
	if err != nil {
		return nil, err
	}
	ext, err := url.Parse(s.Cfg.ExternalURL)
	if err != nil {
		return nil, err
	}
	if name == strings.ToLower(ext.Hostname()) || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return nil, nil
	}
	at := strings.ToLower(root.Hostname())
	if name == at {
		return &pagesHost{name: name}, nil
	}
	if top, ok := strings.CutSuffix(name, "."+at); ok {
		return &pagesHost{name: name, top: top}, nil
	}
	id, err := s.domainProject(ctx, name)
	if err != nil || id == 0 {
		return nil, err
	}
	return &pagesHost{name: name, project: id}, nil
}

// pagesHandler answers for the hosts of the sites, and leaves the others to gitness.
func (s *API) pagesHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, err := s.pagesHostOf(r.Context(), r.Host)
		if err == nil && h == nil {
			next.ServeHTTP(w, r)
			return
		}
		httpx.Adapt(func(c *C) error {
			if err != nil {
				return err
			}
			return s.servePages(c, h)
		}, s.serverError)(w, r)
	})
}

// found is the site of an address, and where it begins in its host.
type found struct {
	project *core.Project
	*siteRow
	base string
}

// findPages looks for the site of an address: the project which has the longest path, then its prefix.
func (s *API) findPages(ctx context.Context, h *pagesHost, at string) (*found, error) {
	segments := strings.Split(strings.Trim(at, "/"), "/")
	id, base := h.project, ""
	if id == 0 {
		if (h.top == "") != s.Cfg.PagesInPath {
			return nil, nil
		}
		paths, top := []string{}, ""
		if h.top != "" {
			top = h.top + "/"
			paths = append(paths, top+h.name)
		}
		for i := 1; i <= min(len(segments), pagesDepth); i++ {
			paths = append(paths, top+strings.ToLower(strings.Join(segments[:i], "/")))
		}
		type row struct {
			ID   int64
			Path string
		}
		r, err := core.Row[row](ctx, s.Pool, `SELECT r.source_id AS id, lower(r.path) AS path FROM routes r WHERE r.source_type = 'Project' AND lower(r.path) = ANY($1)
			AND EXISTS (SELECT 1`+deploymentFrom+`WHERE d.project_id = r.source_id AND `+onlinePages+`) ORDER BY lower(r.path) = $2, length(r.path) DESC LIMIT 1`, paths, top+h.name)
		if err != nil || r == nil {
			return nil, err
		}
		id = r.ID
		if rest := strings.TrimPrefix(r.Path, top); rest != h.name || top == "" {
			n := strings.Count(rest, "/") + 1
			base = "/" + strings.Join(segments[:n], "/") // as it was asked: the case isn't the same
			segments = segments[n:]
		}
	}
	p, err := s.ProjectByID(ctx, id)
	if err != nil || p == nil || p.PendingDelete {
		return nil, err
	}
	prefix := ""
	if len(segments) > 0 {
		prefix = segments[0]
	}
	d, err := core.Row[siteRow](ctx, s.Pool, `SELECT `+deploymentColumns+deploymentFrom+`WHERE d.project_id = $1 AND coalesce(d.path_prefix, '') IN ('', $2) AND `+onlinePages+` ORDER BY coalesce(d.path_prefix, '') DESC, d.id DESC LIMIT 1`, id, prefix)
	if err != nil || d == nil {
		return nil, err
	}
	if d.PathPrefix != "" {
		base += "/" + d.PathPrefix
	}
	return &found{p, d, base}, nil
}

// maySee tells whether someone, or anyone when u is nil, may read a site.
func (s *API) maySee(ctx context.Context, p *core.Project, access int, u *core.User) (bool, error) {
	if access >= 30 && u == nil {
		forced, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT a.force_pages_access_control FROM application_settings a ORDER BY a.id DESC LIMIT 1), false)`)
		return !forced, err
	}
	if access >= 30 {
		return true, nil
	}
	q := &Project{Project: p, User: u}
	var err error
	if q.Level, err = s.ProjectAccess(ctx, u, p); err != nil {
		return false, err
	}
	return q.feature(access, core.Guest), nil
}

func (s *API) seesPages(ctx context.Context, f *found, u *core.User) (bool, error) {
	if f == nil {
		return false, nil
	}
	access, _, err := s.pagesLimits(ctx, f.project.ID)
	if err != nil {
		return false, err
	}
	return s.maySee(ctx, f.project, access, u)
}

func (s *API) servePages(c *C, h *pagesHost) error {
	ctx, w, r := c.R.Context(), c.W, c.R
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	if r.URL.Path == pagesSignIn {
		return s.pagesSignedIn(c, h)
	}
	f, err := s.findPages(ctx, h, r.URL.Path)
	if err != nil {
		return err
	}
	anyone, err := s.seesPages(ctx, f, nil)
	if err != nil {
		return err
	}
	if anyone {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		return s.sendPage(c, f)
	}
	// What is private and what doesn't exist are told apart only once the visitor is known. With one host for all the
	// sites, a private one could be read by the scripts of any other: it isn't served.
	if (s.Cfg.PagesInPath || h.top == "") && h.project == 0 {
		pages.NotFound(w)
		return nil
	}
	u, err := s.pagesVisitor(ctx, r, h)
	if err != nil {
		return err
	}
	if u == nil {
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			pages.NotFound(w)
			return nil
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", s.WebURL("v1/pages/session?to=%s", url.QueryEscape(s.pagesScheme()+"://"+r.Host+r.URL.RequestURI())))
		w.WriteHeader(http.StatusFound)
		return nil
	}
	if ok, err := s.seesPages(ctx, f, u); err != nil || !ok {
		if err == nil {
			pages.NotFound(w)
		}
		return err
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return s.sendPage(c, f)
}

func (s *API) sendPage(c *C, f *found) error {
	site, err := s.openedSite(c.R.Context(), f.siteRow)
	if err != nil {
		return err
	}
	return site.Serve(c.W, c.R, f.base)
}

func (s *API) pagesScheme() string {
	scheme, _, _ := strings.Cut(s.Cfg.PagesURL, "://")
	return scheme
}

// pagesCookie is only of its host: the prefix has the browsers refuse the one which another host would set.
func (s *API) pagesCookie() string {
	if s.pagesScheme() == "https" {
		return "__Host-gitness_pages"
	}
	return "gitness_pages"
}

func (s *API) pagesVisitor(ctx context.Context, r *http.Request, h *pagesHost) (*core.User, error) {
	k, err := r.Cookie(s.pagesCookie())
	if err != nil {
		return nil, nil
	}
	return s.pagesUser(ctx, k.Value, "pages visit "+h.name)
}

// pagesUser reads a token which sign made for one host.
func (s *API) pagesUser(ctx context.Context, token, audience string) (*core.User, error) {
	claims, ok := s.signed(token, audience)
	if !ok {
		return nil, nil
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return nil, nil
	}
	u, err := s.UserByID(ctx, id)
	if err != nil || u == nil || !u.Active() {
		return nil, err
	}
	return u, nil
}

// pagesSignedIn is where gitness sends a visitor back, with a ticket of one minute.
func (s *API) pagesSignedIn(c *C, h *pagesHost) error {
	q := c.R.URL.Query()
	u, err := s.pagesUser(c.R.Context(), q.Get("ticket"), "pages ticket "+h.name)
	if err != nil {
		return err
	}
	to := q.Get("to")
	c.W.Header().Set("Cache-Control", "no-store")
	c.W.Header().Set("Referrer-Policy", "no-referrer")
	if u == nil || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.ContainsAny(to, "\\\r\n\t") {
		pages.NotFound(c.W)
		return nil
	}
	token, err := s.sign("pages visit "+h.name, strconv.FormatInt(u.ID, 10), pagesVisit, nil)
	if err != nil {
		return err
	}
	// #nosec G124 -- Secure follows the address of the sites: http is possible on a local network.
	http.SetCookie(c.W, &http.Cookie{Name: s.pagesCookie(), Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.pagesScheme() == "https", MaxAge: int(pagesVisit.Seconds())})
	c.W.Header().Set("Location", to)
	c.W.WriteHeader(http.StatusFound)
	return nil
}

func (s *API) pagesSessionRoutes() {
	const tag = "Pages"
	s.Add("GET", "/v1/pages/session", tag, "Where the browsers go from a private website: they come back to it with a ticket, once the visitor is signed in and may see it", "to* string Address of the page", "", func(c *C) error {
		ctx := c.R.Context()
		to, err := url.Parse(c.P.Str("to"))
		if err != nil || to.Host == "" {
			return httpx.BadRequest("to is missing or invalid")
		}
		h, err := s.pagesHostOf(ctx, to.Host)
		if err != nil {
			return err
		}
		if h == nil {
			return httpx.BadRequest("to is missing or invalid")
		}
		c.W.Header().Set("Cache-Control", "no-store")
		x := core.AuthOf(c)
		if x.User != nil && (x.Job != nil || !x.Can("api", "read_api")) {
			return httpx.Forbidden("")
		}
		if x.User == nil {
			c.W.Header().Set("Location", s.WebURL("users/sign_in?back=%s", url.QueryEscape("/v1/pages/session?to="+url.QueryEscape(to.String()))))
			c.W.WriteHeader(http.StatusFound)
			return nil
		}
		f, err := s.findPages(ctx, h, to.Path)
		if err != nil {
			return err
		}
		if ok, err := s.seesPages(ctx, f, x.User); err != nil || !ok {
			if err == nil {
				pages.NotFound(c.W)
			}
			return err
		}
		ticket, err := s.sign("pages ticket "+h.name, strconv.FormatInt(x.User.ID, 10), pagesTicket, nil)
		if err != nil {
			return err
		}
		back := url.URL{Scheme: s.pagesScheme(), Host: to.Host, Path: pagesSignIn, RawQuery: url.Values{"ticket": {ticket}, "to": {to.RequestURI()}}.Encode()}
		c.W.Header().Set("Referrer-Policy", "no-referrer")
		c.W.Header().Set("Location", back.String())
		c.W.WriteHeader(http.StatusFound)
		return nil
	})
	s.Add("GET", "/v1/pages/ask", tag, "Whether a host is the one of a website: 200 or 404. A proxy which asks for its certificates on demand, such as Caddy, calls it first", "domain* string Host", "", func(c *C) error {
		h, err := s.pagesHostOf(c.R.Context(), c.P.Str("domain"))
		if err != nil {
			return err
		}
		ok := h != nil && (h.project > 0 || h.top == "" && s.Cfg.PagesInPath)
		if h != nil && h.top != "" {
			if ok, err = core.One[bool](c.R.Context(), s.Pool, `SELECT EXISTS (SELECT 1`+deploymentFrom+`JOIN projects p ON p.id = d.project_id JOIN namespaces n ON n.id = p.namespace_id JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = n.traversal_ids[1]
				WHERE lower(r.path) = $1 AND `+onlinePages+`)`, h.top); err != nil {
				return err
			}
		}
		if !ok {
			return httpx.NotFound("")
		}
		return c.OK(M{"domain": h.name})
	})
}
