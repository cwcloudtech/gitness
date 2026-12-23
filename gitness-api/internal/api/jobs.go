package api

import (
	"context"
	"encoding/json"
	"strconv"

	"gitness-api/internal/core"
)

// Jobs says how the background jobs are done. They are in the database: any instance does
// them, not only the one which had the request.
func (s *API) Jobs() {
	s.Handle("project_delete", func(ctx context.Context, _ core.Task, p *core.Project, _ *core.User) error {
		return s.DestroyProject(ctx, p)
	})
	s.Handle("group_delete", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return s.destroyGroup(ctx, t.ID)
	})
	s.Handle("webhook", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		h, err := core.Row[webhook](ctx, s.Pool, webhookSelect+`WHERE w.id = $1`, t.ID)
		if err != nil || h == nil {
			return err
		}
		_, _, _ = s.deliver(ctx, h, t.Action, t.Data)
		return nil
	})
	s.Handle("issue_created", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		var i Issuable
		if err := json.Unmarshal(t.Data, &i); err != nil {
			return err
		}
		s.Warn("references", s.crossReference(ctx, u, p, "#"+strconv.FormatInt(i.IID, 10), t.Text))
		s.issueHook(ctx, u, p, i.ID, "open", nil)
		return nil
	})
	s.Handle("issue_hook", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		s.issueHook(ctx, u, p, t.ID, t.Action, t.Changes)
		return nil
	})
	s.Handle("note", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		var i Issuable
		if err := json.Unmarshal(t.Data, &i); err != nil {
			return err
		}
		if t.Action == "create" {
			sign := "#"
			if i.Kind == mrKind {
				sign = "!"
			}
			s.Warn("references", s.crossReference(ctx, u, p, sign+strconv.FormatInt(i.IID, 10), t.Text))
		}
		s.noteHook(ctx, u, p, &i, t.ID, t.Action)
		return nil
	})
	s.Handle("merge_created", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		m, err := s.mergeByID(ctx, t.ID)
		if err != nil || m == nil {
			return err
		}
		s.Warn("references", s.crossReference(ctx, u, p, "!"+strconv.FormatInt(m.IID, 10), core.Deref(m.Description)))
		s.mergeHook(ctx, u, p, m.ID, "open", nil, nil)
		if s.OnMergeRequest != nil {
			s.OnMergeRequest(ctx, p, u, m.ID)
		}
		return nil
	})
	s.Handle("merge_hook", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		s.mergeHook(ctx, u, p, t.ID, t.Action, t.Changes, nil)
		return nil
	})
	s.Handle("merged", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		m, err := s.mergeByID(ctx, t.ID)
		if err != nil || m == nil {
			return err
		}
		s.mergeHook(ctx, u, p, m.ID, "merge", M{"state_id": M{"previous": 1, "current": 3}}, nil)
		if m.TargetBranch != s.Repo(p).DefaultBranch(ctx) {
			return nil
		}
		issues, err := s.closedBy(ctx, p, core.Deref(m.Description))
		if err != nil {
			return err
		}
		for _, i := range issues {
			if i.StateID == 1 {
				s.Warn("issue closed by a merge", s.setIssueState(ctx, u, p, i, 2, ""))
			}
		}
		return nil
	})
	s.Handle("release", func(ctx context.Context, t core.Task, p *core.Project, _ *core.User) error {
		var r release
		if err := json.Unmarshal(t.Data, &r); err != nil {
			return err
		}
		s.releaseHook(ctx, &Project{Project: p}, r, t.Action)
		return nil
	})
}
