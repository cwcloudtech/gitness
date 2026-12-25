package scionserver

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
	"gitness-api/internal/scion"
)

// Many land at once, on a same branch and on others: nothing is lost, and git has the same branches.
func TestParallelLandings(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	by := ByUser(&core.User{ID: 1, Username: "ann"})
	r := s.Open(p, by)
	defer r.Close()
	root, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	base := r.testCommit(t, root.Target, newChange(), "base", "shared.txt", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	if _, err := r.Land(ctx, "main", base.ID, false, false); err != nil {
		t.Fatal(err)
	}
	const agents = 24
	var g sync.WaitGroup
	refused := make(chan error, 2*agents)
	for i := range agents {
		name := "main"
		if i%3 == 0 {
			name = fmt.Sprintf("agent/%d", i%6)
		}
		// Two changes, and a same file for all the agents.
		x := s.Open(p, by)
		one := x.testCommit(t, base.ID, newChange(), "one", fmt.Sprintf("dir/%d.txt", i), "x\n", fmt.Sprintf("same/%d.txt", i%2), "same\n")
		two := x.testCommit(t, one.ID, newChange(), "two", fmt.Sprintf("dir/%d.txt", i), fmt.Sprintf("%d\n", i))
		x.Close()
		g.Go(func() {
			x := s.Open(p, by)
			defer x.Close()
			if _, err := x.Land(ctx, name, two.ID, true, true); err != nil {
				refused <- fmt.Errorf("%s: %w", name, err)
			}
		})
	}
	g.Wait()
	close(refused)
	for err := range refused {
		t.Error(err)
	}
	git := exported(t, s, p)
	for name, want := range map[string]int{"main": 16, "agent/0": 4, "agent/3": 4} {
		ref, err := r.Ref(ctx, name)
		if err != nil || ref == nil {
			t.Fatal(name, err)
		}
		tip, err := r.Set(ctx, ref.Target)
		if err != nil {
			t.Fatal(err)
		}
		if got := git.Ref(ctx, "refs/heads/"+name); got != tip.SHA {
			t.Errorf("%s is %s in git, not %s", name, got, tip.SHA)
		}
		out, err := git.Git(ctx, "ls-tree", "-r", "--name-only", name, "dir/")
		if n := len(strings.Fields(out)); err != nil || n != want {
			t.Errorf("%s has %d files, not %d (%v)", name, n, want, err)
		}
	}

	// Two changes of a same line: only one lands.
	var ids []scion.ID
	for _, text := range []string{"a", "b"} {
		ids = append(ids, r.testCommit(t, base.ID, newChange(), text, "shared.txt", text+"\n2\n3\n4\n5\n6\n7\n8\n9\n").ID)
	}
	results := make(chan error, 2)
	for _, id := range ids {
		g.Go(func() {
			x := s.Open(p, by)
			defer x.Close()
			_, err := x.Land(ctx, "main", id, false, false)
			results <- err
		})
	}
	g.Wait()
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || !isCode(a, scion.MergeConflict) && !isCode(b, scion.MergeConflict) {
		t.Errorf("two changes of a same line gave %v and %v", a, b)
	}
}

// Without git, ancestor says the same as git.
func TestAncestor(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	root, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	a := r.testCommit(t, root.Target, newChange(), "a", "a.txt", "a\n")
	b := r.testCommit(t, a.ID, newChange(), "b", "b.txt", "b\n")
	c := r.testCommit(t, a.ID, newChange(), "c", "c.txt", "c\n")
	m, err := r.Merge(ctx, b, c, scion.Meta{Author: []byte("Ann <a@b.c>"), Message: []byte("merge\n")}, newChange())
	if err != nil {
		t.Fatal(err)
	}
	d := r.testCommit(t, m.ID, newChange(), "d", "d.txt", "d\n")
	if err := s.contents(*p.ScionStore).setNames(ctx, []gitn.Update{{Ref: "refs/heads/d", New: d.SHA}}); err != nil {
		t.Fatal(err)
	}
	git := exported(t, s, p)
	all := []*Set{a, b, c, m, d}
	for i, x := range all {
		for j, y := range all {
			if got, want := r.ancestor(ctx, x, y), git.IsAncestor(ctx, x.SHA, y.SHA); got != want {
				t.Errorf("ancestor(%d, %d) is %v", i, j, got)
			}
		}
	}
}

// What was in the cache before a conversion to git and back isn't there anymore.
func TestCacheAfterConversion(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	root, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	set := r.testCommit(t, root.Target, newChange(), "a", "a.txt", "a\n")
	if s.Open(p, ByUser(nil)).known(set.ID) == nil {
		t.Fatal("the changeset isn't in the cache")
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_scion_repositories SET created_at = created_at + interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Land(ctx, "main", set.ID, false, false); !isCode(err, scion.Unavailable) {
		t.Errorf("a landing with the rights of before the conversion gave %v", err)
	}
	later := *p
	since := p.ScionSince.Add(1e9)
	later.ScionSince = &since
	if s.Open(&later, ByUser(nil)).known(set.ID) != nil {
		t.Error("the cache of before the conversion is still used")
	}
}
