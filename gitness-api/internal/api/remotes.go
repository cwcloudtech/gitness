package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/remote"
)

const remoteKind = "remote_import"

// instance is another GitLab or gitness, whose projects are copied here.
type instance struct {
	ID                   int64
	Name, URL            string
	Token, TokenIV       string
	GroupPath            string
	VerifyTLS            bool `db:"verify_tls"`
	SendMails            bool
	CreatedAt, UpdatedAt time.Time
	Conflicts            int
}

const instanceColumns = `(SELECT count(*) FROM gitness_remote_conflicts x WHERE x.remote_id = gitness_remotes.id)::int conflicts, id, name, url, token, token_iv, group_path, verify_tls, send_mails, created_at, updated_at`

// tally counts what an import did with a kind of things.
type tally struct {
	Total   int `json:"total"`
	Done    int `json:"done"`
	Created int `json:"created"`
	Updated int `json:"updated"`
	Failed  int `json:"failed"`
}

// remoteImport is a copy of an instance, running or over.
type remoteImport struct {
	ID, RemoteID    int64
	UserID          *int64
	Status, Current string
	Admin           bool
	Steps, Problems json.RawMessage
	Error           *string
	CreatedAt       time.Time
	FinishedAt      *time.Time
}

const importColumns = `id, remote_id, user_id, status, admin, current, steps, problems, error, created_at, finished_at`

func (r *remoteImport) view() any {
	if r == nil {
		return nil
	}
	return M{"id": r.ID, "status": r.Status, "admin": r.Admin, "current": r.Current, "steps": r.Steps, "problems": r.Problems, "error": r.Error, "user_id": r.UserID, "created_at": r.CreatedAt, "finished_at": r.FinishedAt}
}

// instanceView never has the token.
func instanceView(r *instance, last *remoteImport) M {
	return M{"id": r.ID, "name": r.Name, "url": r.URL, "group": r.GroupPath, "verify_tls": r.VerifyTLS, "send_mails": r.SendMails, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt, "conflicts": r.Conflicts, "last_import": last.view()}
}

// remoteClient speaks to an instance. As for the webhooks, the local network is refused unless the settings allow it.
func (s *API) remoteClient(ctx context.Context, address, token string, verify bool) *remote.Client {
	h := s.outbound(ctx, verify)
	h.Timeout = 2 * time.Minute
	return &remote.Client{URL: address, Token: token, HTTP: h}
}

// checkInstance tells whether an instance can be read with its token, and by whom.
func (s *API) checkInstance(ctx context.Context, c *remote.Client, group string) (*remote.User, error) {
	fast := *c
	fast.Pause = 50 * time.Millisecond
	var me remote.User
	if _, err := fast.Get(ctx, "/user", nil, &me); err != nil {
		switch code := remote.Code(err); {
		case errors.Is(err, errLocal):
			return nil, httpx.Invalid("this instance is on the local network: allow the requests to the local network from the webhooks and the integrations first")
		case code == http.StatusUnauthorized:
			return nil, httpx.Invalid("the instance refuses this token")
		case code == http.StatusForbidden:
			return nil, httpx.Invalid("this token can't read the API: it needs the scopes read_api and read_repository, or api")
		case code >= 300 && code < 400:
			return nil, httpx.Invalid("this address redirects to another one: use the final one")
		case code != 0:
			return nil, httpx.Invalid("this address doesn't answer like a GitLab or a gitness")
		}
		return nil, httpx.Invalid(err.Error())
	}
	if group != "" {
		var g remote.Group
		if _, err := fast.Get(ctx, "/groups/"+url.PathEscape(group), url.Values{"with_projects": {"false"}}, &g); err != nil {
			if remote.Code(err) == http.StatusNotFound {
				return nil, httpx.Invalid("this token doesn't see the group " + group)
			}
			return nil, httpx.Invalid(err.Error())
		}
	}
	return &me, nil
}

// closeLost ends the imports whose job is gone.
func (s *API) closeLost(ctx context.Context, q db.Q) error {
	_, err := q.Exec(ctx, `UPDATE gitness_remote_imports i SET status = 'failed', error = 'The import was interrupted', finished_at = now()
		WHERE status = 'running' AND NOT EXISTS (SELECT 1 FROM gitness_jobs WHERE kind = $1 AND failed_at IS NULL AND (payload->>'id')::bigint = i.id)`, remoteKind)
	return err
}

// startImport begins an import, nil when there's already one.
func (s *API) startImport(ctx context.Context, u *core.User, r *instance) (i *remoteImport, err error) {
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if err := s.closeLost(ctx, tx); err != nil {
			return err
		}
		if i, err = core.Row[remoteImport](ctx, tx, `INSERT INTO gitness_remote_imports (remote_id, user_id) SELECT $1::bigint, $2 WHERE NOT EXISTS (SELECT 1 FROM gitness_remote_imports WHERE remote_id = $1 AND status = 'running') RETURNING `+importColumns, r.ID, u.ID); err != nil || i == nil {
			return err
		}
		// Only the last imports are worth reading.
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_remote_imports WHERE remote_id = $1 AND id NOT IN (SELECT id FROM gitness_remote_imports WHERE remote_id = $1 ORDER BY id DESC LIMIT 20)`, r.ID); err != nil {
			return err
		}
		return s.Enqueue(ctx, tx, remoteKind, core.Task{ID: i.ID}, core.Options{})
	})
	if db.UniqueViolation(err) { // the index decides between two requests at once
		return nil, nil
	}
	return i, err
}

// importJob is a part of an import: what is common to all the projects, then the projects one after the other. The
// next part is written with what this one did, so that an instance which stops doesn't lose the work.
func (s *API) importJob(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
	i, err := core.Row[remoteImport](ctx, s.Pool, `SELECT `+importColumns+` FROM gitness_remote_imports WHERE id = $1 AND status = 'running'`, t.ID)
	if err != nil || i == nil {
		return err
	}
	c, err := s.newCopier(ctx, i)
	if err != nil {
		return err
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	saved := make(chan struct{})
	go func() { // tells how far it is, and hears that it's stopped
		defer close(saved)
		for tick := time.NewTicker(2 * time.Second); ; {
			select {
			case <-work.Done():
				tick.Stop()
				return
			case <-tick.C:
				if on, err := c.save(work, s.Pool, "running", nil); err == nil && !on {
					stop()
				}
			}
		}
	}()
	more, failure := c.run(work, t.Action)
	stopped := work.Err() != nil
	stop()
	<-saved
	if stopped {
		return nil
	}
	status, message := "running", (*string)(nil)
	switch {
	case failure != nil:
		slog.Error("an import failed", "id", i.ID, "remote", c.from.Name, "error", failure)
		status, message = "failed", core.Ptr(importError(failure))
	case !more:
		status = "success"
	}
	on := false
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if on, err = c.save(ctx, tx, status, message); err != nil || !on {
			return err
		}
		if status != "running" {
			_, err := tx.Exec(ctx, `DELETE FROM gitness_remote_queue WHERE import_id = $1`, i.ID)
			return err
		}
		return s.Enqueue(ctx, tx, remoteKind, core.Task{ID: i.ID, Action: "projects"}, core.Options{})
	}); err != nil {
		return err
	}
	if on && status != "running" {
		mark := map[string]string{"success": ":inbox_tray:", "failed": "[ERROR] :fire:"}[status]
		s.Notify(fmt.Sprintf("%s import of %s: %s, projects = %d, problems = %d", mark, c.from.Name, status, c.steps["projects"].Done, len(c.problems)))
	}
	return nil
}

// importError is what an administrator may read of an error: the cause of an internal one is in the logs.
func importError(err error) string {
	var status *remote.StatusError
	var gone *remote.UnreachableError
	var input core.InputError
	switch {
	case errors.As(err, &gone):
		return gone.Error()
	case errors.As(err, &status):
		if status.Code == http.StatusUnauthorized {
			return "the instance refuses the token"
		}
		return "the instance answers " + status.Error()
	case errors.As(err, &input):
		return input.Error()
	case errors.Is(err, core.ErrTaken):
		return "this path is already taken"
	}
	return "internal error: the logs of the API tell why"
}

// RemoteRoutes adds the copy of other instances.
func (s *API) RemoteRoutes() {
	const tag = "Synchronization"
	s.HandleLong(remoteKind, s.importJob)
	list := func(ctx context.Context, id int64) ([]M, error) {
		if err := s.closeLost(ctx, s.Pool); err != nil {
			return nil, err
		}
		rows, err := core.Rows[instance](ctx, s.Pool, `SELECT `+instanceColumns+` FROM gitness_remotes WHERE $1 = 0 OR id = $1 ORDER BY lower(name), id`, id)
		if err != nil {
			return nil, err
		}
		last, err := core.Rows[remoteImport](ctx, s.Pool, `SELECT DISTINCT ON (remote_id) `+importColumns+` FROM gitness_remote_imports WHERE $1 = 0 OR remote_id = $1 ORDER BY remote_id, id DESC`, id)
		if err != nil {
			return nil, err
		}
		of := map[int64]*remoteImport{}
		for n := range last {
			of[last[n].RemoteID] = &last[n]
		}
		out := []M{}
		for n := range rows {
			out = append(out, instanceView(&rows[n], of[rows[n].ID]))
		}
		return out, nil
	}
	one := func(c *C, status int, id int64) error {
		l, err := list(c.R.Context(), id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return httpx.NotFound("Instance")
		}
		return c.JSON(status, l[0])
	}
	find := func(c *C) (*instance, error) {
		id, err := c.ID("remote_id")
		if err != nil {
			return nil, err
		}
		r, err := core.Row[instance](c.R.Context(), s.Pool, `SELECT `+instanceColumns+` FROM gitness_remotes WHERE id = $1`, id)
		if err == nil && r == nil {
			err = httpx.NotFound("Instance")
		}
		return r, err
	}
	save := func(c *C, u *core.User, old *instance) error {
		ctx := c.R.Context()
		r := instance{VerifyTLS: true, SendMails: true}
		if old != nil {
			r = *old
		}
		token := c.P.Str("token")
		if v := c.P.Str("url"); v != "" || old == nil {
			address, err := remote.CleanURL(v)
			if err != nil {
				return httpx.Invalid(err.Error())
			}
			if strings.EqualFold(address, strings.TrimRight(s.Cfg.ExternalURL, "/")) {
				return httpx.Invalid("this is the address of this instance")
			}
			// The token was given for the former address: another one never gets it.
			if old != nil && address != old.URL && token == "" {
				return httpx.Invalid("the address changes: give the token again")
			}
			r.URL = address
		}
		if token == "" {
			if old == nil {
				return httpx.Missing("token")
			}
			var err error
			if token, err = s.Box.OpenGCM(old.Token, old.TokenIV); err != nil {
				return err
			}
		}
		if c.P.Has("group") {
			r.GroupPath = strings.Trim(strings.TrimSpace(c.P.Str("group")), "/")
		}
		r.VerifyTLS, r.SendMails = c.P.Bool("verify_tls", r.VerifyTLS), c.P.Bool("send_mails", r.SendMails)
		if r.Name = first(strings.TrimSpace(c.P.Str("name")), r.Name); r.Name == "" {
			r.Name = strings.SplitN(r.URL, "://", 2)[1]
		}
		if _, err := s.checkInstance(ctx, s.remoteClient(ctx, r.URL, token, r.VerifyTLS), r.GroupPath); err != nil {
			return err
		}
		value, iv := s.Box.SealGCM(token)
		status, sql, args := 200, `UPDATE gitness_remotes SET name = $1, url = $2, token = $3, token_iv = $4, group_path = $5, verify_tls = $6, send_mails = $7, updated_at = now() WHERE id = $8 RETURNING id`,
			[]any{r.Name, r.URL, value, iv, r.GroupPath, r.VerifyTLS, r.SendMails, r.ID}
		if old == nil {
			status, sql = 201, `INSERT INTO gitness_remotes (name, url, token, token_iv, group_path, verify_tls, send_mails, created_by_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`
			args[7] = u.ID
		}
		id, err := core.One[int64](ctx, s.Pool, sql, args...)
		if err != nil {
			return err
		}
		core.TrailOf(ctx).Target = r.URL
		return one(c, status, id)
	}
	const fields = "group string Only this group, with its subgroups (default: all that the token sees)\nname string Name (default: its address)\nverify_tls boolean Check the certificate (default true)\nsend_mails boolean Send the new accounts a link to choose their password, when the token is an administrator's (default true)"

	s.Add("GET", "/v1/admin/remotes", tag, "List the other instances, with their last import", "", "Remote[]", s.admin(func(c *C, _ *core.User) error {
		l, err := list(c.R.Context(), 0)
		if err != nil {
			return err
		}
		return c.OK(l)
	}))
	s.Add("GET", "/v1/admin/remotes/:remote_id", tag, "Another instance, with its last import and how far it is", "", "Remote", s.admin(func(c *C, _ *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		return one(c, 200, r.ID)
	}))
	s.Add("POST", "/v1/admin/remotes", tag, "Add another instance, a GitLab or a gitness: its address and its token are checked", "url* string Address, like https://gitlab.example.com\ntoken* string Personal access token, with the scopes read_api and read_repository. An administrator's one also gives the accounts\n"+fields, "Remote",
		s.admin(func(c *C, u *core.User) error { return save(c, u, nil) }))
	s.Add("PUT", "/v1/admin/remotes/:remote_id", tag, "Change another instance", "url string Address: the token is needed again\ntoken string Personal access token (default: the same)\n"+fields, "Remote", s.admin(func(c *C, u *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		return save(c, u, r)
	}))
	s.Add("DELETE", "/v1/admin/remotes/:remote_id", tag, "Forget another instance and its token. What was copied stays", "", "", s.admin(func(c *C, _ *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		core.TrailOf(c.R.Context()).Target = r.URL
		return s.deleted(c, "Instance", `DELETE FROM gitness_remotes WHERE id = $1`, r.ID)
	}))
	s.Add("POST", "/v1/admin/remotes/:remote_id/import", tag, "Copy its groups and its projects, or update them, without waiting for the end: 409 when an import is already running", "", "RemoteImport", s.admin(func(c *C, u *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		core.TrailOf(c.R.Context()).Target = r.URL
		i, err := s.startImport(c.R.Context(), u, r)
		if err != nil {
			return err
		}
		if i == nil {
			return &httpx.Error{Status: 409, Body: M{"message": "An import is already running", "code": "import_running"}}
		}
		return c.JSON(202, i.view())
	}))
	s.Add("GET", "/v1/admin/remotes/:remote_id/conflicts", tag, "The branches and the tags which were changed on both sides, and which side has the most recent version", "", "RemoteConflict[]", s.admin(func(c *C, _ *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		l, err := s.conflictViews(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.OK(l)
	}))
	s.Add("POST", "/v1/admin/remotes/:remote_id/conflicts/:conflict_id", tag, "Resolve a conflict: with a merge request which brings the commits of the other instance, by taking its version, or by keeping the one which is here", "resolution* merge_request|there|here Decision", "", s.admin(func(c *C, u *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		id, err := c.ID("conflict_id")
		if err != nil {
			return err
		}
		x, err := core.Row[refConflict](c.R.Context(), s.Pool, `SELECT `+conflictColumns+` FROM gitness_remote_conflicts WHERE id = $1 AND remote_id = $2`, id, r.ID)
		if err != nil {
			return err
		}
		if x == nil {
			return httpx.NotFound("Conflict")
		}
		return s.resolveConflict(c, u, r, x)
	}))
	s.Add("POST", "/v1/admin/remotes/:remote_id/stop", tag, "Stop the running import. What was copied stays, and the next import goes on from there", "", "", s.admin(func(c *C, _ *core.User) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE gitness_remote_imports SET status = 'stopped', finished_at = now() WHERE remote_id = $1 AND status = 'running'`, r.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
}
