package scionserver

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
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
	out := slices.DeleteFunc(slices.AppendSeq([]string{}, maps.Keys(branches)), scion.ValidRef) // never null in the API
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
	scion := c.Target == core.ScionRepository || c.Target == core.Importing
	before := s.progress(ctx, p.ID)
	time.Sleep(grace)
	switch c.Target {
	case core.ScionRepository, core.Importing:
		err = s.toScion(ctx, p, u, c.Target == core.Importing)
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
	// The network or the storage may come back. What is written stays, and the next try goes on from there.
	if n, most := core.Try(ctx); scion && !errors.As(Refusal(err), new(core.InputError)) && n < most && (n < 5 || s.progress(ctx, p.ID) > before) {
		return err
	}
	if scion { // what it had written
		if _, e := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_stores WHERE project_id = $1`, p.ID); e != nil {
			return errors.Join(err, e)
		}
	}
	why := "An unexpected error stopped the conversion. Nothing has changed."
	if c.Target == core.ScionStorage {
		why = "The object storage doesn't answer as expected: check its settings, then try again. Nothing is lost."
	}
	var known core.InputError
	if errors.As(Refusal(err), &known) {
		why = string(known)
	}
	if c.Target == core.Importing {
		why = "The repository is imported, but it stays a git one: " + why
	}
	slog.Error("conversion failed", "project", p.ID, "target", c.Target, "error", err)
	return s.Undo(ctx, c, why)
}

// progress grows with what a conversion to scion has written.
func (s *Store) progress(ctx context.Context, project int64) int64 {
	n, _ := core.One[int64](ctx, s.Pool, `SELECT (SELECT count(*) FROM gitness_scion_changesets WHERE project_id = $1) + (SELECT count(*) FROM gitness_scion_packs p JOIN gitness_scion_stores s ON s.id = p.store_id WHERE s.project_id = $1 AND p.used)`, project)
	return n
}

// Undo ends a conversion which failed: the git repository was never changed.
func (s *Store) Undo(ctx context.Context, c *core.Conversion, why string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE gitness_conversions SET status = 'failed', error = $2, finished_at = now() WHERE project_id = $1 AND status = 'running'`, c.ProjectID, why)
		if err != nil || tag.RowsAffected() == 0 || c.Target != core.ScionRepository && c.Target != core.Importing {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, c.ProjectID)
		return err
	})
}

const converted = `UPDATE gitness_conversions SET status = 'success', finished_at = now() WHERE project_id = $1 AND status = 'running'`

// keepGit is how long the git repository of a project stays on the disk once it's a scion one.
const keepGit = 7 * 24 * time.Hour

func (s *Store) toScion(ctx context.Context, p *core.Project, u *core.User, imported bool) error {
	repo, side := s.Repo(p), s.WikiRepo(p) // the ones of git: the project is a git one until the end
	bucket, err := s.wanted(ctx, p)
	if err != nil {
		return err
	}
	total, branch := 0, "main"
	if repo.Exists() {
		branch = repo.DefaultBranch(ctx)
		if !scion.ValidRef(branch) { // now rather than after the copy
			return badDefault(branch)
		}
		if !repo.IsEmpty(ctx) {
			if total, err = repo.CountCommits(ctx); err != nil {
				return err
			}
		}
	}
	// What is there stays: the objects and the changesets of a try which died, or the changesets of a version
	// where git had the files. They have the same commits.
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE gitness_conversions SET total = $2 WHERE project_id = $1`, p.ID, total); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_repositories (project_id) VALUES ($1) ON CONFLICT DO NOTHING`, p.ID)
		return err
	}); err != nil {
		return err
	}
	main, wiki, err := s.stores(ctx, p, bucket)
	if err != nil {
		return err
	}
	if err := errors.Join(s.loadGit(ctx, repo, main, "refs/"), s.loadGit(ctx, side, wiki, "refs/")); err != nil {
		return err
	}
	made, err := s.begin(ctx, p, u, branch, main, wiki)
	if err != nil {
		return err
	}
	if err := s.follow(ctx, made, u, repo); err != nil {
		return err
	}
	if err := s.findWaiting(ctx, made, repo); err != nil {
		return err
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, converted, p.ID); err != nil {
			return err
		}
		after := keepGit
		if imported { // nobody has used it
			after = 0
		}
		return s.Enqueue(ctx, tx, dropJob, core.Task{Project: p.ID}, core.Options{Delay: after})
	})
}

// findWaiting finds again the changes which are on no branch: git kept their commits. A fork knows the ones of
// its source too, and doesn't have them.
func (s *Store) findWaiting(ctx context.Context, p *core.Project, git gitx.Repo) error {
	kept, err := git.RefMap(ctx, "refs/keep-around/")
	if err != nil {
		return err
	}
	shas, err := core.Col[string](ctx, s.Pool, `SELECT git_sha FROM gitness_scion_changesets x WHERE project_id = $1
		AND EXISTS (SELECT 1 FROM gitness_scion_contents c WHERE c.store_id = $2 AND c.sha = decode(x.git_sha, 'hex'))`, p.ID, *p.ScionStore)
	if err != nil {
		return err
	}
	history := gitn.Repo{DB: s.contents(*p.ScionStore)}
	not, err := history.Tips(ctx, "refs/heads/", "refs/tags/")
	if err != nil {
		return err
	}
	if shas, err = history.Order(ctx, shas, not); err != nil {
		return err
	}
	commits, err := history.Commits(ctx, shas)
	if err != nil {
		return err
	}
	under := map[string]bool{}
	for _, c := range commits {
		for _, p := range c.Parents {
			under[p] = true
		}
	}
	shas = slices.DeleteFunc(shas, func(sha string) bool { return under[sha] || kept[sha] == "" })
	_, err = s.Pool.Exec(ctx, `INSERT INTO gitness_scion_waiting (project_id, sha) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`, p.ID, shas)
	return err
}

// follow checks that each branch is the one of git: a push may have ended after the lock.
func (s *Store) follow(ctx context.Context, p *core.Project, u *core.User, git gitx.Repo) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	type row struct{ Name, GitSha string }
	for range 5 {
		if !git.Exists() {
			return nil
		}
		branches, err := git.RefMap(ctx, "refs/heads/")
		if err != nil {
			return err
		}
		if len(branches) == 0 { // it only has its first changeset
			return nil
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
				if git.Native == nil {
					if err := r.git.FetchFrom(ctx, git, sha); err != nil {
						return err
					}
				}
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

// toGit writes a git repository with the same commits, and forgets the changesets. The changes which are on
// no branch get theirs, so that nothing is lost.
func (s *Store) toGit(ctx context.Context, p *core.Project) error {
	if !p.Scion {
		return errType
	}
	dirs := []string{s.GitDir(p, ".git"), s.GitDir(p, ".wiki.git")}
	for _, dir := range dirs { // the one from before the project was a scion one, or of a try which died
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		// Nobody adds a changeset nor moves a branch from here on.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_scion_repositories WHERE project_id = $1 FOR UPDATE`, p.ID); err != nil {
			return err
		}
		repo := s.Repo(p)
		git, err := repo.Export(ctx, dirs[0], "refs/")
		if err != nil {
			return err
		}
		if wiki := s.WikiRepo(p); wiki.Exists() {
			if _, err := wiki.Export(ctx, dirs[1], "refs/"); err != nil {
				return err
			}
		}
		waiting, err := s.Changes(ctx, p)
		if err != nil {
			return err
		}
		for _, w := range waiting {
			if err := git.FetchFrom(ctx, repo, w.Head.SHA); err != nil {
				return err
			}
			if err := git.UpdateRef(ctx, "refs/heads/"+ReviewBranch(w.ID), w.Head.SHA, ""); err != nil {
				return err
			}
		}
		if err := s.Forget(ctx, p); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, p.ID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, converted, p.ID)
		return err
	})
}
