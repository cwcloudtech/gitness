package scionserver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitn"
	"gitness-api/internal/scion"
)

// A scion repository has no directory: its objects and its references are in the database, and the big
// ones in packs which never change, on the disk or in a bucket. What a change needs is written in one
// transaction, and nothing makes the changes of a project wait for each other.

const (
	// looseBatch is what a write takes in the database, compressed. More goes to a pack.
	looseBatch = 4 << 20
	// looseObject is the biggest object the database takes.
	looseObject = 1 << 20
	// readGap is what is read for nothing rather than asking twice, readRange the most which is read at once.
	readGap   = 128 << 10
	readRange = 16 << 20
	readers   = 8
	// packDir is where the packs of the disk are, in the directory of the repositories.
	packDir     = "@scion"
	contentRoom = 128 << 20
	contentMax  = 1 << 20
	graphRoom   = 2_000_000 // commits
)

var kindNumbers = map[string]int16{gitn.Commit: 1, gitn.Tree: 2, gitn.Blob: 3, gitn.Tag: 4}

func kindName(n int16) string {
	return []string{"", gitn.Commit, gitn.Tree, gitn.Blob, gitn.Tag}[max(0, min(n, 4))]
}

// contents is a repository, or a wiki, for the time of a call.
type contents struct {
	s     *Store
	store int64
	q     db.Q
	tx    bool
}

var _ gitn.Database = (*contents)(nil)

// Native implements core.ScionStore.
func (s *Store) Native(p *core.Project, wiki bool) gitn.Database {
	id := p.ScionStore
	if wiki {
		id = p.ScionWiki
	}
	if id == nil {
		return nil
	}
	return s.contents(*id)
}

func (s *Store) contents(store int64) *contents { return &contents{s: s, store: store, q: s.Pool} }

// within is the same repository in a transaction.
func (c *contents) within(tx pgx.Tx) *contents {
	return &contents{s: c.s, store: c.store, q: tx, tx: true}
}

type contentKey struct {
	store int64
	sha   string
}

type graphs struct {
	mu   sync.Mutex
	open map[int64]*gitn.Graph
}

// Graph implements gitn.Database. When the histories take too much room, the other ones are forgotten.
func (c *contents) Graph() *gitn.Graph {
	l := &c.s.graphs
	l.mu.Lock()
	defer l.mu.Unlock()
	if g := l.open[c.store]; g != nil {
		return g
	}
	total := 0
	for _, g := range l.open {
		total += g.Len()
	}
	if l.open == nil || total > graphRoom {
		l.open = map[int64]*gitn.Graph{}
	}
	g := gitn.NewGraph()
	l.open[c.store] = g
	return g
}

func ids(shas []string) [][]byte {
	out := make([][]byte, 0, len(shas))
	for _, s := range shas {
		if b, err := hex.DecodeString(s); err == nil && len(b) == 20 {
			out = append(out, b)
		}
	}
	return out
}

// lookup finds rows by their id, with one search in the index each, whatever the statistics say.
const lookup = ` FROM unnest($2::bytea[]) k (v) CROSS JOIN LATERAL (SELECT * FROM gitness_scion_contents WHERE store_id = $1 AND sha = k.v LIMIT 1) x`

type part struct {
	sha      string
	at, size int64
}

// raw reads objects as they are kept.
func (c *contents) raw(ctx context.Context, shas []string) (map[string]gitn.Raw, error) {
	out := make(map[string]gitn.Raw, len(shas))
	if len(shas) == 0 {
		return out, nil
	}
	rows, err := c.q.Query(ctx, `SELECT x.sha, x.kind, x.size, x.data, x.base, x.position, x.length, f.name, f.size`+lookup+` LEFT JOIN gitness_scion_packs f ON f.id = x.pack_id`, c.store, ids(shas))
	if err != nil {
		return nil, err
	}
	packs, sizes := map[string][]part{}, map[string]int64{}
	var sha, data, base []byte
	var kind int16
	var size int64
	var at, length, whole *int64
	var name *string
	if _, err := pgx.ForEachRow(rows, []any{&sha, &kind, &size, &data, &base, &at, &length, &name, &whole}, func() error {
		r := gitn.Raw{SHA: hex.EncodeToString(sha), Kind: kindName(kind), Size: size, Base: hex.EncodeToString(base), Zip: data}
		if name != nil {
			packs[*name] = append(packs[*name], part{r.SHA, *at, *length})
			sizes[*name] = *whole
		}
		out[r.SHA] = r
		data = nil
		return nil
	}); err != nil || len(packs) == 0 {
		return out, err
	}
	store, err := c.place(ctx)
	if err != nil {
		return nil, err
	}
	read := store.Range
	if _, far := store.(restored); far {
		read = func(ctx context.Context, name string, at, length int64) ([]byte, error) {
			return c.s.Blocks.Range(ctx, store, name, sizes[name], at, length)
		}
	}
	var mu sync.Mutex
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(readers)
	for name, l := range packs {
		slices.SortFunc(l, func(a, b part) int { return int(a.at - b.at) })
		for i := 0; i < len(l); {
			from, end := i, l[i].at+l[i].size
			for i++; i < len(l) && l[i].at-end <= readGap && l[i].at+l[i].size-l[from].at <= readRange; i++ {
				end = max(end, l[i].at+l[i].size)
			}
			group := l[from:i]
			g.Go(func() error {
				b, err := read(ctx, name, group[0].at, end-group[0].at)
				if err != nil {
					return fmt.Errorf("the pack %s can't be read: %w", name, err)
				}
				mu.Lock()
				defer mu.Unlock()
				for _, x := range group {
					r := out[x.sha]
					r.Zip = b[x.at-group[0].at:][:x.size]
					out[x.sha] = r
				}
				return nil
			})
		}
	}
	return out, g.Wait()
}

type spot struct {
	sha      [20]byte
	pack, at int64
}

func shasOf(l []spot) []string {
	out := make([]string, len(l))
	for i := range l {
		out[i] = hex.EncodeToString(l[i].sha[:])
	}
	return out
}

// Stream implements gitn.Database. A pack is read from its beginning to its end, some parts ahead.
func (c *contents) Stream(ctx context.Context, shas []string, each func(gitn.Raw) error) error {
	spots := make([]spot, 0, len(shas))
	for part := range slices.Chunk(shas, 20_000) {
		rows, err := c.q.Query(ctx, `SELECT x.sha, coalesce(x.pack_id, 0), coalesce(x.position, 0)`+lookup, c.store, ids(part))
		if err != nil {
			return err
		}
		var sha []byte
		var x spot
		if _, err := pgx.ForEachRow(rows, []any{&sha, &x.pack, &x.at}, func() error {
			copy(x.sha[:], sha)
			spots = append(spots, x)
			return nil
		}); err != nil {
			return err
		}
	}
	slices.SortFunc(spots, func(a, b spot) int { return cmp.Or(cmp.Compare(a.pack, b.pack), cmp.Compare(a.at, b.at)) })
	type batch struct {
		rows map[string]gitn.Raw
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	parts := slices.Collect(slices.Chunk(spots, 5000))
	var ahead []chan batch
	for i, part := range parts {
		for len(ahead) < 4 && i+len(ahead) < len(parts) {
			one, wanted := make(chan batch, 1), shasOf(parts[i+len(ahead)])
			read := func() {
				rows, err := c.raw(ctx, wanted)
				one <- batch{rows, err}
			}
			if ahead = append(ahead, one); !c.tx { // a transaction does one thing at a time
				go read()
				continue
			}
			read()
			break
		}
		got := <-ahead[0]
		ahead = ahead[1:]
		if got.err != nil {
			return got.err
		}
		for _, sha := range shasOf(part) {
			r, ok := got.rows[sha]
			if !ok {
				return fmt.Errorf("the object %s isn't there anymore", sha)
			}
			if err := each(r); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// place is where the packs are.
func (c *contents) place(ctx context.Context) (files.Store, error) {
	var bucket *int64
	if err := c.q.QueryRow(ctx, `SELECT bucket_id FROM gitness_scion_stores WHERE id = $1`, c.store).Scan(&bucket); err != nil {
		if db.NotFound(err) {
			err = errMoved
		}
		return nil, err
	}
	return c.s.packs(ctx, c.q, bucket)
}

func (s *Store) packs(ctx context.Context, q db.Q, bucket *int64) (files.Store, error) {
	disk := files.Directory(filepath.Join(s.Cfg.ReposPath, packDir))
	if bucket == nil {
		return disk, nil
	}
	b, err := s.bucket(ctx, q, *bucket)
	return restored{b, disk}, err
}

// restored also looks on the disk for the packs of a bucket: a backup brings them back there.
type restored struct {
	files.Store
	disk files.Store
}

func (r restored) Range(ctx context.Context, key string, at, length int64) ([]byte, error) {
	b, err := r.Store.Range(ctx, key, at, length)
	if errors.Is(err, fs.ErrNotExist) {
		if old, e := r.disk.Range(ctx, key, at, length); e == nil {
			return old, nil
		}
	}
	return b, err
}

func (r restored) Open(ctx context.Context, key string) (files.File, error) {
	f, err := r.Store.Open(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		if old, e := r.disk.Open(ctx, key); e == nil {
			return old, nil
		}
	}
	return f, err
}

// Read implements gitn.Database.
func (c *contents) Read(ctx context.Context, shas []string) (map[string]gitn.Object, error) {
	out := make(map[string]gitn.Object, len(shas))
	var ask []string
	for _, s := range shas {
		if o, ok := c.s.objects.get(contentKey{c.store, s}).(gitn.Object); ok {
			out[s] = o
		} else {
			ask = append(ask, s)
		}
	}
	// A delta needs its base, which may be one too.
	wanted := len(ask)
	rows := map[string]gitn.Raw{}
	for len(ask) > 0 {
		l, err := c.raw(ctx, ask)
		if err != nil {
			return nil, err
		}
		ask = ask[:0:0]
		for s, r := range l {
			rows[s] = r
		}
		for _, r := range l {
			if r.Base == "" {
				continue
			}
			if _, ok := rows[r.Base]; !ok && !slices.Contains(ask, r.Base) {
				if o, ok := c.s.objects.get(contentKey{c.store, r.Base}).(gitn.Object); ok {
					out[r.Base] = o
				} else {
					ask = append(ask, r.Base)
				}
			}
		}
	}
	if wanted == 0 {
		return out, nil
	}
	return out, unpack(rows, out, c.remember)
}

// unpack opens the rows with all the processors, and adds them to out, which has the bases which were already known.
func unpack(rows map[string]gitn.Raw, out map[string]gitn.Object, done func(gitn.Object)) error {
	type slot struct {
		once sync.Once
		o    gitn.Object
		err  error
	}
	slots := make(map[string]*slot, len(rows))
	for s, r := range rows {
		slots[s] = &slot{}
		// A row which would wait for itself is refused.
		for n := 0; r.Base != ""; n++ {
			if _, ok := out[r.Base]; ok {
				break
			}
			next, ok := rows[r.Base]
			if !ok || n > 10_000 {
				return fmt.Errorf("the base %s of an object is missing", r.Base)
			}
			r = next
		}
	}
	var open func(sha string) (gitn.Object, error)
	open = func(sha string) (gitn.Object, error) {
		x, ok := slots[sha]
		if !ok {
			return out[sha], nil
		}
		x.once.Do(func() {
			r := rows[sha]
			data, err := gitn.Unzip(r.Zip, r.Size)
			if err == nil && r.Base != "" {
				var base gitn.Object
				if base, x.err = open(r.Base); x.err != nil {
					return
				}
				data, err = gitn.Patch(base.Data, data)
			}
			if err != nil {
				x.err = fmt.Errorf("object %s: %w", sha, err)
				return
			}
			x.o = gitn.Object{SHA: sha, Kind: r.Kind, Data: data}
			if gitn.ID(x.o.Kind, x.o.Data) != sha {
				x.err = fmt.Errorf("the content of %s is damaged", sha)
			}
		})
		return x.o, x.err
	}
	if err := together(slices.Collect(maps.Keys(rows)), func(s string) error { _, err := open(s); return err }); err != nil {
		return err
	}
	for s, x := range slots {
		out[s] = x.o
		done(x.o)
	}
	return nil
}

// together calls f for each value, on several processors when there are enough values.
func together[T any](l []T, f func(T) error) error {
	const few = 16
	if len(l) <= few {
		for _, x := range l {
			if err := f(x); err != nil {
				return err
			}
		}
		return nil
	}
	var g errgroup.Group
	g.SetLimit(runtime.GOMAXPROCS(0))
	for part := range slices.Chunk(l, few) {
		g.Go(func() error {
			for _, x := range part {
				if err := f(x); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return g.Wait()
}

// remember keeps an object for the next calls, unless its transaction may still be cancelled.
func (c *contents) remember(o gitn.Object) {
	if !c.tx && len(o.Data) <= contentMax {
		c.s.objects.put(contentKey{c.store, o.SHA}, o, len(o.Data))
	}
}

// Sizes implements gitn.Database.
func (c *contents) Sizes(ctx context.Context, shas []string) (map[string]gitn.Size, error) {
	rows, err := c.q.Query(ctx, `SELECT x.sha, x.kind, x.size`+lookup, c.store, ids(shas))
	if err != nil {
		return nil, err
	}
	out := make(map[string]gitn.Size, len(shas))
	var sha []byte
	var kind int16
	var size int64
	_, err = pgx.ForEachRow(rows, []any{&sha, &kind, &size}, func() error {
		out[hex.EncodeToString(sha)] = gitn.Size{Kind: kindName(kind), Size: size}
		return nil
	})
	return out, err
}

// All implements gitn.Database.
func (c *contents) All(ctx context.Context, each func(sha string, s gitn.Size) error) error {
	rows, err := c.q.Query(ctx, `SELECT sha, kind, size FROM gitness_scion_contents WHERE store_id = $1`, c.store)
	if err != nil {
		return err
	}
	var sha []byte
	var kind int16
	var size int64
	_, err = pgx.ForEachRow(rows, []any{&sha, &kind, &size}, func() error {
		return each(hex.EncodeToString(sha), gitn.Size{Kind: kindName(kind), Size: size})
	})
	return err
}

// Prefix implements gitn.Database.
func (c *contents) Prefix(ctx context.Context, digits string) ([]string, error) {
	low, _ := hex.DecodeString(digits + strings.Repeat("0", 40-len(digits)))
	high, _ := hex.DecodeString(digits + strings.Repeat("f", 40-len(digits)))
	return core.Col[string](ctx, c.q, `SELECT encode(sha, 'hex') FROM gitness_scion_contents WHERE store_id = $1 AND sha BETWEEN $2 AND $3 LIMIT 100`, c.store, low, high)
}

// Below implements gitn.Database. PostgreSQL walks the history, some commits at a time: more each time.
func (c *contents) Below(ctx context.Context, shas []string, known func(sha string) bool) ([]gitn.Object, error) {
	var out []gitn.Object
	seen := map[string]bool{}
	next := slices.Clone(shas)
	for limit := 64; len(next) > 0; limit = min(limit*8, 50_000) {
		rows, err := c.q.Query(ctx, `WITH RECURSIVE w (sha) AS (SELECT * FROM unnest($2::bytea[]) UNION
			SELECT substring(x.parents FROM i * 20 + 1 FOR 20) FROM w CROSS JOIN LATERAL (SELECT parents FROM gitness_scion_contents WHERE store_id = $1 AND sha = w.sha AND kind = 1) x
			CROSS JOIN LATERAL generate_series(0, length(x.parents) / 20 - 1) i)
			SELECT x.sha, x.size, x.data FROM (SELECT sha FROM w LIMIT $3) k CROSS JOIN LATERAL (SELECT * FROM gitness_scion_contents WHERE store_id = $1 AND sha = k.sha AND kind = 1) x`, c.store, ids(next), limit)
		if err != nil {
			return nil, err
		}
		asked := map[string]bool{}
		for _, s := range next {
			asked[s] = true
		}
		var got []gitn.Object
		var sha, data []byte
		var size int64
		if _, err := pgx.ForEachRow(rows, []any{&sha, &size, &data}, func() error {
			id := hex.EncodeToString(sha)
			if seen[id] || known(id) && !asked[id] {
				return nil
			}
			text, err := gitn.Unzip(data, size)
			seen[id] = true
			got = append(got, gitn.Object{SHA: id, Kind: gitn.Commit, Data: text})
			return err
		}); err != nil {
			return nil, err
		}
		out = append(out, got...)
		for _, o := range got {
			seen[o.SHA] = true
		}
		next = next[:0]
		if len(got) == 0 {
			break
		}
		wait := map[string]bool{}
		for _, o := range got {
			i, err := gitn.ParseCommit(o)
			if err != nil {
				return nil, err
			}
			for _, p := range i.Parents {
				if !seen[p] && !known(p) && !wait[p] && !asked[p] {
					wait[p] = true
					next = append(next, p)
				}
			}
		}
	}
	return out, nil
}

// Write implements gitn.Database.
// Within a transaction everything goes to the database, and a job packs it later: sending a pack takes time, and a
// second connection.
func (c *contents) Write(ctx context.Context, list []gitn.Object) error {
	seen := map[string]bool{}
	var small, big []packable
	total := 0
	for _, o := range list {
		if seen[o.SHA] {
			continue
		}
		seen[o.SHA] = true
		l := packable{sha: o.SHA, kind: o.Kind, size: int64(len(o.Data)), data: gitn.Zip(o.Data)}
		if o.Kind == gitn.Commit {
			i, err := gitn.ParseCommit(o)
			if err != nil {
				return err
			}
			l.parents = bytes.Join(ids(i.Parents), nil)
		} else if len(l.data) > looseObject && !c.tx {
			big = append(big, l)
			continue
		}
		total += len(l.data)
		small = append(small, l)
	}
	if total > looseBatch && !c.tx { // the commits stay in the database
		var commits []packable
		for _, l := range small {
			if l.kind == gitn.Commit {
				commits = append(commits, l)
			} else {
				big = append(big, l)
			}
		}
		small = commits
	}
	if len(big) > 0 {
		if err := c.pack(ctx, big); err != nil {
			return err
		}
	}
	if err := c.insert(ctx, small, nil); err != nil {
		return err
	}
	for _, o := range list {
		c.remember(o)
	}
	return nil
}

var (
	errMoved = scion.Errorf(scion.Unavailable, "the repository has just been moved to another storage: try again")
	errType  = scion.Errorf(scion.Unavailable, "the type of the repository has just changed")
)

// packable is a row of gitness_scion_contents.
type packable struct {
	sha, kind, base string
	size            int64
	parents, data   []byte
	at, length      int64
	inner           int64 // the size of what is compressed
}

func (c *contents) insert(ctx context.Context, list []packable, pack *int64) error {
	slices.SortFunc(list, func(a, b packable) int { return strings.Compare(a.sha, b.sha) }) // two writers of the same objects don't wait for each other
	for part := range slices.Chunk(list, 5000) {
		var shas, parents, data, bases [][]byte
		var kinds []int16
		var sizes []int64
		var at, length []*int64
		for i := range part {
			l := &part[i]
			sha, err := hex.DecodeString(l.sha)
			if err != nil {
				return err
			}
			shas, kinds, sizes = append(shas, sha), append(kinds, kindNumbers[l.kind]), append(sizes, l.size)
			var base []byte
			if l.base != "" {
				base, _ = hex.DecodeString(l.base)
			}
			bases, parents = append(bases, base), append(parents, l.parents)
			if l.data == nil {
				at, length, data = append(at, &l.at), append(length, &l.length), append(data, nil)
			} else {
				at, length, data = append(at, nil), append(length, nil), append(data, l.data)
			}
		}
		if _, err := c.q.Exec(ctx, `INSERT INTO gitness_scion_contents (store_id, sha, kind, size, parents, data, pack_id, position, length, base)
			SELECT $1, x.sha, x.kind, x.size, x.parents, x.data, CASE WHEN x.data IS NULL THEN $2::bigint END, x.at, x.length, x.base
			FROM unnest($3::bytea[], $4::smallint[], $5::bigint[], $6::bytea[], $7::bytea[], $8::bigint[], $9::bigint[], $10::bytea[]) x (sha, kind, size, parents, data, at, length, base)
			ON CONFLICT DO NOTHING`, c.store, pack, shas, kinds, sizes, parents, data, at, length, bases); err != nil {
			return err
		}
	}
	return nil
}

// pack writes compressed objects in a new pack.
func (c *contents) pack(ctx context.Context, list []packable) error {
	return c.packWith(ctx, list, func(in *contents, pack int64) error { return in.insert(ctx, list, &pack) })
}

func (c *contents) packWith(ctx context.Context, list []packable, rows func(in *contents, pack int64) error) error {
	f, err := os.CreateTemp("", "gitness-pack-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	w, err := gitn.NewPackWriter(f, len(list))
	for i := range list {
		if err != nil {
			break
		}
		l := &list[i]
		inner := l.size
		if l.base != "" {
			inner = l.inner
		}
		l.at, err = w.Add(l.kind, l.base, inner, l.data)
		l.length = int64(len(l.data))
	}
	if err == nil {
		err = w.Close()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	for i := range list {
		list[i].data = nil
	}
	return c.keep(ctx, f.Name(), w.N, rows)
}

// keep sends a pack to its place, then writes what is in it.
func (c *contents) keep(ctx context.Context, file string, size int64, rows func(in *contents, pack int64) error) error {
	if c.tx {
		return errors.New("a pack can't be sent within a transaction")
	}
	var bucket *int64
	var prefix string
	if err := c.q.QueryRow(ctx, `SELECT bucket_id, prefix FROM gitness_scion_stores WHERE id = $1`, c.store).Scan(&bucket, &prefix); err != nil {
		if db.NotFound(err) {
			err = errMoved
		}
		return err
	}
	place, err := c.s.packs(ctx, c.q, bucket)
	if err != nil {
		return err
	}
	name := prefix + "/" + strings.ToLower(rand.Text()) + ".pack"
	// It's known before it's sent, to be deleted if it isn't used.
	id, err := core.One[int64](ctx, c.q, `INSERT INTO gitness_scion_packs (store_id, name, size) VALUES ($1, $2, $3) RETURNING id`, c.store, name, size)
	if err != nil {
		return err
	}
	if err := place.Put(ctx, name, file); err != nil {
		return fmt.Errorf("the storage of the packs: %w", err)
	}
	return c.do(ctx, func(in *contents) error {
		// The repository may have moved meanwhile, without this pack.
		same, err := core.One[bool](ctx, in.q, `SELECT coalesce((SELECT bucket_id IS NOT DISTINCT FROM $2 FROM gitness_scion_stores WHERE id = $1 FOR SHARE), false)`, c.store, bucket)
		if err != nil {
			return err
		}
		if !same {
			return errMoved
		}
		if err := rows(in, id); err != nil {
			return err
		}
		_, err = in.q.Exec(ctx, `UPDATE gitness_scion_packs SET used = true WHERE id = $1 AND EXISTS (SELECT 1 FROM gitness_scion_contents WHERE pack_id = $1)`, id)
		return err
	})
}

// do runs in the transaction of the call, or in a new one.
func (c *contents) do(ctx context.Context, f func(in *contents) error) error {
	if c.tx {
		return f(c)
	}
	return c.s.Tx(ctx, func(tx pgx.Tx) error { return f(c.within(tx)) })
}

// Ingest adds the objects of a pack, whose file may be gone after that. It gives how many there are.
func (c *contents) Ingest(ctx context.Context, path string) (int, error) {
	f, err := os.Open(path) // #nosec G304 -- a temporary file of gitness
	if err != nil {
		return 0, err
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		return 0, err
	}
	list, err := gitn.ReadPack(ctx, f, i.Size(), func(sha string) (gitn.Object, error) {
		l, err := c.Read(ctx, []string{sha})
		if o, ok := l[sha]; ok || err != nil {
			return o, err
		}
		return gitn.Object{}, gitn.ErrNotFound
	})
	if err != nil || len(list) == 0 {
		return 0, err
	}
	rows := make([]packable, 0, len(list))
	for _, p := range list {
		l := packable{sha: p.SHA, kind: p.Kind, size: p.Size, base: p.Base, at: p.At, length: p.Length}
		if p.Kind == gitn.Commit { // always in the database, whole
			c, err := gitn.ParseCommit(gitn.Object{SHA: p.SHA, Kind: p.Kind, Data: p.Data})
			if err != nil {
				return 0, err
			}
			l.parents, l.data, l.base = bytes.Join(ids(c.Parents), nil), gitn.Zip(p.Data), ""
		}
		rows = append(rows, l)
	}
	slices.SortFunc(rows, func(a, b packable) int { return strings.Compare(a.sha, b.sha) })
	rows = slices.CompactFunc(rows, func(a, b packable) bool { return a.sha == b.sha })
	if i.Size() <= looseBatch { // the deltas stay: their base is there too
		for k := range rows {
			if l := &rows[k]; l.data == nil && l.length <= looseObject {
				l.data = make([]byte, l.length)
				if _, err := f.ReadAt(l.data, l.at); err != nil {
					return 0, err
				}
			}
		}
		if !slices.ContainsFunc(rows, func(l packable) bool { return l.data == nil }) {
			return len(list), c.do(ctx, func(in *contents) error { return in.insert(ctx, rows, nil) })
		}
	}
	return len(list), c.keep(ctx, path, i.Size(), func(in *contents, pack int64) error { return in.insert(ctx, rows, &pack) })
}

// Refs implements gitn.Database.
func (c *contents) Refs(ctx context.Context, prefix string) (map[string]string, error) {
	return c.names(ctx, `name >= $2 AND name < $2 || E'\x7f'`, prefix)
}

// Find implements gitn.Database.
func (c *contents) Find(ctx context.Context, names ...string) (map[string]string, error) {
	return c.names(ctx, `name = ANY($2::text[])`, names)
}

func (c *contents) names(ctx context.Context, where string, arg any) (map[string]string, error) {
	rows, err := c.q.Query(ctx, `SELECT name, target FROM gitness_scion_names WHERE store_id = $1 AND `+where, c.store, arg)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var name, target string
	_, err = pgx.ForEachRow(rows, []any{&name, &target}, func() error { out[name] = target; return nil })
	return out, err
}

// Move implements gitn.Database.
func (c *contents) Move(ctx context.Context, list []gitn.Update) error {
	if len(list) == 0 {
		return nil
	}
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b gitn.Update) int { return strings.Compare(a.Ref, b.Ref) })
	return c.do(ctx, func(in *contents) error {
		for _, u := range list {
			if err := in.moveOne(ctx, u); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *contents) moveOne(ctx context.Context, u gitn.Update) error {
	elsewhere := func() error { return fmt.Errorf("%w: %s isn't where it was expected", gitn.ErrConflict, u.Ref) }
	if u.New == "" {
		tag, err := c.q.Exec(ctx, `DELETE FROM gitness_scion_names WHERE store_id = $1 AND name = $2 AND (NOT $3 OR target = $4)`, c.store, u.Ref, u.Check, u.Old)
		if err == nil && u.Check && tag.RowsAffected() == 0 {
			err = elsewhere()
		}
		return err
	}
	if !u.Check || u.Old != "" {
		tag, err := c.q.Exec(ctx, `UPDATE gitness_scion_names SET target = $3 WHERE store_id = $1 AND name = $2 AND (NOT $4 OR target = $5)`, c.store, u.Ref, u.New, u.Check, u.Old)
		if err != nil || tag.RowsAffected() > 0 {
			return err
		}
		if u.Check {
			return elsewhere()
		}
	}
	// git can't have a/b beside a: nobody could clone the repository.
	if _, err := c.q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('scion-names:' || $1::bigint::text, 0))`, c.store); err != nil {
		return err
	}
	var above []string
	for i, x := range u.Ref {
		if x == '/' {
			above = append(above, u.Ref[:i])
		}
	}
	other, err := core.One[string](ctx, c.q, `SELECT name FROM gitness_scion_names WHERE store_id = $1 AND (name = ANY($2::text[]) OR name >= $3 AND name < $4) LIMIT 1`, c.store, above, u.Ref+"/", u.Ref+"0")
	if err != nil {
		return err
	}
	if other != "" {
		return core.InputError(fmt.Sprintf("%s can't be created: %s exists", short(u.Ref), short(other)))
	}
	tag, err := c.q.Exec(ctx, `INSERT INTO gitness_scion_names (store_id, name, target) VALUES ($1, $2, $3) ON CONFLICT (store_id, name) DO UPDATE SET target = excluded.target WHERE NOT $4`, c.store, u.Ref, u.New, u.Check)
	if err == nil && tag.RowsAffected() == 0 {
		err = elsewhere()
	}
	return err
}

func short(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/tags/")
}
