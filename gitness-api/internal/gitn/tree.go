package gitn

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strings"
)

// The modes of git.
const (
	Dir        = "40000"
	File       = "100644"
	Executable = "100755"
	Symlink    = "120000"
	Link       = "160000" // a submodule
)

// Entry is a line of a directory.
type Entry struct{ Mode, Name, SHA string }

// Kind is the kind of its object.
func (e Entry) Kind() string {
	switch e.Mode {
	case Dir:
		return Tree
	case Link:
		return Commit
	}
	return Blob
}

func (e Entry) same(o Entry) bool { return e.Mode == o.Mode && e.SHA == o.SHA }

// ParseTree reads a directory.
func ParseTree(data []byte) (out []Entry, err error) {
	for len(data) > 0 {
		mode, rest, ok := bytes.Cut(data, []byte(" "))
		name, rest, ok2 := bytes.Cut(rest, []byte{0})
		if !ok || !ok2 || len(rest) < 20 {
			return nil, fmt.Errorf("damaged tree")
		}
		m := strings.TrimLeft(string(mode), "0")
		if m == "100664" { // very old commits
			m = File
		}
		out = append(out, Entry{m, string(name), hex.EncodeToString(rest[:20])})
		data = rest[20:]
	}
	return out, nil
}

// EncodeTree sorts and writes a directory.
func EncodeTree(l []Entry) []byte {
	key := func(e Entry) string {
		if e.Mode == Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	l = slices.Clone(l)
	slices.SortFunc(l, func(a, b Entry) int { return strings.Compare(key(a), key(b)) })
	var b bytes.Buffer
	for _, e := range l {
		id, _ := hex.DecodeString(e.SHA)
		b.WriteString(e.Mode + " " + e.Name + "\x00")
		b.Write(id)
	}
	return b.Bytes()
}

// Trees reads directories.
func (r Repo) Trees(ctx context.Context, shas []string) (map[string][]Entry, error) {
	out := map[string][]Entry{}
	var ask []string
	for _, s := range shas {
		if s == EmptyTree || s == "" {
			out[s] = nil
		} else {
			ask = append(ask, s)
		}
	}
	slices.Sort(ask)
	for part := range slices.Chunk(slices.Compact(ask), 2000) {
		l, err := r.DB.Read(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, s := range part {
			o, ok := l[s]
			if !ok || o.Kind != Tree {
				return nil, fmt.Errorf("tree %s: %w", s, ErrNotFound)
			}
			if out[s], err = ParseTree(o.Data); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func find(l []Entry, name string) (Entry, bool) {
	for _, e := range l {
		if e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

// At finds a path in many directories at once: the same place of the result has the entry, without a
// mode when there's none.
func (r Repo) At(ctx context.Context, roots []string, p string) ([]Entry, error) {
	out := make([]Entry, len(roots))
	for i, s := range roots {
		out[i] = Entry{Mode: Dir, SHA: s}
	}
	if p = strings.Trim(p, "/"); p == "" {
		return out, nil
	}
	for name := range strings.SplitSeq(p, "/") {
		var ask []string
		for _, e := range out {
			if e.Mode == Dir {
				ask = append(ask, e.SHA)
			}
		}
		l, err := r.Trees(ctx, ask)
		if err != nil {
			return nil, err
		}
		for i, e := range out {
			if out[i] = (Entry{}); e.Mode == Dir {
				out[i], _ = find(l[e.SHA], name)
			}
		}
	}
	return out, nil
}

// Item is an entry with its whole path.
type Item struct {
	Entry
	Path string
}

// Walk lists what is under a directory, in the order of git. dirs also gives the directories.
func (r Repo) Walk(ctx context.Context, root, prefix string, dirs bool) ([]Item, error) {
	// By level, for the database to be asked a few times only.
	below := map[string][]Entry{}
	for level := []string{root}; len(level) > 0; {
		l, err := r.Trees(ctx, level)
		if err != nil {
			return nil, err
		}
		var next []string
		for s, entries := range l {
			below[s] = entries
			for _, e := range entries {
				if _, ok := below[e.SHA]; e.Mode == Dir && !ok {
					next = append(next, e.SHA)
				}
			}
		}
		level = next
	}
	var out []Item
	var walk func(sha, prefix string)
	walk = func(sha, prefix string) {
		for _, e := range below[sha] {
			p := path.Join(prefix, e.Name)
			if e.Mode != Dir || dirs {
				out = append(out, Item{e, p})
			}
			if e.Mode == Dir {
				walk(e.SHA, p)
			}
		}
	}
	walk(root, prefix)
	return out, nil
}

// Change is a file which isn't the same in two directories. A side without a mode doesn't have it.
type Change struct {
	Path     string
	Old, New Entry
}

// Compare lists the files which change between two directories, by their path. Without paths, all of them.
func (r Repo) Compare(ctx context.Context, a, b string, paths ...string) ([]Change, error) {
	type pair struct{ dir, a, b string }
	wanted := func(p string, dir bool) bool {
		return len(paths) == 0 || slices.ContainsFunc(paths, func(x string) bool {
			x = strings.Trim(x, "/")
			return x == "" || p == x || strings.HasPrefix(p, x+"/") || dir && strings.HasPrefix(x, p+"/")
		})
	}
	var out []Change
	for level := []pair{{"", a, b}}; len(level) > 0; {
		var ask []string
		level = slices.DeleteFunc(level, func(x pair) bool { return x.a == x.b })
		for _, x := range level {
			ask = append(ask, x.a, x.b)
		}
		l, err := r.Trees(ctx, ask)
		if err != nil {
			return nil, err
		}
		var next []pair
		for _, x := range level {
			old := map[string]Entry{}
			for _, e := range l[x.a] {
				old[e.Name] = e
			}
			each := func(name string, o, n Entry) {
				if o.same(n) {
					return
				}
				p := path.Join(x.dir, name)
				sub := pair{dir: p}
				if o.Mode == Dir {
					sub.a, o = o.SHA, Entry{}
				}
				if n.Mode == Dir {
					sub.b, n = n.SHA, Entry{}
				}
				if (sub.a != "" || sub.b != "") && wanted(p, true) {
					next = append(next, sub)
				}
				if (o.Mode != "" || n.Mode != "") && wanted(p, false) {
					out = append(out, Change{p, o, n})
				}
			}
			for _, n := range l[x.b] {
				o := old[n.Name]
				delete(old, n.Name)
				each(n.Name, o, n)
			}
			for name, o := range old {
				each(name, o, Entry{})
			}
		}
		level = next
	}
	slices.SortFunc(out, func(x, y Change) int { return strings.Compare(x.Path, y.Path) })
	return out, nil
}

// Edit changes files of a directory, and gives the new one with the objects to write. An entry without a
// mode deletes its file. The directories which become empty go.
func (r Repo) Edit(ctx context.Context, root string, files map[string]Entry) (string, []Object, error) {
	var news []Object
	var build func(sha string, files map[string]Entry) ([]Entry, error)
	build = func(sha string, files map[string]Entry) ([]Entry, error) {
		l, err := r.Trees(ctx, []string{sha})
		if err != nil {
			return nil, err
		}
		entries := map[string]Entry{}
		for _, e := range l[sha] {
			entries[e.Name] = e
		}
		below := map[string]map[string]Entry{}
		var here []string
		for p, e := range files {
			name, rest, deeper := strings.Cut(p, "/")
			if deeper {
				if below[name] == nil {
					below[name] = map[string]Entry{}
				}
				below[name][rest] = e
				continue
			}
			here = append(here, name)
			if e.Mode == "" {
				if entries[name].Mode != Dir {
					delete(entries, name)
				}
				continue
			}
			e.Name = name
			entries[name] = e
		}
		for name, l := range below {
			old := entries[name]
			if old.Mode != Dir {
				if old.Mode != "" && slices.Contains(here, name) && !slices.ContainsFunc(entriesOf(l), func(e Entry) bool { return e.Mode != "" }) {
					continue // a file took the place of the directory
				}
				old = Entry{}
			}
			sub, err := build(old.SHA, l)
			if err != nil {
				return nil, err
			}
			if len(sub) == 0 {
				if entries[name].Mode == Dir {
					delete(entries, name)
				}
				continue
			}
			o := New(Tree, EncodeTree(sub))
			news = append(news, o)
			entries[name] = Entry{Dir, name, o.SHA}
		}
		return entriesOf(entries), nil
	}
	l, err := build(root, files)
	if err != nil {
		return "", nil, err
	}
	o := New(Tree, EncodeTree(l))
	return o.SHA, append(news, o), nil
}

func entriesOf(m map[string]Entry) []Entry {
	out := make([]Entry, 0, len(m))
	for _, e := range m {
		out = append(out, e)
	}
	return out
}
