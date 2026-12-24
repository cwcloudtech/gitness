package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scion"
	"gitness-api/internal/scionserver"
)

// landed closes a merge request whose change was landed with a scion client.
func (s *API) landed(ctx context.Context, p *core.Project, u *core.User, m *mergeRequest) (bool, error) {
	sha, err := s.Changesets.LandedAs(ctx, p, m.TargetBranch, *m.HeadSHA)
	if err != nil || sha == "" || !s.Repo(p).IsAncestor(ctx, sha, "refs/heads/"+m.TargetBranch) {
		return false, err
	}
	if err := s.markMerged(ctx, p, u, m, "", "", sha, true); err != nil {
		return false, err
	}
	if core.Deref(m.SourceProjectID) == p.ID && strings.HasPrefix(m.SourceBranch, scionserver.ReviewPrefix) {
		ref := "refs/heads/" + m.SourceBranch
		if head := s.Repo(p).Ref(ctx, ref); head != "" {
			s.Warn("branch of a landed change", s.WriteRef(ctx, p, u, ref, head, gitx.ZeroSHA))
		}
	}
	return true, nil
}

// addChangesets gives the commits of a scion project the ids of their changesets.
func (s *API) addChangesets(ctx context.Context, p *core.Project, commits []M) {
	shas := make([]string, len(commits))
	for i, m := range commits {
		shas[i] = m["id"].(string)
	}
	names, err := s.Changesets.Name(ctx, p, shas)
	s.Warn("changesets of commits", err)
	for _, m := range commits {
		if x, ok := names[m["id"].(string)]; ok {
			m["changeset_id"], m["change_id"] = x.Changeset, x.Change
		}
	}
}

func scionErr(err error) error {
	var e *scion.Error
	if errors.As(err, &e) {
		switch e.Code {
		case scion.Unauthenticated, scion.PermissionDenied:
			return httpx.Forbidden(e.Message)
		case scion.NotFound:
			return httpx.NotFound("Project")
		}
	}
	return asHTTP(scionserver.Refusal(err))
}

// ScionRoutes adds the protocol of the scion clients, their sign-in, and the changes which wait for a review.
func (s *API) ScionRoutes() {
	const tag = "Scion"
	calls := s.Changesets.Handler()
	s.r.Method(http.MethodPost, "/scion.v1.{service}/{method}", calls)
	onScion := func(h func(c *C, p *Project) error) func(c *C, p *Project) error {
		return func(c *C, p *Project) error {
			if !p.Scion {
				return httpx.Invalid("This is a git project")
			}
			return h(c, p)
		}
	}
	s.Add("GET", "/projects/:id/scion/changes", tag, "The changes which were sent with a scion client and aren't on a branch yet, the latest first", "", "ScionChange[]", s.project(ReadCode, onScion(func(c *C, p *Project) error {
		l, err := s.Changesets.Changes(c.R.Context(), p.Project)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(l, func(x scionserver.Change) M {
			title, _, _ := strings.Cut(strings.TrimSpace(x.Message), "\n")
			name, _, _ := strings.Cut(x.Author, " <")
			return M{"change_id": x.ID.String(), "changeset_id": x.Head.ID.String(), "commit_id": x.Head.SHA, "title": title, "message": x.Message, "author_name": name,
				"revisions": x.Revision, "files_count": len(x.Head.Delta), "created_at": httpx.Time(&x.Sent), "web_url": s.WebURL("%s/-/commit/%s", p.FullPath, x.Head.SHA)}
		}))
	})))
	s.Add("POST", "/projects/:id/scion/changes/:change_id/branch", tag, "Make the branch of a change, to open its merge request: it then follows the new revisions of the change", "", "ScionBranch", s.project(Develop, onScion(func(c *C, p *Project) error {
		branch, sha, err := s.Changesets.Review(c.R.Context(), p.Project, c.Param("change_id"))
		if errors.Is(err, gitx.ErrNotFound) {
			return httpx.NotFound("Change")
		}
		if err != nil {
			return err
		}
		old := s.Repo(p.Project).Ref(c.R.Context(), "refs/heads/"+branch)
		if old == "" {
			old = gitx.ZeroSHA
		}
		if old != sha {
			if err := s.updateRef(c, p, "refs/heads/"+branch, old, sha); err != nil {
				return err
			}
		}
		return c.Created(M{"branch": branch, "commit_id": sha})
	})))
	s.Add("POST", "/projects/:id/scion/token", tag, "A token for a scion client (SCION_TOKEN), with my rights on this project, valid for 12 hours", "", "ScionToken", s.project(ReadCode, onScion(func(c *C, p *Project) error {
		x := core.AuthOf(c)
		if x.User == nil {
			return httpx.Unauthorized()
		}
		w, err := s.Changesets.NewSession(c.R.Context(), x, p.FullPath)
		if err != nil {
			return scionErr(err)
		}
		return c.Created(M{"token": w.Token, "endpoint": s.Cfg.ScionURL, "principal": w.By.Name, "can_write": w.Write, "expires_at": httpx.Time(&w.Expires)})
	})))

	// The sign-in of the clients: the one of OAuth for devices.
	s.Add("POST", "/v1/scion/login/device/code", tag, "Start the sign-in of a scion client, to approve in the browser", "client_id string Client\nscope string Ignored", "ScionDevice", func(c *C) error {
		d, err := s.Changesets.NewDevice(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"device_code": d.Code, "user_code": d.UserCode, "verification_uri": s.WebURL("-/scion/device"), "expires_in": int(d.Expires.Seconds()), "interval": 5})
	})
	s.Add("POST", "/v1/scion/login/oauth/access_token", tag, "The result of the sign-in of a scion client", "client_id string Client\ndevice_code* string Code of the client\ngrant_type string Ignored", "object", func(c *C) error {
		code, err := need(c, "device_code")
		if err != nil {
			return err
		}
		token, problem, err := s.Changesets.PollDevice(c.R.Context(), code)
		switch {
		case err != nil:
			return err
		case problem != "": // GitHub answers 200 too
			return c.OK(M{"error": problem})
		}
		return c.OK(M{"access_token": token, "token_type": "bearer", "scope": ""})
	})
	s.Add("POST", "/v1/scion/device", tag, "Approve or refuse the sign-in of a scion client", "user_code* string Code shown by the client\nproject string Scion project the client works on (id or path), none to refuse", "", s.webSession(func(c *C, u *core.User) error {
		code, err := need(c, "user_code")
		if err != nil {
			return err
		}
		var on *core.Project
		if ref := c.P.Str("project"); ref != "" {
			p, err := s.load(c, ref)
			if err != nil {
				return err
			}
			if !p.Can(ReadCode) {
				return httpx.NotFound("Project")
			}
			if !p.Scion {
				return httpx.Invalid("This is a git project")
			}
			on = p.Project
		}
		ok, err := s.Changesets.AnswerDevice(c.R.Context(), u, code, on)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.NotFound("Code")
		}
		return c.NoContent()
	}))
}
