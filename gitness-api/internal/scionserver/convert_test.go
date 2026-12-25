package scionserver

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

func TestConvert(t *testing.T) {
	ctx := context.Background()
	s, scion := store(t)
	git := *scion // the same project, once it's a git one
	git.Scion, git.ScionStore, git.ScionWiki = false, nil, nil
	r := s.Open(scion, ByUser(&core.User{ID: 1, Username: "ann"}))
	defer r.Close()
	begin := func(target string) *core.Conversion {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, $2) ON CONFLICT (project_id) DO UPDATE SET target = excluded.target, status = 'running'`, git.ID, target); err != nil {
			t.Fatal(err)
		}
		return &core.Conversion{ProjectID: git.ID, Target: target}
	}
	end := func(status string, scion int) {
		t.Helper()
		c, err := s.Conversion(ctx, git.ID)
		if err != nil || c.Status != status {
			t.Fatalf("the conversion is %+v, %v: not %s", c, err, status)
		}
		n, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM gitness_scion_stores WHERE project_id = $1 AND NOT wiki`, git.ID)
		if err != nil || n != scion {
			t.Fatalf("%d scion repositories, not %d (%v)", n, scion, err)
		}
		if err := s.Writable(ctx, git.ID); err != nil {
			t.Fatalf("still locked: %v", err)
		}
	}
	again := func() *core.Project { // what the database says
		t.Helper()
		type row struct {
			ID   int64
			Wiki bool
		}
		l, err := core.Rows[row](ctx, s.Pool, `SELECT id, wiki FROM gitness_scion_stores WHERE project_id = $1 ORDER BY wiki`, git.ID)
		if err != nil || len(l) != 2 {
			t.Fatal(l, err)
		}
		p := git
		since, err := core.One[time.Time](ctx, s.Pool, `SELECT created_at FROM gitness_scion_repositories WHERE project_id = $1`, git.ID)
		if err != nil {
			t.Fatal(err)
		}
		p.Scion, p.ScionStore, p.ScionWiki, p.ScionSince = true, &l[0].ID, &l[1].ID, &since
		return &p
	}
	main, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	landed := r.testCommit(t, main.Target, newChange(), "landed", "a.txt", "a\n", "b/c.txt", "c\n")
	if _, err := r.Land(ctx, "main", landed.ID, false, false); err != nil {
		t.Fatal(err)
	}
	waiting := r.testCommit(t, landed.ID, newChange(), "waiting", "a.txt", "aa\n")
	by := gitx.Signature{Name: "Ann", Email: "ann@example.com"}
	if err := s.Repo(scion).CreateTag(ctx, "v1", landed.SHA, "version 1", by); err != nil {
		t.Fatal(err)
	}
	wiki, err := s.WikiRepo(scion).Create(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	page, err := wiki.CommitActions(ctx, "", "page", by, by, []gitx.Action{{Action: "create", FilePath: "home.md", Content: "hello\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := wiki.UpdateRef(ctx, "refs/heads/main", page, ""); err != nil {
		t.Fatal(err)
	}
	tag := s.Repo(scion).Ref(ctx, "refs/tags/v1")

	// Towards git: the change which is on no branch gets its own.
	c := begin(core.GitRepository)
	if s.Writable(ctx, git.ID) != core.ErrConverting {
		t.Fatal("the repository isn't locked")
	}
	if err := s.Convert(ctx, c, scion, nil); err != nil {
		t.Fatal(err)
	}
	end("success", 0)
	repo := s.Repo(&git)
	review := "refs/heads/" + ReviewBranch(waiting.Change)
	for ref, want := range map[string]string{review: waiting.SHA, "refs/heads/main": landed.SHA, "refs/tags/v1": tag} {
		if got := repo.Ref(ctx, ref); got != want {
			t.Fatalf("%s is at %q, not %s", ref, got, want)
		}
	}
	if out, err := repo.Git(ctx, "fsck", "--full", "--strict"); err != nil {
		t.Fatal(out, err)
	}
	if got := s.WikiRepo(&git).Ref(ctx, "refs/heads/main"); got != page {
		t.Fatalf("the wiki is at %q, not %s", got, page)
	}

	// A default branch scion doesn't have: the project stays as it was.
	if err := repo.UpdateRef(ctx, "refs/heads/Other", waiting.SHA, ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetDefaultBranch(ctx, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := s.Convert(ctx, begin(core.ScionRepository), &git, nil); err != nil {
		t.Fatal(err)
	}
	end("failed", 0)

	// Back to scion, with the same commits.
	if err := repo.SetDefaultBranch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if err := s.Convert(ctx, begin(core.ScionRepository), &git, nil); err != nil {
		t.Fatal(err)
	}
	end("success", 1)
	back := again()
	all := exported(t, s, back)
	for ref, want := range map[string]string{review: waiting.SHA, "refs/heads/main": landed.SHA, "refs/heads/Other": waiting.SHA, "refs/tags/v1": tag} {
		if got := all.Ref(ctx, ref); got != want {
			t.Fatalf("%s is at %q, not %s", ref, got, want)
		}
	}
	if got, err := s.WikiRepo(back).ReadFile(ctx, "main", "home.md", 100); err != nil || string(got) != "hello\n" {
		t.Fatalf("the page of the wiki is %q, %v", got, err)
	}

	// A branch which moves after its conversion is followed.
	late, err := repo.CommitActions(ctx, landed.SHA, "late", by, by, []gitx.Action{{Action: "create", FilePath: "late.txt", Content: "late\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRef(ctx, "refs/heads/main", late, landed.SHA); err != nil {
		t.Fatal(err)
	}
	if err := s.follow(ctx, back, nil, repo); err != nil {
		t.Fatal(err)
	}
	x := s.Open(back, ByUser(nil))
	defer x.Close()
	moved, err := x.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if set, err := x.Set(ctx, moved.Target); err != nil || set.SHA != late {
		t.Fatalf("main wasn't followed: %v", err)
	}
}

// The projects of the version before: a git repository, and changesets in the database. The migration asks for
// their conversion, which finds again the changes which wait.
func TestConvertOldProject(t *testing.T) {
	ctx := context.Background()
	s, scion := store(t)
	r := s.Open(scion, ByUser(&core.User{ID: 1, Username: "ann"}))
	defer r.Close()
	main, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	landed := r.testCommit(t, main.Target, newChange(), "landed", "a.txt", "a\n")
	if _, err := r.Land(ctx, "main", landed.ID, false, false); err != nil {
		t.Fatal(err)
	}
	low := r.testCommit(t, landed.ID, newChange(), "low", "b.txt", "b\n")
	high := r.testCommit(t, low.ID, newChange(), "high", "c.txt", "c\n")
	old := *scion
	old.Scion, old.ScionStore, old.ScionWiki = false, nil, nil
	git, err := s.Repo(scion).Export(ctx, s.GitDir(&old, ".git"), "refs/")
	if err != nil {
		t.Fatal(err)
	}
	if err := git.FetchFrom(ctx, s.Repo(scion), high.SHA); err != nil {
		t.Fatal(err)
	}
	if err := git.UpdateRef(ctx, "refs/keep-around/"+high.SHA, high.SHA, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_stores`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_waiting`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, 'scion')`, old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Convert(ctx, &core.Conversion{ProjectID: old.ID, Target: core.ScionRepository}, &old, nil); err != nil {
		t.Fatal(err)
	}
	c, err := s.Conversion(ctx, old.ID)
	if err != nil || c.Status != "success" {
		t.Fatalf("%+v %v", c, err)
	}
	now := *scion
	var id int64
	if err := s.Pool.QueryRow(ctx, `SELECT id FROM gitness_scion_stores WHERE NOT wiki`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	now.ScionStore = &id
	x := s.Open(&now, ByUser(nil))
	defer x.Close()
	ref, err := x.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if set, err := x.Set(ctx, ref.Target); err != nil || set.SHA != landed.SHA || set.ID != landed.ID {
		t.Fatalf("main is %+v, not %s (%v)", set, landed.SHA, err)
	}
	l, err := s.Changes(ctx, &now)
	if err != nil {
		t.Fatal(err)
	}
	var shas []string
	for _, w := range l {
		shas = append(shas, w.Head.SHA)
	}
	if !slices.Contains(shas, high.SHA) {
		t.Fatalf("the waiting changes are %v, without %s", shas, high.SHA)
	}
	if _, err := os.Stat(git.Dir); err != nil {
		t.Fatal("the git repository was deleted at once")
	}
}
