package scionserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// grace leaves the pushes which were accepted just before the lock the time to finish.
const grace = 2 * time.Second

// Frozen are the branches whose name scion doesn't have: they stay in the git repository, where
// they can be read but not changed.
func (s *Store) Frozen(ctx context.Context, p *core.Project) ([]string, error) {
	branches, err := s.Repo(p).RefMap(ctx, "refs/heads/")
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(slices.Collect(maps.Keys(branches)), scion.ValidRef)
	slices.Sort(out)
	return out, nil
}

// Converted counts the commits which already have their changeset.
func (s *Store) Converted(ctx context.Context, project int64) (int64, error) {
	return core.One[int64](ctx, s.Pool, `SELECT count(*) FROM gitness_scion_changesets WHERE project_id = $1`, project)
}

// Convert changes the type of a repository, whose changes are locked meanwhile. When it fails,
// the project stays as it was. A second try begins again.
func (s *Store) Convert(ctx context.Context, c *core.Conversion, p *core.Project, u *core.User) error {
	var err error
	time.Sleep(grace)
	switch c.Target {
	case core.ScionRepository:
		err = s.toScion(ctx, p, u)
	case core.ScionStorage:
		err = s.relocate(ctx, p)
	default:
		err = s.toGit(ctx, p)
	}
	if err == nil {
		slog.Info("repository converted", "project", p.ID, "target", c.Target)
		return nil
	}
	if ctx.Err() != nil {
		return err // the lock was lost: another instance goes on
	}
	why := "An unexpected error stopped the conversion. Nothing has changed."
	if c.Target == core.ScionStorage {
		why = "The object storage doesn't answer as expected: check its settings, then try again. Nothing is lost."
	}
	var known core.InputError
	if errors.As(Refusal(err), &known) {
		why = string(known)
	}
	slog.Error("conversion failed", "project", p.ID, "target", c.Target, "error", err)
	return s.Undo(ctx, c, why)
}

// Undo ends a conversion which failed: the git repository was never changed.
func (s *Store) Undo(ctx context.Context, c *core.Conversion, why string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE gitness_conversions SET status = 'failed', error = $2, finished_at = now() WHERE project_id = $1 AND status = 'running'`, c.ProjectID, why)
		if err != nil || tag.RowsAffected() == 0 || c.Target != core.ScionRepository {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, c.ProjectID)
		return err
	})
}

const converted = `UPDATE gitness_conversions SET status = 'success', finished_at = now() WHERE project_id = $1 AND status = 'running'`

func (s *Store) toScion(ctx context.Context, project *core.Project, u *core.User) error {
	copied := *project
	copied.ScionSince, copied.ScionBucket = nil, nil // the ones of a try which died: it begins again
	p := &copied
	repo := s.Repo(p)
	if !repo.Exists() {
		if _, err := gitx.Init(ctx, repo.Dir, "main"); err != nil {
			return err
		}
	}
	out, err := repo.Git(ctx, "rev-list", "--count", "--branches")
	if err != nil {
		return err
	}
	total, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	// What a try which died has left goes first.
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE gitness_conversions SET total = $2 WHERE project_id = $1`, p.ID, total); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, p.ID); err != nil {
			return err
		}
		return core.SetScion(ctx, tx, p.ID)
	}); err != nil {
		return err
	}
	if err := s.Create(ctx, p, u, repo.DefaultBranch(ctx)); err != nil {
		return err
	}
	if err := s.follow(ctx, p, u); err != nil {
		return err
	}
	if want, err := s.StorageOf(ctx, p.ID, p.TraversalIDs); err != nil {
		return err
	} else if want != nil && want.BucketID != nil {
		if err := s.attach(ctx, p, *want.BucketID); err != nil {
			slog.Error("a converted repository can't go to its object storage", "project", p.ID, "error", err)
			return core.InputError("The object storage of the scion repositories doesn't answer: check its settings. Nothing has changed.")
		}
	}
	_, err = s.Pool.Exec(ctx, converted, p.ID)
	return err
}

// follow checks that each branch is the one of git: a push may have ended after the lock.
func (s *Store) follow(ctx context.Context, p *core.Project, u *core.User) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	type row struct{ Name, GitSha string }
	for range 5 {
		branches, err := r.git.RefMap(ctx, "refs/heads/")
		if err != nil {
			return err
		}
		maps.DeleteFunc(branches, func(name, _ string) bool { return !scion.ValidRef(name) })
		rows, err := core.Rows[row](ctx, s.Pool, `SELECT f.name, c.git_sha FROM gitness_scion_refs f JOIN gitness_scion_changesets c ON c.project_id = f.project_id AND c.id = f.target WHERE f.project_id = $1`, p.ID)
		if err != nil {
			return err
		}
		moved := maps.Clone(branches)
		for _, x := range rows {
			if branches[x.Name] == x.GitSha {
				delete(moved, x.Name)
			} else if branches[x.Name] == "" {
				moved[x.Name] = "" // deleted
			}
		}
		if len(moved) == 0 {
			return nil
		}
		for name, sha := range moved {
			target := scion.ID{}
			if sha != "" {
				set, err := r.Adopt(ctx, sha)
				if err != nil {
					return err
				}
				target = set.ID
			}
			if _, _, err := r.move(ctx, name, func(context.Context, *Ref) (scion.ID, []Landed, error) { return target, nil, nil }); err != nil {
				return err
			}
		}
	}
	return core.InputError("The branches go on changing: try again.")
}

// toGit forgets the changesets: their commits are already in the git repository. The changes
// which are on no branch get theirs, so that nothing is lost.
func (s *Store) toGit(ctx context.Context, p *core.Project) (err error) {
	if p.ScionBucket != nil { // git needs the disk
		if err := s.detach(ctx, p); err != nil {
			return err
		}
		if p, err = s.ProjectByID(ctx, p.ID); err != nil || p == nil {
			return err
		}
	}
	repo := s.Repo(p)
	var made []string
	defer func() {
		if err != nil {
			for _, ref := range made {
				err = errors.Join(err, repo.DeleteRef(context.WithoutCancel(ctx), ref))
			}
		}
	}()
	return s.Tx(ctx, func(tx pgx.Tx) error {
		// Nobody adds a changeset nor moves a branch from here on.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_scion_repositories WHERE project_id = $1 FOR UPDATE`, p.ID); err != nil {
			return err
		}
		for {
			waiting, err := s.Changes(ctx, p)
			if err != nil {
				return err
			}
			if len(waiting) == 0 {
				break
			}
			for _, w := range waiting {
				ref := "refs/heads/" + ReviewBranch(w.ID)
				if slices.Contains(made, ref) {
					return fmt.Errorf("the change %s has no branch after its creation", w.ID)
				}
				if repo.Ref(ctx, ref) == "" {
					made = append(made, ref)
				}
				if err := repo.UpdateRef(ctx, ref, w.Head.SHA, ""); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, p.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, converted, p.ID)
		return err
	})
}
