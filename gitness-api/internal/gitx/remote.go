package gitx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"gitness-api/internal/gitn"
)

// FetchFrom copies a commit of another repository of the server, with what it needs. Each one may be in the
// database, or on the disk.
func (r Repo) FetchFrom(ctx context.Context, other Repo, sha string) error {
	if r.Native == nil && other.Native == nil {
		_, err := r.Git(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", other.Dir, sha)
		return err
	}
	// What a branch has needn't be sent again.
	var known []string
	refs, err := r.RefMap(ctx, "refs/heads/")
	if err != nil {
		return err
	}
	for _, sha := range refs {
		known = append(known, sha)
	}
	if other.Native == nil {
		ask := []string{sha}
		if len(known) > 0 {
			out, err := other.run(ctx, strings.NewReader(strings.Join(known, "\n")+"\n"), nil, "cat-file", "--batch-check=%(objectname)")
			if err != nil {
				return err
			}
			for line := range strings.Lines(string(out)) {
				if line = strings.TrimSpace(line); IsSHA(line) { // "<sha> missing" otherwise
					ask = append(ask, "^"+line)
				}
			}
		}
		file, err := other.Pack(ctx, ask...)
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(file) }()
		_, err = r.Native.Ingest(ctx, file)
		return err
	}
	l, err := other.Native.Sizes(ctx, known)
	if err != nil {
		return err
	}
	known = known[:0]
	for sha := range l {
		known = append(known, sha)
	}
	file, err := other.native().Pack(ctx, []string{sha}, known)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file) }()
	if r.Native != nil {
		_, err = r.Native.Ingest(ctx, file)
		return err
	}
	return r.addPack(ctx, file)
}

func (r Repo) addPack(ctx context.Context, file string) error {
	f, err := os.Open(file) // #nosec G304 -- a temporary file of gitness
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = r.run(ctx, f, nil, "index-pack", "--stdin")
	return err
}

// beside gives a temporary git repository with some references: git itself speaks with the other servers.
func (r Repo) beside(ctx context.Context, prefixes []string, f func(git Repo) error) error {
	dir, err := os.MkdirTemp("", "gitness-fetch-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	git, err := r.Export(ctx, dir, prefixes...)
	if err != nil {
		return err
	}
	return f(git)
}

// Beside is a repository which git can push from: this one, or a temporary copy of the history of a commit when
// it's in the database. done removes the copy.
func (r Repo) Beside(ctx context.Context, sha string) (git Repo, done func(), err error) {
	if r.Native == nil {
		return r, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "gitness-push-*")
	if err != nil {
		return git, nil, err
	}
	done = func() { _ = os.RemoveAll(dir) }
	if git, err = Init(ctx, dir, "main"); err == nil {
		err = git.FetchFrom(ctx, r, sha)
	}
	if err != nil {
		done()
	}
	return git, done, err
}

func (r Repo) fetchBeside(ctx context.Context, m Remote, refs [][2]string) error {
	var prefixes []string
	for _, ref := range refs {
		to, _, _ := strings.Cut(ref[1], "*")
		prefixes = append(prefixes, to)
	}
	return r.beside(ctx, prefixes, func(git Repo) error {
		if err := git.Fetch(ctx, m, refs...); err != nil {
			return err
		}
		var moves []gitn.Update
		var want, have []string
		for _, prefix := range prefixes {
			old, err := r.Native.Refs(ctx, prefix)
			if err != nil {
				return err
			}
			now, err := git.RefMap(ctx, prefix)
			if err != nil {
				return err
			}
			for name, sha := range now {
				if name = prefix + name; old[name] != sha {
					moves, want = append(moves, gitn.Update{Ref: name, New: sha}), append(want, sha)
				}
				have = append(have, old[name])
				delete(old, name)
			}
			for name, sha := range old {
				moves, have = append(moves, gitn.Update{Ref: name}), append(have, sha)
			}
		}
		if len(want) > 0 {
			for _, sha := range have {
				if sha != "" {
					want = append(want, "^"+sha)
				}
			}
			file, err := git.Pack(ctx, want...)
			if err != nil {
				return err
			}
			defer func() { _ = os.Remove(file) }()
			if _, err := r.Native.Ingest(ctx, file); err != nil {
				return err
			}
		}
		return nativeError(r.Native.Move(ctx, moves))
	})
}

// Object is what git knows of an object without opening it. Disk is what it takes in its pack.
type Object struct {
	SHA, Kind  string
	Size, Disk int64
}

// Objects calls each for everything a repository of the disk has, in the order of its packs: an object is near
// the one it's a delta of.
func (r Repo) Objects(ctx context.Context, each func(Object) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{"cat-file", "--batch-all-objects", "--unordered", "--buffer", "--batch-check=%(objectname) %(objecttype) %(objectsize) %(objectsize:disk)"}
	cmd := r.Command(ctx, nil, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(out)
	for err == nil && lines.Scan() {
		f := strings.Fields(lines.Text())
		if len(f) != 4 {
			err = errors.New("git lists an object it can't read: " + lines.Text())
			break
		}
		o := Object{SHA: strings.Clone(f[0]), Kind: f[1]}
		o.Size, _ = strconv.ParseInt(f[2], 10, 64)
		o.Disk, _ = strconv.ParseInt(f[3], 10, 64)
		err = each(o)
	}
	if err = errors.Join(err, lines.Err()); err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	if err := cmd.Wait(); err != nil {
		return &Error{Args: args, Stderr: stderr.String(), Err: err}
	}
	return nil
}

// CountCommits is the number of commits of all the branches of a repository of the disk.
func (r Repo) CountCommits(ctx context.Context) (int, error) {
	out, err := r.Git(ctx, "rev-list", "--count", "--branches")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// PathOf finds where the history of some branches has a file. It reads it all: only to explain a refusal.
func (r Repo) PathOf(ctx context.Context, sha string, branches ...string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := r.Command(ctx, nil, "rev-list", "--objects", "--stdin")
	cmd.Stdin = strings.NewReader(strings.Join(branches, "\n") + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadString('\n')
		if name, ok := strings.CutPrefix(line, sha+" "); ok {
			cancel()
			_ = cmd.Wait()
			return strings.TrimSuffix(name, "\n"), nil
		}
		if err != nil {
			return "", cmd.Wait()
		}
	}
}

// Pack writes the objects of a history in a temporary file. It needs no other object.
func (r Repo) Pack(ctx context.Context, shas ...string) (string, error) {
	return r.pack(ctx, shas, "--revs")
}

// PackOnly writes only the objects which are given.
func (r Repo) PackOnly(ctx context.Context, shas []string) (string, error) { return r.pack(ctx, shas) }

func (r Repo) pack(ctx context.Context, shas []string, more ...string) (file string, err error) {
	args, in := append([]string{"pack-objects", "--stdout", "-q", "--delta-base-offset", "--threads=2"}, more...), strings.Join(shas, "\n")+"\n"
	f, err := os.CreateTemp("", "gitness-pack-*")
	if err != nil {
		return "", err
	}
	var stderr strings.Builder
	cmd := r.Command(ctx, nil, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(in), f, &stderr
	if len(shas) == 0 { // an empty pack
		cmd.Stdin = strings.NewReader("")
	}
	if err = cmd.Run(); err != nil {
		err = &Error{Args: []string{"pack-objects"}, Stderr: stderr.String(), Err: err}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}

// Export writes a repository of the database in a new directory: git then does everything alone.
func (r Repo) Export(ctx context.Context, dir string, prefixes ...string) (out Repo, err error) {
	name, _, err := r.native().Head(ctx)
	if err != nil {
		return out, err
	}
	if out, err = Init(ctx, dir, strings.TrimPrefix(name, "refs/heads/")); err != nil {
		return out, err
	}
	refs := map[string]string{}
	for _, prefix := range prefixes {
		l, err := r.Native.Refs(ctx, prefix)
		if err != nil {
			return out, err
		}
		for name, sha := range l {
			if name != "HEAD" {
				refs[name] = sha
			}
		}
	}
	if len(refs) == 0 {
		return out, nil
	}
	var in strings.Builder
	var tips []string
	for name, sha := range refs {
		in.WriteString("create " + name + "\x00" + sha + "\x00")
		tips = append(tips, sha)
	}
	file, err := r.native().Pack(ctx, tips, nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = os.Remove(file) }()
	if err := out.addPack(ctx, file); err != nil {
		return out, err
	}
	_, err = out.run(ctx, io.Reader(strings.NewReader(in.String())), nil, "update-ref", "-z", "--stdin")
	return out, err
}

// Create makes a repository which has none yet.
func (r Repo) Create(ctx context.Context, branch string) (Repo, error) {
	if r.Native != nil {
		return r, nativeError(r.Native.Move(ctx, []gitn.Update{{Ref: "HEAD", New: "ref: refs/heads/" + branch}}))
	}
	_, err := Init(ctx, r.Dir, branch)
	return r, err
}
