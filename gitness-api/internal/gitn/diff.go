package gitn

import (
	"bytes"
	"cmp"
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
)

// FileDiff is a file of a comparison. The modes are "0" for a side without the file.
type FileDiff struct {
	OldPath, NewPath   string
	OldMode, NewMode   string
	Text               []byte // from the first @@
	Added, Deleted     int
	New, Gone, Renamed bool
	Binary, Large      bool
}

const (
	// maxDiffText is the size over which the text of a file isn't compared.
	maxDiffText = 20 << 20
	// renameLimit is the one of git: over it, only the files which didn't change are followed.
	renameLimit = 1000
)

// Diff compares two directories, with the renames.
func (r Repo) Diff(ctx context.Context, from, to string, paths ...string) ([]FileDiff, error) {
	l, err := r.Compare(ctx, from, to, paths...)
	if err != nil {
		return nil, err
	}
	pairs, err := r.renames(ctx, l)
	if err != nil {
		return nil, err
	}
	out := make([]FileDiff, 0, len(pairs))
	for part := range slices.Chunk(pairs, 200) {
		var ask []string
		for _, p := range part {
			for _, e := range []Entry{p.Old, p.New} {
				if e.Mode != "" && e.Mode != Link {
					ask = append(ask, e.SHA)
				}
			}
		}
		blobs, err := r.blobs(ctx, ask, maxDiffText)
		if err != nil {
			return nil, err
		}
		for _, p := range part {
			out = append(out, patch(p, blobs))
		}
	}
	return out, nil
}

// blobs reads files. The ones over a size are absent.
func (r Repo) blobs(ctx context.Context, shas []string, limit int64) (map[string][]byte, error) {
	slices.Sort(shas)
	shas = slices.Compact(shas)
	out := map[string][]byte{}
	if len(shas) == 0 {
		return out, nil
	}
	sizes, err := r.DB.Sizes(ctx, shas)
	if err != nil {
		return nil, err
	}
	shas = slices.DeleteFunc(shas, func(s string) bool { return sizes[s].Kind != Blob || sizes[s].Size > limit })
	for part := range slices.Chunk(shas, 500) {
		l, err := r.DB.Read(ctx, part)
		if err != nil {
			return nil, err
		}
		for s, o := range l {
			out[s] = append([]byte{}, o.Data...)
		}
	}
	return out, nil
}

type renamed struct {
	From string
	Change
}

func patch(p renamed, blobs map[string][]byte) FileDiff {
	f := FileDiff{OldPath: cmp.Or(p.From, p.Path), NewPath: p.Path, OldMode: cmp.Or(p.Old.Mode, "0"), NewMode: cmp.Or(p.New.Mode, "0"),
		New: p.Old.Mode == "", Gone: p.New.Mode == "", Renamed: p.From != ""}
	if p.Old.SHA == p.New.SHA {
		return f
	}
	read := func(e Entry) []byte {
		switch e.Mode {
		case "":
			return nil
		case Link:
			return []byte("Subproject commit " + e.SHA + "\n")
		}
		b, ok := blobs[e.SHA]
		if !ok {
			f.Large = true
		}
		return b
	}
	old, now := read(p.Old), read(p.New)
	if f.Binary = Binary(old) || Binary(now); f.Binary || f.Large {
		return f
	}
	f.Text, f.Added, f.Deleted = unified(old, now, 3)
	return f
}

// unified writes the hunks between two texts.
func unified(old, now []byte, context int) (text []byte, added, deleted int) {
	a, b := diffLines(old, now)
	l := runs(a, b)
	var out bytes.Buffer
	line := func(tag byte, s []byte) {
		out.WriteByte(tag)
		out.Write(s)
		if !bytes.HasSuffix(s, []byte("\n")) {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
	numbers := func(start, count int) string {
		if count == 0 {
			start--
		}
		if s := strconv.Itoa(start + 1); count != 1 {
			return s + "," + strconv.Itoa(count)
		} else {
			return s
		}
	}
	for i := 0; i < len(l); {
		last := i
		for last+1 < len(l) && l[last+1].a0-l[last].a1 <= 2*context {
			last++
		}
		a0, b0 := max(l[i].a0-context, 0), max(l[i].b0-context, 0)
		a1, b1 := min(l[last].a1+context, len(a.lines)), min(l[last].b1+context, len(b.lines))
		out.WriteString("@@ -" + numbers(a0, a1-a0) + " +" + numbers(b0, b1-b0) + " @@")
		if t := title(a.lines, a0); len(t) > 0 {
			out.WriteByte(' ')
			out.Write(t)
		}
		out.WriteByte('\n')
		at := a0
		for ; i <= last; i++ {
			for ; at < l[i].a0; at++ {
				line(' ', a.lines[at])
			}
			for ; at < l[i].a1; at++ {
				line('-', a.lines[at])
				deleted++
			}
			for j := l[i].b0; j < l[i].b1; j++ {
				line('+', b.lines[j])
				added++
			}
		}
		for ; at < a1; at++ {
			line(' ', a.lines[at])
		}
	}
	return out.Bytes(), added, deleted
}

// renames puts together the files which are gone and the ones which look like them.
func (r Repo) renames(ctx context.Context, l []Change) ([]renamed, error) {
	var gone, made []int
	out := make([]renamed, 0, len(l))
	for _, c := range l {
		if c.Old.Mode != "" && c.New.Mode != "" && kindOf(c.Old.Mode) != kindOf(c.New.Mode) { // a link instead of a file
			out = append(out, renamed{"", Change{c.Path, c.Old, Entry{}}}, renamed{"", Change{c.Path, Entry{}, c.New}})
			continue
		}
		out = append(out, renamed{"", c})
	}
	for i, c := range out {
		if c.New.Mode == "" {
			gone = append(gone, i)
		} else if c.Old.Mode == "" {
			made = append(made, i)
		}
	}
	if len(gone) == 0 || len(made) == 0 {
		return out, nil
	}
	used, from := map[int]bool{}, map[int]int{}
	take := func(src, dst int) { used[src] = true; from[dst] = src }
	// First the same contents: the ones with the same name are preferred.
	bySHA := map[string][]int{}
	for _, i := range gone {
		bySHA[out[i].Old.SHA] = append(bySHA[out[i].Old.SHA], i)
	}
	for _, d := range made {
		best := -1
		for _, s := range bySHA[out[d].New.SHA] {
			if used[s] || kindOf(out[s].Old.Mode) != kindOf(out[d].New.Mode) {
				continue
			}
			if best < 0 || path.Base(out[s].Path) == path.Base(out[d].Path) && path.Base(out[best].Path) != path.Base(out[d].Path) {
				best = s
			}
		}
		if best >= 0 {
			take(best, d)
		}
	}
	left := func(l []int, done func(int) bool) []int { return slices.DeleteFunc(slices.Clone(l), done) }
	regular := func(m string) bool { return m == File || m == Executable }
	src := left(gone, func(i int) bool { return used[i] || !regular(out[i].Old.Mode) })
	dst := left(made, func(i int) bool { _, ok := from[i]; return ok || !regular(out[i].New.Mode) })
	if len(src) > 0 && len(dst) > 0 && len(src)*len(dst) <= renameLimit*renameLimit {
		var ask []string
		for _, i := range src {
			ask = append(ask, out[i].Old.SHA)
		}
		for _, i := range dst {
			ask = append(ask, out[i].New.SHA)
		}
		blobs, err := r.blobs(ctx, ask, maxDiffText)
		if err != nil {
			return nil, err
		}
		marks := map[string]map[uint32]int{}
		mark := func(sha string) map[uint32]int {
			if marks[sha] == nil {
				marks[sha] = fingerprint(blobs[sha])
			}
			return marks[sha]
		}
		type pair struct{ src, dst, score, name int }
		var pairs []pair
		for _, d := range dst {
			for _, s := range src {
				x, y := blobs[out[s].Old.SHA], blobs[out[d].New.SHA]
				if x == nil || y == nil || len(x) == 0 || len(y) == 0 || min(len(x), len(y))*2 < max(len(x), len(y)) {
					continue
				}
				score := similar(mark(out[s].Old.SHA), mark(out[d].New.SHA)) * 60000 / max(len(x), len(y))
				if score >= 30000 {
					name := 0
					if path.Base(out[s].Path) == path.Base(out[d].Path) {
						name = 1
					}
					pairs = append(pairs, pair{s, d, score, name})
				}
			}
		}
		slices.SortStableFunc(pairs, func(a, b pair) int { return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.name, a.name)) })
		for _, p := range pairs {
			if _, ok := from[p.dst]; !ok && !used[p.src] {
				take(p.src, p.dst)
			}
		}
	}
	var l2 []renamed
	for i, c := range out {
		if used[i] {
			continue
		}
		if s, ok := from[i]; ok {
			c.From, c.Old = out[s].Path, out[s].Old
		}
		l2 = append(l2, c)
	}
	return l2, nil
}

func kindOf(mode string) string {
	if mode == Executable {
		return File
	}
	return mode
}

// fingerprint counts the bytes of each piece of a file: a line, or 64 bytes. It's the estimation git makes.
func fingerprint(b []byte) map[uint32]int {
	out, text := map[uint32]int{}, !Binary(b)
	var x, y uint32
	n := 0
	for i := range b {
		c := b[i]
		if text && c == '\r' && i+1 < len(b) && b[i+1] == '\n' {
			continue
		}
		old := x
		x = x<<7 ^ y>>25
		y = y<<7 ^ old>>25
		x += uint32(c)
		if n++; n < 64 && c != '\n' {
			continue
		}
		out[(x+y*0x61)%107927] += n
		x, y, n = 0, 0, 0
	}
	if n > 0 {
		out[(x+y*0x61)%107927] += n
	}
	return out
}

func similar(a, b map[uint32]int) (n int) {
	for k, x := range a {
		n += min(x, b[k])
	}
	return n
}

// Counts are the lines added and deleted by a commit, against its first parent. A merge has none.
func (r Repo) Counts(ctx context.Context, c *Info) (added, deleted int, err error) {
	if len(c.Parents) > 1 {
		return 0, 0, nil
	}
	from := EmptyTree
	if len(c.Parents) == 1 {
		n, err := r.node(ctx, c.Parents[0])
		if err != nil {
			return 0, 0, err
		}
		from = n.tree
	}
	l, err := r.Diff(ctx, from, c.Tree)
	for _, f := range l {
		added, deleted = added+f.Added, deleted+f.Deleted
	}
	return added, deleted, err
}

// Blamed is a line with the commit which wrote it. Path and Line are where it was there.
type Blamed struct {
	SHA, Path string
	Line      int
	Text      []byte
}

// Blame tells which commit wrote each line of a file, through its renames.
func (r Repo) Blame(ctx context.Context, sha, p string) ([]Blamed, error) {
	n, err := r.node(ctx, sha)
	if err != nil {
		return nil, err
	}
	l, err := r.At(ctx, []string{n.tree}, p)
	if err != nil {
		return nil, err
	}
	if l[0].Mode == "" || l[0].Mode == Dir || l[0].Mode == Link {
		return nil, ErrNotFound
	}
	text, err := r.One(ctx, Blob, l[0].SHA)
	if err != nil {
		return nil, err
	}
	lines := splitLines(text.Data)
	out := make([]Blamed, len(lines))
	// What a commit is asked for: the lines of its version of a file (key) and where they are in the result.
	type suspect struct {
		path  string
		entry Entry
		lines map[int]int
	}
	waiting := map[string][]*suspect{}
	q := &queue{less: func(a, b queued) bool {
		if a.n.generation != b.n.generation {
			return a.n.generation > b.n.generation
		}
		return byDate(a, b)
	}}
	give := func(sha string, s *suspect) error {
		if waiting[sha] == nil {
			n, err := r.node(ctx, sha)
			if err != nil {
				return err
			}
			q.add(sha, n)
		}
		for _, x := range waiting[sha] {
			if x.path == s.path {
				for k, v := range s.lines { // two children may have the same line of it
					if old, ok := x.lines[k]; ok && old != v {
						waiting[sha] = append(waiting[sha], &suspect{s.path, s.entry, map[int]int{k: v}})
						continue
					}
					x.lines[k] = v
				}
				return nil
			}
		}
		waiting[sha] = append(waiting[sha], s)
		return nil
	}
	all := map[int]int{}
	for i := range lines {
		all[i] = i
	}
	if err := give(sha, &suspect{strings.Trim(p, "/"), l[0], all}); err != nil {
		return nil, err
	}
	w := map[string]*walker{}
	for q.Len() > 0 {
		x := q.next()
		list := waiting[x.sha]
		delete(waiting, x.sha)
		for _, s := range list {
			if w[s.path] == nil {
				w[s.path] = &walker{r: r, o: LogOptions{Path: s.path}, entries: map[string]Entry{}}
			}
			type origin struct {
				sha  string
				path string
				e    Entry
			}
			var from []origin
			for _, parent := range x.n.parents {
				e, err := w[s.path].entry(ctx, parent)
				if err != nil {
					return nil, err
				}
				if e.Mode != "" && e.Mode != Dir && e.Mode != Link {
					from = append(from, origin{parent, s.path, e})
				} else if o, ok, err := r.before(ctx, parent, x.n.tree, s.path); err != nil {
					return nil, err
				} else if ok {
					from = append(from, origin{parent, o.From, o.Old})
				}
			}
			if i := slices.IndexFunc(from, func(o origin) bool { return o.e.SHA == s.entry.SHA }); i >= 0 {
				if err := give(from[i].sha, &suspect{from[i].path, from[i].e, s.lines}); err != nil {
					return nil, err
				}
				continue
			}
			for _, o := range from {
				if len(s.lines) == 0 {
					break
				}
				both, err := r.DB.Read(ctx, []string{o.e.SHA, s.entry.SHA})
				if err != nil {
					return nil, err
				}
				a, b := diffLines(both[o.e.SHA].Data, both[s.entry.SHA].Data)
				moved := map[int]int{}
				for i, j := 0, 0; i < len(a.lines) || j < len(b.lines); {
					switch {
					case i < len(a.lines) && a.is(i):
						i++
					case j < len(b.lines) && b.is(j):
						j++
					default:
						if where, ok := s.lines[j]; ok {
							moved[i] = where
							delete(s.lines, j)
						}
						i, j = i+1, j+1
					}
				}
				if len(moved) > 0 {
					if err := give(o.sha, &suspect{o.path, o.e, moved}); err != nil {
						return nil, err
					}
				}
			}
			for line, where := range s.lines {
				out[where] = Blamed{x.sha, s.path, line + 1, lines[where]}
			}
		}
	}
	return out, nil
}

// before finds the name a file had in a parent.
func (r Repo) before(ctx context.Context, parent, tree, p string) (renamed, bool, error) {
	n, err := r.node(ctx, parent)
	if err != nil {
		return renamed{}, false, err
	}
	l, err := r.Compare(ctx, n.tree, tree)
	if err != nil {
		return renamed{}, false, err
	}
	l = slices.DeleteFunc(l, func(c Change) bool { return c.New.Mode != "" && c.Path != p })
	pairs, err := r.renames(ctx, l)
	if err != nil {
		return renamed{}, false, err
	}
	for _, x := range pairs {
		if x.Path == p && x.From != "" {
			return x, true, nil
		}
	}
	return renamed{}, false, nil
}
