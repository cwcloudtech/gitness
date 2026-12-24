package scionserver

import (
	"context"
	"testing"

	"gitness-api/internal/core"
)

func TestConvert(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(&core.User{ID: 1, Username: "ann"}))
	defer r.Close()
	begin := func(target string) *core.Conversion {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, $2) ON CONFLICT (project_id) DO UPDATE SET target = excluded.target, status = 'running'`, p.ID, target); err != nil {
			t.Fatal(err)
		}
		return &core.Conversion{ProjectID: p.ID, Target: target}
	}
	end := func(status string, scion int) {
		t.Helper()
		c, err := s.Conversion(ctx, p.ID)
		if err != nil || c.Status != status {
			t.Fatalf("the conversion is %+v, %v: not %s", c, err, status)
		}
		n, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM gitness_scion_repositories WHERE project_id = $1`, p.ID)
		if err != nil || n != scion {
			t.Fatalf("%d scion repositories, not %d (%v)", n, scion, err)
		}
		if err := s.Writable(ctx, p.ID); err != nil {
			t.Fatalf("still locked: %v", err)
		}
	}
	main, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	waiting := r.testCommit(t, main.Target, newChange(), "waiting", "a.txt", "a\n")

	// Towards git: the change which is on no branch gets its own.
	c := begin(core.GitRepository)
	if s.Writable(ctx, p.ID) != core.ErrConverting {
		t.Fatal("the repository isn't locked")
	}
	if err := s.Convert(ctx, c, p, nil); err != nil {
		t.Fatal(err)
	}
	end("success", 0)
	if got := s.Repo(p).Ref(ctx, "refs/heads/"+ReviewBranch(waiting.Change)); got != waiting.SHA {
		t.Fatalf("the branch of the change is at %q, not %s", got, waiting.SHA)
	}

	// A default branch scion doesn't have: the project stays as it was.
	if err := s.Repo(p).UpdateRef(ctx, "refs/heads/Main", waiting.SHA, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Repo(p).SetDefaultBranch(ctx, "Main"); err != nil {
		t.Fatal(err)
	}
	if err := s.Convert(ctx, begin(core.ScionRepository), p, nil); err != nil {
		t.Fatal(err)
	}
	end("failed", 0)

	// A branch which moves after its conversion is followed.
	if err := s.Repo(p).SetDefaultBranch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if err := s.Convert(ctx, begin(core.ScionRepository), p, nil); err != nil {
		t.Fatal(err)
	}
	end("success", 1)
	if err := s.Repo(p).UpdateRef(ctx, "refs/heads/main", waiting.SHA, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.follow(ctx, p, nil); err != nil {
		t.Fatal(err)
	}
	moved, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if set, err := r.Set(ctx, moved.Target); err != nil || set.SHA != waiting.SHA {
		t.Fatalf("main wasn't followed: %v", err)
	}
}
