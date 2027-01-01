package scionserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

const (
	cleanJob = "scion_clean"
	dropJob  = "scion_drop_git"
	// keepOld leaves the packs which moved to the calls which are reading them.
	keepOld = time.Hour
	// keepLost is after how long a pack nobody uses is deleted.
	keepLost = 24 * time.Hour
	// packFrom is when the objects of the database go to a pack, packUpTo what a pack takes.
	packFrom = 8 << 20
	packUpTo = 64 << 20
	// The search of the deltas, as git does it by default.
	deltaWindow = 10
	deltaDepth  = 50
	deltaMax    = 8 << 20
	// copySize is what a pack takes at most of a git repository which is copied.
	copySize = 256 << 20
)

// copyObjects is the most objects such a pack has. The tests have less.
var copyObjects = 200_000

// stores are the repository of a project and the one of its wiki, for a conversion. The ones of a try which died
// have a part of the objects already.
func (s *Store) stores(ctx context.Context, p *core.Project, bucket *int64) (main, wiki *contents, err error) {
	l, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM gitness_scion_stores WHERE project_id = $1 AND bucket_id IS NOT DISTINCT FROM $2 ORDER BY wiki`, p.ID, bucket)
	if err != nil {
		return nil, nil, err
	}
	if len(l) != 2 {
		return s.newStores(ctx, p, bucket)
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM gitness_scion_names WHERE store_id = ANY($1)`, l)
	return s.contents(l[0]), s.contents(l[1]), err
}

// newStores adds the empty repository of a project and the one of its wiki.
func (s *Store) newStores(ctx context.Context, p *core.Project, bucket *int64) (main, wiki *contents, err error) {
	var ids [2]int64
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_scion_stores WHERE project_id = $1`, p.ID); err != nil { // of a try which failed
			return err
		}
		for i := range ids {
			prefix := fmt.Sprintf("%d-%s", p.ID, strings.ToLower(rand.Text()[:16]))
			if err := tx.QueryRow(ctx, `INSERT INTO gitness_scion_stores (project_id, wiki, bucket_id, prefix) VALUES ($1, $2, $3, $4) RETURNING id`, p.ID, i == 1, bucket, prefix).Scan(&ids[i]); err != nil {
				return err
			}
			if err := s.contents(ids[i]).within(tx).Write(ctx, []gitn.Object{gitn.New(gitn.Tree, nil)}); err != nil {
				return err
			}
			// What is sent goes away if this never ends.
			if err := s.clean(ctx, tx, cleaning{Bucket: bucket, Prefix: prefix}, keepLost); err != nil {
				return err
			}
		}
		return nil
	})
	return s.contents(ids[0]), s.contents(ids[1]), err
}

// wanted is the bucket the settings give to a project. nil: the disk. It must answer.
func (s *Store) wanted(ctx context.Context, p *core.Project) (*int64, error) {
	want, err := s.StorageOf(ctx, p.ID, p.TraversalIDs)
	if err != nil || want == nil || want.BucketID == nil {
		return nil, err
	}
	if err := s.CheckBucket(ctx, want.Bucket); err != nil {
		slog.Error("the object storage of a scion repository doesn't answer", "project", p.ID, "error", err)
		return nil, core.InputError("The object storage of the scion repositories doesn't answer: check its settings")
	}
	return want.BucketID, nil
}

// loadGit copies a git repository of the disk: all its objects, then the references of some prefixes.
func (s *Store) loadGit(ctx context.Context, git gitx.Repo, to *contents, prefixes ...string) error {
	if !git.Exists() {
		return nil
	}
	moves := []gitn.Update{{Ref: "HEAD", New: "ref: refs/heads/" + git.DefaultBranch(ctx)}}
	for _, prefix := range prefixes { // before the objects: they can only be more
		refs, err := git.RefMap(ctx, prefix)
		if err != nil {
			return err
		}
		for name, sha := range refs {
			// They only protected commits from the cleaning of git.
			if name = prefix + name; !strings.HasPrefix(name, "refs/keep-around/") && !strings.HasPrefix(name, "refs/tmp/") {
				moves = append(moves, gitn.Update{Ref: name, New: sha})
			}
		}
	}
	if err := to.copyObjects(ctx, git, moves[1:]); err != nil {
		return err
	}
	// Each reference must have its object.
	var shas []string
	for _, u := range moves[1:] {
		shas = append(shas, u.New)
	}
	there, err := to.Sizes(ctx, shas)
	if err != nil {
		return err
	}
	for _, u := range moves[1:] {
		if _, ok := there[u.New]; !ok {
			return fmt.Errorf("the object %s of %s is missing", u.New, u.Ref)
		}
	}
	return to.setNames(ctx, moves)
}

// copyObjects takes all the objects of a git repository, in packs of a limited size: neither the memory nor the
// temporary files grow with the repository. What is already there, from a try which died, isn't sent again.
func (c *contents) copyObjects(ctx context.Context, git gitx.Repo, refs []gitn.Update) error {
	list, err := os.CreateTemp("", "gitness-objects-*")
	if err != nil {
		return err
	}
	defer func() { _ = list.Close(); _ = os.Remove(list.Name()) }()
	// An id on each line, and an empty one between two packs.
	w := bufio.NewWriter(list)
	var big []string
	n, size := 0, int64(0)
	if err := git.Objects(ctx, func(o gitx.Object) error {
		if o.Kind == gitn.Blob && o.Size > scion.MaxBlob {
			big = append(big, o.SHA)
		}
		if n++; n > copyObjects || n > 1 && size+o.Disk > copySize {
			_ = w.WriteByte('\n')
			n, size = 1, 0
		}
		size += o.Disk
		_, err := w.WriteString(o.SHA + "\n")
		return err
	}); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := refuseBig(ctx, git, big, refs); err != nil { // now rather than after hours
		return err
	}
	if _, err := list.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var part []string
	send := func() error {
		there, err := c.Sizes(ctx, part)
		if err != nil {
			return err
		}
		part = slices.DeleteFunc(part, func(sha string) bool { _, ok := there[sha]; return ok })
		if len(part) == 0 {
			return nil
		}
		file, err := git.PackOnly(ctx, part)
		part = part[:0]
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(file) }()
		_, err = c.Ingest(ctx, file)
		return err
	}
	lines := bufio.NewScanner(list)
	for lines.Scan() {
		if sha := lines.Text(); sha != "" {
			part = append(part, sha)
		} else if err := send(); err != nil {
			return err
		}
	}
	return errors.Join(lines.Err(), send())
}

// refuseBig names a file which scion can't have, when a branch which will be converted has one.
func refuseBig(ctx context.Context, git gitx.Repo, big []string, refs []gitn.Update) error {
	var branches []string
	for _, u := range refs {
		if name, ok := strings.CutPrefix(u.Ref, "refs/heads/"); ok && scion.ValidRef(name) {
			branches = append(branches, u.New)
		}
	}
	if len(branches) == 0 {
		return nil
	}
	for _, sha := range big {
		if path, err := git.PathOf(ctx, sha, branches...); err != nil {
			return err
		} else if path != "" {
			return tooBig(path)
		}
	}
	return nil
}

func tooBig(path string) error {
	return core.InputError(fmt.Sprintf("the file %s is over %d MiB, the limit of a scion repository", path, scion.MaxBlob>>20))
}

// setNames gives their first references to a repository.
func (c *contents) setNames(ctx context.Context, list []gitn.Update) error {
	var names, targets []string
	for _, u := range list {
		names, targets = append(names, u.Ref), append(targets, u.New)
	}
	_, err := c.q.Exec(ctx, `INSERT INTO gitness_scion_names (store_id, name, target) SELECT $1, * FROM unnest($2::text[], $3::text[]) ON CONFLICT (store_id, name) DO UPDATE SET target = excluded.target`, c.store, names, targets)
	return err
}

type packRow struct {
	ID, Size int64
	Name     string
}

func (c *contents) packRows(ctx context.Context) ([]packRow, error) {
	return core.Rows[packRow](ctx, c.q, `SELECT id, size, name FROM gitness_scion_packs WHERE store_id = $1 AND used ORDER BY id`, c.store)
}

// carry copies a pack to another place, under a name.
func carry(ctx context.Context, from files.Store, name string, to files.Store, as string) error {
	in, err := from.Open(ctx, name)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp("", "gitness-pack-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	n, err := io.Copy(f, in)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n != in.Size() {
		return fmt.Errorf("the pack %s was cut", name)
	}
	return to.Put(ctx, as, f.Name())
}

// follow calls carry for the packs of a repository until it has them all, then end in a transaction where no
// new one can come.
func (c *contents) follow(ctx context.Context, carry func(packRow) error, end func(tx pgx.Tx) error) error {
	done := map[int64]bool{}
	for {
		l, err := c.packRows(ctx)
		if err != nil {
			return err
		}
		for _, x := range l {
			if !done[x.ID] {
				if err := carry(x); err != nil {
					return err
				}
				done[x.ID] = true
			}
		}
		late := false
		err = c.s.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_scion_stores WHERE id = $1 FOR UPDATE`, c.store); err != nil {
				return err
			}
			l, err := c.within(tx).packRows(ctx)
			if err != nil {
				return err
			}
			if late = slices.ContainsFunc(l, func(x packRow) bool { return !done[x.ID] }); late {
				return nil
			}
			return end(tx)
		})
		if err != nil || !late {
			return err
		}
	}
}

// loadStore copies another repository of the database, with its branches and its tags.
func (c *contents) loadStore(ctx context.Context, from *contents) error {
	source, err := from.place(ctx)
	if err != nil {
		return err
	}
	place, err := c.place(ctx)
	if err != nil {
		return err
	}
	prefix, err := core.One[string](ctx, c.q, `SELECT prefix FROM gitness_scion_stores WHERE id = $1`, c.store)
	if err != nil {
		return err
	}
	var old, now []int64
	return from.follow(ctx, func(x packRow) error {
		name := prefix + "/" + strings.ToLower(rand.Text()) + ".pack"
		id, err := core.One[int64](ctx, c.s.Pool, `INSERT INTO gitness_scion_packs (store_id, name, size) VALUES ($1, $2, $3) RETURNING id`, c.store, name, x.Size)
		if err != nil {
			return err
		}
		old, now = append(old, x.ID), append(now, id)
		return carry(ctx, source, x.Name, place, name)
	}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_scion_contents (store_id, sha, kind, size, parents, data, pack_id, position, length, base)
			SELECT $1, x.sha, x.kind, x.size, x.parents, x.data, m.now, x.position, x.length, x.base FROM gitness_scion_contents x LEFT JOIN unnest($3::bigint[], $4::bigint[]) m (old, now) ON m.old = x.pack_id
			WHERE x.store_id = $2 ON CONFLICT DO NOTHING`, c.store, from.store, old, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE gitness_scion_packs SET used = true WHERE id = ANY($1)`, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_names (store_id, name, target) SELECT $1, name, target FROM gitness_scion_names
			WHERE store_id = $2 AND (name = 'HEAD' OR name LIKE 'refs/heads/%' OR name LIKE 'refs/tags/%') ON CONFLICT DO NOTHING`, c.store, from.store)
		return err
	})
}

// moveTo changes the place of the packs of a repository. The changes go on meanwhile.
func (c *contents) moveTo(ctx context.Context, bucket *int64) error {
	type row struct {
		BucketID *int64
		Prefix   string
	}
	old, err := core.Row[row](ctx, c.q, `SELECT bucket_id, prefix FROM gitness_scion_stores WHERE id = $1`, c.store)
	if err != nil || old == nil || same(old.BucketID, bucket) {
		return err
	}
	source, err := c.s.packs(ctx, c.q, old.BucketID)
	if err != nil {
		return err
	}
	place, err := c.s.packs(ctx, c.q, bucket)
	if err != nil {
		return err
	}
	there, err := c.s.samePlace(ctx, old.BucketID, bucket, old.Prefix)
	if err != nil { // a bucket which is gone may be left when it had nothing: the copy says it otherwise
		slog.Warn("the former object storage of a scion repository doesn't answer", "store", c.store, "error", err)
	}
	return c.follow(ctx, func(x packRow) error {
		if there {
			return nil
		}
		return carry(ctx, source, x.Name, place, x.Name)
	}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE gitness_scion_stores SET bucket_id = $2 WHERE id = $1`, c.store, bucket); err != nil || there {
			return err
		}
		return c.s.clean(ctx, tx, cleaning{Bucket: old.BucketID, Prefix: old.Prefix}, keepOld)
	})
}

// relocate moves the packs of a repository where its settings want them.
func (s *Store) relocate(ctx context.Context, p *core.Project) error {
	bucket, err := s.wanted(ctx, p)
	if err != nil {
		return err
	}
	if err := s.moveStores(ctx, p, bucket); err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, converted, p.ID)
	return err
}

func (s *Store) moveStores(ctx context.Context, p *core.Project, bucket *int64) error {
	for _, id := range []*int64{p.ScionStore, p.ScionWiki} {
		if id != nil {
			if err := s.contents(*id).moveTo(ctx, bucket); err != nil {
				return err
			}
		}
	}
	return nil
}

// Settled is whether a repository and its wiki are both in a bucket, or on the disk without any.
func (s *Store) Settled(ctx context.Context, project int64, bucket *int64) (bool, error) {
	return core.One[bool](ctx, s.Pool, `SELECT NOT EXISTS (SELECT 1 FROM gitness_scion_stores WHERE project_id = $1 AND bucket_id IS DISTINCT FROM $2)`, project, bucket)
}

// Usage is what a repository takes, with its wiki: its packs, and what waits for the next one in the database.
type Usage struct {
	BucketID         *int64
	Packs, PackBytes int64
	Rows, RowsBytes  int64
}

// UsageOf is where a project is now. nil: it isn't there yet.
func (s *Store) UsageOf(ctx context.Context, project int64) (*Usage, error) {
	return core.Row[Usage](ctx, s.Pool, `SELECT max(bucket_id) AS bucket_id, sum(packs)::bigint AS packs, sum(pack_bytes)::bigint AS pack_bytes, sum(rows)::bigint AS rows, sum(rows_bytes)::bigint AS rows_bytes FROM (
		SELECT s.bucket_id, (SELECT count(*) FROM gitness_scion_packs k WHERE k.store_id = s.id AND k.used) packs, (SELECT coalesce(sum(size), 0) FROM gitness_scion_packs k WHERE k.store_id = s.id AND k.used) pack_bytes,
		x.rows, x.rows_bytes FROM gitness_scion_stores s CROSS JOIN LATERAL (SELECT count(*) AS rows, coalesce(sum(length(data)), 0) rows_bytes FROM gitness_scion_contents c WHERE c.store_id = s.id AND c.data IS NOT NULL AND c.kind IN (2, 3)) x
		WHERE s.project_id = $1) y HAVING count(*) > 0`, project)
}

type cleaning struct {
	Bucket *int64
	Prefix string
}

// clean deletes the packs of a prefix, if no repository has it there.
func (s *Store) clean(ctx context.Context, q db.Q, c cleaning, after time.Duration) error {
	return s.Enqueue(ctx, q, cleanJob, core.Task{}.With(c), core.Options{Delay: after, Attempts: 50})
}

// cleanUp deletes the packs of a prefix. A repository which moves keeps its prefix, and may have come back
// meanwhile, or be in the same bucket by another setting: nothing is deleted where it is.
func (s *Store) cleanUp(ctx context.Context, c cleaning) error {
	if c.Prefix == "" {
		return nil
	}
	place := files.Directory(filepath.Join(s.Cfg.ReposPath, packDir))
	if c.Bucket != nil {
		if b, err := s.BucketByID(ctx, *c.Bucket); err != nil || b == nil {
			return err
		}
		var err error
		if place, err = s.bucket(ctx, s.Pool, *c.Bucket); err != nil {
			return err
		}
	}
	type row struct {
		ProjectID int64
		BucketID  *int64
	}
	const now = `SELECT project_id, bucket_id FROM gitness_scion_stores WHERE prefix = $1`
	x, err := core.Row[row](ctx, s.Pool, now, c.Prefix)
	if err != nil {
		return err
	}
	if x == nil {
		return place.RemoveAll(ctx, c.Prefix)
	}
	// Not during a move, which may be writing there.
	return s.WithLock(ctx, fmt.Sprint("conversion:", x.ProjectID), time.Minute, func(ctx context.Context) error {
		x, err := core.Row[row](ctx, s.Pool, now, c.Prefix)
		if err != nil {
			return err
		}
		if x != nil {
			if is, err := s.samePlace(ctx, c.Bucket, x.BucketID, c.Prefix); err != nil || is {
				return err
			}
		}
		return place.RemoveAll(ctx, c.Prefix)
	})
}

// samePlace is whether two settings lead to the same files. Two buckets may be one, with two addresses: what
// is written in the second is searched in the first.
func (s *Store) samePlace(ctx context.Context, a, b *int64, prefix string) (bool, error) {
	if a == nil || b == nil || *a == *b {
		return same(a, b), nil
	}
	first, err := s.bucket(ctx, s.Pool, *a)
	if err != nil {
		return false, err
	}
	second, err := s.bucket(ctx, s.Pool, *b)
	if err != nil {
		return false, err
	}
	f, err := os.CreateTemp("", "gitness-check-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString("gitness")
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	name := prefix + "/check-" + strings.ToLower(rand.Text())
	if err := second.Put(ctx, name, f.Name()); err != nil {
		return false, err
	}
	defer func() { _ = second.Remove(context.WithoutCancel(ctx), name) }()
	in, err := first.Open(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, in.Close()
}

// Refresh implements core.ScionStore. The packs never change: only the new ones are copied.
func (s *Store) Refresh(ctx context.Context) error {
	l, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM gitness_scion_stores WHERE bucket_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return err
	}
	disk := files.Directory(filepath.Join(s.Cfg.ReposPath, packDir))
	for _, id := range l {
		c := s.contents(id)
		place, err := c.place(ctx)
		if errors.Is(err, errMoved) { // deleted
			continue
		}
		if err != nil {
			return err
		}
		packs, err := c.packRows(ctx)
		if err != nil {
			return err
		}
		for _, x := range packs {
			if i, err := os.Stat(filepath.Join(s.Cfg.ReposPath, packDir, filepath.FromSlash(x.Name))); err == nil && i.Size() == x.Size {
				continue
			}
			if err := carry(ctx, place, x.Name, disk, x.Name); err != nil {
				return fmt.Errorf("the pack %s: %w", x.Name, err)
			}
		}
	}
	return nil
}

// Forget implements core.ScionStore.
func (s *Store) Forget(ctx context.Context, p *core.Project) error {
	type row struct {
		BucketID *int64
		Prefix   string
	}
	l, err := core.Rows[row](ctx, s.Pool, `SELECT bucket_id, prefix FROM gitness_scion_stores WHERE project_id = $1`, p.ID)
	if err != nil {
		return err
	}
	for _, x := range l {
		if err := s.clean(ctx, s.Pool, cleaning{Bucket: x.BucketID, Prefix: x.Prefix}, keepOld); err != nil {
			return err
		}
	}
	return nil
}

// PackAll puts in packs what the database has too much of.
func (s *Store) PackAll(ctx context.Context) error {
	l, err := core.Col[int64](ctx, s.Pool, `SELECT store_id FROM gitness_scion_contents WHERE data IS NOT NULL AND kind IN (2, 3) GROUP BY store_id HAVING sum(length(data)) >= $1`, packFrom)
	if err != nil {
		return err
	}
	for _, id := range l {
		for {
			n, err := s.contents(id).packLoose(ctx)
			if err != nil {
				slog.Error("the objects of a scion repository can't be packed", "store", id, "error", err)
			}
			if n == 0 || err != nil {
				break
			}
		}
	}
	return ctx.Err()
}

// packLoose makes a pack of the objects of the database, with their deltas. It gives how many went there.
func (c *contents) packLoose(ctx context.Context) (int, error) {
	type row struct {
		Sha    []byte
		Kind   int16
		Size   int64
		Length int64
		Base   []byte
	}
	all, err := core.Rows[row](ctx, c.q, `SELECT sha, kind, size, length(data)::bigint AS length, base FROM gitness_scion_contents WHERE store_id = $1 AND data IS NOT NULL AND kind IN (2, 3) ORDER BY kind, size DESC, sha`, c.store)
	if err != nil {
		return 0, err
	}
	total := int64(0)
	for i, x := range all {
		if total += x.Length; total > packUpTo {
			all = all[:i+1]
			break
		}
	}
	if total < packFrom {
		return 0, nil
	}
	type candidate struct {
		sha, kind string
		index     *gitn.Index
		size      int
		depth     int
	}
	var window []candidate
	list := make([]packable, 0, len(all))
	for part := range slices.Chunk(all, 500) {
		var shas []string
		for _, x := range part {
			shas = append(shas, fmt.Sprintf("%x", x.Sha))
		}
		rows, err := c.raw(ctx, shas)
		if err != nil {
			return 0, err
		}
		for _, sha := range shas {
			r, ok := rows[sha]
			if !ok {
				continue
			}
			l := packable{sha: sha, kind: r.Kind, base: r.Base, size: r.Size, data: r.Zip}
			data, err := gitn.Unzip(r.Zip, r.Size)
			if err != nil {
				return 0, err
			}
			l.inner = int64(len(data))
			if r.Base == "" && len(data) >= 50 && len(data) <= deltaMax && (r.Kind == gitn.Tree || !gitn.Binary(data)) {
				best, depth := []byte(nil), 0
				limit := len(data)/2 - 20
				for _, w := range slices.Backward(window) {
					if w.kind != r.Kind || w.depth >= deltaDepth || w.size > 8*len(data) || limit <= 0 {
						continue
					}
					if d := w.index.Delta(data, limit); d != nil {
						best, l.base, depth, limit = d, w.sha, w.depth+1, len(d)-1
					}
				}
				if best != nil {
					if z := gitn.Zip(best); len(z) < len(l.data) {
						l.data, l.inner = z, int64(len(best))
					} else {
						l.base, depth = "", 0
					}
				}
				window = append(window, candidate{sha, r.Kind, gitn.NewIndex(data), len(data), depth})
				if len(window) > deltaWindow {
					window = slices.Delete(window, 0, 1)
				}
			}
			list = append(list, l)
		}
	}
	moved := 0
	err = c.packWith(ctx, list, func(in *contents, pack int64) error {
		for part := range slices.Chunk(list, 5000) {
			var bases [][]byte
			var shas []string
			var at, length []int64
			for _, l := range part {
				var base []byte
				if l.base != "" {
					base = ids([]string{l.base})[0]
				}
				shas, bases, at, length = append(shas, l.sha), append(bases, base), append(at, l.at), append(length, l.length)
			}
			tag, err := in.q.Exec(ctx, `UPDATE gitness_scion_contents c SET data = NULL, pack_id = $2, position = x.at, length = x.length, base = x.base
				FROM unnest($3::bytea[], $4::bigint[], $5::bigint[], $6::bytea[]) x (sha, at, length, base) WHERE c.store_id = $1 AND c.sha = x.sha AND c.data IS NOT NULL`, c.store, pack, ids(shas), at, length, bases)
			if err != nil {
				return err
			}
			moved += int(tag.RowsAffected())
		}
		return nil
	})
	if err == nil {
		slog.Info("objects of a scion repository packed", "store", c.store, "objects", moved, "before", total)
	}
	return moved, err
}

// StorageJobs adds the tasks of the storage. To call before Work.
func (s *Store) StorageJobs() {
	s.objects.room = contentRoom
	s.HandleSlow(cleanJob, func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		var c cleaning
		if err := json.Unmarshal(t.Data, &c); err != nil {
			return core.Final{Err: err}
		}
		return s.cleanUp(ctx, c)
	})
	s.HandleSlow(dropJob, func(ctx context.Context, _ core.Task, project *core.Project, _ *core.User) error {
		return s.WithLock(ctx, fmt.Sprint("conversion:", project.ID), time.Minute, func(ctx context.Context) error {
			p, err := s.ProjectByID(ctx, project.ID)
			if err != nil || p == nil || !p.Scion || p.Converting { // git has it again
				return err
			}
			return errors.Join(os.RemoveAll(s.GitDir(p, ".git")), os.RemoveAll(s.GitDir(p, ".wiki.git")))
		})
	})
	s.Every("scion_pack", 10*time.Minute, s.PackAll)
	s.Every("scion_buckets", 6*time.Hour, func(ctx context.Context) error {
		// The packs whose objects never came.
		type row struct {
			ID, StoreID int64
			Name        string
		}
		l, err := core.Rows[row](ctx, s.Pool, `SELECT id, store_id, name FROM gitness_scion_packs WHERE NOT used AND created_at < now() - $1::interval ORDER BY id LIMIT 1000`, keepLost.String())
		if err != nil {
			return err
		}
		for _, x := range l {
			place, err := s.contents(x.StoreID).place(ctx)
			if err != nil {
				return err
			}
			if err := place.Remove(ctx, x.Name); err != nil {
				return err
			}
			if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_packs WHERE id = $1 AND NOT used`, x.ID); err != nil {
				return err
			}
		}
		// A bucket stays as long as something has to be deleted there.
		_, err = s.Pool.Exec(ctx, `DELETE FROM gitness_scion_buckets b WHERE updated_at < now() - interval '1 day' AND NOT EXISTS (SELECT 1 FROM gitness_scion_storages s WHERE s.bucket_id = b.id)
			AND NOT EXISTS (SELECT 1 FROM gitness_scion_stores p WHERE p.bucket_id = b.id)
			AND NOT EXISTS (SELECT 1 FROM gitness_jobs j WHERE j.kind = $1 AND j.failed_at IS NULL AND (j.payload->'data'->>'Bucket')::bigint = b.id)`, cleanJob)
		return err
	})
}
