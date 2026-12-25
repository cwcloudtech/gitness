package scionserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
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
	for part := range slices.Chunk(list, 200) {
		if known, err = r.BySHA(ctx, part...); err != nil {
			return nil, err
		}
		if r.ahead, err = c.Read(ctx, part); err != nil {
			return nil, err
		}
		commits := r.ahead
		for _, id := range part {
			if known[id] != nil {
				continue
			}
			r.ahead = map[string]gitn.Object{id: commits[id]}
			if _, err := r.adoptOne(ctx, id, trees); err != nil {
				return nil, fmt.Errorf("commit %s: %w", id, err)
			}
		}
		if err := r.flush(ctx); err != nil {
			return nil, err
		}
		clear(r.shas)
		if len(r.objects) > 200_000 || len(trees) > 100_000 {
			clear(r.objects)
			clear(trees)
		}
		clear(r.sets)
	}
	if known, err = r.BySHA(ctx, sha); err == nil && known[sha] == nil {
		err = fmt.Errorf("commit %s wasn't converted", sha)
	}
	return known[sha], err
}

func (r *Repo) adoptOne(ctx context.Context, sha string, trees map[string]scion.ID) (*Set, error) {
	kind, data, err := r.read(ctx, sha)
	if err != nil {
		return nil, err
	}
	if kind != "commit" {
		return nil, core.InputError("not a commit")
	}
	head, message, _ := bytes.Cut(data, []byte("\n\n"))
	var tree string
	var parents []string
	m := &scion.Meta{Creator: []byte(r.by.Name), Message: message}
	for line := range strings.SplitSeq(string(head), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			tree = value
		case "parent":
			if !slices.Contains(parents, value) {
				parents = append(parents, value)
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
	c := scion.Changeset{Change: scion.ImportedChange(id)}
	sets, err := r.BySHA(ctx, parents...)
	if err != nil {
		return nil, err
	}
	before := scion.EmptyTree
	for i, p := range parents {
		if sets[p] == nil {
			return nil, core.InputError("its parent " + p + " is missing: a shallow history can't be converted")
		}
		if i == 0 {
			before = sets[p].Root
		}
		c.Parents = append(c.Parents, sets[p].ID)
	}
	var links []link
	if c.Root, err = r.adoptTree(ctx, tree, "", trees, &links); err != nil {
		return nil, err
	}
	if len(links) > 0 {
		m.Ext = append(m.Ext, scion.Extension{Tag: scion.ExtGitlinks, Value: encodeLinks(links)})
	}
	changes, err := r.Compare(ctx, before, c.Root)
	if err != nil {
		return nil, err
	}
	for _, d := range changes {
		c.Delta = append(c.Delta, scion.Change{Path: d.Path, File: d.New})
	}
	return r.save(ctx, c, m, sha, nil)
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

// adoptTree converts a directory of git, and what is new below.
func (r *Repo) adoptTree(ctx context.Context, sha, path string, trees map[string]scion.ID, links *[]link) (scion.ID, error) {
	if id, ok := trees[sha]; ok {
		return id, nil
	}
	_, data, err := r.read(ctx, sha)
	if err != nil {
		return scion.ID{}, err
	}
	entries, err := readGitTree(data)
	if err != nil {
		return scion.ID{}, err
	}
	var shas []string
	for _, e := range entries {
		shas = append(shas, e.sha)
	}
	known, err := r.knownObjects(ctx, shas)
	if err != nil {
		return scion.ID{}, err
	}
	var fresh []string
	for _, e := range entries {
		if _, ok := known[e.sha]; !ok && e.mode != "160000" && trees[e.sha].IsZero() {
			fresh = append(fresh, e.sha)
		}
	}
	var ahead map[string]gitn.Object
	if len(fresh) > 1 {
		if err := r.ask(ctx, fresh); err != nil {
			return scion.ID{}, err
		}
		ahead, r.ahead = r.ahead, nil
	}
	t, before := &scion.Tree{}, len(*links)
	for _, e := range entries {
		x := scion.Entry{Name: e.name}
		if o, ok := ahead[e.sha]; ok {
			r.ahead = map[string]gitn.Object{e.sha: o}
		}
		if err := scion.CheckPath(path + e.name); err != nil {
			return scion.ID{}, core.InputError("scion can't have the file " + path + e.name + ": " + err.Error())
		}
		switch e.mode {
		case "160000":
			*links = append(*links, link{path + e.name, e.sha})
			continue
		case "40000":
			x.Mode = scion.Dir
			id, ok := known[e.sha]
			if !ok || id.Kind() != scion.TreeKind {
				if id, err = r.adoptTree(ctx, e.sha, path+e.name+"/", trees, links); err != nil {
					return scion.ID{}, err
				}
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
			id, ok := known[e.sha]
			if !ok || id.Kind() != scion.Blob {
				if id, err = r.adoptBlob(ctx, e.sha, path+e.name); err != nil {
					return scion.ID{}, err
				}
			}
			x.ID, x.Size = id, r.objects[id].size
		}
		t.Entries = append(t.Entries, x)
	}
	slices.SortFunc(t.Entries, func(a, b scion.Entry) int { return strings.Compare(a.Name, b.Name) })
	id, err := r.putTree(ctx, t)
	if err == nil && len(*links) == before {
		trees[sha] = id
	}
	return id, err
}

func (r *Repo) adoptBlob(ctx context.Context, sha, path string) (scion.ID, error) {
	_, data, err := r.read(ctx, sha)
	if err != nil {
		return scion.ID{}, err
	}
	if len(data) > scion.MaxBlob {
		return scion.ID{}, core.InputError(fmt.Sprintf("the file %s is over %d MiB, the limit of a scion repository", path, scion.MaxBlob>>20))
	}
	id := scion.HashID(scion.Blob, data)
	if _, ok := r.objects[id]; !ok {
		r.add(row{id: id, sha: sha, size: uint64(len(data))}, nil)
		if r.shas != nil {
			r.shas[sha] = id
		}
	}
	return id, nil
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
			r.objects[id] = object{sha: sha, size: uint64(max(size, 0))} // #nosec G115 -- not negative
		}
	}
	return out, rows.Err()
}

// commitOf is the commit of a branch, empty when there's none.
func (r *Repo) commitOf(ctx context.Context, branch string) string {
	return r.git.Ref(ctx, "refs/heads/"+branch)
}
