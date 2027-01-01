package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitness-api/internal/crypt"
	"gitness-api/internal/gitx"
)

func TestImport(t *testing.T) {
	a, ctx := database(t, nil), context.Background()
	a.Box, a.Cfg.ReposPath = crypt.New(strings.Repeat("k", 64)), t.TempDir()
	u := &User{ID: 1}
	source := filepath.Join(t.TempDir(), "x.git")
	if _, err := gitx.Init(ctx, source, "trunk"); err != nil {
		t.Fatal(err)
	}
	in := exec.Command("git", "--git-dir", source, "fast-import", "--quiet")
	in.Stdin = strings.NewReader("commit refs/heads/trunk\ncommitter Ann <ann@example.com> 1700000000 +0000\ndata 1\nx\nM 100644 inline a\ndata 1\na\n")
	if out, err := in.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer private.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }))
	defer broken.Close()
	for i, c := range []struct {
		name, url, status string
		try               int
		scion             bool
		branch            string
	}{
		{"git", source, "success", 1, false, "trunk"},
		{"scion", source, "running", 1, true, "trunk"}, // its conversion comes next, under the same lock
		{"refused", private.URL + "/x.git", "failed", 1, false, ""},
		{"cut, for now", broken.URL + "/x.git", "running", 1, false, ""},
		{"cut, for good", broken.URL + "/x.git", "failed", importTries, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &Project{ID: int64(i + 1), FullPath: fmt.Sprint("p", i)}
			a.mustExec(t, `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, 'import')`, p.ID)
			if err := a.startImport(ctx, p, u, NewProject{ImportURL: c.url, Scion: c.scion}); err != nil {
				t.Fatal(err)
			}
			if err := a.Writable(ctx, p.ID); err != ErrImporting {
				t.Fatalf("the repository isn't locked: %v", err)
			}
			if kept, err := One[string](ctx, a.Pool, `SELECT payload::text FROM gitness_jobs WHERE kind = $1 AND payload::text LIKE $2`, importKind, "%"+c.url+"%"); err != nil || kept != "" {
				t.Fatalf("the address is readable in the database: %s, %v", kept, err)
			}
			task := Task{Project: p.ID, User: u.ID}.With(importOrder{URL: a.Box.EncryptToken(c.url), Scion: c.scion})
			err := a.importJob(context.WithValue(ctx, tryKey{}, job{Attempts: c.try, MaxAttempts: 10}), task, p, u)
			if (err != nil) != (c.branch == "" && c.status == "running") {
				t.Fatalf("the job: %v", err)
			}
			got, err := a.Conversion(ctx, p.ID)
			if err != nil || got.Status != c.status || (got.Error != nil) != (c.status == "failed") {
				t.Fatalf("%+v, %v", got, err)
			}
			if locked := a.Writable(ctx, p.ID) != nil; locked != (c.status == "running") {
				t.Errorf("locked: %v", locked)
			}
			repo := gitx.Repo{Dir: a.GitDir(p, ".git")}
			if !repo.Exists() || repo.IsEmpty(ctx) != (c.branch == "") || c.branch != "" && repo.DefaultBranch(ctx) != c.branch {
				t.Errorf("the repository has the branch %q, not %q", repo.DefaultBranch(ctx), c.branch)
			}
			next, err := One[int](ctx, a.Pool, `SELECT count(*) FROM gitness_jobs WHERE kind = $1 AND (payload->>'project')::bigint = $2`, conversionJob, p.ID)
			if err != nil || (next == 1) != c.scion {
				t.Errorf("%d conversions are asked, %v", next, err)
			}
		})
	}
}
