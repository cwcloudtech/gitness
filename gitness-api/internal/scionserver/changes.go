package scionserver

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gitness-api/internal/scion"
)

// NewChange is a changeset to create.
type NewChange struct {
	Parents  []scion.ID
	Delta    []scion.Change
	Meta     scion.Meta // the creator is set here
	Change   scion.ChangeID
	Expected *scion.ID // the tree the client computed
	Import   bool
}

// Create checks and keeps a changeset.
func (r *Repo) Create(ctx context.Context, n NewChange) (*Set, error) {
	parents, err := r.Sets(ctx, n.Parents...)
	if err != nil {
		return nil, err
	}
	for i, id := range n.Parents {
		if parents[id] == nil {
			return nil, scion.Invalid("missing_parent", "parent %d does not exist", i)
		}
		if slices.Contains(n.Parents[:i], id) {
			return nil, scion.Invalid("duplicate_parent", "parent %d is repeated", i)
		}
	}
	if len(n.Parents) > scion.MaxParents {
		return nil, scion.TooBig("max_parents", scion.MaxParents, len(n.Parents))
	}
	if err := scion.CheckDelta(n.Delta); err != nil {
		return nil, err
	}
	if len(n.Meta.Message) > scion.MaxMessage {
		return nil, scion.TooBig("max_message_bytes", scion.MaxMessage, len(n.Meta.Message))
	}
	var blobs []scion.ID
	for _, d := range n.Delta {
		if d.File != nil {
			blobs = append(blobs, d.File.ID)
		}
	}
	if err := r.load(ctx, blobs...); err != nil {
		return nil, err
	}
	for i, d := range n.Delta {
		if d.File == nil {
			continue
		}
		o, ok := r.objects[d.File.ID]
		if !ok {
			return nil, scion.Invalid("missing_blob", "delta entry %d: blob %s was not uploaded", i, d.File.ID)
		}
		if o.size != d.File.Size {
			return nil, scion.Invalid("size_mismatch", "delta entry %d: the size is %d, not %d", i, o.size, d.File.Size)
		}
	}
	root := scion.EmptyTree
	if len(n.Parents) > 0 {
		root = parents[n.Parents[0]].Root
	}
	if root, err = r.apply(ctx, root, n.Delta); err != nil {
		return nil, err
	}
	if n.Expected != nil && *n.Expected != root {
		return nil, scion.Invalid("root_tree_mismatch", "the tree is %s, not %s", root, *n.Expected)
	}
	n.Meta.Creator = []byte(r.by.Name)
	c := scion.Changeset{Parents: n.Parents, Root: root, Change: n.Change, Delta: n.Delta}
	if len(n.Parents) == 0 && !n.Import {
		// A second history can't start by mistake, but the same request can come twice.
		c.Meta = scion.HashID(scion.MetaKind, n.Meta.Encode())
		id := scion.HashID(scion.ChangesetKind, c.Encode())
		if old, err := r.Sets(ctx, id); err != nil {
			return nil, err
		} else if old[id] != nil {
			return old[id], nil
		}
		var any bool
		if err := r.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM gitness_scion_changesets WHERE project_id = $1 AND generation = 1)`, r.p.ID).Scan(&any); err != nil {
			return nil, err
		}
		if any {
			return nil, scion.Invalid("parentless_not_allowed", "the repository already has a first changeset")
		}
	}
	return r.save(ctx, c, &n.Meta, "", r.by.userID())
}

type pathChange struct {
	rest  string
	path  string
	index int
	file  *scion.Info
}

// apply gives the tree after a delta. Its files are already there.
func (r *Repo) apply(ctx context.Context, root scion.ID, delta []scion.Change) (scion.ID, error) {
	if len(delta) == 0 {
		return root, nil
	}
	l := make([]pathChange, len(delta))
	for i, d := range delta {
		l[i] = pathChange{d.Path, d.Path, i, d.File}
	}
	t, err := r.rebuild(ctx, root, l)
	if err != nil {
		return root, err
	}
	return r.putTree(ctx, t, "")
}

func (r *Repo) rebuild(ctx context.Context, id scion.ID, changes []pathChange) (*scion.Tree, error) {
	old, err := r.Tree(ctx, id)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]scion.Info, len(old.Entries))
	for _, e := range old.Entries {
		entries[e.Name] = e.Info
	}
	refuse := func(c pathChange, subcode, text string) error {
		return scion.Invalid(subcode, "delta entry %d: %s: %s", c.index, c.path, text)
	}
	below, order := map[string][]pathChange{}, []string{}
	var puts []pathChange
	for _, c := range changes {
		name, rest, deeper := strings.Cut(c.rest, "/")
		switch {
		case deeper:
			if below[name] == nil {
				order = append(order, name)
			}
			c.rest = rest
			below[name] = append(below[name], c)
		case c.file != nil:
			puts = append(puts, c)
		default:
			e, ok := entries[name]
			if !ok {
				return nil, refuse(c, "delete_absent", "the deleted file does not exist")
			}
			if e.Mode == scion.Dir {
				return nil, refuse(c, "delete_not_file", "a directory can't be deleted")
			}
			delete(entries, name)
		}
	}
	for _, name := range order {
		l, e := below[name], entries[name]
		if e.Mode != 0 && e.Mode != scion.Dir {
			return nil, refuse(l[0], "file_directory", "a parent directory is a file")
		}
		t, err := r.rebuild(ctx, e.ID, l)
		if err != nil {
			return nil, err
		}
		if len(t.Entries) == 0 {
			delete(entries, name)
			continue
		}
		sub, err := r.putTree(ctx, t, "")
		if err != nil {
			return nil, err
		}
		entries[name] = scion.Info{Mode: scion.Dir, ID: sub}
	}
	for _, c := range puts {
		e, ok := entries[c.rest]
		if ok && e.Mode == scion.Dir {
			return nil, refuse(c, "file_directory", "a directory has this name")
		}
		if ok && scion.Same(&e, c.file) {
			return nil, refuse(c, "noop_put", "the file is already the same")
		}
		entries[c.rest] = *c.file
	}
	t := &scion.Tree{}
	for name, i := range entries {
		t.Entries = append(t.Entries, scion.Entry{Name: name, Info: i})
	}
	slices.SortFunc(t.Entries, func(a, b scion.Entry) int { return strings.Compare(a.Name, b.Name) })
	return t, nil
}

// resolve puts changes on a tree. What can't be merged is in the report.
func (r *Repo) resolve(ctx context.Context, ours scion.ID, changes []Difference) ([]scion.Change, *scion.Report, error) {
	var delta []scion.Change
	report := &scion.Report{}
	for _, c := range changes {
		o, blocked, err := r.Find(ctx, ours, c.Path)
		if err != nil {
			return nil, nil, err
		}
		conflict := scion.Conflict{Path: c.Path, Base: c.Old, Theirs: c.New}
		if o != nil && o.Mode == scion.Dir || blocked && c.New != nil {
			conflict.Kind = "file_directory"
			report.Conflicts = append(report.Conflicts, conflict)
			continue
		}
		conflict.Ours = o
		take, kind, content := scion.Classify(c.Old, o, c.New)
		if content {
			take, kind, conflict.Regions, err = r.mergeFile(ctx, c.Old, o, c.New)
			if err != nil {
				return nil, nil, err
			}
		}
		if kind != "" {
			conflict.Kind = kind
			report.Conflicts = append(report.Conflicts, conflict)
			continue
		}
		if !scion.Same(take, o) {
			delta = append(delta, scion.Change{Path: c.Path, File: take})
		}
	}
	if len(report.Conflicts) == 0 {
		return delta, nil, nil
	}
	report.Clean = delta
	return nil, report, nil
}

func (r *Repo) mergeFile(ctx context.Context, b, o, t *scion.Info) (*scion.Info, string, []scion.Region, error) {
	var texts [3][]byte
	for i, x := range []*scion.Info{b, o, t} {
		if x.Size > scion.MaxText {
			return nil, "binary", nil, nil
		}
		data, err := r.Blob(ctx, x.ID)
		if err != nil {
			return nil, "", nil, err
		}
		if scion.Binary(data) {
			return nil, "binary", nil, nil
		}
		texts[i] = data
	}
	text, regions := scion.MergeText(texts[0], texts[1], texts[2])
	if len(regions) > 0 {
		return nil, "content", regions, nil
	}
	id, err := r.putBlob(text)
	return &scion.Info{Mode: scion.MergeMode(b.Mode, o.Mode, t.Mode), ID: id, Size: uint64(len(text))}, "", nil, err
}

func conflicts(what string, r *scion.Report) error {
	return &scion.Error{Code: scion.MergeConflict, Message: fmt.Sprintf("%s: %d conflicting path(s)", what, len(r.Conflicts)), Payload: r}
}

// Rebase puts a change on another parent.
func (r *Repo) Rebase(ctx context.Context, c, onto *Set) (*Set, error) {
	return r.rebase(ctx, c, onto, false)
}

func (r *Repo) rebase(ctx context.Context, c, onto *Set, allowEmpty bool) (*Set, error) {
	if len(c.Parents) != 1 {
		return nil, scion.Invalid("multi_parent", "only a changeset with one parent can be rebased")
	}
	if c.Parents[0] == onto.ID {
		return c, nil
	}
	parent, err := r.Set(ctx, c.Parents[0])
	if err != nil {
		return nil, err
	}
	var changes []Difference
	for _, d := range c.Delta {
		old, err := r.file(ctx, parent.Root, d.Path)
		if err != nil {
			return nil, err
		}
		changes = append(changes, Difference{d.Path, old, d.File})
	}
	delta, report, err := r.resolve(ctx, onto.Root, changes)
	if err != nil {
		return nil, err
	}
	if report != nil {
		return nil, conflicts("rebase", report)
	}
	if len(delta) == 0 {
		if allowEmpty {
			return onto, nil
		}
		return nil, scion.Errorf(scion.EmptyChange, "the change is empty after the rebase")
	}
	root, err := r.apply(ctx, onto.Root, delta)
	if err != nil {
		return nil, err
	}
	m, err := r.meta(ctx, c)
	if err != nil {
		return nil, err
	}
	return r.save(ctx, scion.Changeset{Parents: []scion.ID{onto.ID}, Root: root, Change: c.Change, Delta: delta}, m, "", r.by.userID())
}

// mergeDelta is what b brings to a.
func (r *Repo) mergeDelta(ctx context.Context, a, b *Set) ([]scion.Change, error) {
	bases, err := r.bases(ctx, a, b)
	if err != nil {
		return nil, err
	}
	root := scion.EmptyTree
	if len(bases) > 1 {
		var ids []scion.ID
		for _, x := range bases {
			ids = append(ids, x.ID)
		}
		return nil, &scion.Error{Code: scion.AmbiguousMergeBase, Message: fmt.Sprintf("%d merge bases", len(ids)), Payload: ids}
	}
	if len(bases) == 1 {
		root = bases[0].Root
	}
	changes, err := r.Compare(ctx, root, b.Root)
	if err != nil {
		return nil, err
	}
	delta, report, err := r.resolve(ctx, a.Root, changes)
	if err == nil && report != nil {
		err = conflicts("merge", report)
	}
	return delta, err
}

// Merge makes a changeset with two parents.
func (r *Repo) Merge(ctx context.Context, a, b *Set, m scion.Meta, change scion.ChangeID) (*Set, error) {
	if len(m.Message) > scion.MaxMessage {
		return nil, scion.TooBig("max_message_bytes", scion.MaxMessage, len(m.Message))
	}
	if a.ID == b.ID {
		return nil, scion.Invalid("duplicate_parent", "parent 1 is repeated")
	}
	delta, err := r.mergeDelta(ctx, a, b)
	if err != nil {
		return nil, err
	}
	root, err := r.apply(ctx, a.Root, delta)
	if err != nil {
		return nil, err
	}
	m.Creator = []byte(r.by.Name)
	return r.save(ctx, scion.Changeset{Parents: []scion.ID{a.ID, b.ID}, Root: root, Change: change, Delta: delta}, &m, "", r.by.userID())
}
