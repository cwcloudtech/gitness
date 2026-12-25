// Package gitn reads and writes a git repository which has no directory: its objects and its references are
// in a Database. It never starts git, whose results it gives nevertheless.
package gitn

import (
	"bytes"
	"cmp"
	"container/heap"
	"context"
	"crypto/sha1" // #nosec G505 -- the ids of git
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound is an unknown revision, path or object.
	ErrNotFound = errors.New("not found")
	// ErrConflict is a reference which isn't where it was expected, or a merge which can't be made.
	ErrConflict = errors.New("conflict")
)

// The kinds of objects.
const (
	Commit = "commit"
	Tree   = "tree"
	Blob   = "blob"
	Tag    = "tag"
)

// EmptyTree is the directory without anything.
const EmptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Object is an object of git, without its header.
type Object struct {
	SHA, Kind string
	Data      []byte
}

// ID is the id of git.
func ID(kind string, data []byte) string {
	h := sha1.New() // #nosec G401 -- the ids of git
	_, _ = fmt.Fprintf(h, "%s %d\x00", kind, len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// New makes an object.
func New(kind string, data []byte) Object { return Object{ID(kind, data), kind, data} }

// Update moves a reference. An empty New deletes it. With Check, it must be at Old: empty, it must not exist.
type Update struct {
	Ref, New, Old string
	Check         bool
}

// Database is where a repository is. It always has EmptyTree.
type Database interface {
	// Read gives the objects which exist, in any order.
	Read(ctx context.Context, shas []string) (map[string]Object, error)
	// Sizes gives the kind and the size of objects, without their content.
	Sizes(ctx context.Context, shas []string) (map[string]Size, error)
	// Write keeps objects. The ones which are already there cost nothing.
	Write(ctx context.Context, list []Object) error
	// Below gives commits and all their ancestors, but the ones under a commit which is known.
	Below(ctx context.Context, shas []string, known func(sha string) bool) ([]Object, error)
	// Prefix finds the objects whose id begins with these digits.
	Prefix(ctx context.Context, digits string) ([]string, error)
	// All gives the kind and the size of every object.
	All(ctx context.Context, each func(sha string, s Size) error) error
	// Stream gives objects as they are kept, for a pack, in the order which is the fastest to read.
	Stream(ctx context.Context, shas []string, each func(Raw) error) error
	// Ingest adds the objects of a pack, and tells how many there are. The file isn't kept.
	Ingest(ctx context.Context, file string) (int, error)
	// Refs are the references whose whole name begins with a prefix, and HEAD as "ref: refs/heads/main".
	Refs(ctx context.Context, prefix string) (map[string]string, error)
	// Find gives the references of these names which exist.
	Find(ctx context.Context, names ...string) (map[string]string, error)
	// Move changes references, all or none. ErrConflict when one isn't where it was expected.
	Move(ctx context.Context, list []Update) error
	// Graph is the memory of the history, kept between the calls.
	Graph() *Graph
}

// Size is an object without its content.
type Size struct {
	Kind string
	Size int64
}

type node struct {
	tree       string
	parents    []string
	at         int64 // the date of the committer
	generation int
}

// Graph remembers the history of a repository. The commits never change.
type Graph struct {
	mu    sync.RWMutex
	nodes map[string]*node
	whole *whole
}

// NewGraph is an empty memory.
func NewGraph() *Graph { return &Graph{nodes: map[string]*node{}} }

func (g *Graph) get(sha string) *node {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.nodes[sha]
}

// Known tells whether a commit is in the memory.
func (g *Graph) Known(sha string) bool { return g.get(sha) != nil }

// Len is the number of commits which are known.
func (g *Graph) Len() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n := len(g.nodes)
	if g.whole != nil {
		n += len(g.whole.objects) / 10
	}
	return n
}

// Repo reads a repository, for the time of a call.
type Repo struct{ DB Database }

func (r Repo) node(ctx context.Context, sha string) (*node, error) {
	g := r.DB.Graph()
	if n := g.get(sha); n != nil {
		return n, nil
	}
	l, err := r.DB.Below(ctx, []string{sha}, func(s string) bool { return g.get(s) != nil })
	if err != nil {
		return nil, err
	}
	news := map[string]*node{}
	for _, o := range l {
		c, err := ParseCommit(o)
		if err != nil {
			return nil, err
		}
		news[o.SHA] = &node{tree: c.Tree, parents: c.Parents, at: c.Committer.At.Unix()}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// The generation of a commit needs the ones of its parents. No recursion: a history is deep.
	for first := range news {
		for stack := []string{first}; len(stack) > 0; {
			top := stack[len(stack)-1]
			n := news[top]
			if n == nil || n.generation > 0 {
				stack = stack[:len(stack)-1]
				continue
			}
			high, wait := 0, false
			for _, p := range n.parents {
				x := g.nodes[p]
				if x == nil {
					x = news[p]
				}
				if x == nil {
					continue // a shallow history
				}
				if x.generation == 0 {
					stack, wait = append(stack, p), true
				}
				high = max(high, x.generation)
			}
			if !wait {
				n.generation, stack = high+1, stack[:len(stack)-1]
			}
		}
	}
	for s, n := range news {
		if g.nodes[s] == nil {
			g.nodes[s] = n
		}
	}
	if n := g.nodes[sha]; n != nil {
		return n, nil
	}
	return nil, ErrNotFound
}

// One reads an object of a kind, any when it's empty.
func (r Repo) One(ctx context.Context, kind, sha string) (Object, error) {
	if sha == EmptyTree {
		return Object{SHA: sha, Kind: Tree}, nil
	}
	l, err := r.DB.Read(ctx, []string{sha})
	if err != nil {
		return Object{}, err
	}
	o, ok := l[sha]
	if !ok || kind != "" && o.Kind != kind {
		return Object{}, ErrNotFound
	}
	return o, nil
}

// Person is an author, a committer or a tagger.
type Person struct {
	Name, Email string
	At          time.Time
}

func (p Person) String() string {
	return fmt.Sprintf("%s <%s> %d %s", p.Name, p.Email, p.At.Unix(), p.At.Format("-0700"))
}

func parsePerson(s string) (p Person) {
	i, j := strings.IndexByte(s, '<'), strings.LastIndexByte(s, '>')
	if i < 0 || j < i {
		p.Name = s
		p.At = time.Unix(0, 0).UTC()
		return p
	}
	p.Name, p.Email = strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:j])
	f := strings.Fields(s[j+1:])
	p.At = time.Unix(0, 0).UTC()
	if len(f) > 0 {
		n, _ := strconv.ParseInt(f[0], 10, 64)
		zone := 0
		if len(f) > 1 {
			z, _ := strconv.Atoi(strings.TrimLeft(f[1], "+-"))
			if zone = (z/100*60 + z%100) * 60; strings.HasPrefix(f[1], "-") {
				zone = -zone
			}
		}
		p.At = time.Unix(n, 0).In(time.FixedZone("", zone))
		if zone == 0 {
			p.At = p.At.UTC()
		}
	}
	return p
}

// Info is a commit.
type Info struct {
	SHA, Tree         string
	Parents           []string
	Author, Committer Person
	Message           string
}

// ParseCommit reads a commit.
func ParseCommit(o Object) (*Info, error) {
	if o.Kind != Commit {
		return nil, fmt.Errorf("%s is a %s, not a commit", o.SHA, o.Kind)
	}
	c := &Info{SHA: o.SHA}
	head, message, _ := bytes.Cut(o.Data, []byte("\n\n"))
	for line := range strings.SplitSeq(string(head), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			c.Tree = value
		case "parent":
			c.Parents = append(c.Parents, value)
		case "author":
			c.Author = parsePerson(value)
		case "committer":
			c.Committer = parsePerson(value)
		}
	}
	if len(c.Tree) != 40 {
		return nil, fmt.Errorf("%s: damaged commit", o.SHA)
	}
	c.Message = strings.TrimLeft(string(message), "\n")
	return c, nil
}

// Commits reads commits, in the order which was asked.
func (r Repo) Commits(ctx context.Context, shas []string) ([]*Info, error) {
	out := make([]*Info, 0, len(shas))
	for part := range slices.Chunk(shas, 1000) {
		l, err := r.DB.Read(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, sha := range part {
			o, ok := l[sha]
			if !ok {
				return nil, fmt.Errorf("commit %s: %w", sha, ErrNotFound)
			}
			c, err := ParseCommit(o)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// TagInfo is an annotated tag.
type TagInfo struct {
	Object, Kind string
	Tagger       Person
	Message      string
}

// ParseTag reads an annotated tag.
func ParseTag(data []byte) (t TagInfo) {
	head, message, _ := strings.Cut(string(data), "\n\n")
	t.Message = message
	for line := range strings.SplitSeq(head, "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "object":
			t.Object = value
		case "type":
			t.Kind = value
		case "tagger":
			t.Tagger = parsePerson(value)
		}
	}
	return t
}

// peel follows the tags, to an object of a kind: a commit also gives its tree.
func (r Repo) peel(ctx context.Context, sha, kind string) (string, error) {
	if kind == Commit && r.DB.Graph().get(sha) != nil {
		return sha, nil
	}
	for range 20 {
		o, err := r.One(ctx, "", sha)
		if err != nil {
			return "", err
		}
		switch {
		case o.Kind == kind || kind == "" && o.Kind != Tag:
			return sha, nil
		case o.Kind == Tag:
			sha = ParseTag(o.Data).Object
		case o.Kind == Commit && kind == Tree:
			c, err := ParseCommit(o)
			if err != nil {
				return "", err
			}
			return c.Tree, nil
		default:
			return "", ErrNotFound
		}
	}
	return "", ErrNotFound
}

func isSHA(s string) bool { return len(s) == 40 && isHex(s) }

func isHex(s string) bool {
	return !strings.ContainsFunc(s, func(c rune) bool { return (c < '0' || c > '9') && (c < 'a' || c > 'f') })
}

// Head is the whole name of the default branch, and its commit when it has one.
func (r Repo) Head(ctx context.Context) (name, sha string, err error) {
	l, err := r.DB.Find(ctx, "HEAD")
	if err != nil {
		return "", "", err
	}
	name = strings.TrimPrefix(l["HEAD"], "ref: ")
	if isSHA(name) || name == "" {
		return name, name, nil
	}
	l, err = r.DB.Find(ctx, name)
	return name, l[name], err
}

// named finds the object of a reference, by its short or its whole name.
func (r Repo) named(ctx context.Context, name string) (string, error) {
	if name == "HEAD" || name == "@" {
		_, sha, err := r.Head(ctx)
		return sha, err
	}
	var names []string
	if strings.HasPrefix(name, "refs/") {
		names = append(names, name)
	}
	names = append(names, "refs/"+name, "refs/tags/"+name, "refs/heads/"+name, "refs/remotes/"+name)
	l, err := r.DB.Find(ctx, names...)
	for _, n := range names {
		if l[n] != "" {
			return l[n], err
		}
	}
	return "", err
}

// Parse gives the object of a revision, as "git rev-parse --verify" does.
func (r Repo) Parse(ctx context.Context, rev string) (string, error) {
	base, steps := rev, ""
	if i := strings.IndexAny(rev, "~^"); i >= 0 {
		base, steps = rev[:i], rev[i:]
	}
	sha := ""
	if isSHA(base) {
		sha = base
	} else {
		var err error
		if sha, err = r.named(ctx, base); err != nil {
			return "", err
		}
		if sha == "" && len(base) >= 4 && len(base) < 40 && isHex(base) {
			l, err := r.DB.Prefix(ctx, base)
			if err != nil {
				return "", err
			}
			if len(l) > 1 { // a commit wins
				var commits []string
				for _, s := range l {
					if c, err := r.peel(ctx, s, Commit); err == nil {
						commits = append(commits, c)
					}
				}
				l = commits
			}
			if len(l) == 1 {
				sha = l[0]
			}
		}
	}
	if sha == "" {
		return "", ErrNotFound
	}
	for steps != "" {
		op := steps[0]
		steps = steps[1:]
		if op == '^' && strings.HasPrefix(steps, "{") {
			kind, rest, ok := strings.Cut(steps[1:], "}")
			if !ok || !slices.Contains([]string{"", Commit, Tree, Blob, Tag}, kind) {
				return "", ErrNotFound
			}
			var err error
			if sha, err = r.peel(ctx, sha, kind); err != nil {
				return "", err
			}
			steps = rest
			continue
		}
		digits := len(steps) - len(strings.TrimLeft(steps, "0123456789"))
		n := 1
		if digits > 0 {
			var err error
			if n, err = strconv.Atoi(steps[:digits]); err != nil {
				return "", ErrNotFound
			}
		}
		steps = steps[digits:]
		if steps != "" && steps[0] != '~' && steps[0] != '^' {
			return "", ErrNotFound
		}
		var err error
		if sha, err = r.peel(ctx, sha, Commit); err != nil {
			return "", err
		}
		times, parent := n, 0
		if op == '^' {
			if times, parent = 1, n-1; n == 0 {
				continue
			}
		}
		for range times {
			c, err := r.node(ctx, sha)
			if err != nil || parent >= len(c.parents) {
				return "", cmp.Or(err, ErrNotFound)
			}
			sha = c.parents[parent]
		}
	}
	return sha, nil
}

// Resolve gives the commit of a revision.
func (r Repo) Resolve(ctx context.Context, rev string) (string, error) {
	sha, err := r.Parse(ctx, rev)
	if err != nil {
		return "", err
	}
	return r.peel(ctx, sha, Commit)
}

// queue gives the commits in an order.
type queue struct {
	list []queued
	less func(a, b queued) bool
	seq  int
}

type queued struct {
	sha string
	n   *node
	seq int
}

func (q *queue) Len() int           { return len(q.list) }
func (q *queue) Less(i, j int) bool { return q.less(q.list[i], q.list[j]) }
func (q *queue) Swap(i, j int)      { q.list[i], q.list[j] = q.list[j], q.list[i] }
func (q *queue) Push(x any)         { q.list = append(q.list, x.(queued)) }
func (q *queue) Pop() any {
	x := q.list[len(q.list)-1]
	q.list = q.list[:len(q.list)-1]
	return x
}
func (q *queue) add(sha string, n *node) { q.seq++; heap.Push(q, queued{sha, n, q.seq}) }
func (q *queue) next() queued            { return heap.Pop(q).(queued) }

func byDate(a, b queued) bool {
	if a.n.at != b.n.at {
		return a.n.at > b.n.at
	}
	return a.seq < b.seq
}

func byGeneration(a, b queued) bool { return a.n.generation > b.n.generation }

const (
	left  = 1
	right = 2
	stale = 4
)

// paint goes down from two sides at once, the highest generation first: a commit is only met once all the
// ones above have been. It ends when the queue has nothing which only the left side has.
func (r Repo) paint(ctx context.Context, a, b []string, each func(sha string, side int)) error {
	q, side := &queue{less: byGeneration}, map[string]int{}
	open := 0
	mark := func(sha string, with int) error {
		old, seen := side[sha]
		now := old | with
		side[sha] = now
		if old != left && now == left {
			open++
		} else if old == left && now != left {
			open--
		}
		if seen {
			return nil
		}
		n, err := r.node(ctx, sha)
		if err == nil {
			q.add(sha, n)
		}
		return err
	}
	for i, l := range [][]string{a, b} {
		for _, sha := range l {
			if err := mark(sha, []int{left, right}[i]); err != nil {
				return err
			}
		}
	}
	for open > 0 {
		x := q.next()
		s := side[x.sha]
		if s == left {
			open--
		}
		each(x.sha, s)
		for _, p := range x.n.parents {
			if err := mark(p, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// Ahead are the commits of some which aren't in the history of others.
func (r Repo) Ahead(ctx context.Context, tips, not []string) (map[string]bool, error) {
	out := map[string]bool{}
	err := r.paint(ctx, tips, not, func(sha string, side int) {
		if side == left {
			out[sha] = true
		}
	})
	return out, err
}

// IsAncestor reports that a is b, or is below it.
func (r Repo) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}
	x, err := r.node(ctx, a)
	if err != nil {
		return false, err
	}
	seen, q := map[string]bool{b: true}, []string{b}
	for len(q) > 0 {
		n, err := r.node(ctx, q[len(q)-1])
		if err != nil {
			return false, err
		}
		q = q[:len(q)-1]
		if n.generation <= x.generation {
			continue
		}
		for _, p := range n.parents {
			if p == a {
				return true, nil
			}
			if !seen[p] {
				seen[p] = true
				q = append(q, p)
			}
		}
	}
	return false, nil
}

// MergeBases are the best common ancestors, the latest first.
func (r Repo) MergeBases(ctx context.Context, a, b string) ([]string, error) {
	q, side := &queue{less: byGeneration}, map[string]int{}
	mark := func(sha string, with int) error {
		old, seen := side[sha]
		side[sha] = old | with
		if seen {
			return nil
		}
		n, err := r.node(ctx, sha)
		if err == nil {
			q.add(sha, n)
		}
		return err
	}
	if err := errors.Join(mark(a, left), mark(b, right)); err != nil {
		return nil, err
	}
	var out []queued
	for q.Len() > 0 && slices.ContainsFunc(q.list, func(x queued) bool { return side[x.sha]&stale == 0 }) {
		x := q.next()
		s := side[x.sha]
		if s == left|right {
			out = append(out, x)
			s |= stale // the ones below aren't the best
		}
		for _, p := range x.n.parents {
			if err := mark(p, s); err != nil {
				return nil, err
			}
		}
	}
	slices.SortStableFunc(out, func(x, y queued) int { return cmp.Compare(y.n.at, x.n.at) })
	l := []string{}
	for _, x := range out {
		if side[x.sha]&stale == 0 {
			l = append(l, x.sha)
		}
	}
	return l, nil
}
