package scionserver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

// history makes a git repository where each commit changes a file, with a submodule, an executable and a merge.
func history(t *testing.T, dir string, commits int, more string) {
	t.Helper()
	var in strings.Builder
	for i := 1; i <= commits; i++ {
		fmt.Fprintf(&in, "commit refs/heads/main\nmark :%d\ncommitter Ann <ann@example.com> %d +0100\ndata 2\nc\n", i, 1_700_000_000+i)
		if i > 1 {
			fmt.Fprintf(&in, "from :%d\n", i-1)
		}
		if i == commits {
			fmt.Fprintf(&in, "merge :%d\n", i/2)
		}
		text := fmt.Sprintf("text %d\n", i)
		fmt.Fprintf(&in, "M 100644 inline d%d/e/f%d\ndata %d\n%s", i%5, i%17, len(text), text)
		if i == 3 {
			fmt.Fprintf(&in, "M 100755 inline run.sh\ndata 2\nx\nM 160000 %040d d1/sub\n", 7)
		}
	}
	in.WriteString("tag v1\nfrom :2\ntagger Ann <ann@example.com> 1700000000 +0000\ndata 2\nt\n" + more)
	if _, err := gitx.Init(context.Background(), dir, "main"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "--git-dir", dir, "fast-import", "--quiet")
	cmd.Stdin = strings.NewReader(in.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// toConvert is a git project whose conversion is asked.
func toConvert(t *testing.T, commits int, more string) (*Store, *core.Project) {
	s, made := store(t)
	p := *made
	p.Scion, p.ScionStore, p.ScionWiki, p.ScionSince = false, nil, nil, nil
	if _, err := s.Pool.Exec(context.Background(), `DELETE FROM gitness_scion_repositories`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(context.Background(), `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, 'scion')`, p.ID); err != nil {
		t.Fatal(err)
	}
	dir := s.GitDir(&p, ".git")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	history(t, dir, commits, more)
	return s, &p
}

func TestConversionGoesOn(t *testing.T) {
	old := copyObjects
	copyObjects = 100
	t.Cleanup(func() { copyObjects = old })
	ctx := context.Background()
	s, p := toConvert(t, 700, "")
	count := func(sql string) int {
		t.Helper()
		n, err := core.One[int](ctx, s.Pool, sql)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	const objects, sets = `SELECT count(*) FROM gitness_scion_contents`, `SELECT count(*) FROM gitness_scion_changesets`
	// A try which dies once some objects are there.
	dying, die := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for dying.Err() == nil {
			if n, err := core.One[int](ctx, s.Pool, objects); err != nil || n > 150 {
				die()
			}
		}
	}()
	err := s.toScion(dying, p, nil, false)
	die()
	<-watched
	if err == nil {
		t.Fatal("the first try has ended")
	}
	first, store := count(objects), count(`SELECT min(id)::int FROM gitness_scion_stores`)
	if first < 150 || count(sets) != 0 {
		t.Fatalf("%d objects and %d changesets after the first try", first, count(sets))
	}
	if err := s.toScion(ctx, p, nil, false); err != nil {
		t.Fatal(err)
	}
	if now := count(`SELECT min(id)::int FROM gitness_scion_stores`); now != store {
		t.Error("the second try has begun again")
	}
	if n, total := count(sets), count(`SELECT total::int FROM gitness_conversions`); n != 700 || total != 700 {
		t.Errorf("%d changesets, and a total of %d", n, total)
	}
	type row struct {
		ID   int64
		Wiki bool
	}
	l, err := core.Rows[row](ctx, s.Pool, `SELECT id, wiki FROM gitness_scion_stores ORDER BY wiki`)
	if err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	made := *p
	made.Scion, made.ScionStore, made.ScionWiki = true, &l[0].ID, &l[1].ID
	git := gitx.Repo{Dir: s.GitDir(p, ".git")}
	out := exported(t, s, &made)
	want, err := git.Git(ctx, "rev-list", "--all", "--objects")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := out.Git(ctx, "rev-list", "--all", "--objects"); err != nil || got != want {
		t.Errorf("the repository isn't the same: %v", err)
	}
}

// A file scion can't have is refused before anything is copied, unless no branch has it.
func TestConversionRefusesBigFile(t *testing.T) {
	ctx := context.Background()
	big := "blob\nmark :900\ndata 104857601\n" + strings.Repeat("x", 104857601) + "\n"
	s, p := toConvert(t, 5, big)
	if err := s.toScion(ctx, p, nil, false); err != nil {
		t.Errorf("a file which no branch has: %v", err)
	}
	s, p = toConvert(t, 5, big+"commit refs/heads/main\ncommitter Ann <ann@example.com> 1700001000 +0000\ndata 2\nb\nM 100644 :900 videos/a b.mp4\n")
	err := s.toScion(ctx, p, nil, false)
	if err == nil || !strings.Contains(err.Error(), "videos/a b.mp4 is over 100 MiB") {
		t.Errorf("a big file: %v", err)
	}
	if n, _ := core.One[int](ctx, s.Pool, `SELECT count(*) FROM gitness_scion_packs`); n != 0 {
		t.Errorf("%d packs were sent", n)
	}
}
