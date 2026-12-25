package gitx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// NewFile is a file to write in a commit.
type NewFile struct {
	Path       string
	Content    []byte
	Executable bool
}

// Replace makes a commit on top of parent (empty: a first commit), without touching any
// reference: the directories are emptied, then the files are written. ErrEmpty when nothing
// changes. However many files there are, git is only run a few times.
func (r Repo) Replace(ctx context.Context, parent, message string, by Signature, dirs []string, files []NewFile) (string, error) {
	if r.Native != nil {
		return r.native().replace(ctx, parent, message, by, dirs, files)
	}
	tmp, err := os.MkdirTemp("", "gitness-index-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + tmp + "/index"}
	var index, paths strings.Builder
	if parent != "" {
		if _, err := r.run(ctx, nil, env, "read-tree", parent); err != nil {
			return "", err
		}
		if len(dirs) > 0 {
			args := []string{"ls-files", "-z", "--"}
			for _, d := range dirs {
				args = append(args, ":(literal)"+d)
			}
			old, err := r.run(ctx, nil, env, args...)
			if err != nil {
				return "", err
			}
			for _, p := range strings.Split(strings.TrimRight(string(old), "\x00"), "\x00") {
				if p != "" {
					fmt.Fprintf(&index, "0 %s\t%s\x00", ZeroSHA, p)
				}
			}
		}
	}
	for i, f := range files {
		name := filepath.Join(tmp, fmt.Sprint(i))
		if err := os.WriteFile(name, f.Content, 0o600); err != nil {
			return "", err
		}
		paths.WriteString(name + "\n")
	}
	ids, err := r.run(ctx, strings.NewReader(paths.String()), nil, "hash-object", "-w", "--no-filters", "--stdin-paths")
	if err != nil {
		return "", err
	}
	blobs := strings.Fields(string(ids))
	if len(blobs) != len(files) {
		return "", fmt.Errorf("%d objects for %d files", len(blobs), len(files))
	}
	for i, f := range files {
		p, err := cleanPath(f.Path)
		if err != nil {
			return "", err
		}
		mode := "100644"
		if f.Executable {
			mode = "100755"
		}
		fmt.Fprintf(&index, "%s %s\t%s\x00", mode, blobs[i], p)
	}
	if _, err := r.run(ctx, strings.NewReader(index.String()), env, "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	out, err := r.run(ctx, nil, env, "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(string(out))
	if parent != "" {
		if old, err := r.Git(ctx, "rev-parse", parent+"^{tree}"); err != nil {
			return "", err
		} else if old == tree {
			return "", ErrEmpty
		}
	}
	return r.commitTree(ctx, tree, message, by, by, parent)
}
