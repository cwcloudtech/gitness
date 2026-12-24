// Package scionserver keeps the projects of the scion type and serves the scion.v1 protocol.
//
// The changesets, their trees and the versions of the branches are in tables of gitness. Each
// changeset is also a commit of the git repository of the project, so that the merge requests,
// the comments, the pipelines and the search work as with git.
//
// The protocol is the one of https://github.com/CarterT27/scion, whose client works with it.
package scionserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// Store is the repositories of the scion projects.
type Store struct {
	*core.App
	// Access finds a project with the rights of git.
	Access func(ctx context.Context, x *core.Auth, project string, write bool) (*core.Project, int, error)

	cache   cache
	lines   lines
	copies  copies
	buckets buckets
}

var errNoProject = gitx.ErrNotFound

// By is who acts. The user is empty for the background work.
type By struct {
	Name string
	User *core.User
}

// ByUser is an account, under the name the protocol gives it.
func ByUser(u *core.User) By {
	if u == nil {
		return By{Name: "service:gitness"}
	}
	return By{Name: "service:" + u.Username, User: u}
}

func (b By) userID() *int64 {
	if b.User == nil {
		return nil
	}
	return &b.User.ID
}

// object is what the database knows of a blob or a tree.
type object struct {
	sha  string
	size uint64
	tree *scion.Tree
	// data is the canonical form of a tree or a meta, and the content of a small file which was read.
	data []byte
}

// Set is a changeset with its commit.
type Set struct {
	scion.Changeset
	ID         scion.ID
	SHA        string
	Generation uint64
	Encoded    []byte
}

type row struct {
	id   scion.ID
	sha  string
	size uint64
	data []byte
}

// Repo is the repository of a project, for the time of a call: it isn't shared.
type Repo struct {
	s       *Store
	p       *core.Project
	git     gitx.Repo
	q       db.Q
	by      By
	reader  *gitx.Objects
	objects map[scion.ID]object
	sets    map[scion.ID]*Set
	pending []row
	// dry computes without keeping anything: is there a conflict?
	dry   bool
	texts map[scion.ID][]byte
	// tx: a branch is moving, in a transaction. fresh is what to share after it.
	tx    bool
	fresh []scion.ID
	// What a repository of an object storage hasn't sent yet: the objects, and the commits to protect.
	out   *gitx.PackWriter
	packs []*gitx.Pack
	kept  []gitx.RefUpdate
	// late: something was read in the database, which the copy may not have yet.
	late bool
}

// Open prepares the repository. Close it at the end.
func (s *Store) Open(p *core.Project, by By) *Repo {
	return &Repo{s: s, p: p, git: s.Repo(p), q: s.Pool, by: by, objects: map[scion.ID]object{}, sets: map[scion.ID]*Set{}}
}

// Close stops what reads the files.
func (r *Repo) Close() {
	if r.reader != nil {
		r.reader.Close()
		r.reader = nil
	}
	r.out.Abandon()
	for _, x := range r.packs {
		x.Discard()
	}
}

// shared is the object storage of the repository, nil when it's on the disk.
func (r *Repo) shared() *shared {
	m, _ := r.git.Shared.(*shared)
	return m
}

// current makes sure that git has the objects which the database has given.
func (r *Repo) current(ctx context.Context) error {
	m := r.shared()
	if m == nil || !r.late {
		return nil
	}
	err := m.sync(ctx)
	r.late = err != nil
	return err
}

func (r *Repo) read(ctx context.Context, sha string) (string, []byte, error) {
	if err := r.current(ctx); err != nil {
		return "", nil, err
	}
	if r.reader == nil {
		o, err := r.git.Objects(ctx)
		if err != nil {
			return "", nil, err
		}
		r.reader = o
	}
	return r.reader.Read(sha)
}

// ask starts to read files, for read to give them in this order.
func (r *Repo) ask(ctx context.Context, shas []string) error {
	if len(shas) == 0 {
		return nil
	}
	if err := r.current(ctx); err != nil {
		return err
	}
	if r.reader == nil {
		o, err := r.git.Objects(ctx)
		if err != nil {
			return err
		}
		r.reader = o
	}
	r.reader.Ask(shas...)
	return nil
}

func raw(ids []scion.ID) [][]byte {
	out := make([][]byte, len(ids))
	for i := range ids {
		out[i] = ids[i][:]
	}
	return out
}

// load reads the blobs and the trees which aren't known yet.
func (r *Repo) load(ctx context.Context, ids ...scion.ID) error {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id scion.ID) bool {
		_, ok := r.objects[id]
		if !ok {
			if o, found := r.recall(id).(object); found {
				r.objects[id], ok, r.late = o, true, true
			}
		}
		return ok
	})
	if len(ids) == 0 {
		return nil
	}
	r.late = true
	rows, err := r.q.Query(ctx, `SELECT x.id, coalesce(x.git_sha, ''), x.size, x.data `+each("gitness_scion_objects", "id"), r.p.ID, raw(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b, data []byte
		var o object
		var size int64
		if err := rows.Scan(&b, &o.sha, &size, &data); err != nil {
			return err
		}
		id, err := scion.ParseID(b)
		if err != nil {
			return err
		}
		o.size = uint64(max(size, 0)) // #nosec G115 -- not negative
		if id.Kind() == scion.TreeKind {
			if o.tree, err = scion.DecodeTree(data); err != nil {
				return fmt.Errorf("tree %s: %w", id, err)
			}
		}
		if id.Kind() != scion.Blob {
			o.data = data
		}
		r.objects[id] = o
		r.share(id)
	}
	return rows.Err()
}

func missing(what string, id scion.ID) error {
	return scion.Errorf(scion.NotFound, "%s %s not found", what, id)
}

// Tree reads a directory.
func (r *Repo) Tree(ctx context.Context, id scion.ID) (*scion.Tree, error) {
	if id == scion.EmptyTree || id.IsZero() {
		return &scion.Tree{}, nil
	}
	if err := r.load(ctx, id); err != nil {
		return nil, err
	}
	if o := r.objects[id]; o.tree != nil {
		return o.tree, nil
	}
	return nil, missing("tree", id)
}

// Blob reads the content of a file.
func (r *Repo) Blob(ctx context.Context, id scion.ID) ([]byte, error) {
	if err := r.load(ctx, id); err != nil {
		return nil, err
	}
	if data, ok := r.texts[id]; ok {
		return data, nil
	}
	o, ok := r.objects[id]
	if !ok || id.Kind() != scion.Blob {
		return nil, missing("blob", id)
	}
	if o.data != nil {
		return o.data, nil
	}
	_, data, err := r.read(ctx, o.sha)
	if errors.Is(err, gitx.ErrNotFound) {
		return nil, missing("blob", id)
	}
	if err == nil && scion.HashID(scion.Blob, data) != id {
		return nil, scion.Errorf(scion.Integrity, "the content of %s is damaged", id)
	}
	if err == nil && 0 < len(data) && len(data) <= cacheBlob {
		if k, ok := r.key(id); ok && !r.dry && !r.tx {
			o.data = data
			r.s.cache.put(k, o, len(data))
		}
	}
	return data, err
}

func (r *Repo) write(kind string, data []byte) (string, error) {
	if r.dry {
		return gitx.ObjectID(kind, data), nil
	}
	sha, err := r.git.WriteObject(kind, data)
	if err == nil && r.git.Shared != nil {
		if r.out == nil {
			r.out = gitx.NewPackWriter("")
		}
		err = r.out.Add(kind, sha, data)
	}
	return sha, err
}

// parcels are the packs of what wasn't sent yet.
func (r *Repo) parcels(ctx context.Context) ([]parcel, error) {
	if !r.out.Empty() {
		x, err := r.out.Finish()
		if err != nil {
			return nil, err
		}
		r.packs = append(r.packs, x)
	}
	packs := r.packs
	r.out, r.packs = nil, nil
	if len(packs) == 0 {
		return nil, nil
	}
	return r.shared().send(ctx, packs...)
}

// putBlob keeps the content of a file.
func (r *Repo) putBlob(data []byte) (scion.ID, error) {
	id := scion.HashID(scion.Blob, data)
	if _, ok := r.objects[id]; ok {
		return id, nil
	}
	sha, err := r.write("blob", data)
	if err != nil {
		return id, err
	}
	if r.dry {
		r.texts[id] = data
	}
	r.add(row{id: id, sha: sha, size: uint64(len(data))}, nil)
	return id, nil
}

func (r *Repo) add(x row, tree *scion.Tree) {
	r.objects[x.id] = object{sha: x.sha, size: x.size, tree: tree, data: x.data}
	r.pending = append(r.pending, x)
}

var gitModes = map[scion.Mode]string{scion.File: "100644", scion.Executable: "100755", scion.Symlink: "120000", scion.Dir: "40000"}

// gitTree is the same directory for git, which sorts the directories as if they ended with a slash.
func (r *Repo) gitTree(ctx context.Context, t *scion.Tree) ([]byte, error) {
	var ids []scion.ID
	for _, e := range t.Entries {
		ids = append(ids, e.ID)
	}
	if err := r.load(ctx, ids...); err != nil {
		return nil, err
	}
	key := func(e scion.Entry) string {
		if e.Mode == scion.Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	entries := slices.Clone(t.Entries)
	slices.SortFunc(entries, func(a, b scion.Entry) int { return strings.Compare(key(a), key(b)) })
	var out bytes.Buffer
	for _, e := range entries {
		o := r.objects[e.ID]
		sha, err := hex.DecodeString(o.sha)
		if err != nil || len(sha) == 0 {
			return nil, missing("object", e.ID)
		}
		out.WriteString(gitModes[e.Mode] + " " + e.Name + "\x00")
		out.Write(sha)
	}
	return out.Bytes(), nil
}

// putTree keeps a directory, whose files are already there.
func (r *Repo) putTree(ctx context.Context, t *scion.Tree) (scion.ID, error) {
	data := t.Encode()
	id := scion.HashID(scion.TreeKind, data)
	if o, ok := r.objects[id]; ok && o.sha != "" {
		return id, nil
	}
	content, err := r.gitTree(ctx, t)
	if err != nil {
		return id, err
	}
	sha, err := r.write("tree", content)
	if err != nil {
		return id, err
	}
	r.add(row{id: id, sha: sha, size: uint64(len(data)), data: data}, t)
	return id, nil
}

// flush writes the new objects in the database. An object storage has them in the same transaction. When
// a branch moves, they go with it.
func (r *Repo) flush(ctx context.Context) error {
	if r.git.Shared == nil || r.tx {
		return r.flushRows(ctx)
	}
	if len(r.pending) == 0 && r.out.Empty() && len(r.packs) == 0 && len(r.kept) == 0 {
		return nil
	}
	parcels, err := r.parcels(ctx)
	if err != nil {
		return err
	}
	var done func(bool)
	kept, q := r.kept, r.q
	err = r.s.Tx(ctx, func(tx pgx.Tx) error {
		r.q, r.tx = tx, true
		defer func() { r.q, r.tx = q, false }()
		if err := r.flushRows(ctx); err != nil || len(parcels)+len(kept) == 0 {
			return err
		}
		var err error
		done, err = r.shared().stage(ctx, tx, parcels, kept, func(git gitx.Repo) error {
			for _, u := range kept {
				if u.New == "" {
					git.Release(ctx, u.Old)
				} else if err := git.Keep(ctx, u.New); err != nil {
					return err
				}
			}
			return nil
		})
		return err
	})
	if done != nil {
		done(err == nil)
	}
	if err == nil {
		r.kept = nil
		r.share(r.fresh...)
	}
	r.fresh = nil
	return err
}

func (r *Repo) flushRows(ctx context.Context) error {
	if len(r.pending) == 0 {
		return nil
	}
	var ids, data [][]byte
	var shas []*string
	var sizes []int64
	seen := map[scion.ID]bool{}
	for _, x := range r.pending {
		if seen[x.id] {
			continue
		}
		seen[x.id] = true
		id := x.id
		ids, data, sizes = append(ids, id[:]), append(data, x.data), append(sizes, int64(x.size)) // #nosec G115 -- the length of a slice
		if x.sha == "" {
			shas = append(shas, nil)
		} else {
			shas = append(shas, &x.sha)
		}
	}
	// In the order of the ids: two calls which add the same objects don't wait for each other.
	// The time of the repository changes when it's converted or moved: this call would write at the old place.
	same, err := core.One[bool](ctx, r.q, `WITH same AS MATERIALIZED (SELECT 1 FROM gitness_scion_repositories WHERE project_id = $1 AND ($6::timestamptz IS NULL OR created_at = $6) FOR KEY SHARE),
		added AS (INSERT INTO gitness_scion_objects AS o (project_id, id, git_sha, size, data)
		SELECT $1, x.id, x.sha, x.size, x.data FROM unnest($2::bytea[], $3::text[], $4::bigint[], $5::bytea[]) x (id, sha, size, data) WHERE EXISTS (SELECT 1 FROM same) ORDER BY x.id
		ON CONFLICT (project_id, id) DO UPDATE SET git_sha = excluded.git_sha WHERE o.git_sha IS NULL AND excluded.git_sha IS NOT NULL)
		SELECT EXISTS (SELECT 1 FROM same)`, r.p.ID, ids, shas, sizes, data, r.p.ScionSince)
	if err == nil && !same {
		err = errMoved
	}
	if err == nil {
		r.pending = nil
		for id := range seen {
			r.share(id)
		}
	}
	return err
}

// each finds the rows of a project by a key, $2, with one search in the index for each value: with
// "= ANY", PostgreSQL reads the whole project when its statistics don't know it yet.
func each(table, key string) string {
	kind, project := "bytea[]", "project_id"
	if key == "git_sha" {
		kind, project = "text[]", "project_id + 0" // not with the primary key, which would read the project too
	}
	return "FROM unnest($2::" + kind + ") k (v) CROSS JOIN LATERAL (SELECT * FROM " + table + " WHERE " + project + " = $1 AND " + key + " = k.v LIMIT 1) x"
}

func (r *Repo) readSets(ctx context.Context, key string, values any) ([]*Set, error) {
	rows, err := r.q.Query(ctx, "SELECT x.id, x.git_sha, x.generation, x.encoded "+each("gitness_scion_changesets", key), r.p.ID, values)
	if err != nil {
		return nil, err
	}
	r.late = true
	defer rows.Close()
	var out []*Set
	for rows.Next() {
		s, b, generation := &Set{}, []byte{}, int64(0)
		if err := rows.Scan(&b, &s.SHA, &generation, &s.Encoded); err != nil {
			return nil, err
		}
		s.Generation = uint64(max(generation, 0)) // #nosec G115 -- not negative
		if s.ID, err = scion.ParseID(b); err != nil {
			return nil, err
		}
		c, err := scion.DecodeChangeset(s.Encoded)
		if err != nil {
			return nil, fmt.Errorf("changeset %s: %w", s.ID, err)
		}
		s.Changeset = *c
		r.sets[s.ID] = s
		r.share(s.ID)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Sets reads changesets. The ones which don't exist are absent from the result.
func (r *Repo) Sets(ctx context.Context, ids ...scion.ID) (map[scion.ID]*Set, error) {
	var ask []scion.ID
	for _, id := range ids {
		if r.known(id) == nil {
			ask = append(ask, id)
		}
	}
	if len(ask) > 0 {
		if _, err := r.readSets(ctx, "id", raw(ask)); err != nil {
			return nil, err
		}
	}
	out := map[scion.ID]*Set{}
	for _, id := range ids {
		if s := r.sets[id]; s != nil {
			out[id] = s
		}
	}
	return out, nil
}

// Set reads a changeset.
func (r *Repo) Set(ctx context.Context, id scion.ID) (*Set, error) {
	l, err := r.Sets(ctx, id)
	if err != nil {
		return nil, err
	}
	if l[id] == nil {
		return nil, missing("changeset", id)
	}
	return l[id], nil
}

// BySHA reads the changesets of commits.
func (r *Repo) BySHA(ctx context.Context, shas ...string) (map[string]*Set, error) {
	out := map[string]*Set{}
	for part := range slices.Chunk(shas, 5000) {
		l, err := r.readSets(ctx, "git_sha", part)
		if err != nil {
			return nil, err
		}
		for _, s := range l {
			out[s.SHA] = s
		}
	}
	return out, nil
}

// Metas reads the authors and the messages of changesets.
func (r *Repo) Metas(ctx context.Context, sets ...*Set) (map[scion.ID]*scion.Meta, error) {
	var ids []scion.ID
	for _, s := range sets {
		ids = append(ids, s.Meta)
	}
	if err := r.load(ctx, ids...); err != nil {
		return nil, err
	}
	out := map[scion.ID]*scion.Meta{}
	for _, id := range ids {
		o, ok := r.objects[id]
		if !ok {
			continue
		}
		var err error
		if out[id], err = scion.DecodeMeta(o.data); err != nil {
			return nil, fmt.Errorf("meta %s: %w", id, err)
		}
	}
	return out, nil
}

func (r *Repo) meta(ctx context.Context, s *Set) (*scion.Meta, error) {
	l, err := r.Metas(ctx, s)
	if err == nil && l[s.Meta] == nil {
		err = missing("meta", s.Meta)
	}
	return l[s.Meta], err
}

const keepAround = "refs/keep-around/"

var identity = regexp.MustCompile(`^[^<>\n\x00]*<[^<>\n\x00]*>$`)

// signature is a line of a commit. git only knows the dates after 1970.
func signature(who []byte, t scion.Time) string {
	name := string(who)
	if !identity.MatchString(name) {
		name = strings.TrimSpace(strings.Map(func(c rune) rune {
			if strings.ContainsRune("<>\n\x00", c) {
				return ' '
			}
			return c
		}, name)) + " <>"
	}
	sign, zone := "+", t.Zone
	if zone < 0 {
		sign, zone = "-", -zone
	}
	if zone > 99*60+59 {
		zone = 0
	}
	return fmt.Sprintf("%s %d %s%02d%02d", name, max(t.Seconds, 0), sign, zone/60, zone%60)
}

// commit writes the changeset as a commit. The one it was imported from comes back as it was.
func (r *Repo) commit(ctx context.Context, s *Set, m *scion.Meta) (string, error) {
	if s.Root == scion.EmptyTree {
		if _, err := r.putTree(ctx, &scion.Tree{}); err != nil {
			return "", err
		}
	}
	if err := r.load(ctx, s.Root); err != nil {
		return "", err
	}
	parents, err := r.Sets(ctx, s.Parents...)
	if err != nil {
		return "", err
	}
	var head strings.Builder
	head.WriteString("tree " + r.objects[s.Root].sha + "\n")
	for _, p := range s.Parents {
		head.WriteString("parent " + parents[p].SHA + "\n")
	}
	committer, at := m.Author, m.AuthorTime
	if m.Committer != nil {
		committer = m.Committer
	}
	if m.CommitterTime != nil {
		at = *m.CommitterTime
	}
	head.WriteString("author " + signature(m.Author, m.AuthorTime) + "\ncommitter " + signature(committer, at) + "\n")
	message := bytes.ReplaceAll(m.Message, []byte{0}, []byte(" "))
	if sha := scion.Find(m.Ext, scion.ExtGitCommit); len(sha) == 20 {
		same := append([]byte(head.String()+"\n"), message...)
		if id := gitx.ObjectID("commit", same); id == hex.EncodeToString(sha) {
			if other, err := r.BySHA(ctx, id); err != nil {
				return "", err
			} else if len(other) == 0 {
				return r.write("commit", same)
			}
		}
	}
	return r.write("commit", append([]byte(head.String()+"scion-changeset "+s.ID.String()+"\n\n"), message...))
}

// save keeps a changeset whose tree and meta are ready. sha is its commit, when it comes from git.
func (r *Repo) save(ctx context.Context, c scion.Changeset, m *scion.Meta, sha string, user *int64) (*Set, error) {
	data := m.Encode()
	c.Meta = scion.HashID(scion.MetaKind, data)
	s := &Set{Changeset: c, Encoded: c.Encode(), SHA: sha, Generation: 1}
	s.ID = scion.HashID(scion.ChangesetKind, s.Encoded)
	if old, err := r.Sets(ctx, s.ID); err != nil {
		return nil, err
	} else if old[s.ID] != nil {
		return old[s.ID], nil
	}
	parents, err := r.Sets(ctx, c.Parents...)
	if err != nil {
		return nil, err
	}
	for i, id := range c.Parents {
		if parents[id] == nil {
			return nil, scion.Invalid("missing_parent", "parent %d does not exist", i)
		}
		s.Generation = max(s.Generation, parents[id].Generation+1)
	}
	r.pending = append(r.pending, row{id: c.Meta, size: uint64(len(data)), data: data})
	if s.SHA == "" {
		if s.SHA, err = r.commit(ctx, s, m); err != nil {
			return nil, err
		}
		if r.dry {
			r.sets[s.ID] = s
			return s, nil
		}
		if err := r.keep(ctx, s, parents); err != nil {
			return nil, err
		}
	}
	if err := r.flush(ctx); err != nil {
		return nil, err
	}
	_, err = r.q.Exec(ctx, `INSERT INTO gitness_scion_changesets (project_id, id, git_sha, change_id, generation, encoded, user_id) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (project_id, id) DO NOTHING`, r.p.ID, s.ID[:], s.SHA, s.Change[:], int64(s.Generation), s.Encoded, user) // #nosec G115 -- a length of history
	if err != nil {
		return nil, err
	}
	r.sets[s.ID] = s
	r.share(s.ID)
	return s, nil
}

// keep protects a commit no branch has yet from the cleaning of git. It protects its parents too:
// theirs isn't needed anymore. During the move of a branch, nothing is needed: the branch keeps it.
func (r *Repo) keep(ctx context.Context, s *Set, parents map[scion.ID]*Set) error {
	if r.tx {
		return nil
	}
	if r.git.Shared != nil {
		r.kept = append(r.kept, gitx.RefUpdate{Ref: keepAround + s.SHA, New: s.SHA})
		for _, p := range parents {
			r.kept = append(r.kept, gitx.RefUpdate{Ref: keepAround + p.SHA, Old: p.SHA})
		}
		return nil
	}
	if err := r.git.Keep(ctx, s.SHA); err != nil {
		return err
	}
	for _, p := range parents {
		r.git.Release(ctx, p.SHA)
	}
	return nil
}

// Find follows a path. blocked is a path which goes through a file.
func (r *Repo) Find(ctx context.Context, root scion.ID, path string) (found *scion.Info, blocked bool, err error) {
	found = &scion.Info{Mode: scion.Dir, ID: root}
	if path == "" {
		return found, false, nil
	}
	for name := range strings.SplitSeq(path, "/") {
		if found.Mode != scion.Dir {
			return nil, true, nil
		}
		t, err := r.Tree(ctx, found.ID)
		if err != nil {
			return nil, false, err
		}
		if found = t.Get(name); found == nil {
			return nil, false, nil
		}
	}
	return found, false, nil
}

// file is Find for the files alone.
func (r *Repo) file(ctx context.Context, root scion.ID, path string) (*scion.Info, error) {
	i, _, err := r.Find(ctx, root, path)
	if i != nil && i.Mode == scion.Dir {
		i = nil
	}
	return i, err
}

// Difference is a file which isn't the same in two trees.
type Difference struct {
	Path     string
	Old, New *scion.Info
}

// Compare lists the files which changed between two directories.
func (r *Repo) Compare(ctx context.Context, a, b scion.ID) ([]Difference, error) {
	var out []Difference
	var walk func(prefix string, a, b scion.ID) error
	dir := func(i *scion.Info) scion.ID {
		if i != nil && i.Mode == scion.Dir {
			return i.ID
		}
		return scion.EmptyTree
	}
	file := func(i *scion.Info) *scion.Info {
		if i != nil && i.Mode == scion.Dir {
			return nil
		}
		return i
	}
	walk = func(prefix string, a, b scion.ID) error {
		if a == b {
			return nil
		}
		x, err := r.Tree(ctx, a)
		if err != nil {
			return err
		}
		y, err := r.Tree(ctx, b)
		if err != nil {
			return err
		}
		each := func(name string, o, n *scion.Info) error {
			if scion.Same(o, n) {
				return nil
			}
			if fo, fn := file(o), file(n); !scion.Same(fo, fn) {
				out = append(out, Difference{prefix + name, fo, fn})
			}
			return walk(prefix+name+"/", dir(o), dir(n))
		}
		for i := range x.Entries {
			if err := each(x.Entries[i].Name, &x.Entries[i].Info, y.Get(x.Entries[i].Name)); err != nil {
				return err
			}
		}
		for i := range y.Entries {
			if x.Get(y.Entries[i].Name) == nil {
				if err := each(y.Entries[i].Name, nil, &y.Entries[i].Info); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := walk("", a, b)
	slices.SortFunc(out, func(a, b Difference) int { return strings.Compare(a.Path, b.Path) })
	return out, err
}

// bases are the best common ancestors.
func (r *Repo) bases(ctx context.Context, a, b *Set) ([]*Set, error) {
	if err := r.current(ctx); err != nil {
		return nil, err
	}
	out, err := r.git.Git(ctx, "merge-base", "--all", a.SHA, b.SHA)
	if err != nil {
		var e *gitx.Error
		if errors.As(err, &e) && e.Stderr == "" {
			return nil, nil // none in common
		}
		return nil, err
	}
	shas := strings.Fields(out)
	found, err := r.BySHA(ctx, shas...)
	if err != nil {
		return nil, err
	}
	var l []*Set
	for _, sha := range shas {
		if found[sha] == nil {
			return nil, fmt.Errorf("commit %s has no changeset", sha)
		}
		l = append(l, found[sha])
	}
	slices.SortFunc(l, func(a, b *Set) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return l, nil
}

// ancestor reports that a is b, or is below it. In a history without merges, whose changesets are
// in the cache, it does without git: each step goes one generation down.
func (r *Repo) ancestor(ctx context.Context, a, b *Set) bool {
	if a.ID == b.ID {
		return true
	}
	if a.Generation >= b.Generation {
		return false
	}
	for s, n := b, 0; n < 10000 && len(s.Parents) == 1; n++ {
		if s = r.known(s.Parents[0]); s == nil {
			break
		}
		if s.ID == a.ID {
			return true
		}
		if s.Generation <= a.Generation {
			return false
		}
	}
	return r.current(ctx) == nil && r.git.IsAncestor(ctx, a.SHA, b.SHA)
}

func number(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
