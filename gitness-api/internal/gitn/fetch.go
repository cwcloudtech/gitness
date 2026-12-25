package gitn

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"
)

// Fetch is what someone asks for, and what they have.
type Fetch struct {
	// Wants are commits, tags, or any object. Haves which aren't here are ignored.
	Wants, Haves []string
	// Shallow are the commits whose parents the client doesn't have.
	Shallow []string
	// Depth limits the history, 0 for all of it. Relative: from what the client has.
	Depth    int
	Relative bool
	Since    time.Time
	Not      []string
	Filter   Filter
	// Tags adds the annotated tags of what is sent.
	Tags bool
}

// Filter leaves out what the client asks for later.
type Filter struct {
	Blobs     bool  // leave files out
	BlobLimit int64 // from this size, all of them with 0
	Trees     bool  // leave directories and files out
	TreeDepth int   // from this depth
}

// Plan is the answer: the ids of the objects to send, and the new ends of the history of the client.
type Plan struct {
	Objects            []string
	Shallow, Unshallow []string
}

// whole is what a full clone takes: the next one only looks at what is new.
type whole struct {
	tips    []string
	objects [][20]byte
}

const wholeMax = 2_000_000

// level is a directory of all the commits at once: what is wanted there, and what the client has.
type level struct{ want, have map[string]bool }

// Contents lists the directories and the files of commits, without the ones that known commits have at the
// same places. Only the directories which changed are read.
func (r Repo) Contents(ctx context.Context, commits, known []string, f Filter) ([]string, error) {
	top := &level{map[string]bool{}, map[string]bool{}}
	for i, l := range [][]string{commits, known} {
		for _, sha := range l {
			n, err := r.node(ctx, sha)
			if err != nil {
				return nil, err
			}
			[]map[string]bool{top.want, top.have}[i][n.tree] = true
		}
	}
	return r.below(ctx, top, f)
}

func (r Repo) below(ctx context.Context, top *level, f Filter) ([]string, error) {
	var out, blobs []string
	seen := map[string]bool{}
	take := func(l *level) {
		for sha := range l.want {
			if seen[sha] || l.have[sha] {
				delete(l.want, sha)
			} else {
				seen[sha] = true
				out = append(out, sha)
			}
		}
	}
	if f.Trees && f.TreeDepth <= 0 {
		return nil, nil
	}
	take(top)
	for depth, now := 1, []*level{top}; len(now) > 0; depth++ {
		var next []*level
		for len(now) > 0 {
			// Many small directories are read together, never too many of them.
			var ask []string
			n := 0
			for ; n < len(now) && (n == 0 || len(ask)+len(now[n].want)+len(now[n].have) <= 4000); n++ {
				if len(now[n].want) > 0 {
					ask = append(slices.AppendSeq(ask, maps.Keys(now[n].want)), slices.Collect(maps.Keys(now[n].have))...)
				}
			}
			part := now[:n]
			now = now[n:]
			trees, err := r.Trees(ctx, ask)
			if err != nil {
				return nil, err
			}
			for _, l := range part {
				if len(l.want) == 0 {
					continue
				}
				has, dirs := map[string]bool{}, map[string]*level{}
				for sha := range l.have {
					for _, e := range trees[sha] {
						has[e.SHA] = true
					}
				}
				for sha := range l.want {
					for _, e := range trees[sha] {
						switch {
						case e.Mode == Link || seen[e.SHA] || has[e.SHA] || f.Trees && depth >= f.TreeDepth:
						case e.Kind() == Tree:
							d := dirs[e.Name]
							if d == nil {
								d = &level{map[string]bool{}, map[string]bool{}}
								dirs[e.Name] = d
								next = append(next, d)
							}
							d.want[e.SHA] = true
						default:
							seen[e.SHA] = true
							blobs = append(blobs, e.SHA)
						}
					}
				}
				for sha := range l.have {
					for _, e := range trees[sha] {
						if d := dirs[e.Name]; d != nil && e.Kind() == Tree {
							d.have[e.SHA] = true
						}
					}
				}
				for _, d := range dirs {
					take(d)
				}
			}
		}
		now = next
	}
	if !f.Blobs {
		return append(out, blobs...), nil
	}
	if f.BlobLimit > 0 {
		for part := range slices.Chunk(blobs, 5000) {
			sizes, err := r.DB.Sizes(ctx, part)
			if err != nil {
				return nil, err
			}
			for _, sha := range part {
				if s, ok := sizes[sha]; ok && s.Size < f.BlobLimit {
					out = append(out, sha)
				}
			}
		}
	}
	return out, nil
}

// everything is Plan for a whole clone.
func (r Repo) everything(ctx context.Context, tips []string) ([]string, error) {
	g := r.DB.Graph()
	g.mu.RLock()
	last := g.whole
	g.mu.RUnlock()
	if last != nil {
		if gone, err := r.Ahead(ctx, last.tips, tips); err != nil {
			return nil, err
		} else if len(gone) > 0 { // another part of the history
			last = nil
		}
	}
	if last == nil {
		last = &whole{}
	}
	in, err := r.Ahead(ctx, tips, last.tips)
	if err != nil {
		return nil, err
	}
	commits := slices.Collect(maps.Keys(in))
	fresh, err := r.Contents(ctx, commits, last.tips, Filter{})
	if err != nil {
		return nil, err
	}
	fresh = append(fresh, commits...)
	news := make(map[[20]byte]bool, len(fresh))
	ids := make([][20]byte, 0, len(last.objects)+len(fresh))
	for _, sha := range fresh {
		var id [20]byte
		if _, err := hex.Decode(id[:], []byte(sha)); err != nil {
			return nil, err
		}
		news[id] = true
		ids = append(ids, id)
	}
	for _, id := range last.objects {
		if len(news) == 0 || !news[id] { // what came back to a place where it wasn't
			ids = append(ids, id)
		}
	}
	if len(fresh) > 0 && len(ids) <= wholeMax {
		g.mu.Lock()
		g.whole = &whole{slices.Clone(tips), ids}
		g.mu.Unlock()
	}
	out := make([]string, len(ids))
	for i := range ids {
		out[i] = hex.EncodeToString(ids[i][:])
	}
	return out, nil
}

// down lists commits and what is below them, but not under the ones which end the history.
func (r Repo) down(ctx context.Context, from []string, end, stop map[string]bool) (map[string]bool, error) {
	seen := map[string]bool{}
	for stack := slices.Clone(from); len(stack) > 0; {
		sha := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[sha] || stop[sha] {
			continue
		}
		seen[sha] = true
		if end[sha] {
			continue
		}
		n, err := r.node(ctx, sha)
		if err != nil {
			return nil, err
		}
		stack = append(stack, n.parents...)
	}
	return seen, nil
}

// near lists the commits at less than some steps.
func (r Repo) near(ctx context.Context, from []string, depth int, into map[string]bool) error {
	seen := map[string]bool{}
	for ; depth > 0 && len(from) > 0; depth-- {
		var next []string
		for _, sha := range from {
			if seen[sha] {
				continue
			}
			seen[sha], into[sha] = true, true
			n, err := r.node(ctx, sha)
			if err != nil {
				return err
			}
			next = append(next, n.parents...)
		}
		from = next
	}
	return nil
}

func set(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, x := range l {
		m[x] = true
	}
	return m
}

// Plan chooses what to send.
func (r Repo) Plan(ctx context.Context, f Fetch) (*Plan, error) {
	p := &Plan{}
	commits, extra, trees, err := r.wanted(ctx, f.Wants)
	if err != nil {
		return nil, err
	}
	kinds, err := r.DB.Sizes(ctx, append(slices.Clone(f.Haves), f.Shallow...))
	if err != nil {
		return nil, err
	}
	var haves []string
	for _, sha := range f.Haves {
		switch kinds[sha].Kind {
		case Commit:
			haves = append(haves, sha)
		case Tag:
			if c, err := r.peel(ctx, sha, Commit); err == nil {
				haves = append(haves, c)
			}
		}
	}
	shallow := set(f.Shallow)
	maps.DeleteFunc(shallow, func(sha string, _ bool) bool { return kinds[sha].Kind != Commit })
	cut := f.Depth > 0 || !f.Since.IsZero() || len(f.Not) > 0
	var send map[string]bool
	switch {
	case !cut && len(shallow) == 0 && len(haves) == 0 && f.Filter == (Filter{}) && len(trees.want) == 0:
		if p.Objects, err = r.everything(ctx, commits); err != nil {
			return nil, err
		}
	case !cut && len(shallow) == 0:
		if send, err = r.Ahead(ctx, commits, haves); err != nil {
			return nil, err
		}
	default:
		had, err := r.down(ctx, haves, shallow, nil)
		if err != nil {
			return nil, err
		}
		in, end := map[string]bool{}, map[string]bool{}
		switch {
		case f.Depth > 0 && f.Relative:
			if err := r.near(ctx, slices.Collect(maps.Keys(shallow)), f.Depth+1, in); err != nil {
				return nil, err
			}
			above, err := r.down(ctx, append(slices.Clone(commits), haves...), shallow, nil)
			if err != nil {
				return nil, err
			}
			maps.Copy(in, above)
		case f.Depth > 0:
			if err := r.near(ctx, commits, f.Depth, in); err != nil {
				return nil, err
			}
		case cut:
			not, err := r.commitsOf(ctx, f.Not)
			if err != nil {
				return nil, err
			}
			if in, err = r.Ahead(ctx, commits, not); err != nil {
				return nil, err
			}
			for sha := range in {
				if n, err := r.node(ctx, sha); err != nil {
					return nil, err
				} else if !f.Since.IsZero() && n.at < f.Since.Unix() {
					delete(in, sha)
				}
			}
			if len(in) == 0 {
				return nil, errors.New("no commits selected for shallow requests")
			}
		default: // the history of the client ends where it did
			if in, err = r.down(ctx, commits, shallow, had); err != nil {
				return nil, err
			}
			end = shallow
		}
		send = map[string]bool{}
		for sha := range in {
			if cut {
				n, err := r.node(ctx, sha)
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(n.parents, func(x string) bool { return !in[x] }) {
					end[sha] = true
				}
			}
			if !had[sha] {
				send[sha] = true
			}
		}
		if cut {
			for sha := range in {
				if end[sha] && !shallow[sha] {
					p.Shallow = append(p.Shallow, sha)
				} else if !end[sha] && shallow[sha] {
					p.Unshallow = append(p.Unshallow, sha)
				}
			}
			slices.Sort(p.Shallow)
			slices.Sort(p.Unshallow)
		}
		haves = nil
		for sha := range send { // the commits of the client which are just under
			if n, err := r.node(ctx, sha); err != nil {
				return nil, err
			} else if !end[sha] {
				for _, x := range n.parents {
					if had[x] {
						haves = append(haves, x)
					}
				}
			}
		}
	}
	if send != nil {
		list := slices.Collect(maps.Keys(send))
		if len(haves) > 200 { // the ones just under what is sent are enough
			near := map[string]bool{}
			for _, sha := range list {
				n, err := r.node(ctx, sha)
				if err != nil {
					return nil, err
				}
				for _, x := range n.parents {
					near[x] = !send[x]
				}
			}
			haves = slices.DeleteFunc(haves, func(x string) bool { return !near[x] })
		}
		if p.Objects, err = r.Contents(ctx, list, haves, f.Filter); err != nil {
			return nil, err
		}
		p.Objects = append(p.Objects, list...)
	}
	if len(trees.want) > 0 { // which were asked by their id: a filter doesn't take them away
		asked := slices.Collect(maps.Keys(trees.want))
		more, err := r.below(ctx, trees, f.Filter)
		if err != nil {
			return nil, err
		}
		extra = append(append(extra, more...), asked...)
	}
	if f.Tags {
		tags, err := r.tagsOf(ctx, p.Objects)
		if err != nil {
			return nil, err
		}
		extra = append(extra, tags...)
	}
	if len(extra) > 0 {
		there := set(p.Objects)
		for _, sha := range extra {
			if !there[sha] {
				there[sha] = true
				p.Objects = append(p.Objects, sha)
			}
		}
	}
	return p, nil
}

func (r Repo) commitsOf(ctx context.Context, names []string) (out []string, err error) {
	for _, name := range names {
		sha, err := r.Resolve(ctx, name)
		if err != nil {
			return nil, err
		}
		out = append(out, sha)
	}
	return out, nil
}

// wanted sorts what is asked: commits, the tags and the files to send as they are, and the directories.
func (r Repo) wanted(ctx context.Context, wants []string) (commits, extra []string, trees *level, err error) {
	trees = &level{map[string]bool{}, map[string]bool{}}
	for ask := slices.Compact(slices.Sorted(slices.Values(wants))); len(ask) > 0; {
		kinds, err := r.DB.Sizes(ctx, ask)
		if err != nil {
			return nil, nil, nil, err
		}
		var tags []string
		for _, sha := range ask {
			switch kinds[sha].Kind {
			case Commit:
				commits = append(commits, sha)
			case Tree:
				trees.want[sha] = true
			case Blob:
				extra = append(extra, sha)
			case Tag:
				tags, extra = append(tags, sha), append(extra, sha)
			default:
				return nil, nil, nil, fmt.Errorf("%s: %w", sha, ErrNotFound)
			}
		}
		ask = nil
		if len(tags) > 0 {
			l, err := r.DB.Read(ctx, tags)
			if err != nil {
				return nil, nil, nil, err
			}
			for _, o := range l {
				ask = append(ask, ParseTag(o.Data).Object)
			}
		}
	}
	slices.Sort(commits)
	return slices.Compact(commits), extra, trees, nil
}

// tagsOf are the annotated tags of commits which are sent.
func (r Repo) tagsOf(ctx context.Context, sent []string) ([]string, error) {
	refs, err := r.DB.Refs(ctx, "refs/tags/")
	if err != nil || len(refs) == 0 {
		return nil, err
	}
	l, err := r.DB.Read(ctx, slices.Collect(maps.Values(refs)))
	if err != nil {
		return nil, err
	}
	there := set(sent)
	var out []string
	for _, o := range l {
		if o.Kind == Tag && there[ParseTag(o.Data).Object] {
			out = append(out, o.SHA)
		}
	}
	return out, nil
}

// Send writes a pack with these objects. What is already compressed isn't done again.
func (r Repo) Send(ctx context.Context, w io.Writer, objects []string) error {
	p, err := NewPackWriter(w, len(objects))
	if err != nil {
		return err
	}
	in := make(map[[20]byte]bool, len(objects))
	id := func(sha string) (b [20]byte) { _, _ = hex.Decode(b[:], []byte(sha)); return b }
	for _, sha := range objects {
		in[id(sha)] = true
	}
	n := 0
	if err := r.DB.Stream(ctx, objects, func(x Raw) error {
		n++
		size := x.Size
		if x.Base != "" {
			if !in[id(x.Base)] { // nobody has what it changes
				l, err := r.DB.Read(ctx, []string{x.SHA})
				if err != nil {
					return err
				}
				x.Base, x.Zip = "", Zip(l[x.SHA].Data)
			} else if size, err = innerSize(x.Zip); err != nil {
				return fmt.Errorf("object %s: %w", x.SHA, err)
			}
		}
		_, err := p.Add(x.Kind, x.Base, size, x.Zip)
		return err
	}); err != nil {
		return err
	}
	if n != len(objects) {
		return fmt.Errorf("%d objects are missing", len(objects)-n)
	}
	return p.Close()
}

// innerSize is the length of a delta, which a pack must give.
func innerSize(zip []byte) (int64, error) {
	b, err := Unzip(zip, int64(len(zip))*2)
	return int64(len(b)), err
}

// Pack writes a temporary file with a history, without what is under the known commits.
func (r Repo) Pack(ctx context.Context, tips, known []string) (string, error) {
	p, err := r.Plan(ctx, Fetch{Wants: tips, Haves: known})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "gitness-pack-*")
	if err != nil {
		return "", err
	}
	if err = errors.Join(r.Send(ctx, f, p.Objects), f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}

// Complete tells whether everything below some commits is there, but under the known ones.
func (r Repo) Complete(ctx context.Context, tips, known []string) (bool, error) {
	commits, extra, trees, err := r.wanted(ctx, tips)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	in, err := r.Ahead(ctx, commits, known)
	if err != nil {
		return false, missing(err)
	}
	list := slices.Collect(maps.Keys(in))
	for sha := range in { // the memory of the history doesn't mind a commit without its parents
		n, err := r.node(ctx, sha)
		if err != nil {
			return false, missing(err)
		}
		for _, x := range n.parents {
			if !in[x] {
				extra = append(extra, x)
			}
		}
	}
	all, err := r.Contents(ctx, list, known, Filter{})
	if err != nil {
		return false, missing(err)
	}
	more, err := r.below(ctx, trees, Filter{})
	if err != nil {
		return false, missing(err)
	}
	all = append(append(all, more...), extra...)
	for part := range slices.Chunk(all, 10_000) {
		l, err := r.DB.Sizes(ctx, part)
		if err != nil {
			return false, err
		}
		for _, sha := range part {
			if _, ok := l[sha]; !ok {
				return false, nil
			}
		}
	}
	return true, nil
}

func missing(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Reach tells whether each of these commits is on top of one of the others.
func (r Repo) Reach(ctx context.Context, tips, others []string) (bool, error) {
	if len(others) == 0 {
		return false, nil
	}
	goal, low := set(others), 0
	for i, sha := range others {
		n, err := r.node(ctx, sha)
		if err != nil {
			return false, err
		}
		if i == 0 || n.generation < low {
			low = n.generation
		}
	}
	for _, tip := range tips {
		seen, stack, found := map[string]bool{}, []string{tip}, false
		for len(stack) > 0 && !found {
			sha := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if found = goal[sha]; found || seen[sha] {
				continue
			}
			seen[sha] = true
			n, err := r.node(ctx, sha)
			if err != nil {
				return false, err
			}
			if n.generation > low {
				stack = append(stack, n.parents...)
			}
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// CommitsOf keeps the commits, and gives the ones of the tags. What isn't here is left out.
func (r Repo) CommitsOf(ctx context.Context, shas []string) ([]string, error) {
	kinds, err := r.DB.Sizes(ctx, shas)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sha := range shas {
		switch kinds[sha].Kind {
		case Commit:
			out = append(out, sha)
		case Tag:
			if c, err := r.peel(ctx, sha, Commit); err == nil {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// Peeled gives what the annotated tags are on, by the id of the tag.
func (r Repo) Peeled(ctx context.Context, shas []string) (map[string]string, error) {
	kinds, err := r.DB.Sizes(ctx, shas)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, sha := range shas {
		if kinds[sha].Kind == Tag {
			if out[sha], err = r.peel(ctx, sha, ""); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
