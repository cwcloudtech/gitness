package gitn

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"gitness-api/internal/scion"
)

// Merged is the result of a merge. Conflicts are the paths a person must solve, News what isn't written yet.
type Merged struct {
	Tree      string
	Conflicts []string
	News      []Object
}

// with reads what a merge has made before the database has it.
type with struct {
	Database
	news map[string]Object
}

func (w with) Read(ctx context.Context, shas []string) (map[string]Object, error) {
	var ask []string
	out := map[string]Object{}
	for _, s := range shas {
		if o, ok := w.news[s]; ok {
			out[s] = o
		} else {
			ask = append(ask, s)
		}
	}
	if len(ask) == 0 {
		return out, nil
	}
	l, err := w.Database.Read(ctx, ask)
	for s, o := range l {
		out[s] = o
	}
	return out, err
}

func (w with) Sizes(ctx context.Context, shas []string) (map[string]Size, error) {
	var ask []string
	out := map[string]Size{}
	for _, s := range shas {
		if o, ok := w.news[s]; ok {
			out[s] = Size{o.Kind, int64(len(o.Data))}
		} else {
			ask = append(ask, s)
		}
	}
	if len(ask) == 0 {
		return out, nil
	}
	l, err := w.Database.Sizes(ctx, ask)
	for s, o := range l {
		out[s] = o
	}
	return out, err
}

// MergeCommits merges two commits. Without a base, it's their common ancestor. Several ones are merged
// first, as git does.
func (r Repo) MergeCommits(ctx context.Context, ours, theirs, base string) (*Merged, error) {
	w := with{r.DB, map[string]Object{}}
	r = Repo{w}
	tree := func(sha string) (string, error) {
		n, err := r.node(ctx, sha)
		if err != nil {
			return "", err
		}
		return n.tree, nil
	}
	a, err := tree(ours)
	if err != nil {
		return nil, err
	}
	b, err := tree(theirs)
	if err != nil {
		return nil, err
	}
	root := EmptyTree
	if base != "" {
		if root, err = tree(base); err != nil {
			return nil, err
		}
	} else {
		l, err := r.MergeBases(ctx, ours, theirs)
		if err != nil {
			return nil, err
		}
		slices.Reverse(l) // the oldest first
		for i, x := range l {
			t, err := tree(x)
			if err != nil {
				return nil, err
			}
			if i == 0 {
				root = t
				continue
			}
			under := EmptyTree
			if y, err := r.MergeBases(ctx, l[i-1], x); err != nil {
				return nil, err
			} else if len(y) > 0 {
				if under, err = tree(y[0]); err != nil {
					return nil, err
				}
			}
			m, err := r.MergeTrees(ctx, under, root, t)
			if err != nil {
				return nil, err
			}
			for _, o := range m.News {
				w.news[o.SHA] = o
			}
			root = m.Tree
		}
	}
	m, err := r.MergeTrees(ctx, root, a, b)
	if err == nil && len(m.Conflicts) == 0 {
		for _, o := range w.news {
			m.News = append(m.News, o)
		}
	}
	return m, err
}

// MergeTrees puts on ours what theirs changes since base. The tree has the marks of the conflicts.
//
// One thing isn't as in git: when a side renames a whole directory and the other one adds a file in it, git
// asks a person where the file goes. Here it stays where it was added.
func (r Repo) MergeTrees(ctx context.Context, base, ours, theirs string) (*Merged, error) {
	if theirs == base || ours == theirs {
		return &Merged{Tree: ours}, nil
	}
	if ours == base {
		return &Merged{Tree: theirs}, nil
	}
	mine, err := r.Compare(ctx, base, ours)
	if err != nil {
		return nil, err
	}
	their, err := r.Compare(ctx, base, theirs)
	if err != nil {
		return nil, err
	}
	type file struct {
		base, ours, theirs Entry
		moved              bool // ours or theirs comes from the old name
	}
	files := map[string]*file{}
	at := func(p string) *file {
		if files[p] == nil {
			files[p] = &file{}
		}
		return files[p]
	}
	for _, c := range mine {
		*at(c.Path) = file{base: c.Old, ours: c.New, theirs: c.Old}
	}
	for _, c := range their {
		if f := files[c.Path]; f != nil {
			f.theirs = c.New
			if f.base.Mode == "" {
				f.base = c.Old
			}
		} else {
			*at(c.Path) = file{base: c.Old, ours: c.Old, theirs: c.New}
		}
	}
	bad := map[string]bool{}
	// A file which one side renames takes the changes of the other one.
	movedTo := [2]map[string]string{{}, {}}
	for i, l := range [][]Change{mine, their} {
		pairs, err := r.renames(ctx, l)
		if err != nil {
			return nil, err
		}
		for _, p := range pairs {
			if p.From != "" {
				movedTo[i][p.From] = p.Path
			}
		}
	}
	for i := range movedTo {
		for from, to := range movedTo[i] {
			f := files[from]
			other := movedTo[1-i][from]
			if other == to {
				files[to].base = f.base
				delete(files, from)
				continue
			}
			if other != "" { // two names for a file
				if i == 0 {
					bad[from], bad[to], bad[other] = true, true, true
				}
				continue
			}
			there := &f.theirs
			if i == 1 {
				there = &f.ours
			}
			if there.same(f.base) {
				continue
			}
			if there.Mode == "" { // renamed on one side, deleted on the other
				bad[to] = true
				delete(files, from)
				continue
			}
			t := files[to]
			free := &t.theirs
			if i == 1 {
				free = &t.ours
			}
			if free.Mode != "" { // the other side has made a file there
				bad[to] = true
				continue
			}
			t.base, *free, t.moved = f.base, *there, true
			delete(files, from)
		}
	}
	var ask []string
	for _, f := range files {
		if !f.ours.same(f.theirs) && !f.ours.same(f.base) && !f.theirs.same(f.base) {
			for _, e := range []Entry{f.base, f.ours, f.theirs} {
				if e.Mode != "" && e.Mode != Link {
					ask = append(ask, e.SHA)
				}
			}
		}
	}
	blobs, err := r.blobs(ctx, ask, scion.MaxText)
	if err != nil {
		return nil, err
	}
	out := &Merged{}
	edits := map[string]Entry{}
	for p, f := range files {
		take, conflict, made := settle(f.base, f.ours, f.theirs, blobs)
		if made != nil {
			out.News = append(out.News, *made)
		}
		if conflict {
			bad[p] = true
		}
		if f.moved || !take.same(f.ours) || f.ours.Mode == "" {
			edits[p] = take
		}
	}
	for i := range movedTo { // what has left its old name
		for from := range movedTo[i] {
			if files[from] == nil {
				edits[from] = Entry{}
			}
		}
	}
	// A file can't be where the other side has a directory.
	kept := map[string]bool{}
	for p, e := range edits {
		if e.Mode != "" {
			for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
				kept[dir] = true
			}
		}
	}
	for p, e := range edits {
		if e.Mode == "" {
			continue
		}
		if kept[p] {
			bad[p] = true
			delete(edits, p)
			continue
		}
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			x, err := r.At(ctx, []string{ours}, dir)
			if err != nil {
				return nil, err
			}
			if x[0].Mode == Dir {
				break
			}
			if gone, ok := edits[dir]; x[0].Mode != "" && (!ok || gone.Mode != "") {
				bad[dir] = true
				delete(edits, p)
				break
			}
		}
		if x, err := r.At(ctx, []string{ours}, p); err != nil {
			return nil, err
		} else if x[0].Mode == Dir {
			inside, err := r.Walk(ctx, x[0].SHA, p, false)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(inside, func(i Item) bool { e, ok := edits[i.Path]; return !ok || e.Mode != "" }) {
				bad[p] = true
				delete(edits, p)
			}
		}
	}
	var news []Object
	if out.Tree, news, err = r.Edit(ctx, ours, edits); err != nil {
		return nil, err
	}
	out.News = append(out.News, news...)
	for p := range bad {
		out.Conflicts = append(out.Conflicts, p)
	}
	slices.Sort(out.Conflicts)
	return out, nil
}

// settle merges a file. A conflict also gives something: what a merge of several bases goes on with.
func settle(base, ours, theirs Entry, blobs map[string][]byte) (take Entry, conflict bool, made *Object) {
	switch {
	case ours.same(theirs) || theirs.same(base):
		return ours, false, nil
	case ours.same(base):
		return theirs, false, nil
	case ours.Mode == "" || theirs.Mode == "":
		return Entry{Mode: cmp.Or(ours.Mode, theirs.Mode), SHA: cmp.Or(ours.SHA, theirs.SHA)}, true, nil
	}
	mode := ours.Mode
	if ours.Mode == base.Mode {
		mode = theirs.Mode
	}
	modes := ours.Mode != theirs.Mode && ours.Mode != base.Mode && theirs.Mode != base.Mode
	if ours.SHA == theirs.SHA {
		return Entry{Mode: mode, SHA: ours.SHA}, modes, nil
	}
	if kindOf(ours.Mode) != File || kindOf(theirs.Mode) != File {
		if ours.SHA == base.SHA && kindOf(ours.Mode) == kindOf(theirs.Mode) {
			return theirs, false, nil
		}
		return ours, true, nil
	}
	if theirs.SHA == base.SHA {
		return Entry{Mode: mode, SHA: ours.SHA}, modes, nil
	}
	if ours.SHA == base.SHA {
		return Entry{Mode: mode, SHA: theirs.SHA}, modes, nil
	}
	x, y := blobs[ours.SHA], blobs[theirs.SHA]
	var z []byte
	if kindOf(base.Mode) == File {
		z = blobs[base.SHA]
	}
	if x == nil || y == nil || Binary(x) || Binary(y) || Binary(z) {
		return ours, true, nil
	}
	text, regions := scion.MergeText(z, x, y)
	if len(regions) > 0 {
		text = scion.Marked(z, x, y)
	}
	o := New(Blob, text)
	return Entry{Mode: mode, SHA: o.SHA}, modes || len(regions) > 0, &o
}

// EncodeCommit writes a commit.
func EncodeCommit(tree string, parents []string, author, committer Person, message string) Object {
	var b strings.Builder
	b.WriteString("tree " + tree + "\n")
	for _, p := range parents {
		if p != "" {
			b.WriteString("parent " + p + "\n")
		}
	}
	b.WriteString("author " + author.String() + "\ncommitter " + committer.String() + "\n\n" + message)
	return New(Commit, []byte(b.String()))
}

// CleanName removes from a name what git doesn't take.
func CleanName(s string) string {
	s = strings.Map(func(c rune) rune {
		if c == '<' || c == '>' || c == '\n' || c == 0 {
			return -1
		}
		return c
	}, s)
	return strings.TrimFunc(s, func(c rune) bool { return c <= 32 || strings.ContainsRune(`.,:;<>"\'`, c) })
}
