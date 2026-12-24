package scionserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/files/s3test"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// instance is another API with the same database, and nothing on its disk.
func instance(t *testing.T, s *Store) *Store {
	t.Helper()
	n := &Store{App: &core.App{Cfg: config.Config{ReposPath: t.TempDir()}, Pool: s.Pool, Box: s.Box}}
	n.Cfg.S3AllowPrivate = true
	n.App.Scion = n
	return n
}

// inBucket moves the project of a test to a bucket.
func inBucket(t *testing.T) (*Store, *core.Project, *s3test.Server) {
	t.Helper()
	ctx := context.Background()
	s, p := store(t)
	s.Box = crypt.New(strings.Repeat("0123456789abcdef", 4))
	s.Cfg.S3AllowPrivate = true
	s.App.Scion = s
	s3 := s3test.New(t)
	var id int64
	if err := s.Pool.QueryRow(ctx, `INSERT INTO gitness_scion_buckets (endpoint, region, bucket, folder, path_style, access_key, secret_key) VALUES ($1, 'us-east-1', 'test', 'scion', 'true', 'a', $2) RETURNING id`,
		s3.URL, s.Box.EncryptToken("b")).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := s.attach(ctx, p, id); err != nil {
		t.Fatal(err)
	}
	since, err := core.One[time.Time](ctx, s.Pool, `SELECT created_at FROM gitness_scion_repositories WHERE project_id = $1`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := *p
	now.ScionBucket, now.ScionSince = &id, &since
	return s, &now, s3
}

func healthy(t *testing.T, s *Store, p *core.Project) {
	t.Helper()
	ctx := context.Background()
	git := s.Repo(p)
	if out, err := git.Git(ctx, "fsck", "--full", "--strict"); err != nil {
		t.Fatalf("fsck: %v %s", err, out)
	}
	want, err := core.One[string](ctx, s.Pool, `SELECT c.git_sha FROM gitness_scion_refs f JOIN gitness_scion_changesets c ON c.project_id = f.project_id AND c.id = f.target WHERE f.project_id = $1 AND f.name = 'main'`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := git.Ref(ctx, "refs/heads/main"); got != want {
		t.Fatalf("main is at %s for git, %s for scion", got, want)
	}
}

func sameRefs(t *testing.T, p *core.Project, l ...*Store) {
	t.Helper()
	ctx := context.Background()
	first := ""
	for i, s := range l {
		out, err := s.Repo(p).Git(ctx, "for-each-ref", "--format=%(refname) %(objectname)")
		if err != nil {
			t.Fatal(err)
		}
		out += "\n" + s.Repo(p).DefaultBranch(ctx)
		if i == 0 {
			first = out
		} else if out != first {
			t.Fatalf("instance %d has\n%s\nand not\n%s", i, out, first)
		}
	}
}

// Two instances with a disk each send and land at the same time: nothing is lost, and both have it all.
func TestSharedByTwoInstances(t *testing.T) {
	ctx := context.Background()
	a, p, s3 := inBucket(t)
	b := instance(t, a)
	const each = 12
	errs := make(chan error, 4*each)
	var wg sync.WaitGroup
	for i, s := range []*Store{a, b, a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range each {
				r := s.Open(p, By{Name: "service:ann"})
				err := func() error {
					main, err := r.Ref(ctx, "main")
					if err != nil {
						return err
					}
					name := fmt.Sprintf("dir%d/file%d", i, n)
					text := name
					if n == 0 { // too big for the database
						text = big()
					}
					id, err := r.putBlob([]byte(text))
					if err != nil {
						return err
					}
					if err := r.flush(ctx); err != nil {
						return err
					}
					set, err := r.Create(ctx, NewChange{Parents: []scion.ID{main.Target}, Change: newChange(), Meta: scion.Meta{Author: []byte("Ann <ann@example.com>"), Message: []byte(name)},
						Delta: []scion.Change{{Path: name, File: &scion.Info{ID: id, Size: uint64(len(text)), Mode: scion.File}}}})
					if err != nil {
						return err
					}
					// The landing is made by the other one: it has never seen this change.
					other := a
					if s == a {
						other = b
					}
					o := other.Open(p, By{Name: "service:ann"})
					defer o.Close()
					_, err = o.Land(ctx, "main", set.ID, false, false)
					return err
				}()
				r.Close()
				if err != nil {
					errs <- fmt.Errorf("%d/%d: %w", i, n, err)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		return
	}
	time.Sleep(freshFor)
	for _, s := range []*Store{a, b} {
		healthy(t, s, p)
		out, err := s.Repo(p).Git(ctx, "ls-tree", "-r", "--name-only", "main")
		if n := len(strings.Fields(out)); err != nil || n != 4*each {
			t.Fatalf("%d files on main, not %d (%v)", n, 4*each, err)
		}
	}
	sameRefs(t, p, a, b)
	if len(s3.Keys()) == 0 {
		t.Fatal("nothing went to the bucket")
	}

	// The journal becomes one pack: a new instance reads it, and the others go on.
	if err := a.Compact(ctx, p.ID, false); err != nil {
		t.Fatal(err)
	}
	if n, err := core.One[int](ctx, a.Pool, `SELECT count(*) FROM gitness_scion_journal WHERE project_id = $1 AND NOT wiki`, p.ID); err != nil || n != 1 {
		t.Fatalf("%d rows after the compaction (%v)", n, err)
	}
	c := instance(t, a)
	healthy(t, c, p)
	sameRefs(t, p, a, b, c)
	if err := c.Repo(p).UpdateRef(ctx, "refs/heads-of/x", c.Repo(p).Ref(ctx, "refs/heads/main"), ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(freshFor)
	sameRefs(t, p, a, b, c)
}

func big() string {
	var b strings.Builder
	for b.Len() < 4*inlinePack {
		b.WriteString(newChange().String())
	}
	return b.String()
}

// What git writes (tags, merges, the default branch), the wiki, a copy which was left in the middle of a
// change, a database which goes back in time, then the way back to the disk.
func TestSharedReferences(t *testing.T) {
	ctx := context.Background()
	a, p, _ := inBucket(t)
	b := instance(t, a)
	fresh := func() { time.Sleep(freshFor) }
	git := a.Repo(p)
	sha, err := git.CommitActions(ctx, git.Ref(ctx, "refs/heads/main"), "from the editor", gitx.Signature{Name: "Ann", Email: "ann@example.com"}, gitx.Signature{Name: "Ann", Email: "ann@example.com"}, []gitx.Action{{Action: "create", FilePath: "a.txt", Content: "a\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Move(ctx, p, nil, core.RefChange{Old: git.Ref(ctx, "refs/heads/main"), New: sha, Ref: "refs/heads/main"}); err != nil {
		t.Fatal(err)
	}
	if err := git.CreateTag(ctx, "v1", sha, "First\n\nversion", gitx.Signature{Name: "Ann", Email: "ann@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := git.CreateTag(ctx, "v1", sha, "", gitx.Signature{Name: "Ann", Email: "ann@example.com"}); err == nil {
		t.Fatal("a tag was replaced")
	}
	if err := git.CreateTag(ctx, "light", sha, "", gitx.Signature{Name: "Ann", Email: "ann@example.com"}); err != nil {
		t.Fatal(err)
	}
	healthy(t, b, p)
	sameRefs(t, p, a, b)
	if kind, err := b.Repo(p).Git(ctx, "cat-file", "-t", "refs/tags/v1"); err != nil || kind != "tag" {
		t.Fatalf("v1 is a %s (%v)", kind, err)
	}
	if err := b.Repo(p).DeleteRef(ctx, "refs/tags/light"); err != nil {
		t.Fatal(err)
	}
	// A value which has changed is refused, whoever asks.
	if err := git.UpdateRef(ctx, "refs/tags/v1", sha, sha); err == nil {
		t.Fatal("v1 has moved from a value it doesn't have")
	}
	fresh()
	sameRefs(t, p, a, b)

	// The wiki has its own journal.
	if a.WikiRepo(p).Exists() {
		t.Fatal("there's no wiki yet")
	}
	if _, err := a.WikiRepo(p).Create(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	wiki := a.WikiRepo(p)
	page, err := wiki.CommitActions(ctx, "", "home", gitx.Signature{Name: "Ann", Email: "ann@example.com"}, gitx.Signature{Name: "Ann", Email: "ann@example.com"}, []gitx.Action{{Action: "create", FilePath: "home.md", Content: "# Home\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := wiki.UpdateRef(ctx, "refs/heads/main", page, ""); err != nil {
		t.Fatal(err)
	}
	if text, err := b.WikiRepo(p).ReadFile(ctx, "main", "home.md", 100); err != nil || string(text) != "# Home\n" {
		t.Fatalf("the wiki of the other instance: %q (%v)", text, err)
	}

	// An instance died between the change of its copy and the end of the transaction.
	dir := b.Repo(p).Dir
	if err := b.Repo(p).Copied().UpdateRef(ctx, "refs/tags/ghost", sha, ""); err != nil {
		t.Fatal(err)
	}
	now := readState(dir)
	now.dirty = true
	if err := writeState(dir, now); err != nil {
		t.Fatal(err)
	}
	b = &Store{App: b.App}
	b.App.Scion = b
	sameRefs(t, p, a, b)

	// The database is the one of an older backup.
	now = readState(dir)
	now.version += 100
	if err := writeState(dir, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Repo(p).Copied().UpdateRef(ctx, "refs/tags/later", sha, ""); err != nil {
		t.Fatal(err)
	}
	b = &Store{App: b.App}
	b.App.Scion = b
	sameRefs(t, p, a, b)

	// The directory of a copy may go at any time.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	fresh()
	healthy(t, b, p)
	sameRefs(t, p, a, b)

	want, err := git.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.detach(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := a.Repo(p).Ready(ctx); a.Repo(p).Shared != nil && !errors.Is(err, errMoved) {
		t.Fatalf("a call which began before the move: %v", err)
	}
	disk := *p
	disk.ScionBucket = nil
	got, err := b.Repo(&disk).State(ctx) // at the place of the projects of an old GitLab
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d references on the disk, not %d (%v)", len(got), len(want), err)
	}
	if _, err := os.Stat(filepath.Join(b.Repo(&disk).Dir, stateFile)); err == nil {
		t.Fatal("the disk still follows the journal")
	}
	r := a.Open(p, By{Name: "service:ann"})
	defer r.Close()
	if _, err := r.putBlob([]byte("late")); err != nil {
		t.Fatal(err)
	}
	if err := r.flush(ctx); err == nil {
		t.Fatal("a call which began before the move has written at the old place")
	}
}

// Without its bucket, the small changes are still kept, and the big ones refused.
func TestSharedWithoutBucket(t *testing.T) {
	ctx := context.Background()
	a, p, _ := inBucket(t)
	if _, err := a.Pool.Exec(ctx, `UPDATE gitness_scion_buckets SET endpoint = 'http://127.0.0.1:1', updated_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	for text, ok := range map[string]bool{"small": true, big(): false} {
		r := a.Open(p, By{Name: "service:ann"})
		_, err := r.putBlob([]byte(text))
		if err == nil {
			err = r.flush(ctx)
		}
		r.Close()
		if ok != (err == nil) {
			t.Fatalf("%d bytes: %v", len(text), err)
		}
		n, err := core.One[int](ctx, a.Pool, `SELECT count(*) FROM gitness_scion_objects WHERE project_id = $1 AND size = $2 AND get_byte(id, 1) = 1`, p.ID, len(text))
		if err != nil || (n == 1) != ok {
			t.Fatalf("%d bytes: %d rows (%v)", len(text), n, err)
		}
	}
}
