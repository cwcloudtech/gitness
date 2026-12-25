package gitn

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LogOptions narrows Log, as the ones of git do.
type LogOptions struct {
	Path                string
	Authors             []*regexp.Regexp // one of them matches "name <address>"
	Search              *regexp.Regexp   // a line of the message
	Since, Until        time.Time
	Skip, Limit         int
	FirstParent, ByDate bool // ByDate: never a parent before its children
	// ByGeneration doesn't put a parent before its children either, without reading the whole history.
	ByGeneration bool
	NoMerges     bool
}

// Span splits a revision: a..b has what is in b but not in a.
func (r Repo) Span(ctx context.Context, rev string) (tips, not []string, err error) {
	one := func(s string) (string, error) { return r.Resolve(ctx, cmp.Or(s, "HEAD")) }
	if a, b, ok := strings.Cut(rev, "..."); ok {
		x, err := one(a)
		if err != nil {
			return nil, nil, err
		}
		y, err := one(b)
		if err != nil {
			return nil, nil, err
		}
		not, err = r.MergeBases(ctx, x, y)
		return []string{y, x}, not, err
	}
	if a, b, ok := strings.Cut(rev, ".."); ok {
		x, err := one(a)
		if err != nil {
			return nil, nil, err
		}
		y, err := one(b)
		return []string{y}, []string{x}, err
	}
	x, err := one(rev)
	return []string{x}, nil, err
}

// Tips are the commits of the references under some prefixes.
func (r Repo) Tips(ctx context.Context, prefixes ...string) ([]string, error) {
	refs := map[string]string{}
	names := []string{}
	for _, p := range prefixes {
		l, err := r.DB.Refs(ctx, p)
		if err != nil {
			return nil, err
		}
		for name, sha := range l {
			if refs[name] == "" {
				names = append(names, name)
			}
			refs[name] = sha
		}
	}
	slices.Sort(names)
	out, seen := []string{}, map[string]bool{}
	for _, name := range names {
		sha, err := r.peel(ctx, refs[name], Commit)
		if err != nil {
			continue // a tag of a file
		}
		if !seen[sha] {
			seen[sha] = true
			out = append(out, sha)
		}
	}
	return out, nil
}

// lookahead is how many commits are read at once in the database.
const lookahead = 256

type walker struct {
	r       Repo
	o       LogOptions
	in      map[string]bool // nil: the whole history
	entries map[string]Entry
}

// entry is the file of the path at a commit. The ones of the next commits are read with it.
func (w *walker) entry(ctx context.Context, sha string) (Entry, error) {
	if e, ok := w.entries[sha]; ok {
		return e, nil
	}
	list, seen := []string{sha}, map[string]bool{sha: true}
	var roots []string
	for i := 0; i < len(list); i++ {
		n, err := w.r.node(ctx, list[i])
		if err != nil {
			return Entry{}, err
		}
		roots = append(roots, n.tree)
		for _, p := range n.parents {
			if _, ok := w.entries[p]; !ok && !seen[p] && len(list) < lookahead {
				seen[p] = true
				list = append(list, p)
			}
		}
	}
	l, err := w.r.At(ctx, roots, w.o.Path)
	if err != nil {
		return Entry{}, err
	}
	for i, s := range list {
		w.entries[s] = l[i]
	}
	return w.entries[sha], nil
}

// parents are the ones to follow. shown is false for a commit which doesn't change the path.
func (w *walker) parents(ctx context.Context, sha string, n *node) (l []string, shown bool, err error) {
	l = n.parents
	if w.o.FirstParent && len(l) > 1 {
		l = l[:1]
	}
	if w.o.Path == "" {
		return l, true, nil
	}
	e, err := w.entry(ctx, sha)
	if err != nil {
		return nil, false, err
	}
	for _, p := range l {
		x, err := w.entry(ctx, p)
		if err != nil {
			return nil, false, err
		}
		if x.same(e) {
			return []string{p}, false, nil // the history of the path is only on this side
		}
	}
	return l, len(l) > 0 || e.Mode != "", nil
}

// Log lists the commits of a history.
func (r Repo) Log(ctx context.Context, tips, not []string, o LogOptions) ([]*Info, error) {
	w := &walker{r: r, o: o, entries: map[string]Entry{}}
	if len(not) > 0 {
		var err error
		if w.in, err = r.Ahead(ctx, tips, not); err != nil {
			return nil, err
		}
	}
	q, seen := &queue{less: byDate}, map[string]bool{}
	if o.ByGeneration {
		q.less = byGeneration
	}
	add := func(l []string) error {
		for _, sha := range l {
			if seen[sha] || w.in != nil && !w.in[sha] {
				continue
			}
			seen[sha] = true
			n, err := r.node(ctx, sha)
			if err != nil {
				return err
			}
			q.add(sha, n)
		}
		return nil
	}
	children := map[string]int{}
	if o.ByDate { // a parent waits for all its children
		stack, met := slices.Clone(tips), map[string]bool{}
		for len(stack) > 0 {
			sha := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if met[sha] || w.in != nil && !w.in[sha] {
				continue
			}
			met[sha] = true
			n, err := r.node(ctx, sha)
			if err != nil {
				return nil, err
			}
			l, _, err := w.parents(ctx, sha, n)
			if err != nil {
				return nil, err
			}
			for _, p := range l {
				children[p]++
			}
			stack = append(stack, l...)
		}
		tips = slices.DeleteFunc(slices.Clone(tips), func(s string) bool { return children[s] > 0 })
	}
	if err := add(tips); err != nil {
		return nil, err
	}
	filter := len(o.Authors) > 0 || o.Search != nil
	var out []*Info
	var batch []string
	skip := o.Skip
	flush := func() error {
		l, err := r.Commits(ctx, batch)
		if err != nil {
			return err
		}
		batch = batch[:0]
		for _, c := range l {
			if filter && !o.match(c) {
				continue
			}
			if skip > 0 {
				skip--
			} else if o.Limit <= 0 || len(out) < o.Limit {
				out = append(out, c)
			}
		}
		return nil
	}
	for q.Len() > 0 && (o.Limit <= 0 || len(out) < o.Limit) {
		x := q.next()
		l, shown, err := w.parents(ctx, x.sha, x.n)
		if err != nil {
			return nil, err
		}
		if o.ByDate {
			l = slices.DeleteFunc(slices.Clone(l), func(p string) bool { children[p]--; return children[p] > 0 })
		}
		if err := add(l); err != nil {
			return nil, err
		}
		if !shown || o.NoMerges && len(x.n.parents) > 1 || !o.Since.IsZero() && x.n.at < o.Since.Unix() || !o.Until.IsZero() && x.n.at > o.Until.Unix() {
			continue
		}
		if !filter && skip > 0 {
			skip--
			continue
		}
		batch = append(batch, x.sha)
		if len(batch) >= 500 || !filter && o.Limit > 0 && len(out)+len(batch) >= o.Limit {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	return out, flush()
}

func (o LogOptions) match(c *Info) bool {
	who := c.Author.Name + " <" + c.Author.Email + ">"
	if len(o.Authors) > 0 && !slices.ContainsFunc(o.Authors, func(re *regexp.Regexp) bool { return re.MatchString(who) }) {
		return false
	}
	if o.Search == nil {
		return true
	}
	for line := range strings.SplitSeq(c.Message, "\n") {
		if o.Search.MatchString(line) {
			return true
		}
	}
	return false
}

// Basic makes a regular expression from a basic one of POSIX, as git takes them.
func Basic(s string, fold bool) *regexp.Regexp {
	var b strings.Builder
	if fold {
		b.WriteString("(?i)")
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			i++
			if strings.IndexByte("+?|(){}", s[i]) >= 0 {
				b.WriteByte(s[i])
			} else {
				b.WriteString(regexp.QuoteMeta(s[i : i+1]))
			}
		case strings.IndexByte("+?|(){}", c) >= 0:
			b.WriteString(`\` + s[i:i+1])
		default:
			b.WriteByte(c)
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		re = regexp.MustCompile(map[bool]string{true: "(?i)"}[fold] + regexp.QuoteMeta(s))
	}
	return re
}

var ago = regexp.MustCompile(`^(\d+)[ .](second|minute|hour|day|week|month|year)s?[ .]ago$`)

// Date reads the dates git takes for --since: the usual forms, and "2 weeks ago". Zero: it can't be read.
func Date(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, form := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05", "2006-01-02 15:04", time.RFC1123Z, time.RFC1123} {
		if t, err := time.Parse(form, s); err == nil {
			return t
		}
	}
	now := time.Now()
	for _, form := range []string{"2006-01-02", "2006/01/02"} {
		if t, err := time.Parse(form, s); err == nil { // git takes the time of the day which it is now
			return time.Date(t.Year(), t.Month(), t.Day(), now.Hour(), now.Minute(), now.Second(), 0, now.Location())
		}
	}
	if n, err := strconv.ParseInt(strings.TrimPrefix(s, "@"), 10, 64); err == nil && n > 100000000 {
		return time.Unix(n, 0)
	}
	switch s {
	case "now":
		return now
	case "yesterday":
		return now.AddDate(0, 0, -1)
	}
	if m := ago.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch m[2] {
		case "day":
			return now.AddDate(0, 0, -n)
		case "week":
			return now.AddDate(0, 0, -7*n)
		case "month":
			return now.AddDate(0, -n, 0)
		case "year":
			return now.AddDate(-n, 0, 0)
		}
		return now.Add(-time.Duration(n) * map[string]time.Duration{"second": time.Second, "minute": time.Minute, "hour": time.Hour}[m[2]])
	}
	return time.Time{}
}

// FirstParents counts a commit and the ones below, by their first parent only.
func (r Repo) FirstParents(ctx context.Context, sha string) (int, error) {
	for n := 1; ; n++ {
		x, err := r.node(ctx, sha)
		if err != nil {
			return 0, err
		}
		if len(x.parents) == 0 {
			return n, nil
		}
		sha = x.parents[0]
	}
}

// Order lists the commits of a history, never a commit before its parents.
func (r Repo) Order(ctx context.Context, tips, not []string) ([]string, error) {
	in, err := r.Ahead(ctx, tips, not)
	if err != nil {
		return nil, err
	}
	type place struct {
		sha string
		n   *node
	}
	l := make([]place, 0, len(in))
	for sha := range in {
		n, err := r.node(ctx, sha)
		if err != nil {
			return nil, err
		}
		l = append(l, place{sha, n})
	}
	slices.SortFunc(l, func(a, b place) int {
		return cmp.Or(cmp.Compare(a.n.generation, b.n.generation), cmp.Compare(a.n.at, b.n.at), strings.Compare(a.sha, b.sha))
	})
	out := make([]string, len(l))
	for i := range l {
		out[i] = l[i].sha
	}
	return out, nil
}
