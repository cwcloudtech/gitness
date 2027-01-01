package core

import (
	"context"
	"encoding/json"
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

func TestFork(t *testing.T) {
	a, ctx := database(t, nil), context.Background()
	a.Box, a.Cfg.ReposPath = crypt.New(strings.Repeat("k", 64)), t.TempDir()
	a.mustExec(t, `INSERT INTO namespaces (id, name, path, type, organization_id, traversal_ids) VALUES (1, 'g', 'g', 'Group', 1, '{1}')`)
	a.mustExec(t, `INSERT INTO projects (id, name, path, namespace_id, project_namespace_id, organization_id) VALUES (1, 'src', 'src', 1, 2, 1)`)
	a.mustExec(t, `INSERT INTO routes (source_id, source_type, path, name, namespace_id) VALUES (1, 'Namespace', 'g', 'g', 1), (1, 'Project', 'g/src', 'src', 2)`)
	src, err := a.ProjectByID(ctx, 1)
	if err != nil || src == nil {
		t.Fatal(src, err)
	}
	repo, err := gitx.Init(ctx, a.GitDir(src, ".git"), "trunk")
	if err != nil {
		t.Fatal(err)
	}
	by := gitx.Signature{Name: "Ann", Email: "ann@example.com"}
	sha, err := repo.CommitActions(ctx, "", "first", by, by, []gitx.Action{{Action: "create", FilePath: "a", Content: "a"}})
	if err == nil {
		err = repo.UpdateRef(ctx, "refs/heads/trunk", sha, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		of           int64
		status, head string
	}{{1, "success", sha}, {9, "failed", ""}} { // the second one was deleted meanwhile
		p := &Project{ID: int64(i + 2), FullPath: fmt.Sprint("g/fork", i)}
		a.mustExec(t, `INSERT INTO gitness_conversions (project_id, target) VALUES ($1, 'import')`, p.ID)
		if err := a.startImport(ctx, p, &User{ID: 1}, NewProject{ForkedFrom: &Project{ID: c.of}}); err != nil {
			t.Fatal(err)
		}
		if err := a.Writable(ctx, p.ID); err != ErrImporting {
			t.Fatalf("the fork isn't locked: %v", err)
		}
		task, err := One[string](ctx, a.Pool, `SELECT payload::text FROM gitness_jobs WHERE (payload->>'project')::bigint = $1`, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		var order Task
		if err := json.Unmarshal([]byte(task), &order); err != nil {
			t.Fatal(err)
		}
		if err := a.importJob(ctx, order, p, &User{ID: 1}); err != nil {
			t.Fatal(err)
		}
		got, err := a.Conversion(ctx, p.ID)
		if err != nil || got.Status != c.status || c.status == "failed" && Deref(got.Error) != string(errForkedGone) {
			t.Fatalf("%+v, %v", got, err)
		}
		fork := gitx.Repo{Dir: a.GitDir(p, ".git")}
		if head := fork.Ref(ctx, "refs/heads/trunk"); head != c.head || !fork.Exists() {
			t.Errorf("the fork is at %q, not %q", head, c.head)
		}
		if err := a.Writable(ctx, p.ID); err != nil {
			t.Errorf("still locked: %v", err)
		}
	}
}
