package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/gitx"
	"gitness-api/internal/remote"
)

func TestCompareRefs(t *testing.T) {
	ctx := context.Background()
	repo, err := gitx.Init(ctx, t.TempDir()+"/a.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Git(ctx, "hash-object", "-t", "tree", "-w", "/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	commit := func(text string, parents ...string) string {
		args := []string{"-c", "user.name=a", "-c", "user.email=a@example.com", "commit-tree", tree, "-m", text}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		sha, err := repo.Git(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	base := commit("base")
	next, other := commit("next", base), commit("other", base)
	merged, rewritten := commit("merged", next, other), commit("rewritten")
	for name, x := range map[string]struct {
		here, there, seen string
		branch            bool
		want              int
	}{
		"the same":                     {base, base, "", true, refSame},
		"commits there":                {base, next, base, true, refForward},
		"commits there, first import":  {base, next, "", true, refForward},
		"commits here":                 {next, base, base, true, refAhead},
		"commits on both sides":        {next, other, base, true, refConflicts},
		"merged here since then":       {merged, other, base, true, refAhead},
		"rewritten there, as it was":   {base, rewritten, base, true, refForward},
		"rewritten there and changed":  {next, rewritten, base, true, refConflicts},
		"rewritten here":               {rewritten, base, base, true, refAhead},
		"a conflict which was refused": {next, other, other, true, refAhead},
		"a tag moved there":            {base, next, base, false, refForward},
		"a tag moved here":             {next, base, base, false, refAhead},
		"a tag, never seen":            {base, next, "", false, refConflicts},
	} {
		if got := compareRefs(ctx, repo, x.here, x.there, x.seen, x.branch); got != x.want {
			t.Errorf("%s: %d, want %d", name, got, x.want)
		}
	}
}

// What has no date is only written again when it changed there: the changes made here stay.
func TestOnce(t *testing.T) {
	calls := []bool{}
	write := func(replace bool) error { calls = append(calls, replace); return nil }
	o := &place{seen: map[string]string{}}
	check := func(what string, want ...bool) {
		t.Helper()
		if len(calls) != len(want) || len(want) > 0 && calls[len(calls)-1] != want[len(want)-1] {
			t.Errorf("%s: %v, want %v", what, calls, want)
		}
	}
	if err := o.once("a", "red", func(bool) error { return errors.New("no") }); err == nil || len(o.seen) > 0 {
		t.Error("a failure must be tried again")
	}
	_ = o.once("a", "red", write)
	check("never seen: what is here stays", false)
	_ = o.once("a", "red", write)
	check("unchanged", false)
	_ = o.once("a", "blue", write)
	check("changed there", false, true)
	calls = nil
	fresh := &place{seen: map[string]string{}, created: true}
	_ = fresh.once("a", "red", write)
	check("a new project", true)
}

func TestImportProblems(t *testing.T) {
	if s := importError(errors.New("pq: secret detail")); strings.Contains(s, "secret") {
		t.Error(s)
	}
	if s := importError(&remote.UnreachableError{Err: &remote.StatusError{Code: 502, Path: "/x"}}); !strings.Contains(s, "doesn't answer") {
		t.Error(s)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 678900000, time.UTC)
	cut := at.Truncate(time.Millisecond)
	if !same(at, &cut) || same(at.Add(time.Second), &cut) || same(at, nil) {
		t.Error("the copy of an item is known by its date")
	}
}
