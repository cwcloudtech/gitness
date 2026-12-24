package scionserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// Refusal turns what the protocol refuses into what the interface shows.
func Refusal(err error) error {
	var known core.InputError
	if errors.As(err, &known) {
		return core.InputError(err.Error())
	}
	var e *scion.Error
	if !errors.As(err, &e) || e.Code == scion.Integrity || e.Code == scion.Unavailable {
		return err
	}
	return core.InputError(e.Message)
}

// Create makes the repository of a new project. A fork keeps the changesets of its origin.
func (s *Store) Create(ctx context.Context, p *core.Project, u *core.User, defaultBranch string) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	branches, err := r.git.RefMap(ctx, "refs/heads/")
	if err != nil {
		return err
	}
	if len(branches) == 0 {
		root, err := r.first(ctx)
		if err != nil {
			return err
		}
		_, _, err = r.CreateRef(ctx, defaultBranch, root.ID)
		return Refusal(err)
	}
	if p.ForkedFromID != nil {
		if err := r.copyHistory(ctx, *p.ForkedFromID); err != nil {
			return err
		}
	}
	if head := r.git.DefaultBranch(ctx); !scion.ValidRef(head) {
		return core.InputError(fmt.Sprintf("the default branch %q can't be the one of a scion project: only lowercase letters, digits, '.', '_', '-' and '/'", head))
	}
	for name, sha := range branches {
		if !scion.ValidRef(name) {
			continue // it stays in the git repository, which can still be read
		}
		set, err := r.Adopt(ctx, sha)
		if err != nil {
			return Refusal(err)
		}
		if _, _, err := r.CreateRef(ctx, name, set.ID); err != nil {
			return Refusal(err)
		}
	}
	return nil
}

// first is the changeset every new repository starts from: the same everywhere.
func (r *Repo) first(ctx context.Context) (*Set, error) {
	m := &scion.Meta{Author: []byte("scion <scion@localhost>"), Creator: []byte("service:scion"), Message: []byte("root")}
	return r.save(ctx, scion.Changeset{Root: scion.EmptyTree, Change: scion.RootChange()}, m, "", nil)
}

// copyHistory takes the changesets of another project whose commits are in this repository.
func (r *Repo) copyHistory(ctx context.Context, origin int64) error {
	out, err := r.git.Git(ctx, "rev-list", "--objects", "--no-object-names", "--branches")
	if err != nil {
		return err
	}
	shas := strings.Fields(out)
	return r.s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_scion_objects (project_id, id, git_sha, size, data) SELECT $1, id, git_sha, size, data FROM gitness_scion_objects
			WHERE project_id = $2 AND (git_sha = ANY($3) OR get_byte(id, 1) = $4) ON CONFLICT DO NOTHING`, r.p.ID, origin, shas, int(scion.MetaKind)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_changesets (project_id, id, git_sha, change_id, generation, encoded, user_id, created_at)
			SELECT $1, id, git_sha, change_id, generation, encoded, user_id, created_at FROM gitness_scion_changesets WHERE project_id = $2 AND git_sha = ANY($3)
			ON CONFLICT DO NOTHING`, r.p.ID, origin, shas)
		return err
	})
}

type landedKey struct{}

// Move changes a branch from the interface, the API or a merge. Its commit gets its changeset.
func (s *Store) Move(ctx context.Context, p *core.Project, u *core.User, c core.RefChange) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	target := scion.ID{}
	if c.New = strings.TrimSpace(c.New); strings.Trim(c.New, "0") != "" {
		set, err := r.Adopt(ctx, c.New)
		if err != nil {
			return Refusal(err)
		}
		target = set.ID
	}
	_, _, err := r.move(ctx, c.Name(), func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
		old := gitx.ZeroSHA
		if cur != nil {
			set, err := r.Set(ctx, cur.Target)
			if err != nil {
				return target, nil, err
			}
			old = set.SHA
		}
		if c.Old != "" && c.Old != old {
			return target, nil, core.InputError("the branch " + c.Name() + " has just changed: try again")
		}
		landed, _ := ctx.Value(landedKey{}).([]Landed)
		return target, landed, nil
	})
	return Refusal(err)
}

func newChange() (c scion.ChangeID) {
	_, _ = rand.Read(c[:])
	return c
}
