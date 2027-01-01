// Package api is GitLab's REST API (/api/v4), and gitness's own routes (/v1).
package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitserver"
	"gitness-api/internal/httpx"
	"gitness-api/internal/notify"
	"gitness-api/internal/saml"
	"gitness-api/internal/scionserver"
)

type (
	// C is a request.
	C = httpx.C
	// M is a JSON object.
	M = httpx.M
)

// API holds the handlers.
type API struct {
	*core.App
	Git *gitserver.Server
	// Changesets are the repositories of the scion projects.
	Changesets *scionserver.Store
	// Observe is told about each answered request (metrics).
	Observe func(ctx context.Context, route, method string, status int, took time.Duration)
	// Wrap is put around the whole router (traces).
	Wrap func(http.Handler) http.Handler
	// OnMergeRequest starts the pipelines of a merge request, when it's opened or pushed.
	OnMergeRequest func(ctx context.Context, p *core.Project, u *core.User, id int64)

	// listPipelines answers with the pipelines of a condition.
	listPipelines func(c *C, p *Project, w *core.Where) error
	// say sends a message to a chat.
	say func(m notify.Message)

	artifacts artifactState
	pages     pagesState

	r    chi.Router
	docs []Doc

	// saml is the provider of the sign-in, nil without one.
	saml *saml.Provider

	summariesOnce sync.Once
	summaryOf     map[string]string
}

// Docs are the documented routes.
func (s *API) Docs() []Doc { return s.docs }

// New prepares the router. The routes are added by the Routes functions.
func New(app *core.App, git *gitserver.Server, changesets *scionserver.Store) *API {
	return &API{App: app, Git: git, Changesets: changesets, r: chi.NewRouter(), say: func(notify.Message) {}, Observe: func(context.Context, string, string, int, time.Duration) {}, Wrap: func(h http.Handler) http.Handler { return h }}
}

// Doc describes a route: the OpenAPI document is made from it.
type Doc struct {
	Method, Path string
	Tag, Summary string
	// Params is one parameter per line: "name* type Description". The type may be
	// string, integer, boolean, date, datetime, file, object, string[], integer[] or a|b|c.
	Params string
	// Returns is the name of a schema, with [] for a list. Empty: no content.
	Returns string
	Public  bool
}

// Add declares a route and its documentation. The paths are written like in GitLab's
// documentation: /projects/:id/issues. Everything is under /api/v4 except /v1 paths.
func (s *API) Add(method, path, tag, summary, params, returns string, h httpx.Handler) {
	s.docs = append(s.docs, Doc{Method: method, Path: path, Tag: tag, Summary: summary, Params: params, Returns: returns})
	pattern := patternOf(path)
	s.r.Method(method, pattern, httpx.Adapt(h, s.serverError, s.authenticate))
	if method == "GET" {
		s.r.Method("HEAD", pattern, httpx.Adapt(h, s.serverError, s.authenticate))
	}
}

// rooted reports a path of gitness itself, out of GitLab's API.
func rooted(path string) bool {
	return path == "/" || path == "/metrics" || path == "/openapi.json" || path == "/sitemap.xml" || path == "/robots.txt" || strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/-/") || strings.HasPrefix(path, "/oauth/") || strings.HasPrefix(path, "/users/auth/") || strings.HasPrefix(path, "/.well-known/")
}

var pathParam = regexp.MustCompile(`:(\w+)`)

func (s *API) serverError(c *C, status int, err error) {
	slog.Error("request failed", "cid", c.CID, "method", c.R.Method, "path", c.R.URL.Path, "status", status, "error", err)
	if strings.HasPrefix(err.Error(), "panic:") {
		slog.Error("stack", "cid", c.CID, "stack", string(debug.Stack()))
	}
	s.Notify(fmt.Sprintf("[ERROR] :fire: %d on %s %s, cid = %s: %s", status, c.R.Method, c.R.URL.Path, c.CID, reason(err)))
}

const maxReason = 600

var addressIn = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>` + "`" + `]+`)

// reason is an error for the chats of the instance: on one line, not too long, and without what the
// addresses may hide, a password or a signature. The client never gets it.
func reason(err error) string {
	text := addressIn.ReplaceAllStringFunc(strings.Join(strings.Fields(err.Error()), " "), func(address string) string {
		scheme, rest, _ := strings.Cut(address, "://")
		rest, _, hidden := strings.Cut(rest, "?")
		host, path, slash := strings.Cut(rest, "/")
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = "***" + host[i:]
		}
		if slash {
			host += "/" + path
		}
		if hidden {
			host += "?***"
		}
		return scheme + "://" + host
	})
	if r := []rune(text); len(r) > maxReason {
		text = string(r[:maxReason-1]) + "…"
	}
	return text
}

// Handler is the whole HTTP server.
func (s *API) Handler() http.Handler {
	root := chi.NewRouter()
	root.NotFound(s.fallback)
	root.Mount("/", s.r)
	s.r.NotFound(s.fallback)
	s.r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		c := &C{W: w, R: r}
		_ = c.JSON(405, M{"error": "405 Not Allowed"})
	})
	return s.Wrap(s.middleware(s.pagesHandler(root)))
}

type statusWriter struct {
	http.ResponseWriter
	status int
	size   int64
	gone   bool
}

// Progress is for httpx.Adapt.
func (w *statusWriter) Progress() (started, gone bool) { return w.status != 0, w.gone }

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	n, err := w.ResponseWriter.Write(b)
	w.size += int64(n)
	w.gone = w.gone || err != nil
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *API) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h := w.Header()
		cid := httpx.NewID()
		h.Set("X-Cid", cid)
		h.Set("X-Request-Id", cid)
		h.Set("X-Content-Type-Options", "nosniff")
		if origin := r.Header.Get("Origin"); origin != "" && slices.Contains(s.Cfg.CORSOrigins, origin) {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Expose-Headers", "Link, X-Total, X-Total-Pages, X-Per-Page, X-Page, X-Next-Page, X-Prev-Page, X-Cid")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS")
				h.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
				h.Set("Access-Control-Max-Age", "7200")
				w.WriteHeader(204)
				return
			}
		} else if origin != "" && openCORS(h, r) {
			w.WriteHeader(204)
			return
		}
		sw := &statusWriter{ResponseWriter: w}
		rctx := chi.NewRouteContext()
		tr, r := newTrail(r, rctx, cid)
		defer func() { // even when the answer is cut
			route := rctx.RoutePattern()
			if route == "" || route == "/*" {
				route = "other"
			}
			took := time.Since(start)
			s.Observe(r.Context(), route, r.Method, sw.status, took)
			s.track(tr, r, route, sw.status, took)
			level := slog.LevelInfo
			if r.URL.Path == "/v1/health" || strings.HasPrefix(r.URL.Path, "/-/") || r.URL.Path == "/metrics" || strings.HasSuffix(r.URL.Path, "/jobs/request") && sw.status == 204 {
				level = slog.LevelDebug
			}
			slog.Log(r.Context(), level, "request", "cid", cid, "method", r.Method, "path", r.URL.Path, "status", sw.status, "size", sw.size, "ms", took.Milliseconds(), "ip", tr.IP)
		}()
		if !probe(r.URL.Path) && s.Banned(r.Context(), tr.IP) {
			s.refuse(sw, r, tr.IP, cid)
		} else {
			next.ServeHTTP(sw, r)
		}
	})
}

// fallback serves what isn't a fixed route: git over HTTP, on the path of any project.
func (s *API) fallback(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	for _, action := range []string{"info/refs", "git-upload-pack", "git-receive-pack"} {
		if repo, ok := strings.CutSuffix(path, "/"+action); ok && strings.Contains(repo, "/") {
			if action != "info/refs" && r.Method != http.MethodPost || action == "info/refs" && r.Method != http.MethodGet {
				break
			}
			s.Git.HTTP(w, r, repo, action)
			return
		}
	}
	if repo, rest, ok := strings.Cut(path, ".git/"); ok {
		if oid, lfs := strings.CutPrefix(rest, "gitlab-lfs/objects/"); lfs {
			httpx.Adapt(func(c *C) error { return s.lfsObject(c, repo, oid) }, s.serverError)(w, r)
			return
		}
		if rest == "info/lfs/objects/batch" && r.Method == http.MethodPost {
			httpx.Adapt(func(c *C) error { return s.lfsBatch(c, repo) }, s.serverError)(w, r)
			return
		}
		if strings.HasPrefix(rest, "info/lfs/locks") {
			c := &C{W: w, R: r}
			_ = c.JSON(501, M{"message": "The file locks aren't supported"})
			return
		}
	}
	httpx.Adapt(s.web, s.serverError, s.authenticate)(w, r)
}

// User is the caller, or a 401.
func (s *API) user(c *C) (*core.User, error) {
	if u := core.AuthOf(c).User; u != nil {
		return u, nil
	}
	return nil, httpx.Unauthorized()
}

// signedIn asks for an account.
func (s *API) signedIn(h func(c *C, u *core.User) error) httpx.Handler {
	return func(c *C) error {
		u, err := s.user(c)
		if err != nil {
			return err
		}
		return h(c, u)
	}
}

// admin asks for an administrator.
func (s *API) admin(h func(c *C, u *core.User) error) httpx.Handler {
	return s.signedIn(func(c *C, u *core.User) error {
		if !u.Admin {
			return httpx.Forbidden("")
		}
		return h(c, u)
	})
}

// Project is the project of a request, with the caller's role on it.
type Project struct {
	*core.Project
	Level int
	User  *core.User
}

// Ability is something to do on a project.
type Ability int

const (
	ReadProject Ability = iota
	ReadCode
	ReadIssues
	ReadMRs
	ReadBuilds
	ReadReleases
	Report         // planner and more: labels, milestones, issues of the others
	Develop        // developer: branches, pipelines
	Maintain       // maintainer: settings, runners, variables
	Own            // owner: deletion, transfer
	ReadMembership // members only
)

// feature applies the access level of a feature: 0 off, 10 members, 20 everyone.
func (p *Project) feature(access, memberLevel int) bool {
	switch {
	case access == 0:
		return false
	case p.Level >= memberLevel:
		return true
	case p.VisibilityLevel == core.Public:
		return access >= 20
	case p.VisibilityLevel == core.Internal:
		return access >= 20 && p.User != nil && !p.User.External
	}
	return false
}

// Can tells whether the caller may do something.
func (p *Project) Can(a Ability) bool {
	switch a {
	case ReadProject:
		return p.Level >= core.Guest || p.VisibilityLevel == core.Public || p.VisibilityLevel == core.Internal && p.User != nil && !p.User.External
	case ReadCode:
		return p.feature(p.RepositoryAccess, core.Reporter)
	case ReadIssues:
		return p.feature(p.IssuesAccess, core.Guest)
	case ReadMRs:
		return p.feature(p.MergeRequestsAccess, core.Reporter) && p.Can(ReadCode)
	case ReadBuilds:
		return p.BuildsAccess != 0 && (p.Level >= core.Reporter || p.PublicBuilds && p.feature(p.BuildsAccess, core.Guest) && p.Can(ReadProject))
	case ReadReleases:
		return p.feature(p.ReleasesAccess, core.Guest)
	case ReadMembership:
		return p.Level >= core.Guest
	case Report:
		return p.Level >= core.Planner
	case Develop:
		return p.Level >= core.Developer
	case Maintain:
		return p.Level >= core.Maintainer
	case Own:
		return p.Level >= core.Owner
	}
	return false
}

// load finds the project named by a parameter, and the caller's role.
func (s *API) load(c *C, ref string) (*Project, error) {
	ctx, x := c.R.Context(), core.AuthOf(c)
	p, err := s.ProjectByRef(ctx, ref)
	if err != nil {
		return nil, err
	}
	if p == nil || p.PendingDelete {
		return nil, httpx.NotFound("Project")
	}
	if tr := core.TrailOf(ctx); tr.Target == "" {
		tr.Target = p.FullPath
	}
	pr := &Project{Project: p, User: x.User}
	if pr.Level, err = s.ProjectAccess(ctx, x.User, p); err != nil {
		return nil, err
	}
	if x.Job != nil {
		ok, err := s.JobMayRead(ctx, x.Job, p)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, httpx.NotFound("Project")
		}
		pr.Level = min(pr.Level, core.Developer)
	}
	if !pr.Can(ReadProject) {
		return nil, httpx.NotFound("Project")
	}
	return pr, nil
}

// project loads the :id project and checks an ability.
func (s *API) project(need Ability, h func(c *C, p *Project) error) httpx.Handler {
	return func(c *C) error {
		p, err := s.load(c, c.Param("id"))
		if err != nil {
			return err
		}
		if !p.Can(need) {
			if p.User == nil {
				return httpx.Unauthorized()
			}
			return httpx.Forbidden("")
		}
		if c.R.Method != "GET" && p.User == nil {
			return httpx.Unauthorized()
		}
		if c.R.Method != "GET" && p.Archived && need != Own && need != Maintain {
			return httpx.Forbidden("the project is archived")
		}
		if c.R.Method != "GET" && p.Filling() && strings.Contains(c.R.URL.Path, "/repository/") { // there may be no repository yet
			return asHTTP(core.ErrImporting)
		}
		return h(c, p)
	}
}

// Group is the group of a request, with the caller's role on it.
type Group struct {
	*core.Namespace
	Level int
	User  *core.User
}

func (s *API) loadGroup(c *C, ref string) (*Group, error) {
	ctx, u := c.R.Context(), core.AuthOf(c).User
	n, err := s.NamespaceByRef(ctx, ref)
	if err != nil {
		return nil, err
	}
	if n == nil || n.Type != "Group" {
		return nil, httpx.NotFound("Group")
	}
	if tr := core.TrailOf(ctx); tr.Target == "" {
		tr.Target = n.FullPath
	}
	g := &Group{Namespace: n, User: u}
	if g.Level, err = s.GroupAccess(ctx, u, n.ID); err != nil {
		return nil, err
	}
	visible := g.Level >= core.Guest || n.VisibilityLevel == core.Public || n.VisibilityLevel == core.Internal && u != nil && !u.External
	if !visible && u != nil { // a member of one of its projects sees the group
		if visible, err = core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_member_projects($1) m JOIN projects p ON p.id = m.id
			JOIN namespaces n ON n.id = p.namespace_id WHERE $2 = ANY (n.traversal_ids))`, u.ID, n.ID); err != nil {
			return nil, err
		}
	}
	if !visible {
		return nil, httpx.NotFound("Group")
	}
	return g, nil
}

// group loads the :id group and asks for a role (0: whoever sees it).
func (s *API) group(level int, h func(c *C, g *Group) error) httpx.Handler {
	return func(c *C) error {
		g, err := s.loadGroup(c, c.Param("id"))
		if err != nil {
			return err
		}
		if g.Level < level {
			return httpx.Forbidden("")
		}
		return h(c, g)
	}
}

// need reads a required parameter.
func need(c *C, name string) (string, error) {
	v := strings.TrimSpace(c.P.Str(name))
	if v == "" {
		if c.P.Has(name) {
			return "", &httpx.Error{Status: 400, Body: M{"error": name + " is empty"}}
		}
		return "", httpx.Missing(name)
	}
	return v, nil
}

// asHTTP turns the refusals of the core into answers.
func asHTTP(err error) error {
	switch e := err.(type) {
	case core.InputError:
		return httpx.Invalid(string(e))
	case nil:
		return nil
	}
	if err == core.ErrTaken {
		return httpx.Invalid(M{"path": []string{core.ErrTaken.Error()}})
	}
	return err
}
