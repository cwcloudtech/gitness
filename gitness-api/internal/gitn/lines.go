package gitn

import "bytes"

func splitLines(b []byte) [][]byte {
	l := bytes.SplitAfter(b, []byte("\n"))
	if len(l[len(l)-1]) == 0 {
		l = l[:len(l)-1]
	}
	return l
}

// Binary is the rule of git: a zero in the first bytes.
func Binary(b []byte) bool { return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 }

// side is a file being compared: changed tells the lines which the other one doesn't have.
type side struct {
	lines   [][]byte
	ids     []int
	changed []bool // with one more on each end
}

func (s *side) is(i int) bool { return s.changed[i+1] }
func (s *side) set(i int)     { s.changed[i+1] = true }

// maxRounds stops the search of the shortest difference between two files which have little in common.
const maxRounds = 3000

// diffLines finds the lines which change.
func diffLines(old, now []byte) (a, b *side) {
	number := map[string]int{}
	read := func(data []byte) *side {
		s := &side{lines: splitLines(data)}
		s.ids, s.changed = make([]int, len(s.lines)), make([]bool, len(s.lines)+2)
		for i, l := range s.lines {
			n, ok := number[string(l)]
			if !ok {
				n = len(number)
				number[string(l)] = n
			}
			s.ids[i] = n
		}
		return s
	}
	a, b = read(old), read(now)
	start, endA, endB := 0, len(a.ids), len(b.ids)
	for start < endA && start < endB && a.ids[start] == b.ids[start] {
		start++
	}
	for endA > start && endB > start && a.ids[endA-1] == b.ids[endB-1] {
		endA, endB = endA-1, endB-1
	}
	// A line which the other side doesn't have has surely changed: the search goes without it.
	has := func(ids []int) []bool {
		out := make([]bool, len(number))
		for _, n := range ids {
			out[n] = true
		}
		return out
	}
	inA, inB := has(a.ids[start:endA]), has(b.ids[start:endB])
	keep := func(s *side, end int, other []bool) (at, ids []int) {
		for i := start; i < end; i++ {
			if other[s.ids[i]] {
				at, ids = append(at, i), append(ids, s.ids[i])
			} else {
				s.set(i)
			}
		}
		return at, ids
	}
	atA, x := keep(a, endA, inB)
	atB, y := keep(b, endB, inA)
	myers(x, y, a, b, atA, atB)
	compact(a, b)
	compact(b, a)
	return a, b
}

// myers marks the lines of the shortest script. Over maxRounds, what is left has all changed.
func myers(x, y []int, a, b *side, atA, atB []int) {
	n, m := len(x), len(y)
	limit := min(n+m, maxRounds)
	v := make([]int, 2*limit+3)
	off := limit + 1
	var trace [][]int32
	i, j, found := 0, 0, n == 0 && m == 0
	best, bestI, bestJ := -1, 0, 0
	for d := 0; d <= limit && !found; d++ {
		row := make([]int32, 0, d+1)
		for k := -d; k <= d; k += 2 {
			p := 0
			if d > 0 {
				if k == -d || k != d && v[off+k-1] < v[off+k+1] {
					p = v[off+k+1]
				} else {
					p = v[off+k-1] + 1
				}
			}
			q := p - k
			for p < n && q < m && q >= 0 && x[p] == y[q] {
				p, q = p+1, q+1
			}
			v[off+k] = p
			row = append(row, int32(min(p, 1<<30))) // #nosec G115 -- bounded
			if p <= n && q <= m && q >= 0 && p+q > best {
				best, bestI, bestJ = p+q, p, q
			}
			if p >= n && q >= m {
				i, j, found = n, m, true
			}
		}
		trace = append(trace, row)
	}
	if !found {
		i, j = bestI, bestJ
		for k := i; k < n; k++ {
			a.set(atA[k])
		}
		for k := j; k < m; k++ {
			b.set(atB[k])
		}
	}
	// Back from the end: which round reached each point.
	at := func(d, k int) int {
		if k < -d || k > d {
			return -1
		}
		return int(trace[d][(k+d)/2])
	}
	d := len(trace) - 1
	for d > 0 && !(abs(i-j) <= d && (d+i-j)%2 == 0 && at(d, i-j) >= i) {
		d--
	}
	for d > 0 && abs(i-j) <= d-2 && at(d-2, i-j) >= i {
		d -= 2
	}
	for ; d > 0; d-- {
		k := i - j
		if k == -d || k != d && at(d-1, k-1) < at(d-1, k+1) {
			i = at(d-1, k+1)
			j = i - k - 1
			if j >= 0 && j < m {
				b.set(atB[j])
			}
		} else {
			i = at(d-1, k-1)
			j = i - k + 1
			if i >= 0 && i < n {
				a.set(atA[i])
			}
		}
	}
}

func abs(n int) int { return max(n, -n) }

// group is a run of changed lines, maybe empty, between two lines which don't change.
type group struct{ start, end int }

func first(s *side) (g group) {
	for g.end < len(s.lines) && s.is(g.end) {
		g.end++
	}
	return g
}

func (g *group) next(s *side) bool {
	if g.end == len(s.lines) {
		return false
	}
	g.start = g.end + 1
	for g.end = g.start; s.is(g.end); g.end++ {
	}
	return true
}

func (g *group) previous(s *side) bool {
	if g.start == 0 {
		return false
	}
	g.end = g.start - 1
	for g.start = g.end; s.is(g.start - 1); g.start-- {
	}
	return true
}

func (g *group) down(s *side) bool {
	if g.end < len(s.lines) && s.ids[g.start] == s.ids[g.end] {
		s.changed[g.start+1], s.changed[g.end+1] = false, true
		g.start, g.end = g.start+1, g.end+1
		for s.is(g.end) {
			g.end++
		}
		return true
	}
	return false
}

func (g *group) up(s *side) bool {
	if g.start > 0 && s.ids[g.start-1] == s.ids[g.end-1] {
		g.start, g.end = g.start-1, g.end-1
		s.changed[g.start+1], s.changed[g.end+1] = true, false
		for s.is(g.start - 1) {
			g.start--
		}
		return true
	}
	return false
}

// compact slides the changes where a person would put them, with the rules of git's xdiff.
func compact(s, other *side) {
	g, o := first(s), first(other)
	for {
		if g.start != g.end {
			var size, earliest, matching int
			for {
				size, matching = g.end-g.start, -1
				for g.up(s) {
					o.previous(other)
				}
				earliest = g.end
				if o.end > o.start {
					matching = g.end
				}
				for g.down(s) {
					o.next(other)
					if o.end > o.start {
						matching = g.end
					}
				}
				if size == g.end-g.start {
					break
				}
			}
			switch {
			case g.end == earliest:
			case matching != -1:
				for o.end == o.start && g.up(s) {
					o.previous(other)
				}
			default:
				best, score := -1, split{}
				for shift := max(earliest, g.end-size-1, g.end-100); shift <= g.end; shift++ {
					x := split{}
					x.add(s, shift)
					x.add(s, shift-size)
					if best == -1 || x.compare(score) <= 0 {
						best, score = shift, x
					}
				}
				for g.end > best && g.up(s) {
					o.previous(other)
				}
			}
		}
		if !g.next(s) {
			return
		}
		o.next(other)
	}
}

type split struct{ indent, penalty int }

func (x split) compare(y split) int {
	c := 0
	if x.indent > y.indent {
		c = 60
	} else if x.indent < y.indent {
		c = -60
	}
	return c + x.penalty - y.penalty
}

func indentOf(line []byte) int {
	n := 0
	for _, c := range line {
		switch {
		case c == ' ':
			n++
		case c == '\t':
			n += 8 - n%8
		case c == '\n' || c == '\r' || c == '\v' || c == '\f':
		default:
			return n
		}
		if n >= 200 {
			return 200
		}
	}
	return -1
}

func (x *split) add(s *side, at int) {
	n := len(s.lines)
	end, indent := at >= n, -1
	if !end {
		indent = indentOf(s.lines[at])
	}
	before, blankBefore := -1, 0
	for i := at - 1; i >= 0; i-- {
		if before = indentOf(s.lines[i]); before != -1 {
			break
		}
		if blankBefore++; blankBefore == 20 {
			before = 0
			break
		}
	}
	after, blankAfter := -1, 0
	for i := at + 1; i < n; i++ {
		if after = indentOf(s.lines[i]); after != -1 {
			break
		}
		if blankAfter++; blankAfter == 20 {
			after = 0
			break
		}
	}
	if before == -1 && blankBefore == 0 {
		x.penalty++
	}
	if end {
		x.penalty += 21
	}
	if indent == -1 {
		blankAfter++
	} else {
		blankAfter = 0
	}
	blanks := blankBefore + blankAfter
	x.penalty += -30*blanks + 6*blankAfter
	if indent == -1 {
		indent = after
	}
	x.indent += indent
	pick := func(without, with int) int {
		if blanks != 0 {
			return with
		}
		return without
	}
	switch {
	case indent == -1 || before == -1 || indent == before:
	case indent > before:
		x.penalty += pick(-4, 10)
	case after != -1 && after > indent:
		x.penalty += pick(24, 17)
	default:
		x.penalty += pick(23, 17)
	}
}

// run is a change: the lines [a0,a1) become [b0,b1).
type run struct{ a0, a1, b0, b1 int }

func runs(a, b *side) (out []run) {
	i, j := 0, 0
	for i < len(a.lines) || j < len(b.lines) {
		r := run{i, i, j, j}
		for r.a1 < len(a.lines) && a.is(r.a1) {
			r.a1++
		}
		for r.b1 < len(b.lines) && b.is(r.b1) {
			r.b1++
		}
		if r.a1 > r.a0 || r.b1 > r.b0 {
			out = append(out, r)
		}
		i, j = r.a1+1, r.b1+1
	}
	return out
}

// title is the line a hunk shows after its numbers: the last one above which begins with a letter.
func title(l [][]byte, from int) []byte {
	for i := from - 1; i >= 0; i-- {
		if len(l[i]) > 0 {
			if c := l[i][0]; c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' {
				t := l[i][:min(len(l[i]), 80)]
				return bytes.TrimRight(t, " \t\r\n\v\f")
			}
		}
	}
	return nil
}
