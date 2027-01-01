package api

import (
	"context"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scion"
)

// conversion is what the settings show before, during and after a change of the type of a repository.
func (s *API) conversion(ctx context.Context, p *core.Project) (M, error) {
	c, err := s.Conversion(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	target := core.ScionRepository
	if p.Scion {
		target = core.GitRepository
	}
	m := M{"repository_type": p.RepositoryType(), "target": target, "status": "none", "error": nil, "total": 0, "done": 0, "started_at": nil, "finished_at": nil,
		"blocked": nil, "read_only_branches": []string{}, "waiting_changes": 0}
	if c != nil && c.Target == core.ScionStorage { // a move, which has its own route, and the same lock
		if c.Status == "running" {
			m["blocked"] = "The repository is moving to another storage"
		}
		c = nil
	}
	if c != nil && c.Target == core.Importing {
		if c.Status == "running" {
			m["blocked"] = string(core.ErrImporting)
		}
		c = nil
	}
	if c != nil {
		done, err := s.Changesets.Converted(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		merge(m, M{"status": c.Status, "error": c.Error, "total": c.Total, "done": min(done, c.Total), "started_at": httpx.Time(&c.StartedAt), "finished_at": httpx.Time(c.FinishedAt)})
		if c.Status == "running" {
			m["target"] = c.Target
			return m, nil
		}
	}
	if p.Scion {
		l, err := s.Changesets.Changes(ctx, p)
		m["waiting_changes"] = len(l)
		return m, err
	}
	repo := s.Repo(p)
	if !repo.Exists() {
		return m, nil
	}
	if head := repo.DefaultBranch(ctx); !scion.ValidRef(head) {
		m["blocked"] = "The default branch, " + head + ", can't be the one of a scion project: a branch has lowercase letters, digits, '.', '_', '-' and '/' only"
	}
	m["read_only_branches"], err = s.Changesets.Frozen(ctx, p)
	return m, err
}

// ConversionRoutes adds the change of the type of a repository.
func (s *API) ConversionRoutes() {
	const tag = "Projects"
	s.Add("GET", "/projects/:id/conversion", tag, "The last conversion of the repository between git and scion, and what the next one would do", "", "Conversion", s.project(Own, func(c *C, p *Project) error {
		m, err := s.conversion(c.R.Context(), p.Project)
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("POST", "/projects/:id/conversion", tag, "Convert the repository from git to scion, or back, in the background. Nobody can change its branches nor its tags until the end", "repository_type* git|scion The new type", "Conversion", s.project(Own, func(c *C, p *Project) error {
		ctx := c.R.Context()
		target := c.P.Str("repository_type")
		if target != core.GitRepository && target != core.ScionRepository {
			return httpx.Invalid("repository_type: git or scion")
		}
		if p.Archived {
			return httpx.Invalid("The project is archived: it's read-only")
		}
		m, err := s.conversion(ctx, p.Project)
		if err != nil {
			return err
		}
		if m["status"] == "running" {
			return httpx.Conflict("The repository is already being converted")
		}
		if target == p.RepositoryType() {
			return httpx.Invalid("The repository already has this type")
		}
		if why, ok := m["blocked"].(string); ok {
			return httpx.Invalid(why)
		}
		started, err := s.Convert(ctx, p.Project, p.User, target)
		if err != nil {
			return err
		}
		if !started {
			return httpx.Conflict("The repository is already being converted")
		}
		if m, err = s.conversion(ctx, p.Project); err != nil {
			return err
		}
		return c.JSON(202, m)
	}))
}
