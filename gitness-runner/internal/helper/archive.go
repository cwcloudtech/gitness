package helper

import (
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gitness-runner/internal/glob"
)

// Everything goes through os.Root: a symbolic link made by a job can't read or write out of its directory,
// where the cache of the other projects is.

// collect lists the files and the directories that the patterns select. A directory is taken with its content.
func (h *helper) collect(root *os.Root, patterns, exclude, untracked []string) []string {
	found := map[string]bool{}
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if rel, err := filepath.Rel(h.Dir, pattern); err == nil && path.IsAbs(pattern) {
			pattern = filepath.ToSlash(rel)
		}
		if pattern == "" {
			continue
		}
		if pattern = path.Clean(pattern); !filepath.IsLocal(pattern) {
			h.warn("%s: a path out of the directory of the project isn't supported", pattern)
			continue
		}
		n := 0
		inGit := strings.HasPrefix(pattern, ".git/") || pattern == ".git"
		walk(root, glob.Base(pattern), func(name string, whole bool) (taken bool) {
			if name == ".git" && !inGit { // it has the token of the job
				return false
			}
			if whole || glob.Match(pattern, name) {
				if name != "." && !excluded(name, exclude) {
					found[name] = true
					n++
				}
				return true
			}
			return false
		})
		if n == 0 {
			h.warn("%s: no matching files. Ensure that the artifact path is relative to the working directory (%s)", pattern, h.Dir)
		} else {
			h.printf("%s: found %d matching artifact files and directories", pattern, n)
		}
	}
	n := 0
	for _, name := range untracked {
		if !excluded(name, exclude) {
			found[name] = true
			n++
		}
	}
	if n > 0 {
		h.printf("untracked: found %d files", n)
	}
	return slices.Sorted(maps.Keys(found))
}

func excluded(name string, exclude []string) bool {
	return slices.ContainsFunc(exclude, func(p string) bool { return glob.Match(path.Clean(p), name) })
}

// walk visits base and what it has. whole is true below a directory that visit took.
func walk(root *os.Root, base string, visit func(name string, whole bool) bool) {
	info, err := root.Lstat(base)
	if err != nil {
		return
	}
	if !info.IsDir() {
		visit(base, false)
		return
	}
	taken := ""
	_ = fs.WalkDir(root.FS(), base, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		whole := taken == "." || taken != "" && strings.HasPrefix(name, taken+"/")
		ok := visit(name, whole)
		if d.IsDir() {
			if ok && !whole {
				taken = name
			}
			if name == ".git" && !ok {
				return fs.SkipDir
			}
		}
		return nil
	})
}

// zipFiles writes an archive of the files.
func zipFiles(root *os.Root, names []string, out io.Writer) error {
	z := zip.NewWriter(out)
	for _, name := range names {
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
			continue // sockets and the like
		}
		head, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		head.Name, head.Method = name, zip.Deflate
		if info.IsDir() {
			head.Name, head.Method = name+"/", zip.Store
		}
		w, err := z.CreateHeader(head)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
		case info.Mode()&fs.ModeSymlink != 0:
			var target string
			if target, err = root.Readlink(name); err == nil {
				_, err = io.WriteString(w, target)
			}
		default:
			err = copyFile(root, name, w)
		}
		if err != nil {
			return err
		}
	}
	return z.Close()
}

func copyFile(root *os.Root, name string, w io.Writer) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// gzipFiles writes the files one after the other, the format of the reports.
func gzipFiles(root *os.Root, names []string, out io.Writer) (int, error) {
	n := 0
	for _, name := range names {
		if info, err := root.Lstat(name); err != nil || !info.Mode().IsRegular() {
			continue
		}
		z := gzip.NewWriter(out)
		z.Name, z.ModTime = path.Base(name), time.Now()
		for _, r := range z.Name {
			if r > 0xff { // gzip only has latin-1 names
				z.Name = ""
				break
			}
		}
		if err := copyFile(root, name, z); err != nil {
			return n, err
		}
		if err := z.Close(); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// unzip extracts an archive, replacing the files that exist.
func unzip(file string, root *os.Root) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	var dirs []*zip.File
	for _, f := range z.File {
		name := path.Clean(f.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%q is out of the directory", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err = root.MkdirAll(name, 0o777); err != nil {
				return err
			}
			dirs = append(dirs, f)
			continue
		}
		if err = root.MkdirAll(path.Dir(name), 0o777); err != nil {
			return err
		}
		if err = extract(f, name, root); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, f := range slices.Backward(dirs) { // last: a directory can be read-only
		_ = root.Chmod(path.Clean(f.Name), f.Mode().Perm())
		_ = root.Chtimes(path.Clean(f.Name), f.Modified, f.Modified)
	}
	return nil
}

func extract(f *zip.File, name string, root *os.Root) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	if info, err := root.Lstat(name); err == nil && !info.IsDir() {
		_ = root.Remove(name)
	}
	if f.Mode()&fs.ModeSymlink != 0 {
		target, err := io.ReadAll(io.LimitReader(r, 4096))
		if err != nil {
			return err
		}
		return root.Symlink(string(target), name)
	}
	w, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r) // #nosec G110 -- the server limits the size of the artifacts
	if err = errors.Join(err, w.Close()); err != nil {
		return err
	}
	_ = root.Chmod(name, f.Mode().Perm())
	return root.Chtimes(name, f.Modified, f.Modified)
}
