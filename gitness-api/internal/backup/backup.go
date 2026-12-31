// Package backup writes the archive of an instance: the repositories, the uploads, the LFS objects,
// a dump of the database and the secrets, in the format and at the places GitLab has them.
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/files"
)

const (
	// What the archive has at its root.
	secretsName = "gitlab-secrets.json"
	dumpName    = "database.dump"
	reposName   = "git-data/repositories"
	uploadsName = "gitlab-rails/uploads"
	lfsName     = "gitlab-rails/shared/lfs-objects"

	// workPrefix starts the names of what isn't finished: a dot hides it from ls.
	workPrefix = ".gitness-backup-"
	// smallFile is read at once: git may write it again meanwhile.
	smallFile = 1 << 20
)

// Name is the file of a backup: gitness-<8 random characters>-<date>.tar.gz. The date is in the
// basic format of ISO 8601, in UTC: tar takes a name with a colon for a file of another machine.
func Name(at time.Time) string {
	return "gitness-" + strings.ToLower(rand.Text()[:8]) + "-" + at.UTC().Format("20060102T150405Z") + ".tar.gz"
}

// Create writes the archive, where the new backups go, and gives its size. Nothing has its name before
// it's complete. refresh brings the repositories of the disk up to date, once the database is written.
func Create(ctx context.Context, cfg config.Config, f *files.Files, name string, refresh func(ctx context.Context) error) (size int64, err error) {
	if err := os.MkdirAll(cfg.BackupPath, 0o700); err != nil {
		return 0, fmt.Errorf("directory of the backups: %w", err)
	}
	// Only one runs at a time: what is there was left by an instance which died.
	old, _ := filepath.Glob(filepath.Join(cfg.BackupPath, workPrefix+"*"))
	for _, dir := range old {
		if err := os.RemoveAll(dir); err != nil {
			return 0, fmt.Errorf("deletion of a former backup: %w", err)
		}
	}
	work, err := os.MkdirTemp(cfg.BackupPath, workPrefix)
	if err != nil {
		return 0, fmt.Errorf("directory of the backups: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()

	secrets, err := Secrets(cfg)
	if err != nil {
		return 0, err
	}
	// The database first: a repository may then be ahead of it, but never late.
	dumpFile := filepath.Join(work, dumpName)
	if err := dump(ctx, cfg.DatabaseURL, dumpFile); err != nil {
		return 0, fmt.Errorf("dump of the database: %w", err)
	}
	if err := refresh(ctx); err != nil {
		return 0, fmt.Errorf("update of the scion repositories: %w", err)
	}
	partial := filepath.Join(work, name)
	if err := write(ctx, partial, secrets, dumpFile, []tree{{cfg.ReposPath, reposName}, {cfg.UploadsPath, uploadsName}, {cfg.LFSPath, lfsName}},
		objects{&f.Uploads, cfg.UploadsPath, uploadsName, files.OnDisk}, objects{&f.LFS, cfg.LFSPath, lfsName, nil}); err != nil {
		return 0, fmt.Errorf("writing of the archive: %w", err)
	}
	fi, err := os.Stat(partial)
	if err != nil {
		return 0, err
	}
	if err := f.Backups.In(f.Backups.Target()).Put(ctx, name, partial); err != nil {
		return 0, fmt.Errorf("sending of the archive (%d bytes) to %s: %w", fi.Size(), f.Backups.Place(f.Backups.Target(), name), err)
	}
	return fi.Size(), nil
}

// Secrets is the gitlab-secrets.json of the keys gitness knows. GitLab makes the others again.
func Secrets(cfg config.Config) ([]byte, error) {
	rails := map[string]string{"db_key_base": cfg.DBKeyBase}
	if cfg.OTPKeyBase != "" {
		rails["otp_key_base"] = cfg.OTPKeyBase
	}
	raw, err := json.MarshalIndent(map[string]any{"gitlab_rails": rails}, "", "  ")
	return append(raw, '\n'), err
}

// dump runs pg_dump, in the format of pg_restore. The list of the backups isn't kept: the one
// which is running would be there, and none of their files.
func dump(ctx context.Context, address, file string) error {
	u, err := url.Parse(address)
	if err != nil {
		return errors.New("backup: invalid address of the database") // the error would have the password
	}
	password, _ := u.User.Password()
	u.User = url.User(u.User.Username())
	cmd := exec.CommandContext(ctx, "pg_dump", "--format=custom", "--exclude-table-data=public.gitness_backups", "--file="+file, "--dbname="+u.String())
	cmd.Env = append(os.Environ(), "PGPASSWORD="+password, "PGAPPNAME=gitness-backup")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		text := strings.TrimSpace(stderr.String())
		return fmt.Errorf("pg_dump: %w: %s", err, text[:min(len(text), 2000)])
	}
	return nil
}

// tree is a directory, and its name in the archive.
type tree struct{ dir, name string }

// objects are the files of a bucket, written as if they were in their directory. onDisk is the name
// a file has there, when it isn't the same.
type objects struct {
	area      *files.Area
	dir, name string
	onDisk    func(key string) string
}

func write(ctx context.Context, file string, secrets []byte, dumpFile string, trees []tree, buckets ...objects) (err error) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	// What git and pg_dump write is already compressed: trying harder would only take time.
	gz, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		return err
	}
	a := &archive{ctx: ctx, tw: tar.NewWriter(gz)}
	if err := a.content(&tar.Header{Name: secretsName, Mode: 0o600, ModTime: time.Now(), Typeflag: tar.TypeReg}, secrets); err != nil {
		return err
	}
	if err := a.add(dumpFile, dumpName); err != nil {
		return err
	}
	parents := map[string]bool{}
	for _, t := range trees {
		dir, err := filepath.EvalSymlinks(t.dir)
		if err != nil {
			return err
		}
		if err := a.parents(filepath.Dir(dir), path.Dir(t.name), parents); err != nil {
			return err
		}
		if err := a.add(dir, t.name); err != nil {
			return err
		}
	}
	// After the disk: a file which is moved meanwhile goes from there to the bucket.
	for _, b := range buckets {
		if err := a.objects(b); err != nil {
			return err
		}
	}
	if err := a.tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Sync()
}

type archive struct {
	ctx context.Context
	tw  *tar.Writer
}

func (a *archive) content(h *tar.Header, data []byte) error {
	h.Size = int64(len(data))
	if err := a.tw.WriteHeader(h); err != nil {
		return err
	}
	_, err := a.tw.Write(data)
	return err
}

// add writes a file or a directory. The error of a file which isn't there anymore is fs.ErrNotExist.
func (a *archive) add(file, name string) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	fi, err := os.Lstat(file)
	if err != nil {
		return err
	}
	switch {
	case fi.IsDir():
		if err := a.directory(file, name); err != nil {
			return err
		}
		return a.children(file, name)
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(file)
		if err != nil {
			return err
		}
		h, err := tar.FileInfoHeader(fi, target)
		if err != nil {
			return err
		}
		h.Name = name
		return a.tw.WriteHeader(h)
	case fi.Mode().IsRegular():
		return a.regular(file, name)
	}
	return nil // a socket or a pipe
}

// parents writes the directories above a tree, once each: tar needs them to extract a part by its name.
func (a *archive) parents(dir, name string, done map[string]bool) error {
	if name == "." || done[name] {
		return nil
	}
	done[name] = true
	if err := a.parents(filepath.Dir(dir), path.Dir(name), done); err != nil {
		return err
	}
	return a.directory(dir, name)
}

// directory writes a directory, without what it holds.
func (a *archive) directory(dir, name string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	h, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	h.Name = name + "/"
	return a.tw.WriteHeader(h)
}

func (a *archive) regular(file, name string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	h, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	h.Name = name
	if fi.Size() <= smallFile {
		data, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		return a.content(h, data)
	}
	if err := a.tw.WriteHeader(h); err != nil {
		return err
	}
	if _, err := io.CopyN(a.tw, f, h.Size); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// objects writes the files of a bucket, with the owner of their directory.
func (a *archive) objects(b objects) error {
	if !b.area.HasBucket() {
		return nil
	}
	root, err := filepath.EvalSymlinks(b.dir)
	if err != nil {
		return err
	}
	fi, err := os.Stat(root)
	if err != nil {
		return err
	}
	owner, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	done := map[string]bool{".": true}
	var parents func(dir string, at time.Time) error
	parents = func(dir string, at time.Time) error {
		if done[dir] {
			return nil
		}
		done[dir] = true
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); err == nil {
			return nil // written with the disk
		}
		if err := parents(path.Dir(dir), at); err != nil {
			return err
		}
		return a.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: path.Join(b.name, dir) + "/", Mode: 0o755, ModTime: at, Uid: owner.Uid, Gid: owner.Gid, Uname: owner.Uname, Gname: owner.Gname})
	}
	return b.area.Walk(a.ctx, func(key string) error {
		f, err := b.area.In(files.Bucket).Open(a.ctx, key)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // deleted meanwhile
		}
		if err != nil {
			return err
		}
		defer f.Close()
		if b.onDisk != nil {
			key = b.onDisk(key)
		}
		if err := parents(path.Dir(key), f.ModTime()); err != nil {
			return err
		}
		if err := a.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: path.Join(b.name, key), Size: f.Size(), Mode: 0o644, ModTime: f.ModTime(), Uid: owner.Uid, Gid: owner.Gid, Uname: owner.Uname, Gname: owner.Gname}); err != nil {
			return err
		}
		if _, err := io.CopyN(a.tw, f, f.Size()); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return nil
	})
}

// children writes what a directory holds, while git may be working in it. The references come
// before the objects, so that none of them points to a missing one. When git has just put the
// objects of a listed file in another one, the directory is read again to find it.
func (a *archive) children(dir, name string) error {
	done := map[string]bool{}
	for range 10 {
		list, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // the project was deleted meanwhile
		}
		if err != nil {
			return err
		}
		slices.SortStableFunc(list, func(x, y fs.DirEntry) int { return rank(x.Name()) - rank(y.Name()) })
		again := false
		for _, e := range list {
			if done[e.Name()] || temporary(name, e) {
				continue
			}
			err := a.add(filepath.Join(dir, e.Name()), path.Join(name, e.Name()))
			if errors.Is(err, fs.ErrNotExist) {
				again = true
				continue
			}
			if err != nil {
				return err
			}
			done[e.Name()] = true
		}
		if !again {
			return nil
		}
	}
	return fmt.Errorf("%s never stops changing", name)
}

func rank(name string) int {
	switch name {
	case "refs":
		return 0
	case "objects":
		return 2
	}
	return 1
}

// temporary reports what git is still writing in a repository. Elsewhere, and in the names of the
// branches, these names are the ones of the users.
func temporary(dir string, e fs.DirEntry) bool {
	if !strings.HasPrefix(dir, reposName+"/") {
		return false
	}
	if strings.Contains(dir+"/", ".git/objects/") {
		return strings.HasPrefix(e.Name(), "tmp_") || strings.HasPrefix(e.Name(), "incoming-") || strings.HasSuffix(e.Name(), ".lock")
	}
	return strings.HasSuffix(e.Name(), ".lock") && !e.IsDir() // never the end of a reference
}
