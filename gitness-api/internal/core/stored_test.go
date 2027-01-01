package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/config"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
)

func storage(t *testing.T, s3 config.S3) (*files.Files, string) {
	dir := t.TempDir()
	f, err := files.New(config.Config{ArtifactsPath: dir + "/artifacts", UploadsPath: dir + "/uploads", LFSPath: dir + "/lfs", BackupPath: dir + "/backups", S3: s3})
	if err != nil {
		t.Fatal(err)
	}
	return f, dir
}

func put(t *testing.T, a *files.Area, store int, key string) {
	in, err := a.Receive(strings.NewReader(key))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Discard()
	if err := a.In(store).Put(context.Background(), key, in.Path); err != nil {
		t.Fatal(err)
	}
}

func onDisk(t *testing.T, dir string) []string {
	list := []string{}
	if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			list = append(list, filepath.ToSlash(rel))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return list
}

// The files of a project go, wherever they are, and not the ones of its neighbours.
func TestRemoveUploads(t *testing.T) {
	const secret = "0123456789abcdef"
	hashed := func(id int64) string { return filepath.ToSlash(HashedDir("@hashed", id)) + "/" + secret + "/a.txt" }
	for _, version := range []int{1, 2} {
		s := s3test.New(t)
		f, dir := storage(t, s.Config())
		a := &f.Uploads
		for _, id := range []int64{1, 12} { // 12 begins like 1
			put(t, a, files.Disk, hashed(id))
			put(t, a, files.Bucket, hashed(id))
			picture := "project/avatar/" + strconv.FormatInt(id, 10) + "/a.png"
			put(t, a, files.Disk, files.Avatars+picture)
			put(t, a, files.Bucket, picture)
		}
		put(t, a, files.Disk, "group/app/"+secret+"/a.txt")
		put(t, a, files.Disk, "group/app/"+secret+"1/unknown.txt")
		p := &Project{ID: 1, FullPath: "group/app", StorageVersion: &version}
		for range 2 { // another attempt doesn't fail
			if err := removeUploads(context.Background(), a, p, []string{secret + "/a.txt"}); err != nil {
				t.Fatal(err)
			}
		}
		want := []string{"-/system/project/avatar/12/a.png", hashed(12), "group/app/" + secret + "1/unknown.txt"}
		if version == 2 { // the files under the path aren't the ones of this project
			want = slices.Insert(want, 2, "group/app/"+secret+"/a.txt")
		}
		if got := onDisk(t, dir+"/uploads"); !slices.Equal(got, want) {
			t.Errorf("version %d, on the disk: %v, want %v", version, got, want)
		}
		if got, want := s.Keys(), []string{"test/uploads/" + hashed(12), "test/uploads/project/avatar/12/a.png"}; !slices.Equal(got, want) {
			t.Errorf("version %d, in the bucket: %v, want %v", version, got, want)
		}
	}
}

// database is an application whose tables are empty copies of the ones of GITNESS_TEST_DATABASE_URL, a
// PostgreSQL where the migrations have run. Without it, the test is skipped.
func database(t *testing.T, f *files.Files) *App {
	url := os.Getenv("GITNESS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GITNESS_TEST_DATABASE_URL isn't set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "gitness_test_" + token()[:12]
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
	for _, table := range []string{"projects", "uploads", "lfs_objects", "lfs_objects_projects", "gitness_conversions", "gitness_jobs", "gitness_locks", "protected_branches", "protected_branch_push_access_levels", "protected_branch_merge_access_levels", "namespaces", "routes"} {
		exec(`CREATE TABLE ` + schema + `.` + table + ` (LIKE public.` + table + ` INCLUDING ALL)`)
	}
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := db.Open(ctx, url+sep+"search_path="+schema+",public", 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &App{Pool: pool, Files: f}
}

func (a *App) mustExec(t *testing.T, sql string, args ...any) {
	if _, err := a.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (a *App) send(t *testing.T, project int64, data string) (oid string, ok bool) {
	in, err := a.Files.LFS.Receive(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Discard()
	oid = hex.EncodeToString(in.SHA256)
	if ok, err = a.SaveLFS(context.Background(), project, oid, in); err != nil {
		t.Error(err)
	}
	return oid, ok
}

func TestEraseLFS(t *testing.T) {
	for name, s3 := range map[string]config.S3{"disk": {}, "bucket": s3test.New(t).Config()} {
		t.Run(name, func(t *testing.T) {
			f, _ := storage(t, s3)
			a, ctx := database(t, f), context.Background()
			a.mustExec(t, `INSERT INTO projects (id, namespace_id, project_namespace_id, organization_id) VALUES (1, 1, 1, 1), (2, 1, 2, 1)`)
			readable := func(oid string) bool {
				store, err := One[int](ctx, a.Pool, `SELECT file_store FROM lfs_objects WHERE oid = $1`, oid)
				if err != nil {
					t.Fatal(err)
				}
				r, err := f.LFS.In(max(store, f.LFS.Target())).Open(ctx, files.LFSKey(oid))
				if (err == nil) != (store != 0) {
					t.Errorf("the row and the file of %s don't agree: store %d, %v", oid[:8], store, err)
				}
				if err != nil {
					return false
				}
				defer r.Close()
				data, err := io.ReadAll(r)
				sum := sha256.Sum256(data)
				return err == nil && bytes.Equal(sum[:], must(hex.DecodeString(oid)))
			}
			alone, _ := a.send(t, 1, "alone")
			shared, _ := a.send(t, 1, "shared")
			a.send(t, 2, "shared")
			if err := a.eraseLFS(ctx, 1); err != nil {
				t.Fatal(err)
			}
			if readable(alone) || !readable(shared) {
				t.Error("only the object of the deleted project goes")
			}

			// A push links the object while its last project is being deleted.
			for i := range 60 {
				data := "race " + strconv.Itoa(i)
				oid, _ := a.send(t, 1, data)
				var wg sync.WaitGroup
				wg.Go(func() {
					if err := a.eraseLFS(ctx, 1); err != nil {
						t.Error(err)
					}
				})
				wg.Go(func() { a.send(t, 2, data) })
				wg.Wait()
				if !readable(oid) {
					t.Fatalf("%d: the object of the push is lost", i)
				}
			}

			// Nothing stays of what is sent to a project being deleted.
			a.mustExec(t, `UPDATE projects SET pending_delete = true WHERE id = 1`)
			if oid, ok := a.send(t, 1, "late"); ok || readable(oid) {
				t.Error("a project being deleted took an object")
			}
			if _, ok := a.send(t, 1, "shared"); ok || !readable(shared) {
				t.Error("the object of the other project is lost")
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// An object storage which doesn't answer leaves the rows, for the next attempt.
func TestEraseOutage(t *testing.T) {
	s := s3test.New(t)
	f, _ := storage(t, s.Config())
	a, ctx := database(t, f), context.Background()
	a.mustExec(t, `INSERT INTO projects (id, namespace_id, project_namespace_id, organization_id) VALUES (1, 1, 1, 1)`)
	a.send(t, 1, "x")
	a.mustExec(t, `INSERT INTO uploads (size, path, model_id, model_type, uploader, store, project_id) VALUES (1, 'project/avatar/1/a.png', 1, 'Project', 'AvatarUploader', 2, 1)`)
	put(t, &f.Uploads, files.Bucket, "project/avatar/1/a.png")
	left := func() int64 {
		return must(One[int64](ctx, a.Pool, `SELECT (SELECT count(*) FROM uploads) + (SELECT count(*) FROM lfs_objects) + (SELECT count(*) FROM lfs_objects_projects)`))
	}
	version := 2
	p := &Project{ID: 1, StorageVersion: &version}
	broken := s.Config()
	broken.Endpoint = "http://127.0.0.1:1"
	a.Files, _ = storage(t, broken)
	if a.eraseUploads(ctx, p) == nil || a.eraseLFS(ctx, 1) == nil || left() != 3 || len(s.Keys()) != 2 {
		t.Errorf("%d rows, %v", left(), s.Keys())
	}
	a.Files = f
	if err := a.eraseUploads(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := a.eraseLFS(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if left() != 0 || len(s.Keys()) != 0 {
		t.Errorf("%d rows, %v", left(), s.Keys())
	}
}
