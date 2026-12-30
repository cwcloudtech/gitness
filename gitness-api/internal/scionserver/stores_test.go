package scionserver

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
)

// noise can't be compressed.
func noise(n int) string {
	r, b := rand.New(rand.NewPCG(uint64(n), 1)), make([]byte, n) // #nosec G404 -- a test
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

func bucketOf(t *testing.T, s *Store) *int64 {
	t.Helper()
	s.Box = crypt.New(strings.Repeat("0123456789abcdef", 4))
	s.Cfg.S3AllowPrivate = true
	s3 := s3test.New(t)
	var id int64
	if err := s.Pool.QueryRow(context.Background(), `INSERT INTO gitness_scion_buckets (endpoint, region, bucket, folder, path_style, access_key, secret_key) VALUES ($1, 'us-east-1', 'test', 'scion', 'true', 'a', $2) RETURNING id`,
		s3.URL, s.Box.EncryptToken("b")).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return &id
}

// The packs: big files, many files, their deltas, on the disk and in a bucket, while others write.
func TestPacks(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	c := s.contents(*p.ScionStore)
	count := func(sql string) int {
		t.Helper()
		n, err := core.One[int](ctx, s.Pool, sql)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	ref, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	last := r.testCommit(t, ref.Target, newChange(), "big", "big.bin", noise(3<<20), "small.txt", "small\n")
	if n := count(`SELECT count(*) FROM gitness_scion_packs WHERE used`); n != 1 {
		t.Fatalf("%d packs for a big file", n)
	}
	// A file which changes a little each time, and more than the database keeps.
	text := make([]string, 9000)
	for i := range text {
		text[i] = fmt.Sprintf("%x", noise(40 + i%977)[i%7:40])
	}
	for i := range 60 {
		text[i*371%len(text)] = fmt.Sprint("line ", i)
		last = r.testCommit(t, last.ID, newChange(), fmt.Sprint("version ", i), fmt.Sprintf("d/%d.txt", i), "x\n", "file.txt", strings.Join(text, "\n"))
	}
	if _, err := r.Land(ctx, "main", last.ID, false, false); err != nil {
		t.Fatal(err)
	}
	before := count(`SELECT sum(length(data)) FROM gitness_scion_contents WHERE kind IN (2, 3)`)
	if before < packFrom {
		t.Fatalf("only %d bytes to pack", before)
	}
	if err := s.PackAll(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM gitness_scion_contents WHERE data IS NOT NULL AND kind IN (2, 3) AND size > 0`); n != 0 {
		t.Fatalf("%d objects stay in the database", n)
	}
	if n := count(`SELECT count(*) FROM gitness_scion_contents WHERE base IS NOT NULL`); n < 50 {
		t.Fatalf("only %d deltas", n)
	}
	if n := count(`SELECT max(size) FROM gitness_scion_packs WHERE id = (SELECT max(id) FROM gitness_scion_packs)`); n > before/5 {
		t.Fatalf("the pack takes %d bytes, the objects took %d", n, before)
	}
	healthy := func(p *core.Project) {
		t.Helper()
		s.objects = cache{}
		s.graphs.open = nil
		if got := exported(t, s, p).Ref(ctx, "refs/heads/main"); got != s.Repo(p).Ref(ctx, "refs/heads/main") || got == "" {
			t.Fatalf("main is at %q", got)
		}
	}
	healthy(p)

	// To a bucket, while someone writes.
	bucket := bucketOf(t, s)
	tip, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	var g sync.WaitGroup
	made := make(chan error, 8)
	for i := range 8 {
		g.Go(func() {
			x := s.Open(p, ByUser(nil))
			defer x.Close()
			id, err := x.putBlob([]byte(noise(2<<20 + i)))
			if err == nil {
				err = x.flush(ctx)
			}
			if err == nil {
				_, err = x.Create(ctx, NewChange{Parents: []scion.ID{tip.Target}, Change: newChange(), Meta: scion.Meta{Author: []byte("Ann <a@b.c>"), Message: []byte("x")},
					Delta: []scion.Change{{Path: "new.bin", File: &scion.Info{ID: id, Size: uint64(2<<20 + i), Mode: scion.File}}}})
			}
			made <- err
		})
	}
	if err := c.moveTo(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	g.Wait()
	close(made)
	for err := range made {
		if err != nil && !errors.Is(err, errMoved) {
			t.Error(err)
		}
	}
	disk := filepath.Join(s.Cfg.ReposPath, packDir)
	if err := os.RemoveAll(disk); err != nil {
		t.Fatal(err)
	}
	healthy(p)

	// A backup has everything on its disk. The restored instance may have lost the bucket.
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_scion_stores SET bucket_id = NULL WHERE id = $1`, c.store); err != nil {
		t.Fatal(err)
	}
	healthy(p)
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_scion_stores SET bucket_id = $2 WHERE id = $1`, c.store, bucket); err != nil {
		t.Fatal(err)
	}

	// Back to the disk, which had nothing left.
	if err := os.RemoveAll(disk); err != nil {
		t.Fatal(err)
	}
	if err := c.moveTo(ctx, nil); err != nil {
		t.Fatal(err)
	}
	healthy(p)

	// A fork has its own packs.
	fork := &core.Project{ID: 2, FullPath: "a/fork", ForkedFromID: &p.ID}
	if err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return core.SetScion(ctx, tx, fork.ID) }); err != nil {
		t.Fatal(err)
	}
	from := s.Repo(p)
	made2, err := s.Create(ctx, fork, nil, "main", &from)
	if err != nil {
		t.Fatal(err)
	}
	x := s.Open(made2, ByUser(nil))
	defer x.Close()
	if ref, err := x.Ref(ctx, "main"); err != nil || ref.Target != tip.Target {
		t.Fatalf("the fork has another changeset (%v)", err)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_repositories WHERE project_id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	healthy(made2)
}

// The names of git: what is expected, and the ones which can't be together.
func TestNames(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Repo(p)
	sha := r.Ref(ctx, "refs/heads/main")
	if err := r.UpdateRef(ctx, "refs/heads/a/b", sha, gitx.ZeroSHA); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"refs/heads/a", "refs/heads/a/b/c"} {
		if err := r.UpdateRef(ctx, name, sha, ""); err == nil {
			t.Errorf("%s was created", name)
		}
	}
	if err := r.UpdateRef(ctx, "refs/heads/a-b", sha, ""); err != nil {
		t.Error(err)
	}
	if err := r.UpdateRef(ctx, "refs/heads/a/b", sha, gitx.ZeroSHA); !errors.Is(err, gitx.ErrConflict) {
		t.Errorf("a branch was created twice: %v", err)
	}
	if err := r.UpdateRefs(ctx, gitx.RefUpdate{Ref: "refs/x/1", New: sha}, gitx.RefUpdate{Ref: "refs/heads/a/b", New: sha, Old: strings.Repeat("1", 40)}); !errors.Is(err, gitx.ErrConflict) {
		t.Errorf("a branch moved from elsewhere: %v", err)
	}
	if r.Ref(ctx, "refs/x/1") != "" {
		t.Error("a part of the changes was made")
	}
	l, err := r.Native.Refs(ctx, "refs/heads/a/")
	if err != nil || len(l) != 1 {
		t.Error(l, err)
	}
	// Two at once: only one of the two is created.
	for i := range 10 {
		var g sync.WaitGroup
		for _, name := range []string{"refs/heads/x%d", "refs/heads/x%d/y"} {
			g.Go(func() { _ = r.UpdateRef(ctx, fmt.Sprintf(name, i), sha, "") })
		}
		g.Wait()
		if l, _ := r.Native.Find(ctx, fmt.Sprintf("refs/heads/x%d", i), fmt.Sprintf("refs/heads/x%d/y", i)); len(l) != 1 {
			t.Fatalf("%d were created", len(l))
		}
	}
}

// The scion clients read a tag by its name. A branch comes first.
func TestTag(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	git := s.Repo(p)
	root := git.Ref(ctx, "refs/heads/main")
	if err := git.CreateTag(ctx, "V1", root, "one", gitx.Signature{Name: "Ann", Email: "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	want, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"V1", "V1~0"} {
		if set, err := r.Resolve(ctx, rev); err != nil || set.ID != want.Target {
			t.Errorf("%s: %v, %v", rev, set, err)
		}
	}
	if _, err := r.Resolve(ctx, "V2"); err == nil {
		t.Error("a tag which doesn't exist was found")
	}
	ref, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	next := r.testCommit(t, ref.Target, newChange(), "x", "x", "x\n")
	if err := git.UpdateRef(ctx, "refs/tags/dev", root, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.CreateRef(ctx, "dev", next.ID); err != nil {
		t.Fatal(err)
	}
	if set, err := r.Resolve(ctx, "dev"); err != nil || set.ID != next.ID {
		t.Errorf("the tag was read, not the branch: %v", err)
	}
}

// Two instances have the same database and the same bucket: each one sees what the other has just written, and
// only reads the bucket once.
func TestTwoInstances(t *testing.T) {
	ctx := context.Background()
	a, p := store(t)
	bucket := bucketOf(t, a)
	if err := a.contents(*p.ScionStore).moveTo(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	p.ScionBucket = bucket
	fresh := func(dir string) *Store {
		app := *a.App // which has its own Scion: nothing is shared but the database and the bucket
		x := &Store{App: &app, Blocks: files.NewCache(dir, 64<<20)}
		app.Scion = x
		return x
	}
	dirs := []string{t.TempDir(), t.TempDir()}
	both := []*Store{fresh(dirs[0]), fresh(dirs[1])}
	ref, err := both[0].Open(p, ByUser(nil)).Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	last := ref.Target
	for i := range 6 {
		writer, reader := both[i%2], both[1-i%2]
		big := noise(3<<20 + i)
		w := writer.Open(p, ByUser(nil))
		set := w.testCommit(t, last, newChange(), fmt.Sprint("change ", i), "big.bin", big, "small.txt", fmt.Sprint(i))
		last = set.ID
		r := reader.Open(p, ByUser(nil))
		got, err := r.Set(ctx, last)
		if err != nil {
			t.Fatalf("%d: the other instance doesn't have the changeset: %v", i, err)
		}
		for name, want := range map[string]string{"big.bin": big, "small.txt": fmt.Sprint(i)} {
			info, err := r.file(ctx, got.Root, name)
			if err != nil {
				t.Fatal(err)
			}
			if b, err := r.Blob(ctx, info.ID); err != nil || string(b) != want {
				t.Fatalf("%d: %s is wrong on the other instance: %d bytes, %v", i, name, len(b), err)
			}
		}
	}

	// A restarted instance finds the pack on its disk, without the bucket.
	if _, err := a.Pool.Exec(ctx, `UPDATE gitness_scion_buckets SET endpoint = 'http://127.0.0.1:1'`); err != nil {
		t.Fatal(err)
	}
	for i, dir := range append(dirs, t.TempDir()) {
		r := fresh(dir).Open(p, ByUser(nil))
		set, err := r.Set(ctx, last)
		if err != nil {
			t.Fatal(err)
		}
		info, err := r.file(ctx, set.Root, "big.bin")
		if err == nil {
			_, err = r.Blob(ctx, info.ID)
		}
		if known := i == 0; known != (err == nil) { // the last change was written by the second one
			t.Errorf("instance %d without the bucket: %v", i, err)
		}
	}
}

// Two settings may be the same bucket, of a project and of its group for example, even with two addresses.
// The cleaning of the old place must not delete the packs of the new one.
func TestMoveToTheSameBucket(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	defer r.Close()
	ref, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	set := r.testCommit(t, ref.Target, newChange(), "big", "big.bin", noise(3<<20))
	if _, err := r.Land(ctx, "main", set.ID, false, false); err != nil {
		t.Fatal(err)
	}
	first := bucketOf(t, s)
	other := func(from string) *int64 {
		t.Helper()
		id, err := core.One[int64](ctx, s.Pool, `INSERT INTO gitness_scion_buckets (endpoint, region, bucket, folder, path_style, access_key, secret_key)
			SELECT `+from+`, region, bucket, folder, path_style, access_key, secret_key FROM gitness_scion_buckets WHERE id = $1 RETURNING id`, *first)
		if err != nil {
			t.Fatal(err)
		}
		return &id
	}
	again, alias := other("endpoint"), other("replace(endpoint, '127.0.0.1', 'localhost')")
	c := s.contents(*p.ScionStore)
	prefix, err := core.One[string](ctx, s.Pool, `SELECT prefix FROM gitness_scion_stores WHERE id = $1`, c.store)
	if err != nil {
		t.Fatal(err)
	}
	from := (*int64)(nil)
	for i, to := range []*int64{first, again, alias, nil, first, nil, alias} {
		if err := c.moveTo(ctx, to); err != nil {
			t.Fatal(i, err)
		}
		// Every cleaning which may be waiting, of this move and of the ones before.
		for _, old := range []*int64{from, nil, first, again, alias} {
			if err := s.cleanUp(ctx, cleaning{Bucket: old, Prefix: prefix}); err != nil {
				t.Fatal(i, err)
			}
		}
		s.objects = cache{}
		s.Blocks = files.NewCache(t.TempDir(), 64<<20)
		if exported(t, s, p).Ref(ctx, "refs/heads/main") == "" {
			t.Fatalf("move %d: main is lost", i)
		}
		if _, err := os.Stat(filepath.Join(s.Cfg.ReposPath, packDir, prefix)); (err == nil) != (to == nil) {
			t.Fatalf("move %d: the disk has the packs: %v", i, err == nil)
		}
		from = to
	}
}

// A move which stopped between the repository and its wiki goes on.
func TestMoveTheWikiToo(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	bucket := bucketOf(t, s)
	if ok, err := s.Settled(ctx, p.ID, nil); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.contents(*p.ScionStore).moveTo(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	for _, place := range []*int64{nil, bucket} {
		if ok, err := s.Settled(ctx, p.ID, place); err != nil || ok {
			t.Fatal("half of the project has moved, and it's settled", err)
		}
	}
	if err := s.moveStores(ctx, p, bucket); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Settled(ctx, p.ID, bucket); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
