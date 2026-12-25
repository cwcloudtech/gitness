package workcopy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"gitness-cli/scion"
)

// folders cleans a list of folders: sorted, without the ones which are in another one. The whole
// repository is an empty list.
func folders(l []string) ([]string, error) {
	var out []string
	for _, p := range l {
		p = strings.Trim(path.Clean("/"+strings.TrimSpace(p)), "/")
		if p == "" {
			return nil, nil
		}
		if err := safe(p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	slices.Sort(out)
	all := slices.Compact(out)
	return slices.DeleteFunc(slices.Clone(all), func(p string) bool {
		return slices.ContainsFunc(all, func(x string) bool { return strings.HasPrefix(p, x+"/") })
	}), nil
}

// opened tells whether a working copy with these folders has the files which are directly in a directory:
// the ones of a folder, of what it has, and of the directories above, as "git sparse-checkout" does.
func opened(dir string, folders []string) bool {
	return dir == "" || dir == "." || within(dir, folders) || slices.ContainsFunc(folders, func(x string) bool { return strings.HasPrefix(x, dir+"/") })
}

// has tells whether a file belongs to the working copy. The others exist on the server only.
func (c *Copy) has(p string) bool { return opened(path.Dir(p), c.Folders) }

// only reads some files of a tree, by their exact paths.
func (c *Copy) only(ctx context.Context, root scion.ID, paths []string) (map[string]file, error) {
	out := map[string]file{}
	if len(paths) == 0 {
		return out, nil
	}
	l, err := c.Remote.Files(ctx, root, paths, trees(c.Files))
	for _, p := range paths {
		if i, ok := l[p]; ok {
			out[p] = known(i)
		}
	}
	return out, err
}

func known(i scion.Info) file { return file{Mode: i.Mode, ID: i.ID.String(), Size: i.Size} }

// Choose opens these folders and closes the others: the files of a closed one leave the disk, not the repository.
func (c *Copy) Choose(ctx context.Context, l []string) (written, removed int, err error) {
	if c.Rebase != nil {
		return 0, 0, ErrConflicts
	}
	if l, err = folders(l); err != nil {
		return 0, 0, err
	}
	changes, err := c.Status()
	if err != nil {
		return 0, 0, err
	}
	for _, x := range changes {
		if x.Old != nil && !opened(path.Dir(x.Path), l) {
			return 0, 0, fmt.Errorf("%s: %w", x.Path, ErrDirty)
		}
	}
	return c.place(ctx, c.Head(), l, true)
}

// Clone writes the first files, all the ones of the branch or the ones of some folders.
func (c *Copy) Clone(ctx context.Context, to scion.ID, l []string) (int, error) {
	l, err := folders(l)
	if err != nil {
		return 0, err
	}
	n, _, err := c.place(ctx, to, l, true)
	if err != nil && len(c.Files) == 0 { // nothing was written: the same command can be run again
		err = errors.Join(err, c.root.RemoveAll(Folder))
		_ = os.Remove(c.Dir)
	}
	return n, err
}

// exist refuses a folder which is neither in the changeset nor on the disk.
func (c *Copy) exist(folders []string, files map[string]scion.Info) error {
	for _, dir := range folders {
		found := false
		for p := range files {
			if found = p == dir || strings.HasPrefix(p, dir+"/"); found {
				break
			}
		}
		if _, err := c.root.Lstat(dir); !found && err != nil {
			return fmt.Errorf("%s isn't in this revision", dir)
		}
	}
	return nil
}

// outside lists the changes of a changeset in the files the working copy doesn't have.
func (c *Copy) outside(delta []scion.Change) []scion.Change {
	return slices.DeleteFunc(slices.Clone(delta), func(x scion.Change) bool { return c.has(x.Path) })
}

// bring opens files which the working copy doesn't have, for a conflict to be solved: as they are in the
// current changeset.
func (c *Copy) bring(ctx context.Context, root scion.ID, paths []string) error {
	l, err := c.only(ctx, root, paths)
	if err != nil {
		return err
	}
	for p, f := range l {
		if err := safe(p); err != nil {
			return err
		}
		if _, err := c.root.Lstat(p); err == nil {
			return fmt.Errorf("%s is in the way: it isn't in a changeset, move it first", p)
		}
		i := f.info()
		if err := c.take(ctx, p, &i); err != nil {
			return err
		}
		c.stamp(p, &f)
		c.Files[p] = f
	}
	return nil
}

// leave closes the files which were only there for a rebase.
func (c *Copy) leave() error {
	var all error
	for p := range c.Files {
		if !c.has(p) {
			all = errors.Join(all, c.remove(p))
			delete(c.Files, p)
		}
	}
	return all
}
