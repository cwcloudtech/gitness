package scionserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// store has empty copies of the tables of GITNESS_TEST_DATABASE_URL, a PostgreSQL where the
// migrations have run. Without it, the test is skipped.
func store(t *testing.T) (*Store, *core.Project) {
	url := os.Getenv("GITNESS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GITNESS_TEST_DATABASE_URL isn't set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"gitness_test_scion_" + newChange().String()[:12]}.Sanitize()
	exec := func(sql string) {
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA ` + schema)
	t.Cleanup(func() {
		exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close(ctx)
	})
	for _, table := range []string{"repositories", "objects", "changesets", "refs", "ref_log", "landed"} {
		exec(`CREATE TABLE ` + schema + `.gitness_scion_` + table + ` (LIKE public.gitness_scion_` + table + ` INCLUDING ALL)`)
		if table != "repositories" { // a copy doesn't have the foreign keys
			exec(`ALTER TABLE ` + schema + `.gitness_scion_` + table + ` ADD FOREIGN KEY (project_id) REFERENCES ` + schema + `.gitness_scion_repositories (project_id) ON DELETE CASCADE`)
		}
	}
	for _, table := range []string{"scion_buckets", "scion_storages", "scion_stores", "scion_packs", "scion_contents", "scion_names", "scion_waiting", "jobs"} {
		exec(`CREATE TABLE ` + schema + `.gitness_` + table + ` (LIKE public.gitness_` + table + ` INCLUDING ALL)`)
	}
	for _, table := range []string{"stores", "waiting"} {
		exec(`ALTER TABLE ` + schema + `.gitness_scion_` + table + ` ADD FOREIGN KEY (project_id) REFERENCES ` + schema + `.gitness_scion_repositories (project_id) ON DELETE CASCADE`)
	}
	for _, table := range []string{"packs", "contents", "names"} {
		exec(`ALTER TABLE ` + schema + `.gitness_scion_` + table + ` ADD FOREIGN KEY (store_id) REFERENCES ` + schema + `.gitness_scion_stores (id) ON DELETE CASCADE`)
	}
	exec(`ALTER TABLE ` + schema + `.gitness_scion_contents ADD FOREIGN KEY (pack_id) REFERENCES ` + schema + `.gitness_scion_packs (id)`)
	exec(`CREATE TABLE ` + schema + `.gitness_conversions (LIKE public.gitness_conversions INCLUDING ALL)`)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := db.Open(ctx, url+sep+"search_path="+strings.Trim(schema, `"`)+",public", 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &Store{App: &core.App{Cfg: config.Config{ReposPath: t.TempDir()}, Pool: pool}, Blocks: files.NewCache(t.TempDir(), 64<<20), Frames: NewFrames(t.TempDir(), 64<<20)}
	s.App.Scion = s
	p := &core.Project{ID: 1, FullPath: "a/b"}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return core.SetScion(ctx, tx, p.ID) }); err != nil {
		t.Fatal(err)
	}
	if p, err = s.Create(ctx, p, nil, "main", nil); err != nil {
		t.Fatal(err)
	}
	return s, p
}

// exported is the repository as a real git reads it, which finds it sound.
func exported(t *testing.T, s *Store, p *core.Project) gitx.Repo {
	t.Helper()
	ctx := context.Background()
	git, err := s.Repo(p).Export(ctx, filepath.Join(t.TempDir(), "x.git"), "refs/")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := git.Git(ctx, "fsck", "--full", "--strict"); err != nil || strings.Contains(out, "missing") {
		t.Fatalf("git fsck: %v %s", err, out)
	}
	return git
}

// commit writes files on top of a changeset. An empty text removes the file.
func (r *Repo) testCommit(t *testing.T, parent scion.ID, change scion.ChangeID, message string, files ...string) *Set {
	t.Helper()
	ctx := context.Background()
	n := NewChange{Parents: []scion.ID{parent}, Change: change, Meta: scion.Meta{Author: []byte("Ann <ann@example.com>"), AuthorTime: scion.Time{Seconds: time.Now().Unix()}, Message: []byte(message)}}
	for i := 0; i < len(files); i += 2 {
		c := scion.Change{Path: files[i]}
		if text := files[i+1]; text != "" {
			id, err := r.putBlob([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			c.File = &scion.Info{ID: id, Size: uint64(len(text)), Mode: scion.File}
		}
		n.Delta = append(n.Delta, c)
	}
	if err := r.flush(ctx); err != nil {
		t.Fatal(err)
	}
	set, err := r.Create(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func (r *Repo) testShow(t *testing.T, what string) string {
	t.Helper()
	rev, path, _ := strings.Cut(what, ":")
	out, err := r.git.ReadFile(context.Background(), rev, path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(out), "\n")
}

// Two stacked changes, one of them amended, land on a branch which has moved. Git sees the result.
func TestLand(t *testing.T) {
	s, p := store(t)
	ctx := context.Background()
	r := s.Open(p, By{Name: "service:ann"})
	defer r.Close()
	main := func() *Ref {
		ref, err := r.Ref(ctx, "main")
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	start := r.testCommit(t, main().Target, newChange(), "start", "a", "1\n2\n3\n4\n5\n", "dir/b", "b\n")
	land := func(id scion.ID, n int) {
		t.Helper()
		out, err := r.Land(ctx, "main", id, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Landed) != n {
			t.Errorf("%d changes landed, not %d", len(out.Landed), n)
		}
	}
	land(start.ID, 1)

	low, high := newChange(), newChange()
	_ = r.testCommit(t, start.ID, low, "low", "a", "one\n2\n3\n4\n5\n")
	first := r.testCommit(t, start.ID, low, "low, again", "a", "ONE\n2\n3\n4\n5\n")
	second := r.testCommit(t, first.ID, high, "high", "dir/b", "", "dir/c", "c\n")
	other := r.testCommit(t, start.ID, newChange(), "other", "a", "1\n2\n3\n4\nfive\n")
	land(other.ID, 1)
	land(second.ID, 2)

	tip, err := r.Set(ctx, main().Target)
	if err != nil {
		t.Fatal(err)
	}
	if tip.Change != high {
		t.Errorf("the change of the branch is %s, not %s", tip.Change, high)
	}
	if got := r.testShow(t, "refs/heads/main:a"); got != "ONE\n2\n3\n4\nfive" {
		t.Errorf("a is %q", got)
	}
	git := exported(t, s, p)
	if got, err := git.Git(ctx, "log", "-1", "--format=%s|%an <%ae>|%H", "refs/heads/main"); err != nil || strings.TrimSpace(got) != "high|Ann <ann@example.com>|"+tip.SHA {
		t.Errorf("the commit is %q, %v", got, err)
	}
	if out, err := git.Git(ctx, "log", "--format=%s", "refs/heads/main"); err != nil || strings.TrimSpace(out) != "high\nlow, again\nother\nstart\nroot" {
		t.Errorf("the history is %q, %v", out, err)
	}

	// A second landing changes nothing, and a conflict neither.
	version := main().Version
	late := r.testCommit(t, start.ID, newChange(), "late", "a", "uno\n2\n3\n4\n5\n")
	if _, err := r.Land(ctx, "main", late.ID, false, false); !isCode(err, scion.MergeConflict) {
		t.Errorf("a conflict gives %v", err)
	}
	if main().Version != version {
		t.Error("the branch moved")
	}
}

// A merge request: its conflicts are found without keeping anything, its changes keep their identity.
func TestMergeRequest(t *testing.T) {
	s, p := store(t)
	ctx := context.Background()
	r := s.Open(p, By{Name: "service:ann"})
	defer r.Close()
	ref, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	base := r.testCommit(t, ref.Target, newChange(), "base", "a", "1\n2\n3\n")
	mine := r.testCommit(t, base.ID, newChange(), "mine", "a", "1\n2\nthree\n")
	theirs := r.testCommit(t, base.ID, newChange(), "theirs", "a", "one\n2\n3\n")
	against := r.testCommit(t, base.ID, newChange(), "against", "a", "1\n2\nTHREE\n")

	if err := s.Conflicts(ctx, p, theirs.SHA, mine.SHA, "main"); err != nil {
		t.Errorf("no conflict was expected: %v", err)
	}
	if err := s.Conflicts(ctx, p, against.SHA, mine.SHA, "main"); !errors.Is(err, gitx.ErrConflict) {
		t.Errorf("a conflict was expected, not %v", err)
	}
	out, err := s.MergeRequest(ctx, p, nil, MergeOptions{Target: theirs.SHA, Head: mine.SHA, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.testShow(t, out.SHA+":a"); got != "one\n2\nthree" {
		t.Errorf("a is %q", got)
	}
	ids, err := s.Name(ctx, p, []string{out.SHA})
	if err != nil {
		t.Fatal(err)
	}
	if ids[out.SHA].Change != mine.Change.String() {
		t.Errorf("the change is %s, not %s", ids[out.SHA].Change, mine.Change)
	}
}
