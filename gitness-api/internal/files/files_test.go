package files_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/iotest"

	"gitness-api/internal/config"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
)

func open(t *testing.T, s3 config.S3) (*files.Files, string) {
	t.Helper()
	dir := t.TempDir()
	f, err := files.New(config.Config{ArtifactsPath: filepath.Join(dir, "artifacts"), UploadsPath: filepath.Join(dir, "uploads"), LFSPath: filepath.Join(dir, "lfs"), BackupPath: filepath.Join(dir, "backups"), S3: s3})
	if err != nil {
		t.Fatal(err)
	}
	return f, dir
}

func put(t *testing.T, a *files.Area, store int, key string, data []byte) {
	t.Helper()
	in, err := a.Receive(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Discard()
	if err := a.In(store).Put(context.Background(), key, in.Path); err != nil {
		t.Fatal(err)
	}
}

// Both places give the same bytes, wherever they are read from.
func TestRead(t *testing.T) {
	f, _ := open(t, s3test.New(t).Config())
	ctx := context.Background()
	for _, size := range []int{0, 1, 5000, 1<<20 + 1, 5<<19 + 7} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(rand.IntN(256))
		}
		for _, store := range []int{files.Disk, files.Bucket} {
			key := "aa/bb/" + strconv.Itoa(size)
			put(t, &f.Artifacts, store, key, data)
			r, err := f.Artifacts.In(store).Open(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			if r.Size() != int64(size) {
				t.Errorf("size %d in %d: %d", size, store, r.Size())
			}
			if size <= 5000 { // it reads byte by byte
				if err := iotest.TestReader(r, data); err != nil {
					t.Errorf("size %d in %d: %v", size, store, err)
				}
			}
			for range 20 {
				at := int64(rand.IntN(size + 1))
				if _, err := r.Seek(at, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, data[at:]) {
					t.Errorf("size %d in %d from %d: %d bytes, %v", size, store, at, len(got), err)
				}
				part := make([]byte, rand.IntN(size-int(at)+1))
				if n, err := r.ReadAt(part, at); err != nil && err != io.EOF || !bytes.Equal(part[:n], data[at:at+int64(len(part))]) {
					t.Errorf("size %d in %d at %d: %d bytes, %v", size, store, at, n, err)
				}
			}
			r.Close()
		}
	}
}

// Reading a small file of an archive doesn't download it all, nor ask for each part of it.
func TestZip(t *testing.T) {
	s := s3test.New(t)
	f, _ := open(t, s.Config())
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	for i := range 5000 {
		w, _ := z.CreateHeader(&zip.FileHeader{Name: "dir/file-" + strconv.Itoa(i), Method: zip.Store})
		_, _ = w.Write(bytes.Repeat([]byte{byte(i)}, 2000))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	put(t, &f.Artifacts, files.Bucket, "x.zip", raw.Bytes())
	before := s.Requests()
	r, err := f.Artifacts.In(files.Bucket).Open(context.Background(), "x.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := zip.NewReader(r, r.Size())
	if err != nil || len(got.File) != 5000 {
		t.Fatal(err)
	}
	e, err := got.File[42].Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(e)
	if err != nil || !bytes.Equal(data, bytes.Repeat([]byte{42}, 2000)) {
		t.Errorf("%d bytes, %v", len(data), err)
	}
	if n := s.Requests() - before; n > 6 {
		t.Errorf("%d requests", n)
	}
}

func TestRemove(t *testing.T) {
	s := s3test.New(t)
	f, dir := open(t, s.Config())
	ctx := context.Background()
	for _, store := range []int{files.Disk, files.Bucket} {
		for _, key := range []string{"aa/bb/1", "aa/bb/c/2", "aa/bbb/3"} {
			put(t, &f.LFS, store, key, []byte(key))
		}
		in := f.LFS.In(store)
		if err := errors.Join(in.RemoveAll(ctx, "aa/bb"), in.Remove(ctx, "aa/none")); err != nil {
			t.Fatal(err)
		}
		for key, there := range map[string]bool{"aa/bb/1": false, "aa/bb/c/2": false, "aa/bbb/3": true} {
			r, err := in.Open(ctx, key)
			if there != (err == nil) || !there && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%d %s: %v", store, key, err)
			}
			if err == nil {
				r.Close()
			}
		}
		if err := in.Remove(ctx, "aa/bbb/3"); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := os.ReadDir(filepath.Join(dir, "lfs")); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}
	if left := s.Keys(); len(left) != 0 {
		t.Error(left)
	}
}

// A key never goes out of its directory, nor of its folder in the bucket.
func TestKeys(t *testing.T) {
	s := s3test.New(t)
	f, dir := open(t, s.Config())
	for _, store := range []int{files.Disk, files.Bucket} {
		put(t, &f.Uploads, store, "../../x", []byte("x"))
	}
	if _, err := os.Stat(filepath.Join(dir, "uploads", "x")); err != nil {
		t.Error(err)
	}
	if got := s.Keys(); !slices.Equal(got, []string{"test/uploads/x"}) {
		t.Error(got)
	}
}

func TestTarget(t *testing.T) {
	cfg := s3test.New(t).Config()
	cfg.LFS = ""
	f, _ := open(t, cfg)
	if f.Uploads.Target() != files.Bucket || f.LFS.Target() != files.Disk || f.LFS.HasBucket() {
		t.Error("a kind without a place stays on the disk")
	}
	if _, err := f.LFS.In(files.Bucket).Open(context.Background(), "x"); !errors.Is(err, fs.ErrNotExist) {
		t.Error(err)
	}
	cfg.Write = false
	f, _ = open(t, cfg)
	if f.Uploads.Target() != files.Disk || !f.Uploads.HasBucket() {
		t.Error("the bucket is only read")
	}
}
