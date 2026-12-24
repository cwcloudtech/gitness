// Package gitserver serves the repositories over HTTP and SSH, in place of Gitaly, Workhorse
// and gitlab-shell. git itself does the work.
package gitserver

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

// Server gives access to the repositories.
type Server struct {
	App  *core.App
	sock string

	mu     sync.Mutex
	pushes map[string]*push
}

// push is a push being received: git's hooks ask about it by its id.
type push struct {
	project *core.Project
	user    *core.User
	level   int
	wiki    bool
	repo    gitx.Repo
	// done ends what the hook of a shared repository has begun.
	done func()
}

// New installs the hooks and listens to them on a Unix socket.
func New(app *core.App, dir string) (*Server, error) {
	s := &Server{App: app, sock: filepath.Join(dir, "hooks.sock"), pushes: map[string]*push{}}
	hooks := filepath.Join(dir, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"pre-receive", "post-receive"} {
		link := filepath.Join(hooks, name)
		_ = os.Remove(link)
		if err := os.Symlink(self, link); err != nil {
			return nil, err
		}
	}
	app.HooksDir = hooks
	_ = os.Remove(s.sock)
	l, err := net.Listen("unix", s.sock)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(s.sock, 0o600); err != nil {
		return nil, err
	}
	go func() {
		if err := http.Serve(l, http.HandlerFunc(s.serveHook)); err != nil { // #nosec G114 -- a local socket, only for the git hooks
			slog.Error("the git hooks aren't served anymore", "error", err)
		}
	}()
	return s, nil
}

type hookRequest struct {
	Push, Name string
	Changes    []core.RefChange
	Env        []string
}

// RunHook is the process git starts for a hook: it asks the server. It returns the exit code.
func RunHook(name string) int {
	req := hookRequest{Push: os.Getenv("GITNESS_PUSH"), Name: name}
	in, _ := io.ReadAll(os.Stdin)
	var options []string
	for i := 0; ; i++ {
		o, ok := os.LookupEnv(fmt.Sprintf("GIT_PUSH_OPTION_%d", i))
		if !ok {
			break
		}
		options = append(options, o)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(in)), "\n") {
		if f := strings.SplitN(line, " ", 3); len(f) == 3 {
			req.Changes = append(req.Changes, core.RefChange{Old: f[0], New: f[1], Ref: f[2], Options: options})
		}
	}
	for _, k := range []string{"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_QUARANTINE_PATH"} {
		if v := os.Getenv(k); v != "" {
			req.Env = append(req.Env, k+"="+v)
		}
	}
	body, _ := json.Marshal(req)
	client := http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", os.Getenv("GITNESS_SOCK"))
	}}}
	res, err := client.Post("http://gitness/", "application/json", strings.NewReader(string(body)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gitness: the push can't be checked")
		return 1
	}
	defer res.Body.Close()
	_, _ = io.Copy(os.Stderr, res.Body)
	if res.StatusCode != 200 {
		return 1
	}
	return 0
}

func (s *Server) serveHook(w http.ResponseWriter, r *http.Request) {
	var req hookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "GitLab: bad request", 400)
		return
	}
	s.mu.Lock()
	p := s.pushes[req.Push]
	s.mu.Unlock()
	if p == nil {
		http.Error(w, "GitLab: unknown push", 403)
		return
	}
	ctx := r.Context()
	if p.wiki {
		if req.Name == "pre-receive" && p.repo.Shared != nil {
			s.shareWiki(ctx, w, p, &req)
		}
		return
	}
	if req.Name == "post-receive" {
		for _, c := range req.Changes {
			s.App.AfterPush(context.WithoutCancel(ctx), p.project, p.user, c)
			if c.IsBranch() && !c.Deleted() && c.Name() != p.repo.DefaultBranch(ctx) {
				var iid int64
				iid, _ = core.One[int64](ctx, s.App.Pool, `SELECT iid FROM merge_requests WHERE source_project_id = $1 AND source_branch = $2 AND state_id = 1 ORDER BY id DESC LIMIT 1`, p.project.ID, c.Name())
				if iid > 0 {
					fmt.Fprintf(w, "\nView merge request for %s:\n  %s\n\n", c.Name(), s.App.WebURL("%s/-/merge_requests/%d", p.project.FullPath, iid))
				} else {
					fmt.Fprintf(w, "\nTo create a merge request for %s, visit:\n  %s\n\n", c.Name(), s.App.WebURL("%s/-/merge_requests/new?merge_request%%5Bsource_branch%%5D=%s", p.project.FullPath, strings.ReplaceAll(c.Name(), "/", "%2F")))
				}
			}
		}
		return
	}
	for _, c := range req.Changes {
		force := func() bool { // with the objects still in quarantine
			cmd := p.repo.Command(ctx, req.Env, "merge-base", "--is-ancestor", c.Old, c.New)
			return cmd.Run() != nil
		}
		if err := s.App.CanUpdateRef(ctx, p.project, p.user, p.level, c, false, force); err != nil {
			var refusal core.InputError
			if !errors.As(err, &refusal) {
				slog.Error("push check failed", "error", err)
				refusal = "The push can't be checked."
			}
			http.Error(w, "GitLab: "+string(refusal), 403)
			return
		}
	}
}

// shareWiki sends a push of a wiki to its object storage, before git accepts it.
func (s *Server) shareWiki(ctx context.Context, w http.ResponseWriter, p *push, req *hookRequest) {
	var list []gitx.RefUpdate
	for _, c := range req.Changes {
		list = append(list, gitx.RefUpdate{Ref: c.Ref, New: c.New, Old: c.Old})
	}
	done, err := p.repo.Shared.Receive(ctx, list, req.Env)
	if err != nil {
		slog.Error("the push of a wiki wasn't kept", "project", p.project.ID, "error", err)
		http.Error(w, "GitLab: The wiki has just changed, or its storage doesn't answer: fetch, then try again.", 403)
		return
	}
	s.mu.Lock()
	p.done = done
	s.mu.Unlock()
}

// target is a repository asked by a client.
type target struct {
	project *core.Project
	repo    gitx.Repo
	wiki    bool
	level   int
}

// open finds the repository and checks the rights. The missing and the forbidden ones are
// answered the same way.
func (s *Server) open(ctx context.Context, x *core.Auth, path string, write bool) (*target, error) {
	t, err := s.find(ctx, x, path, write)
	if err == nil && write && t.project.Scion && !t.wiki {
		return nil, errScion
	}
	return t, err
}

// Access finds a project for another protocol than git, with the same rights.
func (s *Server) Access(ctx context.Context, x *core.Auth, project string, write bool) (*core.Project, int, error) {
	t, err := s.find(ctx, x, project, write)
	if err != nil {
		return nil, 0, err
	}
	return t.project, t.level, nil
}

func (s *Server) find(ctx context.Context, x *core.Auth, path string, write bool) (*target, error) {
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	wiki := strings.HasSuffix(path, ".wiki")
	p, err := s.App.ProjectByRef(ctx, strings.TrimSuffix(path, ".wiki"))
	if err != nil {
		return nil, err
	}
	if p == nil || p.PendingDelete {
		return nil, gitx.ErrNotFound
	}
	t := &target{project: p, wiki: wiki, repo: s.App.Repo(p)}
	feature := p.RepositoryAccess
	if wiki {
		t.repo, feature = s.App.WikiRepo(p), p.WikiAccess
	}
	if x.Deploy != nil {
		ok := x.Deploy.ReadRepository && !write && (x.Deploy.ProjectID != nil && *x.Deploy.ProjectID == p.ID)
		if x.Deploy.GroupID != nil && x.Deploy.ReadRepository && !write {
			for _, id := range p.TraversalIDs {
				ok = ok || id == *x.Deploy.GroupID
			}
		}
		if !ok {
			return nil, gitx.ErrNotFound
		}
		return t, nil
	}
	if t.level, err = s.App.ProjectAccess(ctx, x.User, p); err != nil {
		return nil, err
	}
	if x.Job != nil {
		ok, err := s.App.JobMayRead(ctx, x.Job, p)
		if err != nil || !ok {
			return nil, errors.Join(gitx.ErrNotFound, err)
		}
		if write { // only when the project accepts the pushes of its jobs
			allowed, err := core.One[bool](ctx, s.App.Pool, `SELECT coalesce(push_repository_for_job_token_allowed, false) FROM project_ci_cd_settings WHERE project_id = $1`, p.ID)
			if err != nil || !allowed || x.Job.ProjectID != p.ID {
				return nil, errors.Join(errForbidden, err)
			}
		}
	}
	read := t.level >= core.Reporter || t.level >= core.Guest && p.VisibilityLevel > core.Private
	switch p.VisibilityLevel {
	case core.Public:
		read = read || feature >= 20
	case core.Internal:
		read = read || feature >= 20 && x.User != nil && !x.User.External
	}
	if feature == 0 || !read || !x.Can("api", "read_repository", "write_repository") {
		return nil, gitx.ErrNotFound
	}
	if write && (t.level < core.Developer || !x.Can("api", "write_repository")) {
		return nil, errForbidden
	}
	if wiki && write && !t.repo.Exists() {
		if t.repo, err = t.repo.Create(ctx, "main"); err != nil {
			return nil, err
		}
	}
	if !t.repo.Exists() {
		return nil, gitx.ErrNotFound
	}
	return t, nil
}

var errForbidden = errors.New("You are not allowed to push code to this project.") //revive:disable-line:error-strings GitLab's text

// errScion refuses a git push: git can only read these projects.
const errScion = forbidden("This is a scion project: git can clone and fetch it, but the changes are sent with a scion client.")

type forbidden string

func (f forbidden) Error() string        { return string(f) }
func (f forbidden) Is(target error) bool { return target == errForbidden }

// begin registers a push, for its hooks. The returned function ends it.
func (s *Server) begin(t *target, u *core.User) (env []string, end func()) {
	id := httpx.NewID() + httpx.NewID()
	s.mu.Lock()
	p := &push{project: t.project, user: u, level: t.level, wiki: t.wiki, repo: t.repo, done: func() {}}
	s.pushes[id] = p
	s.mu.Unlock()
	return []string{"GITNESS_PUSH=" + id, "GITNESS_SOCK=" + s.sock}, func() {
		s.mu.Lock()
		delete(s.pushes, id)
		done := p.done
		s.mu.Unlock()
		done()
	}
}

func (s *Server) args(service string, extra ...string) []string {
	args := []string{"-c", "uploadpack.allowFilter=true", "-c", "uploadpack.allowAnySHA1InWant=true", "-c", "transfer.hideRefs=refs/keep-around", "-c", "transfer.hideRefs=refs/sync", "-c", "transfer.hideRefs=refs/tmp"}
	if service == "receive-pack" {
		args = []string{"-c", "core.hooksPath=" + s.App.HooksDir, "-c", "receive.advertisePushOptions=true", "-c", "receive.fsckObjects=false", "-c", "receive.denyDeleteCurrent=ignore",
			"-c", "receive.denyNonFastForwards=false", "-c", "transfer.hideRefs=refs/merge-requests", "-c", "transfer.hideRefs=refs/pipelines", "-c", "transfer.hideRefs=refs/keep-around", "-c", "transfer.hideRefs=refs/sync", "-c", "transfer.hideRefs=refs/tmp"}
	}
	return append(append(args, service), extra...)
}

// HTTP answers the git routes: path is what precedes /info/refs or /git-*-pack.
func (s *Server) HTTP(w http.ResponseWriter, r *http.Request, path, action string) {
	ctx := r.Context()
	x, err := s.httpAuth(r)
	if err != nil {
		cid := w.Header().Get("X-Cid")
		slog.Error("git authentication failed", "cid", cid, "error", err)
		http.Error(w, "500 Internal Server Error, CID: "+cid, 500)
		return
	}
	tr := core.TrailOf(ctx)
	tr.Caller(x)
	challenge := func() {
		w.Header().Set("WWW-Authenticate", `Basic realm="gitness"`)
		http.Error(w, "HTTP Basic: Access denied. If a password was provided for Git authentication, the password was incorrect or you're required to use a token instead of a password.", 401)
	}
	if x == nil {
		challenge()
		return
	}
	service := strings.TrimPrefix(action, "git-")
	if action == "info/refs" {
		service = strings.TrimPrefix(r.URL.Query().Get("service"), "git-")
	}
	if service != "upload-pack" && service != "receive-pack" {
		http.Error(w, "Only the smart HTTP protocol is supported.", 403)
		return
	}
	write := service == "receive-pack"
	if write && action != "info/refs" {
		tr.Action, tr.Target = core.ActionPush, strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	}
	t, err := s.open(ctx, x, path, write)
	switch {
	case errors.Is(err, errForbidden):
		if x.User == nil && x.Job == nil && x.Deploy == nil {
			challenge() // git first asks without credentials
			return
		}
		http.Error(w, err.Error(), 403)
		return
	case errors.Is(err, gitx.ErrNotFound):
		if x.User == nil && x.Job == nil && x.Deploy == nil {
			challenge()
			return
		}
		http.Error(w, "The project you were looking for could not be found or you don't have permission to view it.", 404)
		return
	case err != nil:
		cid := w.Header().Get("X-Cid")
		slog.Error("git request failed", "cid", cid, "error", err, "path", path)
		http.Error(w, "500 Internal Server Error, CID: "+cid, 500)
		return
	}
	if write && x.User == nil {
		challenge()
		return
	}
	env := []string{}
	if v := r.Header.Get("Git-Protocol"); v != "" && !strings.ContainsAny(v, "\n\x00") {
		env = append(env, "GIT_PROTOCOL="+v)
	}
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
	if action == "info/refs" {
		w.Header().Set("Content-Type", "application/x-git-"+service+"-advertisement")
		head := "# service=git-" + service + "\n"
		fmt.Fprintf(w, "%04x%s0000", len(head)+4, head) // #nosec G705 -- one of git's two services, and not HTML
		cmd := t.repo.Command(ctx, env, s.args(service, "--stateless-rpc", "--advertise-refs", t.repo.Dir)...)
		cmd.Stdout = w
		s.report(ctx, cmd.Run(), service, path)
		return
	}
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		if body, err = gzip.NewReader(r.Body); err != nil {
			http.Error(w, "bad gzip body", 400)
			return
		}
	}
	if write {
		extra, end := s.begin(t, x.User)
		defer end()
		env = append(env, extra...)
	}
	w.Header().Set("Content-Type", "application/x-git-"+service+"-result")
	cmd := t.repo.Command(ctx, env, s.args(service, "--stateless-rpc", t.repo.Dir)...)
	cmd.Stdin, cmd.Stdout = body, flusher{w, http.NewResponseController(w)}
	s.report(ctx, cmd.Run(), service, path)
}

func (s *Server) report(ctx context.Context, err error, service, path string) {
	if err != nil && ctx.Err() == nil {
		slog.Warn("git ended with an error", "service", service, "path", path, "error", err)
	}
}

type flusher struct {
	w io.Writer
	c *http.ResponseController
}

func (f flusher) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	_ = f.c.Flush()
	return n, err
}

func (s *Server) httpAuth(r *http.Request) (*core.Auth, error) {
	user, password, ok := r.BasicAuth()
	if !ok {
		if t, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); bearer {
			return s.App.GitLogin(r.Context(), "oauth2", t)
		}
		return &core.Auth{}, nil
	}
	return s.App.GitLogin(r.Context(), user, password)
}
