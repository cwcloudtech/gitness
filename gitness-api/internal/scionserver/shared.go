package scionserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// A repository in an object storage is a journal: each row has a pack of git objects and the
// references which move. The small packs are in the row itself, so that a change is kept with one
// commit of the database, and the others in the bucket. The directory of an instance is a copy,
// which follows the journal: an instance which has nothing yet begins with an empty one.

const (
	// inlinePack is the biggest pack the database takes.
	inlinePack = 128 << 10
	// freshFor is how long a call goes on without asking whether another instance changed something.
	freshFor  = time.Second
	stateFile = gitx.CopyPrefix
	lockFile  = gitx.CopyPrefix + "-lock"
)

// state is how far a copy is. dirty: its references may not be the ones of this version.
type state struct {
	prefix  string
	version int64
	dirty   bool
}

// copied is a directory, for all the calls of this instance.
type copied struct {
	turn chan struct{}
	mu   sync.Mutex
	last state
}

func (c *copied) get() state {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

func (c *copied) set(s state) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = s
}

// wait is for the end of the change which has the lock here.
func (c *copied) wait(ctx context.Context) error {
	select {
	case c.turn <- struct{}{}:
		<-c.turn
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type copies struct {
	mu   sync.Mutex
	dirs map[string]*copied
}

func (l *copies) of(dir string) *copied {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dirs == nil {
		l.dirs = map[string]*copied{}
	}
	c := l.dirs[dir]
	if c == nil {
		c = &copied{turn: make(chan struct{}, 1)}
		l.dirs[dir] = c
	}
	return c
}

// lock is for the ones who change the directory: here, and in the other instances which would have
// the same disk.
func (c *copied) lock(ctx context.Context, dir string) (unlock func(), err error) {
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	free := func() { <-c.turn }
	if err := os.MkdirAll(dir, 0o2770); err != nil { // #nosec G301 -- as git makes them
		free()
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o640) // #nosec G302 G304 -- a fixed name in the directory of the repository
	if err != nil {
		free()
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // #nosec G115 -- a file descriptor
		if err == nil {
			return func() { _ = f.Close(); free() }, nil
		}
		select {
		case <-time.After(5 * time.Millisecond):
			if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
				continue
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
		_ = f.Close()
		free()
		return nil, err
	}
}

func readState(dir string) (s state) {
	raw, err := os.ReadFile(filepath.Join(dir, stateFile)) // #nosec G304 -- a fixed name in the directory of the repository
	if f := strings.Fields(string(raw)); err == nil && len(f) >= 2 {
		s.prefix, s.dirty = f[0], len(f) > 2
		s.version, _ = strconv.ParseInt(f[1], 10, 64)
	}
	return s
}

func writeState(dir string, s state) error {
	text := s.prefix + " " + strconv.FormatInt(s.version, 10)
	if s.dirty {
		text += " dirty"
	}
	path := filepath.Join(dir, stateFile)
	if err := os.WriteFile(path+".new", []byte(text+"\n"), 0o640); err != nil { // #nosec G306 -- as the other files of the repository
		return err
	}
	return os.Rename(path+".new", path)
}

// shared is the repository of a project, or its wiki, in an object storage. It's for one call.
type shared struct {
	s       *Store
	project int64
	wiki    bool
	git     gitx.Repo // the copy
	q       db.Q

	mu      sync.Mutex
	checked time.Time
}

// Shared implements core.ScionStore.
func (s *Store) Shared(p *core.Project, wiki bool, git gitx.Repo) gitx.Shared {
	return &shared{s: s, project: p.ID, wiki: wiki, git: git.Copied(), q: s.Pool}
}

// within is the same repository, whose queries are in a transaction.
func (m *shared) within(tx pgx.Tx) *shared {
	return &shared{s: m.s, project: m.project, wiki: m.wiki, git: m.git, q: tx, checked: m.checked}
}

type place struct {
	bucket  int64
	prefix  string
	version int64
}

var errMoved = scion.Errorf(scion.Unavailable, "the repository has just been moved to another storage: try again")

func (m *shared) place(ctx context.Context) (p place, err error) {
	err = m.q.QueryRow(ctx, `SELECT bucket_id, prefix, version FROM gitness_scion_places WHERE project_id = $1 AND wiki = $2`, m.project, m.wiki).Scan(&p.bucket, &p.prefix, &p.version)
	if db.NotFound(err) {
		err = errMoved
	}
	return p, err
}

// Ready implements gitx.Shared.
func (m *shared) Ready(ctx context.Context) error {
	m.mu.Lock()
	fresh := time.Since(m.checked) < freshFor
	m.mu.Unlock()
	if fresh {
		return nil
	}
	return m.sync(ctx)
}

// sync brings the copy to what is in the database now.
func (m *shared) sync(ctx context.Context) error {
	at := time.Now()
	c := m.s.copies.of(m.git.Dir)
	seen := c.get() // before the place: it can only be late
	p, err := m.place(ctx)
	if err != nil {
		return err
	}
	// A wiki which nobody has written yet has no version, nor any directory.
	if p.version > seen.version && seen.prefix == p.prefix {
		if err := c.wait(ctx); err != nil {
			return err
		}
		seen = c.get()
	}
	if p.version > 0 && (seen.prefix != p.prefix || seen.dirty || seen.version < p.version || !m.git.Exists()) {
		free, err := m.bring(ctx, c, p, false)
		if err != nil {
			return err
		}
		free()
	}
	m.mu.Lock()
	m.checked = at
	m.mu.Unlock()
	return nil
}

// errPacked: this version isn't in the journal anymore, only a later one.
var errPacked = errors.New("the journal has been packed meanwhile")

type journalRow struct {
	version  int64
	complete bool
	pack     *string
	data     []byte
	refs     map[string]*string
}

// entries are the rows after a version, up to another one which must be in the journal: what is packed
// takes the place of its last version.
func (m *shared) entries(ctx context.Context, after, last int64, content bool) ([]journalRow, error) {
	if after >= last {
		return nil, nil
	}
	rows, err := m.q.Query(ctx, `SELECT version, complete, pack, CASE WHEN $5 THEN data END, refs FROM gitness_scion_journal WHERE project_id = $1 AND wiki = $2 AND version > $3 AND version <= $4 ORDER BY version`, m.project, m.wiki, after, last, content)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []journalRow
	for rows.Next() {
		var e journalRow
		var refs []byte
		if err := rows.Scan(&e.version, &e.complete, &e.pack, &e.data, &refs); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(refs, &e.refs); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 || out[len(out)-1].version != last {
		return nil, errPacked
	}
	return out, nil
}

// fold is the state of the references after some rows.
func fold(l []journalRow) (refs map[string]*string, complete bool) {
	refs = map[string]*string{}
	for _, e := range l {
		if e.complete {
			clear(refs)
			complete = true
		}
		for name, sha := range e.refs {
			refs[name] = sha
		}
	}
	return refs, complete
}

// bring adds to the copy what it misses, up to p at least, and returns with its lock. The database is
// read before the lock is taken: who has the lock may be waiting for a connection. held: the place can't
// change, since this transaction has its row.
func (m *shared) bring(ctx context.Context, c *copied, p place, held bool) (free func(), err error) {
	dir := m.git.Dir
	for range 50 {
		// The last change of this instance may be about to end: nothing has to be read then.
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		raw := readState(dir)
		from := raw
		if from.prefix != p.prefix || !m.git.Exists() {
			from = state{}
		}
		if from.version > p.version && !held { // another call was faster
			if p, err = m.place(ctx); err != nil {
				return nil, err
			}
		}
		if from.version > p.version { // the database is the one of an older backup: nothing here counts
			from = state{}
		}
		news, err := m.entries(ctx, from.version, p.version, true)
		refs, complete := fold(news)
		if err == nil && (from.dirty || from.version == 0) {
			var all []journalRow
			all, err = m.entries(ctx, 0, p.version, false)
			refs, _ = fold(all)
			complete = true
		}
		if errors.Is(err, errPacked) && !held {
			if p, err = m.place(ctx); err == nil {
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		store, err := m.storeOf(ctx, p.bucket, news)
		if err != nil {
			return nil, err
		}
		free, err := c.lock(ctx, dir)
		if err != nil {
			return nil, err
		}
		if now := readState(dir); now != raw { // it has changed meanwhile
			if now.prefix == p.prefix && now.version >= p.version && !now.dirty {
				c.set(now)
				return free, nil
			}
			free()
			continue
		}
		to := state{prefix: p.prefix, version: p.version}
		if err := m.apply(ctx, store, news, refs, complete, from, to); err != nil {
			free()
			return nil, fmt.Errorf("the copy of the project %d can't follow its object storage: %w", m.project, err)
		}
		c.set(to)
		return free, nil
	}
	return nil, errors.New("the copy of the repository goes on changing")
}

func (m *shared) apply(ctx context.Context, store files.Store, news []journalRow, refs map[string]*string, complete bool, from, to state) error {
	dir := m.git.Dir
	if !m.git.Exists() {
		if _, err := gitx.Init(ctx, dir, "main"); err != nil {
			return err
		}
	}
	if len(news) > 0 || complete {
		if err := writeState(dir, state{to.prefix, from.version, true}); err != nil {
			return err
		}
	}
	for _, e := range news {
		if err := fetch(ctx, m.git, store, e); err != nil {
			return err
		}
	}
	if err := m.git.SetRefs(ctx, refs, complete); err != nil {
		return err
	}
	return writeState(dir, to)
}

// storeOf opens the bucket, if some of these rows need it. It's before the lock too.
func (m *shared) storeOf(ctx context.Context, bucket int64, l []journalRow) (files.Store, error) {
	for _, e := range l {
		if e.pack != nil {
			return m.s.bucket(ctx, m.q, bucket)
		}
	}
	return nil, nil
}

// fetch adds the objects of a row to a repository.
func fetch(ctx context.Context, git gitx.Repo, store files.Store, e journalRow) error {
	if len(e.data) > 0 {
		return git.AddPack(ctx, e.data)
	}
	if e.pack == nil {
		return nil
	}
	f, err := store.Open(ctx, *e.pack)
	if err != nil {
		return err
	}
	defer f.Close()
	return git.IndexPack(ctx, f)
}

// parcel is a pack which is ready for a row.
type parcel struct {
	pack *string
	data []byte
	size int64
}

// send puts the packs which are too big for the database in the bucket.
func (m *shared) send(ctx context.Context, packs ...*gitx.Pack) (out []parcel, err error) {
	defer func() {
		for _, x := range packs {
			x.Discard()
		}
	}()
	for _, x := range packs {
		if x.File == "" && x.Size <= inlinePack {
			out = append(out, parcel{data: x.Data, size: x.Size})
			continue
		}
		p, err := m.place(ctx)
		if err != nil {
			return nil, err
		}
		name, err := m.s.upload(ctx, m.q, p.bucket, p.prefix, x)
		if err != nil {
			return nil, err
		}
		out = append(out, parcel{pack: &name, size: x.Size})
	}
	return out, nil
}

// upload writes a pack in a bucket, and gives its name.
func (s *Store) upload(ctx context.Context, q db.Q, bucket int64, prefix string, x *gitx.Pack) (string, error) {
	b, err := s.bucket(ctx, q, bucket)
	if err != nil {
		return "", err
	}
	file := x.File
	if file == "" {
		f, err := os.CreateTemp("", gitx.CopyPrefix+"-*")
		if err != nil {
			return "", err
		}
		file = f.Name()
		defer func() { _ = os.Remove(file) }()
		_, err = f.Write(x.Data)
		if err = errors.Join(err, f.Close()); err != nil {
			return "", err
		}
	}
	name := prefix + "/" + strings.ToLower(rand.Text()) + ".pack"
	if err := b.Put(ctx, name, file); err != nil {
		return "", fmt.Errorf("object storage: %w", err)
	}
	return name, nil
}

func (s *Store) insert(ctx context.Context, tx pgx.Tx, project int64, wiki bool, version int64, complete bool, x parcel, refs map[string]*string) error {
	if refs == nil {
		refs = map[string]*string{}
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO gitness_scion_journal (project_id, wiki, version, complete, pack, data, size, refs) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		project, wiki, version, complete, x.pack, x.data, x.size, raw)
	return err
}

func values(list []gitx.RefUpdate) map[string]*string {
	refs := map[string]*string{}
	for _, u := range list {
		refs[u.Ref] = nil
		if strings.Trim(u.New, "0") != "" {
			refs[u.Ref] = &u.New
		}
	}
	return refs
}

// stage writes rows at the end of the journal, in the transaction of m, and changes the copy. The changes of a
// repository go one after the other from here to the end of the transaction. done must then be
// called, with whether it was committed.
func (m *shared) stage(ctx context.Context, tx pgx.Tx, parcels []parcel, list []gitx.RefUpdate, apply func(gitx.Repo) error) (done func(ok bool), err error) {
	if len(parcels) == 0 {
		parcels = []parcel{{}}
	}
	n := int64(len(parcels))
	var p place
	err = tx.QueryRow(ctx, `UPDATE gitness_scion_places SET version = version + $3 WHERE project_id = $1 AND wiki = $2 RETURNING bucket_id, prefix, version`, m.project, m.wiki, n).Scan(&p.bucket, &p.prefix, &p.version)
	if db.NotFound(err) {
		return nil, errMoved
	}
	if err != nil {
		return nil, err
	}
	p.version -= n
	c := m.s.copies.of(m.git.Dir)
	free, err := m.within(tx).bring(ctx, c, p, true)
	if err != nil {
		return nil, err
	}
	before, after := state{p.prefix, p.version, false}, state{p.prefix, p.version + n, false}
	fail := func(changed bool, err error) (func(bool), error) {
		before.dirty = changed
		err = errors.Join(err, writeState(m.git.Dir, before))
		c.set(before)
		free()
		return nil, err
	}
	if len(list) > 0 {
		if err := writeState(m.git.Dir, state{p.prefix, p.version, true}); err != nil {
			return fail(true, err)
		}
		if err := apply(m.git); err != nil {
			return fail(len(list) > 1, err)
		}
	}
	for i, x := range parcels {
		var refs map[string]*string
		if i == len(parcels)-1 {
			refs = values(list)
		}
		if err := m.s.insert(ctx, tx, m.project, m.wiki, p.version+int64(i)+1, false, x, refs); err != nil {
			return fail(len(list) > 0, err)
		}
	}
	return func(ok bool) {
		if ok {
			if err := writeState(m.git.Dir, after); err == nil {
				c.set(after)
			} else {
				c.set(state{})
			}
			free()
			return
		}
		_, _ = fail(len(list) > 0, nil)
	}, nil
}

// keepRows is stage in a transaction of its own. When it's a success, the copy stays locked until end.
func (m *shared) keepRows(ctx context.Context, parcels []parcel, list []gitx.RefUpdate, apply func(gitx.Repo) error) (end func(), err error) {
	var done func(bool)
	err = m.s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		done, err = m.stage(ctx, tx, parcels, list, apply)
		return err
	})
	if done == nil {
		return nil, err
	}
	if err != nil {
		done(false)
		return nil, err
	}
	return func() { done(true) }, nil
}

// pack makes the pack of what is new below these commits.
func (m *shared) pack(ctx context.Context, env []string, list []gitx.RefUpdate) ([]*gitx.Pack, error) {
	var shas []string
	for _, u := range list {
		if gitx.IsSHA(u.New) && strings.Trim(u.New, "0") != "" {
			shas = append(shas, u.New)
		}
	}
	if len(shas) == 0 {
		return nil, nil
	}
	if err := m.Ready(ctx); err != nil {
		return nil, err
	}
	l, err := m.git.NewObjects(ctx, env, shas)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	x, err := m.git.PackObjects(ctx, env, l)
	if err != nil {
		return nil, err
	}
	return []*gitx.Pack{x}, nil
}

// Change implements gitx.Shared.
func (m *shared) Change(ctx context.Context, list []gitx.RefUpdate, apply func(copied gitx.Repo) error) error {
	packs, err := m.pack(ctx, nil, list)
	if err != nil {
		return err
	}
	parcels, err := m.send(ctx, packs...)
	if err != nil {
		return err
	}
	end, err := m.keepRows(ctx, parcels, list, apply)
	if err != nil {
		return err
	}
	end()
	return nil
}

// Receive implements gitx.Shared.
func (m *shared) Receive(ctx context.Context, list []gitx.RefUpdate, env []string) (func(), error) {
	packs, err := m.pack(ctx, env, list)
	if err != nil {
		return nil, err
	}
	parcels, err := m.send(ctx, packs...)
	if err != nil {
		return nil, err
	}
	end, err := m.keepRows(ctx, parcels, list, func(git gitx.Repo) error {
		for _, u := range list { // git moves them after this, if they are still there
			if git.Ref(ctx, u.Ref) != strings.TrimLeft(u.Old, "0") && strings.Trim(u.Old, "0") != "" || strings.Trim(u.Old, "0") == "" && git.Ref(ctx, u.Ref) != "" {
				return gitx.ErrConflict
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		same := true
		for ref, sha := range values(list) {
			same = same && m.git.Ref(ctx, ref) == core.Deref(sha)
		}
		end()
		if !same { // git refused something after all: the journal has decided
			c := m.s.copies.of(m.git.Dir)
			if free, err := c.lock(ctx, m.git.Dir); err == nil {
				now := readState(m.git.Dir)
				now.dirty = true
				_ = writeState(m.git.Dir, now)
				c.set(now)
				free()
			}
		}
	}, nil
}
