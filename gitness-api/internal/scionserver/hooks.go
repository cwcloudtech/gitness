package scionserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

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

// Create implements core.ScionStore.
func (s *Store) Create(ctx context.Context, p *core.Project, u *core.User, defaultBranch string, from *gitx.Repo) (*core.Project, error) {
	bucket, err := s.wanted(ctx, p)
	if err != nil {
		return nil, err
	}
	main, wiki, err := s.newStores(ctx, p, bucket)
	if err != nil {
		return nil, err
	}
	if from != nil {
		if source, ok := from.Native.(*contents); ok {
			err = main.loadStore(ctx, source)
		} else {
			err = s.loadGit(ctx, *from, main, "refs/heads/", "refs/tags/")
		}
		if err != nil {
			return nil, err
		}
	}
	return s.begin(ctx, p, u, defaultBranch, main, wiki)
}

// begin gives their changesets to the branches of a repository which has just been filled.
func (s *Store) begin(ctx context.Context, project *core.Project, u *core.User, defaultBranch string, main, wiki *contents) (*core.Project, error) {
	copied := *project
	p := &copied
	p.Scion, p.ScionStore, p.ScionWiki = true, &main.store, &wiki.store
	since, err := core.One[time.Time](ctx, s.Pool, `SELECT created_at FROM gitness_scion_repositories WHERE project_id = $1`, p.ID)
	if err != nil {
		return nil, err
	}
	p.ScionSince = &since
	r := s.Open(p, ByUser(u))
	defer r.Close()
	branches, err := r.git.RefMap(ctx, "refs/heads/")
	if err != nil {
		return nil, err
	}
	if len(branches) == 0 {
		if err := r.git.SetDefaultBranch(ctx, defaultBranch); err != nil {
			return nil, err
		}
		root, err := r.first(ctx)
		if err != nil {
			return nil, err
		}
		_, _, err = r.CreateRef(ctx, defaultBranch, root.ID)
		return p, Refusal(err)
	}
	s.analyze(ctx, main.store, "contents") // the changesets read them
	if p.ForkedFromID != nil {
		if err := r.copyHistory(ctx, *p.ForkedFromID); err != nil {
			return nil, err
		}
	}
	if head := r.git.DefaultBranch(ctx); !scion.ValidRef(head) {
		return nil, badDefault(head)
	}
	if err := s.follow(ctx, p, u, r.git); err != nil {
		return nil, Refusal(err)
	}
	s.analyze(ctx, main.store, "changesets", "objects")
	return p, nil
}

// analyze tells PostgreSQL about a large repository which was just written. It would do it by itself, but minutes
// later: until then, a list of commits may take more than one.
func (s *Store) analyze(ctx context.Context, store int64, tables ...string) {
	large, err := core.One[bool](ctx, s.Pool, `SELECT count(*) = 10000 FROM (SELECT 1 FROM gitness_scion_contents WHERE store_id = $1 LIMIT 10000) x`, store)
	for _, table := range tables {
		if err == nil && large {
			_, err = s.Pool.Exec(ctx, `ANALYZE gitness_scion_`+table)
		}
	}
	if err != nil {
		slog.Warn("the tables of scion aren't analyzed", "error", err)
	}
}

func badDefault(head string) error {
	return core.InputError(fmt.Sprintf("the default branch %q can't be the one of a scion project: only lowercase letters, digits, '.', '_', '-' and '/'", head))
}

// first is the changeset every new repository starts from: the same everywhere.
func (r *Repo) first(ctx context.Context) (*Set, error) {
	m := &scion.Meta{Author: []byte("scion <scion@localhost>"), Creator: []byte("service:scion"), Message: []byte("root")}
	return r.save(ctx, scion.Changeset{Root: scion.EmptyTree, Change: scion.RootChange()}, m, "", nil)
}

// copyHistory takes the changesets of another project whose commits are in this repository.
func (r *Repo) copyHistory(ctx context.Context, origin int64) error {
	return r.s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_scion_objects (project_id, id, git_sha, size, data) SELECT $1, o.id, o.git_sha, o.size, o.data FROM gitness_scion_objects o
			WHERE o.project_id = $2 AND (get_byte(o.id, 1) = $4 OR EXISTS (SELECT 1 FROM gitness_scion_contents c WHERE c.store_id = $3 AND c.sha = decode(o.git_sha, 'hex'))) ON CONFLICT DO NOTHING`, r.p.ID, origin, *r.p.ScionStore, int(scion.MetaKind)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_changesets (project_id, id, git_sha, change_id, generation, encoded, user_id, created_at)
			SELECT $1, id, git_sha, change_id, generation, encoded, user_id, created_at FROM gitness_scion_changesets x WHERE project_id = $2
			AND EXISTS (SELECT 1 FROM gitness_scion_contents c WHERE c.store_id = $3 AND c.sha = decode(x.git_sha, 'hex')) ON CONFLICT DO NOTHING`, r.p.ID, origin, *r.p.ScionStore)
		return err
	})
}

type landedKey struct{}

// Move changes a branch from the interface, the API or a merge. Its commit gets its changeset.
func (s *Store) Move(ctx context.Context, p *core.Project, u *core.User, c core.RefChange) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	target, err := r.targetOf(ctx, c)
	if err != nil {
		return Refusal(err)
	}
	_, _, err = r.move(ctx, c.Name(), r.from(c, target))
	return Refusal(err)
}

// MoveRefs implements core.ScionStore: all the branches and the tags move, or none.
func (s *Store) MoveRefs(ctx context.Context, p *core.Project, u *core.User, list []core.RefChange) error {
	r := s.Open(p, ByUser(u))
	defer r.Close()
	list = slices.SortedFunc(slices.Values(list), func(a, b core.RefChange) int { return strings.Compare(a.Ref, b.Ref) })
	targets := make([]scion.ID, len(list))
	for i, c := range list {
		if !c.IsBranch() {
			continue
		}
		if !scion.ValidRef(c.Name()) {
			return errBranch
		}
		var err error
		if targets[i], err = r.targetOf(ctx, c); err != nil {
			return Refusal(err)
		}
	}
	return Refusal(r.within(ctx, func(tx pgx.Tx, in *contents) error {
		for i, c := range list {
			var err error
			if c.IsBranch() {
				_, _, err = r.moveIn(ctx, tx, in, c.Name(), r.from(c, targets[i]))
			} else {
				git := r.git
				git.Native = in
				err = git.UpdateRefs(ctx, gitx.RefUpdate{Ref: c.Ref, New: c.New, Old: c.Old})
			}
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

// targetOf is the changeset of the new commit of a branch, zero when it's deleted.
func (r *Repo) targetOf(ctx context.Context, c core.RefChange) (scion.ID, error) {
	if strings.Trim(strings.TrimSpace(c.New), "0") == "" {
		return scion.ID{}, nil
	}
	set, err := r.Adopt(ctx, strings.TrimSpace(c.New))
	if err != nil {
		return scion.ID{}, err
	}
	return set.ID, nil
}

// from moves a branch to a changeset, if it's still where the change begins.
func (r *Repo) from(c core.RefChange, target scion.ID) func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
	return func(ctx context.Context, cur *Ref) (scion.ID, []Landed, error) {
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
	}
}

func newChange() (c scion.ChangeID) {
	_, _ = rand.Read(c[:])
	return c
}
