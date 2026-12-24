package gitx

import (
	"context"
	"os/exec"
	"reflect"
	"testing"
)

func TestActivity(t *testing.T) {
	dir := t.TempDir()
	git := func(who, day string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_AUTHOR_NAME="+who, "GIT_AUTHOR_EMAIL="+who+"@example.com",
			"GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@example.com", "GIT_AUTHOR_DATE="+day+"T12:00:00Z", "GIT_COMMITTER_DATE="+day+"T12:00:00Z")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("ann", "2026-01-01", "init", "-q", "-b", "main")
	git("ann", "2026-01-01", "commit", "-q", "--allow-empty", "-m", "1")
	git("ann", "2026-01-01", "switch", "-q", "-c", "feature/x")
	git("bob", "2026-01-02", "commit", "-q", "--allow-empty", "-m", "2")
	git("ann", "2026-01-03", "switch", "-q", "main")
	git("Ann", "2026-01-03", "commit", "-q", "--allow-empty", "-m", "3")
	git("ann", "2026-01-04", "merge", "-q", "--no-ff", "-m", "merge", "feature/x")
	git("ann", "2026-01-04", "tag", "-a", "v1", "-m", "v1")

	repo, ctx := Repo{Dir: dir + "/.git"}, context.Background()
	list, err := repo.Contributors(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Contributor{}
	for _, c := range list {
		got[c.Name] = *c
	}
	// The merge isn't counted, and the case of an address doesn't make two people.
	want := map[string]Contributor{
		"Ann": {Name: "Ann", Email: "Ann@example.com", Commits: 2, Days: map[string]int{"2026-01-01": 1, "2026-01-03": 1}},
		"bob": {Name: "bob", Email: "bob@example.com", Commits: 1, Days: map[string]int{"2026-01-02": 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("contributors: %v, want %v", got, want)
	}
	if _, err := repo.Contributors(ctx, "nothing"); err == nil {
		t.Error("an unknown revision has contributors")
	}

	head, err := repo.Resolve(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	names, err := repo.RefNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []RefName{{"branch", "main"}, {"tag", "v1"}}; !reflect.DeepEqual(names[head], want) {
		t.Errorf("references of the merge: %v, want %v", names[head], want)
	}
	if commits, err := repo.Log(ctx, "", LogOptions{Heads: true}); err != nil || len(commits) != 4 {
		t.Errorf("commits of all the branches: %d, %v", len(commits), err)
	}
}
