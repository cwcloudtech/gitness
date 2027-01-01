package scionserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// link is a submodule: the protocol has none, the changeset remembers what it left out.
type link struct{ path, sha string }

// Adopt gives the changesets of commits made by git: the ones of the editor of gitness, of a
// merge, or a whole history. The same commit gives the same changeset as scion-import.
func (r *Repo) Adopt(ctx context.Context, sha string) (*Set, error) {
	known, err := r.BySHA(ctx, sha)
	if err != nil || known[sha] != nil {
		return known[sha], err
	}
	c, err := r.contents()
	if err != nil {
		return nil, err
	}
	rows, err := core.Col[string](ctx, r.q, `SELECT DISTINCT c.git_sha FROM gitness_scion_refs f JOIN gitness_scion_changesets c ON c.project_id = f.project_id AND c.id = f.target WHERE f.project_id = $1`, r.p.ID)
	if err != nil {
		return nil, err
	}
	history := gitn.Repo{DB: c}
	list, err := history.Order(ctx, []string{sha}, rows)
	if err != nil {
		return nil, err
	}
	r.bulk, r.shas = true, map[string]scion.ID{}
	defer func() { r.bulk, r.shas = false, nil }()
	trees := map[string]scion.ID{} // what was converted, by git id: not the ones with submodules
	for part := range slices.Chunk(list, adoptPart) {
		if err := r.adoptPart(ctx, c, part, trees); err != nil {
			return nil, err
		}
		if err := r.flush(ctx); err != nil {
			return nil, err
		}
		clear(r.shas)
		if r.weight > adoptRoom {
			r.objects, r.weight = map[scion.ID]object{}, 0
			trees = map[string]scion.ID{}
		}
		clear(r.sets)
	}
	if known, err = r.BySHA(ctx, sha); err == nil && known[sha] == nil {
		err = fmt.Errorf("commit %s wasn't converted", sha)
	}
	return known[sha], err
}

const (
	// adoptPart is how many commits are converted together: what they need is asked at once.
	adoptPart = 500
	// adoptRoom is about what the objects which were converted take in the memory before they are forgotten.
	adoptRoom = 128 << 20
	// blobPart and blobRoom are what is read of the files at once.
	blobPart = 2000
	blobRoom = 64 << 20
)

// imported is a commit of git which is being converted.
type imported struct {
	sha, tree string
	parents   []string
	meta      *scion.Meta
}

func (r *Repo) parseCommit(sha string, o gitn.Object) (*imported, error) {
	if o.Kind != gitn.Commit {
		return nil, core.InputError("not a commit")
	}
	head, message, _ := bytes.Cut(o.Data, []byte("\n\n"))
	x, m := &imported{sha: sha}, &scion.Meta{Creator: []byte(r.by.Name), Message: message}
	for line := range strings.SplitSeq(string(head), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			x.tree = value
		case "parent":
			if !slices.Contains(x.parents, value) {
				x.parents = append(x.parents, value)
			}
		case "author":
			m.Author, m.AuthorTime = person(value)
		case "committer":
			who, at := person(value)
			m.Committer, m.CommitterTime = who, &at
		}
	}
	id, _ := hex.DecodeString(sha)
	m.Ext = []scion.Extension{{Tag: scion.ExtGitCommit, Value: id}}
	x.meta = m
	return x, nil
}

// adoptPart converts some commits, the parents first.
func (r *Repo) adoptPart(ctx context.Context, c *contents, part []string, trees map[string]scion.ID) error {
	sets, err := r.BySHA(ctx, part...)
	if err != nil {
		return err
	}
	if part = slices.DeleteFunc(slices.Clone(part), func(sha string) bool { return sets[sha] != nil }); len(part) == 0 {
		return nil
	}
	objects, err := c.Read(ctx, part)
	if err != nil {
		return err
	}
	here := make(map[string]bool, len(part))
	for _, sha := range part {
		here[sha] = true
	}
	var list []*imported
	var roots, before []string
	for _, sha := range part {
		o, ok := objects[sha]
		if !ok {
			return fmt.Errorf("commit %s: %w", sha, gitx.ErrNotFound)
		}
		x, err := r.parseCommit(sha, o)
		if err != nil {
			return fmt.Errorf("commit %s: %w", sha, err)
		}
		list, roots = append(list, x), append(roots, x.tree)
		for _, p := range x.parents {
			if !here[p] && sets[p] == nil {
				before = append(before, p)
			}
		}
	}
	slices.Sort(before)
	old, err := r.BySHA(ctx, slices.Compact(before)...)
	if err != nil {
		return err
	}
	maps.Copy(sets, old)
	dirs, err := r.gather(ctx, c, roots, trees)
	if err != nil {
		return err
	}
	for _, x := range list {
		if sets[x.sha], err = r.adoptOne(ctx, x, sets, dirs, trees); err != nil {
			return fmt.Errorf("commit %s: %w", x.sha, err)
		}
	}
	return nil
}

func (r *Repo) adoptOne(ctx context.Context, x *imported, sets map[string]*Set, dirs map[string][]gitEntry, trees map[string]scion.ID) (*Set, error) {
	c := scion.Changeset{Change: scion.ImportedChange(x.meta.Ext[0].Value)}
	before := scion.EmptyTree
	for i, p := range x.parents {
		if sets[p] == nil {
			return nil, core.InputError("its parent " + p + " is missing: a shallow history can't be converted")
		}
		if i == 0 {
			before = sets[p].Root
		}
		c.Parents = append(c.Parents, sets[p].ID)
	}
	var links []link
	var err error
	if c.Root, err = r.adoptTree(ctx, x.tree, "", dirs, trees, &links); err != nil {
		return nil, err
	}
	if len(links) > 0 {
		x.meta.Ext = append(x.meta.Ext, scion.Extension{Tag: scion.ExtGitlinks, Value: encodeLinks(links)})
	}
	changes, err := r.Compare(ctx, before, c.Root)
	if err != nil {
		return nil, err
	}
	for _, d := range changes {
		c.Delta = append(c.Delta, scion.Change{Path: d.Path, File: d.New})
	}
	return r.save(ctx, c, x.meta, x.sha, nil)
}

// gather reads the directories which are new in some commits, one level at a time for all of them, and converts
// the files which are new there. The ids of what was already converted go to r.shas.
func (r *Repo) gather(ctx context.Context, c *contents, roots []string, trees map[string]scion.ID) (map[string][]gitEntry, error) {
	dirs, files := map[string][]gitEntry{}, map[string]string{}
	level := map[string]string{} // the path of each one
	for _, sha := range roots {
		if _, ok := trees[sha]; !ok {
			level[sha] = ""
		}
	}
	for len(level) > 0 {
		next := map[string]string{}
		for part := range slices.Chunk(slices.Sorted(maps.Keys(level)), blobPart) {
			known, err := r.knownObjects(ctx, part)
			if err != nil {
				return nil, err
			}
			maps.Copy(r.shas, known)
			part = slices.DeleteFunc(part, func(sha string) bool { _, ok := known[sha]; return ok })
			objects, err := c.Read(ctx, part)
			if err != nil {
				return nil, err
			}
			for _, sha := range part {
				o, ok := objects[sha]
				if !ok || o.Kind != gitn.Tree {
					return nil, fmt.Errorf("the tree %s: %w", sha, gitx.ErrNotFound)
				}
				entries, err := readGitTree(o.Data)
				if err != nil {
					return nil, err
				}
				dirs[sha] = entries
				for _, e := range entries {
					path := level[sha] + e.name
					if err := scion.CheckPath(path); err != nil {
						return nil, core.InputError("scion can't have the file " + path + ": " + err.Error())
					}
					if _, ok := r.shas[e.sha]; ok || e.mode == "160000" {
						continue
					}
					if e.mode != "40000" {
						files[e.sha] = path
					} else if _, ok := trees[e.sha]; !ok && dirs[e.sha] == nil {
						next[e.sha] = path + "/"
					}
				}
			}
		}
		for sha := range level { // one may be at several depths
			delete(next, sha)
		}
		level = next
	}
	return dirs, r.adoptBlobs(ctx, c, files)
}

// adoptBlobs gives their ids to files, whose paths are only for the errors.
func (r *Repo) adoptBlobs(ctx context.Context, c *contents, files map[string]string) error {
	for part := range slices.Chunk(slices.Sorted(maps.Keys(files)), blobPart) {
		known, err := r.knownObjects(ctx, part)
		if err != nil {
			return err
		}
		maps.Copy(r.shas, known)
		part = slices.DeleteFunc(part, func(sha string) bool { _, ok := known[sha]; return ok })
		sizes, err := c.Sizes(ctx, part)
		if err != nil {
			return err
		}
		for _, sha := range part {
			if x, ok := sizes[sha]; !ok || x.Kind != gitn.Blob {
				return fmt.Errorf("the file %s: %w", files[sha], gitx.ErrNotFound)
			} else if x.Size > scion.MaxBlob {
				return tooBig(files[sha])
			}
		}
		for len(part) > 0 {
			n, room := 0, int64(blobRoom)
			for n < len(part) && (n == 0 || sizes[part[n]].Size <= room) {
				room -= sizes[part[n]].Size
				n++
			}
			objects, err := c.Read(ctx, part[:n])
			if err != nil {
				return err
			}
			found := make([]scion.ID, n)
			if err := together(slices.Collect(upTo(n)), func(i int) error {
				o, ok := objects[part[i]]
				if !ok {
					return fmt.Errorf("the file %s: %w", files[part[i]], gitx.ErrNotFound)
				}
				found[i] = scion.HashID(scion.Blob, o.Data)
				return nil
			}); err != nil {
				return err
			}
			for i, id := range found {
				if _, ok := r.objects[id]; !ok {
					r.add(row{id: id, sha: part[i], size: uint64(len(objects[part[i]].Data))}, nil)
				}
				r.shas[part[i]] = id
			}
			part = part[n:]
		}
	}
	return nil
}

func upTo(n int) func(func(int) bool) {
	return func(yield func(int) bool) {
		for i := range n {
			if !yield(i) {
				return
			}
		}
	}
}

func encodeLinks(l []link) []byte {
	slices.SortFunc(l, func(a, b link) int { return strings.Compare(a.path, b.path) })
	out := scion.AppendUvarint(nil, len(l))
	for _, x := range l {
		out = append(scion.AppendUvarint(out, len(x.path)), x.path...)
		id, _ := hex.DecodeString(x.sha)
		out = append(out, id...)
	}
	return out
}

// person splits "Name <address> seconds zone".
func person(s string) ([]byte, scion.Time) {
	i := strings.LastIndexByte(s, ' ')
	if i < 0 {
		return []byte(s), scion.Time{}
	}
	zone, rest := s[i+1:], s[:i]
	j := strings.LastIndexByte(rest, ' ')
	if j < 0 {
		return []byte(s), scion.Time{}
	}
	z := number(strings.TrimLeft(zone, "+-"))
	z = z/100*60 + z%100
	if strings.HasPrefix(zone, "-") {
		z = -z
	}
	return []byte(rest[:j]), scion.Time{Seconds: number(rest[j+1:]), Zone: z}
}

type gitEntry struct{ mode, name, sha string }

func readGitTree(data []byte) (out []gitEntry, err error) {
	for len(data) > 0 {
		mode, rest, ok := bytes.Cut(data, []byte(" "))
		name, rest, ok2 := bytes.Cut(rest, []byte{0})
		if !ok || !ok2 || len(rest) < 20 {
			return nil, errors.New("damaged git tree")
		}
		out = append(out, gitEntry{string(mode), string(name), hex.EncodeToString(rest[:20])})
		data = rest[20:]
	}
	return out, nil
}

// adoptTree converts a directory of git, and what is new below: dirs has them, and r.shas the files.
func (r *Repo) adoptTree(ctx context.Context, sha, path string, dirs map[string][]gitEntry, trees map[string]scion.ID, links *[]link) (scion.ID, error) {
	if id, ok := trees[sha]; ok {
		return id, nil
	}
	if id, ok := r.shas[sha]; ok && id.Kind() == scion.TreeKind {
		return id, nil
	}
	entries, ok := dirs[sha]
	if !ok {
		return scion.ID{}, fmt.Errorf("the directory %s: %w", path, gitx.ErrNotFound)
	}
	t, before := &scion.Tree{}, len(*links)
	for _, e := range entries {
		x := scion.Entry{Name: e.name}
		switch e.mode {
		case "160000":
			*links = append(*links, link{path + e.name, e.sha})
			continue
		case "40000":
			x.Mode = scion.Dir
			id, err := r.adoptTree(ctx, e.sha, path+e.name+"/", dirs, trees, links)
			if err != nil {
				return scion.ID{}, err
			}
			if id == scion.EmptyTree {
				continue // only the root may be empty
			}
			x.ID = id
		default:
			switch e.mode {
			case "100755":
				x.Mode = scion.Executable
			case "120000":
				x.Mode = scion.Symlink
			default:
				x.Mode = scion.File
			}
			id, ok := r.shas[e.sha]
			if !ok || id.Kind() != scion.Blob {
				return scion.ID{}, fmt.Errorf("the file %s: %w", path+e.name, gitx.ErrNotFound)
			}
			x.ID, x.Size = id, r.objects[id].size
		}
		t.Entries = append(t.Entries, x)
	}
	slices.SortFunc(t.Entries, func(a, b scion.Entry) int { return strings.Compare(a.Name, b.Name) })
	id, err := r.putTree(ctx, t, sha)
	if err == nil && len(*links) == before {
		trees[sha] = id
	}
	return id, err
}

// knownObjects are the ids of what was already converted.
func (r *Repo) knownObjects(ctx context.Context, shas []string) (map[string]scion.ID, error) {
	rows, err := r.q.Query(ctx, "SELECT x.git_sha, x.id, x.size "+each("gitness_scion_objects", "git_sha"), r.p.ID, shas)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]scion.ID{}
	for _, sha := range shas { // not written yet
		if id, ok := r.shas[sha]; ok {
			out[sha] = id
		}
	}
	for rows.Next() {
		var sha string
		var b []byte
		var size int64
		if err := rows.Scan(&sha, &b, &size); err != nil {
			return nil, err
		}
		id, err := scion.ParseID(b)
		if err != nil {
			return nil, err
		}
		out[sha] = id
		if _, ok := r.objects[id]; !ok && id.Kind() == scion.Blob {
			r.hold(id, object{sha: sha, size: uint64(max(size, 0))}) // #nosec G115 -- not negative
		}
	}
	return out, rows.Err()
}

// commitOf is the commit of a branch, empty when there's none.
func (r *Repo) commitOf(ctx context.Context, branch string) string {
	return r.git.Ref(ctx, "refs/heads/"+branch)
}
