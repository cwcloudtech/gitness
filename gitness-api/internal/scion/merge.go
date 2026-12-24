package scion

// The merges by lines are the ones of https://github.com/CarterT27/scion, rewritten in Go: two
// servers must find the same conflicts.

import (
	"bytes"
	"cmp"
	"slices"
)

// Binary is git's rule: a zero in the first bytes.
func Binary(b []byte) bool { return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 }

func lines(b []byte) [][]byte {
	l := bytes.SplitAfter(b, []byte("\n"))
	if len(l[len(l)-1]) == 0 {
		l = l[:len(l)-1]
	}
	return l
}

// span is a changed run: [a0,a1) of the old lines becomes [b0,b1) of the new ones.
type span struct{ a0, a1, b0, b1 int }

// block is how many rounds are kept between two saved ones: the memory of a big difference
// stays small, for one more computation of each round.
const block = 64

// diffLines is Myers' algorithm. Which of the shortest scripts it takes is part of the
// protocol, since it decides what conflicts.
func diffLines(x, y [][]byte) []span {
	// The lines become numbers, much faster to compare.
	ids := map[string]int{}
	number := func(l [][]byte) []int {
		out := make([]int, len(l))
		for i, s := range l {
			n, ok := ids[string(s)]
			if !ok {
				n = len(ids)
				ids[string(s)] = n
			}
			out[i] = n
		}
		return out
	}
	a, b := number(x), number(y)
	n, m := len(a), len(b)
	at := func(row []int, d, k int) int { // the furthest point of the diagonal k in the round d
		if i := (k + d) / 2; k+d >= 0 && i < len(row) {
			return row[i]
		}
		return 0
	}
	round := func(prev []int, d int) (row []int, done bool) {
		row = make([]int, 0, d+1)
		for k := -d; k <= d; k += 2 {
			i := 0
			if d > 0 {
				if k == -d || k != d && at(prev, d-1, k-1) < at(prev, d-1, k+1) {
					i = at(prev, d-1, k+1)
				} else {
					i = at(prev, d-1, k-1) + 1
				}
			}
			j := i - k
			for i < n && j < m && a[i] == b[j] {
				i, j = i+1, j+1
			}
			row = append(row, i)
			if i >= n && j >= m {
				return row, true
			}
		}
		return row, false
	}
	var saved, rows [][]int
	last, start := 0, 0
	for d, prev := 0, []int(nil); ; d++ {
		row, done := round(prev, d)
		if done {
			last = d
			break
		}
		if d%block == 0 {
			saved, rows, start = append(saved, row), rows[:0:0], d
		}
		rows, prev = append(rows, row), row
	}
	value := func(d, k int) int {
		if d < start {
			start = d / block * block
			rows = [][]int{saved[d/block]}
			for r := start + 1; r < start+block; r++ {
				row, _ := round(rows[len(rows)-1], r)
				rows = append(rows, row)
			}
		}
		return at(rows[d-start], d, k)
	}
	// Back from the end: the runs come in reverse.
	var out []span
	add := func(s span) {
		if len(out) > 0 {
			if l := &out[len(out)-1]; l.a0 == s.a1 && l.b0 == s.b1 {
				l.a0, l.b0 = s.a0, s.b0
				return
			}
		}
		out = append(out, s)
	}
	i, j := n, m
	for d := last; d > 0; d-- {
		k := i - j
		pk := k - 1
		if k == -d || k != d && value(d-1, k-1) < value(d-1, k+1) {
			pk = k + 1
		}
		pi := value(d-1, pk)
		pj := pi - pk
		if pk > k { // an insertion, then equal lines
			add(span{pi, pi, pj, pj + 1})
		} else {
			add(span{pi, pi + 1, pj, pj})
		}
		i, j = pi, pj
	}
	slices.Reverse(out)
	return out
}

// Hunk is a changed part of a text, with its context. The first byte of a line is ' ', '-' or '+'.
type Hunk struct {
	OldStart, OldLines, NewStart, NewLines uint32
	Lines                                  [][]byte
}

// Hunks compares two texts, with that many lines around the changes.
func Hunks(old, new []byte, context int) []Hunk {
	a, b := lines(old), lines(new)
	spans := diffLines(a, b)
	var out []Hunk
	for i := 0; i < len(spans); {
		j := i + 1
		for j < len(spans) && spans[j].a0-spans[j-1].a1 <= 2*context {
			j++
		}
		first, last := spans[i], spans[j-1]
		pre, post := min(context, first.a0), min(context, len(a)-last.a1)
		a0, a1, b0, b1 := first.a0-pre, last.a1+post, first.b0-pre, last.b1+post
		h := Hunk{OldStart: u32(a0), OldLines: u32(a1 - a0), NewStart: u32(b0), NewLines: u32(b1 - b0)}
		if a1 > a0 {
			h.OldStart++
		}
		if b1 > b0 {
			h.NewStart++
		}
		put := func(tag byte, l [][]byte) {
			for _, s := range l {
				h.Lines = append(h.Lines, append([]byte{tag}, s...))
			}
		}
		pos := a0
		for _, s := range spans[i:j] {
			put(' ', a[pos:s.a0])
			put('-', a[s.a0:s.a1])
			put('+', b[s.b0:s.b1])
			pos = s.a1
		}
		put(' ', a[pos:a1])
		out = append(out, h)
		i = j
	}
	return out
}

// Region is a conflict in a text: lines from 0, the end excluded.
type Region struct{ BaseStart, BaseEnd, OursStart, OursEnd, TheirsStart, TheirsEnd uint32 }

// MergeText is a three-way merge by lines. The regions are the conflicts; without any, the
// text is the result.
func MergeText(base, ours, theirs []byte) (text []byte, conflicts []Region) {
	text, conflicts = merge(base, ours, theirs)
	if len(conflicts) > 0 {
		return nil, conflicts
	}
	return text, nil
}

// Marked is the text of a merge, whose conflicts are between markers for a person to solve.
func Marked(base, ours, theirs []byte) []byte {
	text, _ := merge(base, ours, theirs)
	return text
}

func merge(base, ours, theirs []byte) (text []byte, conflicts []Region) {
	b, o, t := lines(base), lines(ours), lines(theirs)
	type hunk struct {
		span
		side int
	}
	var all []hunk
	for side, l := range [][][]byte{o, t} {
		for _, s := range diffLines(b, l) {
			all = append(all, hunk{s, side})
		}
	}
	slices.SortStableFunc(all, func(x, y hunk) int { return cmp.Or(cmp.Compare(x.a0, y.a0), cmp.Compare(x.a1, y.a1)) })
	// render is a side on [start,end) of the base, and its lines there.
	render := func(l [][]byte, spans []span, start, end int) (text [][]byte, from, to int) {
		pos := start
		for _, s := range spans {
			text = append(append(text, b[pos:s.a0]...), l[s.b0:s.b1]...)
			pos = s.a1
		}
		first, last := spans[0], spans[len(spans)-1]
		return append(text, b[pos:end]...), first.b0 - (first.a0 - start), last.b1 + end - last.a1
	}
	var out [][]byte
	pos := 0
	for i := 0; i < len(all); {
		start, end := all[i].a0, all[i].a1
		var spans [2][]span
		for ; i < len(all) && all[i].a0 <= end; i++ {
			end = max(end, all[i].a1)
			spans[all[i].side] = append(spans[all[i].side], all[i].span)
		}
		out = append(out, b[pos:start]...)
		pos = end
		var texts [2][][]byte
		var r Region
		if len(spans[0]) > 0 {
			l, from, to := render(o, spans[0], start, end)
			texts[0], r.OursStart, r.OursEnd = l, u32(from), u32(to)
		}
		if len(spans[1]) > 0 {
			l, from, to := render(t, spans[1], start, end)
			texts[1], r.TheirsStart, r.TheirsEnd = l, u32(from), u32(to)
		}
		switch {
		case len(spans[1]) == 0 || len(spans[0]) > 0 && slices.EqualFunc(texts[0], texts[1], bytes.Equal):
			out = append(out, texts[0]...)
		case len(spans[0]) == 0:
			out = append(out, texts[1]...)
		default:
			r.BaseStart, r.BaseEnd = u32(start), u32(end)
			conflicts = append(conflicts, r)
			for _, part := range []struct {
				mark  string
				lines [][]byte
			}{{"<<<<<<< ours\n", texts[0]}, {"||||||| base\n", b[start:end]}, {"=======\n", texts[1]}, {">>>>>>> theirs\n", nil}} {
				if n := len(out); n > 0 && !bytes.HasSuffix(out[n-1], []byte("\n")) {
					out[n-1] = append(bytes.Clone(out[n-1]), '\n')
				}
				out = append(append(out, []byte(part.mark)), part.lines...)
			}
		}
	}
	return bytes.Join(append(out, b[pos:]...), nil), conflicts
}

// Conflict is a path which can't be merged. The kind is add_add, modify_delete, symlink,
// binary, file_directory or content.
type Conflict struct {
	Path               string
	Kind               string
	Base, Ours, Theirs *Info
	Regions            []Region
}

// Report is why a rebase or a merge failed, with what could be merged.
type Report struct {
	Clean     []Change
	Conflicts []Conflict
}

// Classify decides a path from its three sides alone. An empty kind with content true needs
// the three texts.
func Classify(b, o, t *Info) (take *Info, kind string, content bool) {
	switch {
	case Same(o, b):
		return t, "", false
	case Same(t, b), Same(o, t):
		return o, "", false
	case b == nil:
		return nil, "add_add", false
	case o == nil || t == nil:
		return nil, "modify_delete", false
	case b.Mode == Symlink || o.Mode == Symlink || t.Mode == Symlink:
		return nil, "symlink", false
	}
	return nil, "", true
}

// MergeMode merges the executable bit.
func MergeMode(b, o, t Mode) Mode {
	if o == b {
		return t
	}
	return o
}
