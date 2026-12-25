package workcopy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"gitness-cli/scion"
)

// Folder holds the state of a working copy.
const Folder = ".gitness-scion"

const stateFile = Folder + "/state.json"

type file struct {
	Mode scion.Mode `json:"mode"`
	ID   string     `json:"id"`
	Size uint64     `json:"size"`
	Time int64      `json:"time"`
}

func (f file) info() scion.Info {
	id, _ := scion.ParseText(f.ID)
	if id.Kind() != scion.Blob {
		id = scion.ID{}
	}
	return scion.Info{Mode: f.Mode, ID: id, Size: f.Size}
}

// Rebase is a rebase which waits for its conflicts to be solved.
type Rebase struct {
	From      string   `json:"from"`    // to go back
	Current   string   `json:"current"` // the changeset being moved
	Rest      []string `json:"rest"`
	Conflicts []string `json:"conflicts"`
	// Outside are the files which are there for this rebase only.
	Outside []string `json:"outside,omitempty"`
}

type state struct {
	Endpoint string    `json:"endpoint"`
	Project  string    `json:"project"`
	Ref      string    `json:"ref"`
	Base     string    `json:"base"`
	Saved    int64     `json:"saved"`
	Token    string    `json:"token"`
	Expires  time.Time `json:"expires"`
	Rebase   *Rebase   `json:"rebase,omitempty"`
	// Folders are the ones the working copy has. Empty: the whole repository.
	Folders []string        `json:"folders,omitempty"`
	Files   map[string]file `json:"files"`
}

// Copy is a working copy.
type Copy struct {
	state
	Dir    string
	Remote *Remote
	root   *os.Root
}

// ErrDirty refuses what would lose changes.
var ErrDirty = errors.New("there are changes which aren't in a changeset: commit or amend them first")

// ErrConflicts stops a rebase until a person decides.
var ErrConflicts = errors.New("the rebase waits: solve the conflicts, run gitness scion resolve <path> for each file, then gitness scion commit (or gitness scion rebase --abort)")

// safe refuses the paths which would write in the folder of the client or in the one of git.
func safe(p string) error {
	if err := scion.CheckPath(p); err != nil {
		return err
	}
	for name := range strings.SplitSeq(p, "/") {
		if strings.EqualFold(name, Folder) || strings.EqualFold(name, ".git") || runtime.GOOS == "windows" && strings.ContainsAny(name, `\:`) {
			return fmt.Errorf("%s: a repository can't have such a file", p)
		}
	}
	return nil
}

// Create makes a working copy in a new or an empty directory.
func Create(dir, endpoint, project, ref string) (*Copy, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(l) > 0 {
		return nil, fmt.Errorf("%s isn't empty", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	c := &Copy{Dir: dir, root: root, state: state{Endpoint: endpoint, Project: project, Ref: ref, Files: map[string]file{}}}
	return c, root.Mkdir(Folder, 0o700)
}

// Open finds the working copy of the current directory.
func Open() (*Copy, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, stateFile))
		if err == nil {
			c := &Copy{Dir: dir}
			if err := json.Unmarshal(b, &c.state); err != nil {
				return nil, fmt.Errorf("%s: %w", stateFile, err)
			}
			if c.Files == nil {
				c.Files = map[string]file{}
			}
			c.root, err = os.OpenRoot(dir)
			return c, err
		}
		up := filepath.Dir(dir)
		if up == dir {
			return nil, errors.New("this isn't a scion working copy: gitness scion clone <project>")
		}
		dir = up
	}
}

// Save writes the state. Only its owner can read it: it has the token of the session.
func (c *Copy) Save() error {
	c.Saved = time.Now().UnixNano()
	b, err := json.Marshal(c.state)
	if err != nil {
		return err
	}
	if err := c.root.WriteFile(stateFile+".new", b, 0o600); err != nil {
		return err
	}
	return c.root.Rename(stateFile+".new", stateFile)
}

// Head is the changeset the working copy is on.
func (c *Copy) Head() scion.ID {
	id, _ := scion.ParseText(c.Base)
	return id
}

// Explain says how to go on when a command failed because the server doesn't know the changeset of the
// working copy anymore: the ones of a project which was converted to git and back have other ids.
func (c *Copy) Explain(ctx context.Context, err error) error {
	var refused *Error
	if !errors.As(err, &refused) && !errors.Is(err, ErrDirty) && !errors.Is(err, ErrConflicts) {
		return err
	}
	if _, lost := c.Remote.Resolve(ctx, c.Base); !code(lost, scion.NotFound) {
		return err
	}
	how := "To go on: gitness scion goto " + c.Ref
	if c.clean() != nil {
		how = "Your files have changes: clone the project again in another directory, and copy them there"
	}
	return fmt.Errorf("the server doesn't know the changeset %s of this working copy anymore: the project was converted to git and back, or restored. "+
		"The changes which were on no branch may be in the branches changes/<id>. %s", c.Head().Short(), how)
}

// Path makes a path of the repository from an argument.
func (c *Copy) Path(arg string) (string, error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(c.Dir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside of the working copy", arg)
	}
	if rel == "." {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// Change is a file which changed: A added, M modified, D deleted.
type Change struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Old  *scion.Info
	New  *scion.Info
}

func (c *Copy) read(p string, m scion.Mode) ([]byte, error) {
	if m == scion.Symlink {
		to, err := c.root.Readlink(p)
		return []byte(filepath.ToSlash(to)), err
	}
	return c.root.ReadFile(p)
}

// look reads the state of a file, nil when it isn't there anymore.
func (c *Copy) look(p string) (*file, error) {
	i, err := c.root.Lstat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || !c.under(p) {
			return nil, nil
		}
		return nil, err
	}
	return c.seen(p, i)
}

// seen compares a file of the disk with what is known of it, and reads it when it may have changed.
func (c *Copy) seen(p string, i fs.FileInfo) (*file, error) {
	old, known := c.Files[p]
	f := &file{Mode: scion.File, Time: i.ModTime().UnixNano()}
	switch {
	case i.Mode()&fs.ModeSymlink != 0:
		f.Mode = scion.Symlink
	case !i.Mode().IsRegular():
		return nil, nil
	case runtime.GOOS == "windows" && known && old.Mode != scion.Symlink:
		f.Mode = old.Mode
	case i.Mode()&0o100 != 0:
		f.Mode = scion.Executable
	}
	// The same date isn't enough for a file written while the state was saved.
	if known && old.Time == f.Time && old.Mode == f.Mode && (f.Mode == scion.Symlink || old.Size == uint64(max(i.Size(), 0))) && f.Time < c.Saved-int64(time.Second) { // #nosec G115 -- a size
		return &old, nil
	}
	if i.Size() > scion.MaxBlob {
		return nil, fmt.Errorf("%s: a file can't have more than %d MiB", p, scion.MaxBlob>>20)
	}
	data, err := c.read(p, f.Mode)
	if err != nil {
		return nil, err
	}
	f.ID, f.Size = scion.HashID(scion.Blob, data).String(), uint64(len(data))
	return f, nil
}

// under tells whether the parent of a path is still a directory.
func (c *Copy) under(p string) bool {
	i, err := c.root.Lstat(path.Dir(p))
	return err == nil && i.IsDir()
}

// now lists the files of the working copy, without the ignored ones. Several directories are read at once.
func (c *Copy) now() (map[string]file, error) {
	out := make(map[string]file, len(c.Files))
	var mu sync.Mutex
	add := func(l map[string]file) {
		mu.Lock()
		defer mu.Unlock()
		maps.Copy(out, l)
	}
	g := crew()
	var walk func(dir string, rules []rule) error
	walk = func(dir string, rules []rule) error {
		l, err := os.ReadDir(filepath.Join(c.Dir, filepath.FromSlash(dir)))
		if err != nil {
			return err
		}
		if slices.ContainsFunc(l, func(e fs.DirEntry) bool { return e.Name() == ".gitignore" }) {
			text, _ := c.root.ReadFile(path.Join(dir, ".gitignore"))
			rules = append(slices.Clone(rules), ignore(dir, string(text))...)
		}
		found := make(map[string]file, len(l))
		var inside []string
		for _, e := range l {
			p := path.Join(dir, e.Name())
			if e.IsDir() {
				if safe(p) == nil && !ignored(rules, p, true) {
					inside = append(inside, p)
				}
				continue
			}
			if _, known := c.Files[p]; safe(p) != nil || !known && ignored(rules, p, false) {
				continue
			}
			i, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			f, err := c.seen(p, i)
			if err != nil {
				return err
			}
			if f != nil {
				found[p] = *f
			}
		}
		add(found)
		for _, p := range inside {
			// When everybody is busy, this one does it.
			if work := func() error { return walk(p, rules) }; !g.TryGo(work) {
				if err := work(); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := errors.Join(walk("", nil), g.Wait()); err != nil {
		return nil, err
	}
	for p := range c.Files { // the known files of the ignored directories
		if _, ok := out[p]; !ok {
			f, err := c.look(p)
			if err != nil {
				return nil, err
			}
			if f != nil {
				out[p] = *f
			}
		}
	}
	return out, nil
}

// crew works on several files at once.
func crew() *errgroup.Group {
	var g errgroup.Group
	g.SetLimit(max(4, runtime.GOMAXPROCS(0)))
	return &g
}

func compare(old, now map[string]file) []Change {
	out := []Change{}
	for _, p := range slices.Sorted(maps.Keys(old)) {
		a := old[p]
		b, ok := now[p]
		if !ok {
			out = append(out, Change{Kind: "D", Path: p, Old: new(a.info())})
		} else if a.ID != b.ID || a.Mode != b.Mode {
			out = append(out, Change{Kind: "M", Path: p, Old: new(a.info()), New: new(b.info())})
		}
	}
	for p, b := range now {
		if _, ok := old[p]; !ok {
			out = append(out, Change{Kind: "A", Path: p, New: new(b.info())})
		}
	}
	slices.SortFunc(out, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Status lists what changed since the last changeset.
func (c *Copy) Status() ([]Change, error) {
	now, err := c.now()
	if err != nil {
		return nil, err
	}
	return compare(c.Files, now), nil
}

func (c *Copy) clean() error {
	if c.Rebase != nil {
		return ErrConflicts
	}
	l, err := c.Status()
	if err == nil && len(l) > 0 {
		err = ErrDirty
	}
	return err
}

// Diff gives the changes of the files as patches.
func (c *Copy) Diff(ctx context.Context, paths []string) ([]Patch, error) {
	l, err := c.Status()
	if err != nil {
		return nil, err
	}
	out := []Patch{}
	for _, x := range l {
		if !within(x.Path, paths) {
			continue
		}
		old, err := c.Remote.blob(ctx, x.Old)
		if err != nil {
			return nil, err
		}
		var now []byte
		if x.New != nil {
			if now, err = c.read(x.Path, x.New.Mode); err != nil {
				return nil, err
			}
		}
		p := Patch{Path: x.Path, Old: x.Old, New: x.New}
		binary := scion.Binary(old) || scion.Binary(now)
		var hunks []scion.Hunk
		if !binary {
			hunks = scion.Hunks(old, now, 3)
		}
		p.Text = patch(p, hunks, binary)
		out = append(out, p)
	}
	return out, nil
}

func within(p string, paths []string) bool {
	return len(paths) == 0 || slices.ContainsFunc(paths, func(x string) bool { return x == "" || p == x || strings.HasPrefix(p, x+"/") })
}

func patch(p Patch, hunks []scion.Hunk, binary bool) string {
	var b bytes.Buffer
	from, to := "a/"+p.Path, "b/"+p.Path
	fmt.Fprintf(&b, "diff --git %s %s\n", from, to)
	mode := func(i *scion.Info) string {
		return map[scion.Mode]string{scion.File: "100644", scion.Executable: "100755", scion.Symlink: "120000"}[i.Mode]
	}
	switch {
	case p.Old == nil && p.New != nil:
		fmt.Fprintf(&b, "new file mode %s\n", mode(p.New))
		from = "/dev/null"
	case p.New == nil && p.Old != nil:
		fmt.Fprintf(&b, "deleted file mode %s\n", mode(p.Old))
		to = "/dev/null"
	case p.Old != nil && p.Old.Mode != p.New.Mode:
		fmt.Fprintf(&b, "old mode %s\nnew mode %s\n", mode(p.Old), mode(p.New))
	}
	if binary {
		fmt.Fprintf(&b, "Binary files %s and %s differ\n", from, to)
	} else if len(hunks) > 0 {
		fmt.Fprintf(&b, "--- %s\n+++ %s\n", from, to)
	}
	for _, h := range hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, l := range h.Lines {
			b.Write(l)
			if !bytes.HasSuffix(l, []byte("\n")) {
				b.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	return b.String()
}

// put writes a file. A link in the way is replaced, never followed.
func (c *Copy) put(p string, m scion.Mode, data []byte) error {
	if dir := path.Dir(p); dir != "." {
		if err := c.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := Folder + "/file-" + rand.Text()
	if m == scion.Symlink {
		if err := c.root.Symlink(filepath.FromSlash(string(data)), tmp); err != nil {
			return err
		}
	} else {
		perm := fs.FileMode(0o644)
		if m == scion.Executable {
			perm = 0o755
		}
		if err := c.root.WriteFile(tmp, data, perm); err != nil {
			return errors.Join(err, c.root.Remove(tmp))
		}
	}
	if err := c.root.Rename(tmp, p); err != nil {
		return errors.Join(err, c.root.Remove(tmp))
	}
	return nil
}

func (c *Copy) remove(p string) error {
	if err := c.root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) && c.under(p) {
		return err
	}
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if c.root.Remove(dir) != nil { // it has other files
			break
		}
	}
	return nil
}

// Goto writes the files of a changeset. The working copy must be clean: the files the server
// doesn't know are never replaced.
func (c *Copy) Goto(ctx context.Context, to scion.ID) (written, removed int, err error) {
	return c.place(ctx, to, c.Folders, false)
}

// place writes the files of some folders of a changeset. must: these folders have to exist.
func (c *Copy) place(ctx context.Context, to scion.ID, folders []string, must bool) (written, removed int, err error) {
	set, err := c.Remote.Changeset(ctx, to)
	if err != nil {
		return 0, 0, err
	}
	files, err := c.Remote.Files(ctx, set.Root, folders, trees(c.Files))
	if err != nil {
		return 0, 0, err
	}
	if must {
		if err := c.exist(folders, files); err != nil {
			return 0, 0, err
		}
	}
	want := map[string]file{}
	for p, i := range files {
		want[p] = known(i)
	}
	places, ids := map[scion.ID][]string{}, []scion.ID{}
	var gone []string
	for _, x := range compare(c.Files, want) {
		if x.New == nil {
			gone = append(gone, x.Path)
			continue
		}
		if x.Old == nil {
			if i, err := c.root.Lstat(x.Path); err == nil && !i.IsDir() {
				return 0, 0, fmt.Errorf("%s is in the way: it isn't in a changeset, move it first", x.Path)
			}
		}
		places[x.New.ID] = append(places[x.New.ID], x.Path)
		ids = append(ids, x.New.ID)
	}
	for _, p := range gone {
		if err := c.remove(p); err != nil {
			return 0, 0, err
		}
		delete(c.Files, p)
	}
	var mu sync.Mutex
	g := crew()
	err = c.Remote.Objects(ctx, ids, func(id scion.ID, data []byte) error {
		g.Go(func() error {
			for _, p := range places[id] {
				f := want[p]
				if err := c.put(p, f.Mode, data); err != nil {
					return err
				}
				c.stamp(p, &f)
				mu.Lock()
				written++
				c.Files[p] = f
				mu.Unlock()
			}
			return nil
		})
		return nil
	})
	if err = errors.Join(err, g.Wait()); err != nil {
		return 0, 0, errors.Join(err, c.Save())
	}
	c.Base, c.Folders = to.String(), folders
	return written, len(gone), c.Save()
}

func (c *Copy) stamp(p string, f *file) {
	if i, err := c.root.Lstat(p); err == nil {
		f.Time = i.ModTime().UnixNano()
	}
}

// Close ends the work.
func (c *Copy) Close() {
	_ = c.root.Close()
	if c.Remote != nil {
		c.Remote.Close()
	}
}
