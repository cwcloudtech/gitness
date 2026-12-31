// Package pages packs the websites which the jobs publish, and serves them from a bucket.
package pages

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

// maxFiles is the largest number of files in a site.
const maxFiles = 200_000

// File says where a file is in the archive of its site: one request to the bucket reads it.
type File struct {
	At       int64  `json:"a"`
	Packed   int64  `json:"p"`
	Size     int64  `json:"s"`
	CRC      uint32 `json:"c"`
	Deflated bool   `json:"d,omitempty"`
}

// Index is what a site has, kept beside its archive.
type Index struct {
	Files     map[string]File `json:"files"`
	Redirects string          `json:"redirects,omitempty"`
}

// Size is the one of the files, unpacked.
func (x *Index) Size() (n int64) {
	for _, f := range x.Files {
		n += f.Size
	}
	return n
}

// Problem is an error for the person who publishes.
type Problem string

func (p Problem) Error() string { return string(p) }

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

const (
	maxRedirects = 64 << 10
	maxLinks     = 10
)

// Pack writes an archive with the files of a directory only: what else the job kept stays out of the bucket of the site.
// The files are copied as they are, still compressed. max is their largest size once unpacked, 0 without any limit.
func Pack(in *zip.Reader, root string, max int64, out io.Writer) (*Index, error) {
	root = strings.Trim(path.Clean("/"+root), "/")
	inside := func(name string) (string, bool) {
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if root == "" {
			return name, name != ""
		}
		return strings.CutPrefix(name, root+"/")
	}
	x := &Index{Files: map[string]File{}}
	links := map[string]string{}
	to := &counter{w: out}
	w := zip.NewWriter(to)
	total := int64(0)
	for _, f := range in.File {
		name, ok := inside(f.Name)
		if !ok || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if f.Mode()&fs.ModeSymlink != 0 {
			target, err := small(f, 4096)
			if err != nil {
				return nil, err
			}
			if !path.IsAbs(string(target)) {
				links[name] = path.Join(root, path.Dir(name), string(target))
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, Problem("The archive of the job has a compression which isn't supported: use the default one")
		}
		if f.UncompressedSize64 > 1<<50 || f.CompressedSize64 > 1<<50 {
			return nil, Problem("The archive of the job can't be read")
		}
		size := int64(f.UncompressedSize64) // #nosec G115 -- checked above
		if total += size; max > 0 && total > max {
			return nil, Problem(fmt.Sprintf("The site is too large: %d MB at most", max>>20))
		}
		if len(x.Files) >= maxFiles {
			return nil, Problem(fmt.Sprintf("The site has too many files: %d at most", maxFiles))
		}
		at, err := copyRaw(w, to, f, name)
		if err != nil {
			return nil, err
		}
		x.Files[name] = File{At: at, Packed: int64(f.CompressedSize64), Size: size, CRC: f.CRC32, Deflated: f.Method == zip.Deflate} // #nosec G115 -- checked above
		if name == "_redirects" {
			raw, err := small(f, maxRedirects)
			if err != nil {
				return nil, err
			}
			x.Redirects = string(raw)
		}
	}
	if len(x.Files) == 0 {
		return nil, Problem("The job kept no file in " + root + "/: the site must be there, or in the directory which publish: names")
	}
	for from, target := range links { // a link which leaves the site leads nowhere
		for range maxLinks {
			name, ok := inside(target)
			if !ok {
				break
			}
			if f, ok := x.Files[name]; ok {
				x.Files[from] = f
				break
			}
			if target, ok = links[name]; !ok {
				break
			}
		}
	}
	return x, w.Close()
}

func copyRaw(w *zip.Writer, to *counter, f *zip.File, name string) (int64, error) {
	h := f.FileHeader
	h.Name, h.Extra, h.Comment = name, nil, ""
	part, err := w.CreateRaw(&h)
	if err != nil {
		return 0, err
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	at := to.n
	r, err := f.OpenRaw()
	if err != nil {
		return 0, err
	}
	_, err = io.Copy(part, r)
	return at, err
}

func small(f *zip.File, max int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(r, max+1))
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, err
	}
	if int64(len(raw)) > max {
		return nil, Problem(fmt.Sprintf("%s is too large: %d bytes at most", path.Base(f.Name), max))
	}
	return raw, nil
}
