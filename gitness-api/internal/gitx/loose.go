package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

const keepPrefix = "refs/keep-around/"

// files reports that the references are files, as opposed to the reftable format.
func (r Repo) files() bool {
	i, err := os.Stat(filepath.Join(r.Dir, "refs", "heads"))
	return err == nil && i.IsDir()
}

// putRef writes a reference the way git does: under its lock, then with a rename. false: git must
// do it, since the reference isn't a file yet.
func (r Repo) putRef(ref, sha string, must bool) (done bool, err error) {
	path := filepath.Join(r.Dir, filepath.FromSlash(ref))
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640) // #nosec G302 G304 -- the group reads the repositories, and the name was checked
	if err != nil {
		return false, nil //nolint:nilerr // git waits for the lock, or says why
	}
	defer func() {
		if !done {
			_ = os.Remove(f.Name())
		}
	}()
	old, err := os.ReadFile(path) // #nosec G304 -- the same name
	if must && (err != nil || !IsSHA(strings.TrimSpace(string(old)))) {
		_ = f.Close()
		return false, nil //nolint:nilerr // packed, or symbolic
	}
	_, err = f.WriteString(sha + "\n")
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err == nil, err
}

// MoveBranch moves a branch, without starting git when it can.
func (r Repo) MoveBranch(ctx context.Context, name, sha string) error {
	ref := "refs/heads/" + name
	if r.Shared == nil && IsSHA(sha) && r.files() {
		if done, err := r.putRef(ref, sha, true); done || err != nil {
			return err
		}
	}
	return r.UpdateRef(ctx, ref, sha, "")
}

// Keep protects a commit which is on no branch from the cleaning of git.
func (r Repo) Keep(ctx context.Context, sha string) error {
	if r.Shared == nil && IsSHA(sha) && r.files() {
		if _, err := os.Stat(filepath.Join(r.Dir, keepPrefix+sha)); err == nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Join(r.Dir, filepath.FromSlash(keepPrefix)), 0o2770); err != nil { // #nosec G301 -- as git makes them
			return err
		}
		if done, err := r.putRef(keepPrefix+sha, sha, false); done || err != nil {
			return err
		}
	}
	return r.UpdateRef(ctx, keepPrefix+sha, sha, "")
}

// Release ends the protection of commits. One which git has packed keeps it, which doesn't harm.
func (r Repo) Release(ctx context.Context, shas ...string) {
	if r.Shared != nil { // the caller changes them together with the new ones
		return
	}
	files := r.files()
	for _, sha := range shas {
		if !IsSHA(sha) {
			continue
		}
		if !files {
			_ = r.DeleteRef(ctx, keepPrefix+sha)
		} else {
			_ = os.Remove(filepath.Join(r.Dir, keepPrefix+sha))
		}
	}
}
