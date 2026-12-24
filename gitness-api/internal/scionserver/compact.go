package scionserver

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

const (
	// compactRows and compactBytes are when the last rows of a journal become a single pack: a new
	// instance then has less to read, and the database less to keep.
	compactRows  = 200
	compactBytes = 16 << 20
	// smallBase is the size under which the whole repository is packed again each time.
	smallBase = 32 << 20
)

// CompactAll packs the journals which are long, or which have waited for a day.
func (s *Store) CompactAll(ctx context.Context) error {
	type row struct {
		ProjectID int64
		Wiki      bool
	}
	l, err := core.Rows[row](ctx, s.Pool, `SELECT project_id, wiki FROM gitness_scion_journal GROUP BY project_id, wiki
		HAVING count(*) >= $1 OR coalesce(sum(size) FILTER (WHERE pack IS NULL), 0) >= $2 OR count(*) > 1 AND min(created_at) FILTER (WHERE NOT complete) < now() - interval '1 day'`, compactRows, compactBytes)
	if err != nil {
		return err
	}
	for _, x := range l {
		if err := s.Compact(ctx, x.ProjectID, x.Wiki); err != nil {
			slog.Error("the journal of a scion repository can't be packed", "project", x.ProjectID, "error", err)
		}
	}
	return nil
}

// Compact replaces the last rows of a journal by one, which does the same. The first one, with most
// of the repository, joins them once they weigh half of it. The changes go on meanwhile.
func (s *Store) Compact(ctx context.Context, project int64, wiki bool) (err error) {
	type size struct {
		Version int64
		Size    int64
	}
	sizes, err := core.Rows[size](ctx, s.Pool, `SELECT version, size FROM gitness_scion_journal WHERE project_id = $1 AND wiki = $2 ORDER BY version`, project, wiki)
	if err != nil || len(sizes) < 2 {
		return err
	}
	rest := int64(0)
	for _, x := range sizes[1:] {
		rest += x.Size
	}
	if first := sizes[0].Size; first >= smallBase && rest < first/2 {
		sizes = sizes[1:]
	}
	if len(sizes) < 2 {
		return nil
	}
	low, high := sizes[0].Version, sizes[len(sizes)-1].Version
	m := &shared{s: s, project: project, wiki: wiki, q: s.Pool}
	p, err := m.place(ctx)
	if err != nil {
		return err
	}
	l, err := m.entries(ctx, low-1, high, true)
	if err != nil {
		return err
	}
	if len(l) != len(sizes) {
		return errors.New("the journal has changed meanwhile")
	}
	dir, err := os.MkdirTemp("", gitx.CopyPrefix+"-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	git, err := gitx.Init(ctx, dir, "main")
	if err != nil {
		return err
	}
	store, err := m.storeOf(ctx, p.bucket, l)
	if err != nil {
		return err
	}
	old := []string{}
	for _, e := range l {
		if err := fetch(ctx, git, store, e); err != nil {
			return err
		}
		if e.pack != nil {
			old = append(old, *e.pack)
		}
	}
	shas, err := git.AllObjects(ctx)
	if err != nil {
		return err
	}
	var x parcel
	if len(shas) > 0 {
		pack, err := git.PackObjects(ctx, nil, shas)
		if err != nil {
			return err
		}
		sent, err := m.send(ctx, pack)
		if err != nil {
			return err
		}
		x = sent[0]
	}
	refs, complete := fold(l)
	if complete {
		for name, sha := range refs {
			if sha == nil {
				delete(refs, name)
			}
		}
	}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM gitness_scion_journal j USING gitness_scion_places p WHERE j.project_id = $1 AND j.wiki = $2 AND j.version BETWEEN $3 AND $4
			AND p.project_id = j.project_id AND p.wiki = j.wiki AND p.prefix = $5`, project, wiki, low, high, p.prefix)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != int64(len(l)) {
			return errors.New("the journal has changed meanwhile")
		}
		if err := s.insert(ctx, tx, project, wiki, high, complete, x, refs); err != nil || len(old) == 0 {
			return err
		}
		return s.clean(ctx, tx, cleaning{Bucket: p.bucket, Prefix: p.prefix, Packs: old}, keepOld)
	})
	if err != nil && x.pack != nil {
		err = errors.Join(err, s.clean(ctx, s.Pool, cleaning{Bucket: p.bucket, Prefix: p.prefix, Packs: []string{*x.pack}}, 0))
	}
	if err == nil {
		slog.Info("journal of a scion repository packed", "project", project, "wiki", wiki, "rows", len(l), "bytes", x.size)
	}
	return err
}
