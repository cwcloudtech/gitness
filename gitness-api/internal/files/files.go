// Package files keeps the files which aren't in the git repositories: the uploads, the LFS objects,
// the artifacts and the logs of the jobs, the backups. They are in the directories of GitLab, or in
// a bucket with an S3 API, under the names GitLab gives them there.
package files

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"gitness-api/internal/config"
)

// Where a file is: the values of the columns store and file_store of GitLab.
const (
	Disk   = 1
	Bucket = 2
)

// File is an open file.
type File interface {
	io.ReadSeekCloser
	io.ReaderAt
	Size() int64
	ModTime() time.Time
}

// Store has files, by their key: a path with slashes. A missing file is fs.ErrNotExist.
type Store interface {
	Open(ctx context.Context, key string) (File, error)
	// Range reads a part of a file, with one request.
	Range(ctx context.Context, key string, at, length int64) ([]byte, error)
	// Put takes the file of the disk whose path is src, and which may be gone after that.
	Put(ctx context.Context, key, src string) error
	// Remove deletes a file. A missing one isn't an error.
	Remove(ctx context.Context, key string) error
	// RemoveAll deletes what is in a directory.
	RemoveAll(ctx context.Context, dir string) error
}

// Files is the whole storage, by kind.
type Files struct{ Artifacts, Uploads, LFS, Backups Area }

// Area is where the files of a kind are.
type Area struct {
	disk   disk
	bucket *bucket
	write  bool
}

// New reads the configuration. Without a bucket, everything is on the disk.
func New(cfg config.Config) (*Files, error) {
	f := &Files{}
	for _, x := range []struct {
		area       *Area
		dir, place string
	}{
		{&f.Artifacts, cfg.ArtifactsPath, cfg.S3.Artifacts}, {&f.Uploads, cfg.UploadsPath, cfg.S3.Uploads},
		{&f.LFS, cfg.LFSPath, cfg.S3.LFS}, {&f.Backups, cfg.BackupPath, cfg.S3.Backups},
	} {
		*x.area = Area{disk: disk{x.dir}, write: cfg.S3.Write}
		if x.place == "" {
			continue
		}
		var err error
		if x.area.bucket, err = newBucket(cfg.S3, x.place, nil); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// Check tells the buckets which don't answer: git works without them.
func (f *Files) Check(ctx context.Context) {
	for name, a := range map[string]*Area{"artifacts": &f.Artifacts, "uploads": &f.Uploads, "lfs": &f.LFS, "backups": &f.Backups} {
		if a.bucket == nil {
			continue
		}
		if err := a.bucket.check(ctx); err != nil {
			slog.Error("the object storage can't be used", "files", name, "place", a.bucket.place(""), "error", err)
		} else {
			slog.Info("object storage", "files", name, "place", a.bucket.place(""), "new_files", a.write)
		}
	}
}

// HasBucket tells whether some files may be in a bucket.
func (a *Area) HasBucket() bool { return a.bucket != nil }

// Target is where the new files go.
func (a *Area) Target() int {
	if a.bucket != nil && a.write {
		return Bucket
	}
	return Disk
}

// In is the place where a file is, from its column in the database.
func (a *Area) In(store int) Store {
	switch {
	case store != Bucket:
		return a.disk
	case a.bucket == nil:
		return absent{}
	}
	return a.bucket
}

// Place is the whole name of a file, for the people.
func (a *Area) Place(store int, key string) string {
	if store == Bucket && a.bucket != nil {
		return a.bucket.place(key)
	}
	return a.disk.path(key)
}

// Path is where a file is on the disk.
func (a *Area) Path(key string) string { return a.disk.path(key) }

// Walk reads the names of what is in the bucket. There is nothing without one.
func (a *Area) Walk(ctx context.Context, f func(key string) error) error {
	if a.bucket == nil {
		return nil
	}
	return a.bucket.walk(ctx, "", f)
}

// Avatars is where GitLab has the pictures of the uploads on the disk: a bucket has them without it.
const Avatars = "-/system/"

// OnDisk is the name on the disk of an upload which is in a bucket.
func OnDisk(key string) string {
	if strings.HasPrefix(key, "@") {
		return key // of a project
	}
	return Avatars + key
}

// LFSKey is where GitLab has an LFS object: aa/bb/<the rest>.
func LFSKey(oid string) string { return oid[:2] + "/" + oid[2:4] + "/" + oid[4:] }

// ErrCut means that a file wasn't received to its end.
var ErrCut = errors.New("the file was not received")

// Incoming is a file which was just received. It's on the disk until Put gives it its name.
type Incoming struct {
	Path   string
	Size   int64
	SHA256 []byte
}

// Receive writes a file beside the others, without a name yet.
func (a *Area) Receive(r io.Reader) (*Incoming, error) {
	if err := os.MkdirAll(a.disk.root, 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(a.disk.root, ".upload-*")
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if err != nil {
		err = errors.Join(ErrCut, err)
	}
	if err := errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return nil, errors.Join(err, os.Remove(f.Name()))
	}
	return &Incoming{f.Name(), n, h.Sum(nil)}, nil
}

// Discard removes it, unless it has got its name.
func (i *Incoming) Discard() { _ = os.Remove(i.Path) }

// disk is a directory of GitLab.
type disk struct{ root string }

func (d disk) path(key string) string {
	return filepath.Join(d.root, filepath.Clean("/"+filepath.FromSlash(key)))
}

// Directory is a storage in a directory of the disk.
func Directory(root string) Store { return disk{root} }

type diskFile struct {
	*os.File
	info fs.FileInfo
}

func (f diskFile) Size() int64        { return f.info.Size() }
func (f diskFile) ModTime() time.Time { return f.info.ModTime() }

func (d disk) Open(_ context.Context, key string) (File, error) {
	f, err := os.Open(d.path(key))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && info.IsDir() {
		err = fs.ErrNotExist
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return diskFile{f, info}, nil
}

func (d disk) Range(_ context.Context, key string, at, length int64) ([]byte, error) {
	f, err := os.Open(d.path(key))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, length)
	_, err = io.ReadFull(io.NewSectionReader(f, at, length), b)
	return b, err
}

func (d disk) Put(_ context.Context, key, src string) error {
	to := d.path(key)
	if err := settle(src); err != nil {
		return err
	}
	for i := 0; ; i++ {
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		err := os.Rename(src, to)
		if errors.Is(err, syscall.EXDEV) { // a temporary directory is often on another disk
			err = beside(src, to)
		}
		if err == nil {
			return settle(filepath.Dir(to))
		}
		// Remove may have just taken the empty directory away.
		if i == 3 || !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
}

// settle makes the disk write a file or a directory for good: a power cut doesn't lose what the database refers to.
func settle(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// beside copies a file from another disk: nobody sees it under its name before it's whole.
func beside(src, to string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(to), ".new-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), to)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return os.Remove(src)
}

func (d disk) Remove(_ context.Context, key string) error {
	file := d.path(key)
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	root := filepath.Clean(d.root)
	for dir := filepath.Dir(file); len(dir) > len(root); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // it isn't empty
			break
		}
	}
	return nil
}

func (d disk) RemoveAll(_ context.Context, dir string) error { return os.RemoveAll(d.path(dir)) }

// absent is the bucket of a file when none is configured.
type absent struct{}

var tellAbsent sync.Once

func (absent) tell() {
	tellAbsent.Do(func() {
		slog.Warn("files are in an object storage in the database, and none is configured: see GITNESS_S3_BUCKET")
	})
}

func (a absent) Open(context.Context, string) (File, error) {
	a.tell()
	return nil, fs.ErrNotExist
}

func (a absent) Range(context.Context, string, int64, int64) ([]byte, error) {
	a.tell()
	return nil, fs.ErrNotExist
}

func (absent) Put(context.Context, string, string) error {
	return errors.New("no object storage is configured")
}
func (a absent) Remove(context.Context, string) error  { a.tell(); return nil }
func (absent) RemoveAll(context.Context, string) error { return nil }
