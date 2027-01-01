// Package gitx drives the git binary on the bare repositories of GitLab's storage.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/gitn"
)

// ZeroSHA stands for a missing side in a push.
const ZeroSHA = "0000000000000000000000000000000000000000"

var (
	// ErrNotFound is an unknown revision, path or repository.
	ErrNotFound = errors.New("not found")
	// ErrEmpty is a commit which would change nothing.
	ErrEmpty = errors.New("nothing to change")
	// ErrConflict is a merge or a commit which can't be applied.
	ErrConflict = errors.New("conflict")
)

// Repo is a bare repository.
type Repo struct {
	Dir string
	// HooksDir is given to the git commands which receive objects from a client.
	HooksDir string
	// Native is set when there is no directory: the repository is in a database.
	Native gitn.Database
}

// Error is a failed git command.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, strings.TrimSpace(e.Stderr))
}
func (e *Error) Unwrap() error { return e.Err }

// Env is the environment of every git command: nothing is read from the host's configuration.
func Env(extra ...string) []string {
	return append([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0",
		// The repositories may belong to another system user (git, in GitLab's packages).
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*",
		"GIT_CONFIG_KEY_1=core.quotePath", "GIT_CONFIG_VALUE_1=false",
	}, extra...)
}

// Exists reports a repository which was created on disk.
func (r Repo) Exists() bool {
	if r.Native != nil {
		refs, err := r.Native.Find(context.Background(), "HEAD")
		return err == nil && refs["HEAD"] != ""
	}
	_, err := os.Stat(filepath.Join(r.Dir, "HEAD"))
	return err == nil
}

// Command prepares a git command on the repository.
func (r Repo) Command(ctx context.Context, env []string, args ...string) *exec.Cmd {
	if r.Native != nil {
		return refuse(ctx)
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir", r.Dir}, args...)...)
	cmd.Env = Env(env...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// Stream runs a command which writes to a client. The client may be slow: with cmd.Stdout, the end of
// the output would be lost WaitDelay after the end of the command.
func Stream(ctx context.Context, cmd *exec.Cmd, w io.Writer) error {
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = out.Close() })()
	_, err = io.Copy(w, out)
	_ = out.Close() // git stops when nobody reads it
	if end := cmd.Wait(); err == nil {
		err = end
	}
	return err
}

func (r Repo) run(ctx context.Context, in io.Reader, env []string, args ...string) ([]byte, error) {
	cmd := r.Command(ctx, env, args...)
	var out, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.Bytes(), &Error{Args: args, Stderr: stderr.String(), Err: err}
	}
	return out.Bytes(), nil
}

// Git runs a command and returns its output, without the last line break.
func (r Repo) Git(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, nil, nil, args...)
	return strings.TrimRight(string(out), "\n"), err
}

// Init creates the bare repository.
func Init(ctx context.Context, dir, defaultBranch string) (Repo, error) {
	r := Repo{Dir: dir}
	if err := os.MkdirAll(filepath.Dir(dir), 0o2770); err != nil {
		return r, err
	}
	_, err := r.Git(ctx, "init", "--bare", "--quiet", "--template=", "--initial-branch="+defaultBranch, dir)
	return r, err
}

// CloneInto makes a bare copy, from a local directory or a remote address.
func CloneInto(ctx context.Context, source, dir string) (Repo, error) {
	r := Repo{Dir: dir}
	if err := os.MkdirAll(filepath.Dir(dir), 0o2770); err != nil {
		return r, err
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "protocol.ext.allow=never", "-c", "http.lowSpeedLimit=100", "-c", "http.lowSpeedTime=300", "clone", "--bare", "--quiet", "--template=", "--", source, dir)
	cmd.Env = Env()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return r, &Error{Args: []string{"clone"}, Stderr: stderr.String(), Err: err}
	}
	_, _ = r.Git(ctx, "remote", "remove", "origin")
	return r, nil
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// IsSHA reports a full commit id.
func IsSHA(s string) bool { return shaRe.MatchString(s) }

func safeRev(rev string) bool {
	return rev != "" && !strings.HasPrefix(rev, "-") && !strings.ContainsAny(rev, "\x00\n :")
}

// Resolve gives the commit id of a branch, a tag or a revision. Branches win over tags,
// like in GitLab.
func (r Repo) Resolve(ctx context.Context, rev string) (string, error) {
	if !safeRev(rev) {
		return "", ErrNotFound
	}
	if r.Native != nil {
		return r.native().resolve(ctx, rev)
	}
	candidates := []string{"refs/heads/" + rev, "refs/tags/" + rev, rev}
	if IsSHA(rev) || strings.HasPrefix(rev, "refs/") {
		candidates = []string{rev}
	}
	for _, c := range candidates {
		if out, err := r.Git(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", c+"^{commit}"); err == nil && out != "" {
			return out, nil
		}
	}
	return "", ErrNotFound
}

// Ref reads one reference, empty when it doesn't exist.
func (r Repo) Ref(ctx context.Context, ref string) string {
	if r.Native != nil {
		sha, _ := r.native().Parse(ctx, ref)
		return sha
	}
	out, _ := r.Git(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", ref)
	return out
}

// DefaultBranch is what HEAD points at.
func (r Repo) DefaultBranch(ctx context.Context) string {
	if r.Native != nil {
		return r.native().head(ctx)
	}
	out, _ := r.Git(ctx, "symbolic-ref", "--short", "HEAD")
	return out
}

// SetDefaultBranch changes HEAD.
func (r Repo) SetDefaultBranch(ctx context.Context, name string) error {
	if r.Native != nil {
		return r.Native.Move(ctx, []gitn.Update{{Ref: "HEAD", New: "ref: refs/heads/" + name}})
	}
	_, err := r.Git(ctx, "symbolic-ref", "HEAD", "refs/heads/"+name)
	return err
}

// IsEmpty reports a repository without any branch.
func (r Repo) IsEmpty(ctx context.Context) bool {
	if r.Native != nil {
		return r.native().isEmpty(ctx)
	}
	out, err := r.Git(ctx, "for-each-ref", "--count=1", "refs/heads")
	return err != nil || out == ""
}

// ValidRefName applies git's own rules.
func (r Repo) ValidRefName(ctx context.Context, name string) bool {
	if !safeRev(name) {
		return false
	}
	if r.Native != nil {
		return validRef(name)
	}
	_, err := r.Git(ctx, "check-ref-format", "refs/heads/"+name)
	return err == nil
}

// UpdateRef moves a reference if it's still at old (empty: whatever it is).
func (r Repo) UpdateRef(ctx context.Context, ref, sha, old string) error {
	if r.Native != nil {
		return nativeError(r.Native.Move(ctx, []gitn.Update{update(RefUpdate{ref, sha, old}, old != "")}))
	}
	args := []string{"update-ref", ref, sha}
	if old != "" {
		args = append(args, old)
	}
	_, err := r.Git(ctx, args...)
	return err
}

// DeleteRef removes a reference.
func (r Repo) DeleteRef(ctx context.Context, ref string) error {
	if r.Native != nil {
		return nativeError(r.Native.Move(ctx, []gitn.Update{{Ref: ref}}))
	}
	_, err := r.Git(ctx, "update-ref", "-d", ref)
	return err
}

// Commit is a commit, with its author and its committer.
type Commit struct {
	ID, Tree                      string
	Parents                       []string
	AuthorName, AuthorEmail       string
	AuthoredDate                  time.Time
	CommitterName, CommitterEmail string
	CommittedDate                 time.Time
	Message                       string
	Additions, Deletions, Total   int
}

// Title is the first line of the message.
func (c Commit) Title() string {
	t, _, _ := strings.Cut(c.Message, "\n")
	return t
}

const commitFormat = "%x1e%H%x1f%T%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%cn%x1f%ce%x1f%cI%x1f%B%x1d"

func parseCommits(out string) []Commit {
	var list []Commit
	for _, rec := range strings.Split(out, "\x1e")[1:] {
		body, tail, _ := strings.Cut(rec, "\x1d")
		f := strings.SplitN(body, "\x1f", 10)
		if len(f) < 10 {
			continue
		}
		c := Commit{ID: f[0], Tree: f[1], Parents: strings.Fields(f[2]), AuthorName: f[3], AuthorEmail: f[4],
			CommitterName: f[6], CommitterEmail: f[7], Message: strings.TrimRight(f[9], "\n")}
		c.AuthoredDate, _ = time.Parse(time.RFC3339, f[5])
		c.CommittedDate, _ = time.Parse(time.RFC3339, f[8])
		for _, line := range strings.Split(tail, "\n") {
			if n := strings.SplitN(line, "\t", 3); len(n) == 3 {
				a, _ := strconv.Atoi(n[0])
				d, _ := strconv.Atoi(n[1])
				c.Additions, c.Deletions = c.Additions+a, c.Deletions+d
			}
		}
		c.Total = c.Additions + c.Deletions
		list = append(list, c)
	}
	return list
}

// LogOptions narrows Log.
type LogOptions struct {
	Path, Author, Search string
	Since, Until         string
	Skip, Limit          int
	FirstParent, Stats   bool
	All                  bool
	Heads                bool     // of all the branches and tags
	DateOrder            bool     // the latest first, but never a parent before its children
	Authors              []string // extended regular expressions, one of which has to match
}

// Log lists the commits of a revision or a range.
func (r Repo) Log(ctx context.Context, rev string, o LogOptions) ([]Commit, error) {
	if r.Native != nil {
		if !o.All && !o.Heads && (rev == "" || strings.HasPrefix(rev, "-")) {
			return nil, ErrNotFound
		}
		return r.native().log(ctx, rev, o)
	}
	if !o.All && !o.Heads && (rev == "" || strings.HasPrefix(rev, "-")) {
		return nil, ErrNotFound
	}
	args := []string{"log", "--format=" + commitFormat}
	add := func(cond bool, a string) {
		if cond {
			args = append(args, a)
		}
	}
	add(o.Limit > 0, "--max-count="+strconv.Itoa(o.Limit))
	add(o.Skip > 0, "--skip="+strconv.Itoa(o.Skip))
	add(o.Since != "", "--since="+o.Since)
	add(o.Until != "", "--until="+o.Until)
	add(o.Author != "", "--author="+o.Author)
	for _, a := range o.Authors {
		args = append(args, "--author="+a)
	}
	if len(o.Authors) > 0 {
		args = append(args, "--extended-regexp", "--regexp-ignore-case")
	}
	add(o.Search != "", "--grep="+o.Search)
	add(o.Search != "", "--regexp-ignore-case")
	add(o.FirstParent, "--first-parent")
	add(o.Stats, "--numstat")
	add(o.All, "--all")
	add(o.DateOrder, "--date-order")
	add(o.Heads, "--branches")
	add(o.Heads, "--tags")
	args = append(args, "--end-of-options")
	if !o.All && !o.Heads {
		args = append(args, rev)
	}
	args = append(args, "--")
	add(o.Path != "", o.Path)
	out, err := r.Git(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return parseCommits(out), nil
}

// CommitByRev reads one commit, with its statistics.
func (r Repo) CommitByRev(ctx context.Context, rev string) (Commit, error) {
	sha, err := r.Resolve(ctx, rev)
	if err != nil {
		return Commit{}, err
	}
	list, err := r.Log(ctx, sha, LogOptions{Limit: 1, Stats: true})
	if err != nil || len(list) == 0 {
		return Commit{}, ErrNotFound
	}
	return list[0], nil
}

// Count is the number of commits of a range.
func (r Repo) Count(ctx context.Context, rev string) int {
	if r.Native != nil {
		n, _ := r.native().count(ctx, rev, false)
		return n
	}
	out, _ := r.Git(ctx, "rev-list", "--count", "--end-of-options", rev)
	n, _ := strconv.Atoi(out)
	return n
}

// Sequence is the number of commits up to a commit, itself included.
func (r Repo) Sequence(ctx context.Context, sha string, firstParent bool) (int, error) {
	if r.Native != nil {
		n, err := r.native().count(ctx, sha, firstParent)
		return n, nativeError(err)
	}
	args := []string{"rev-list", "--count"}
	if firstParent {
		args = append(args, "--first-parent")
	}
	out, err := r.Git(ctx, append(args, "--end-of-options", sha)...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// Ref is a branch or a tag.
type RefInfo struct {
	Name, Target, Message, TagObject string
	Commit                           Commit
	Created                          time.Time
}

// Refs lists the references under a prefix (refs/tags), the newest first or by name.
func (r Repo) Refs(ctx context.Context, prefix, search, sort string) ([]RefInfo, error) {
	if r.Native != nil {
		return r.native().listRefs(ctx, prefix, search, sort)
	}
	prefix = strings.TrimSuffix(prefix, "/") // it isn't in the names
	key := map[string]string{"updated_desc": "-creatordate", "updated_asc": "creatordate", "name_desc": "-refname", "version_desc": "-version:refname"}[sort]
	if key == "" {
		key = "refname"
	}
	const f = "%(refname)%1f%(objectname)%1f%(*objectname)%1f%(objecttype)%1f%(contents)%1f%(creatordate:iso-strict)%1e"
	out, err := r.Git(ctx, "for-each-ref", "--sort="+key, "--format="+f, prefix)
	if err != nil {
		return nil, err
	}
	wanted := refSearch(search)
	var refs []RefInfo
	var ids []string
	for _, rec := range strings.Split(out, "\x1e") {
		p := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(p) < 6 {
			continue
		}
		ref := RefInfo{Name: strings.TrimPrefix(p[0], prefix+"/"), Target: p[1]}
		if p[3] == "tag" {
			ref.TagObject, ref.Target, ref.Message = p[1], p[2], strings.TrimSpace(p[4])
		}
		ref.Created, _ = time.Parse(time.RFC3339, p[5])
		if !wanted.MatchString(strings.ToLower(ref.Name)) {
			continue
		}
		refs, ids = append(refs, ref), append(ids, ref.Target)
	}
	if len(ids) == 0 {
		return refs, nil
	}
	raw, err := r.run(ctx, strings.NewReader(strings.Join(ids, "\n")), nil, "log", "--no-walk=unsorted", "--stdin", "--format="+commitFormat)
	if err != nil {
		return nil, err
	}
	byID := map[string]Commit{}
	for _, c := range parseCommits(string(raw)) {
		byID[c.ID] = c
	}
	for i := range refs {
		refs[i].Commit = byID[refs[i].Target]
	}
	return refs, nil
}

// refSearch is the search of the branches and of the tags, in any case: as in GitLab, ^ is the start of the
// name, $ its end and * any text.
func refSearch(search string) *regexp.Regexp {
	re := regexp.QuoteMeta(strings.ToLower(search))
	re = strings.Replace(strings.ReplaceAll(strings.Replace(re, `\^`, "^", 1), `\*`, ".*?"), `\$`, "$", 1)
	return regexp.MustCompile(re)
}

// MergedInto lists the branches already contained in a commit.
func (r Repo) MergedInto(ctx context.Context, sha string) map[string]bool {
	set := map[string]bool{}
	if r.Native != nil {
		n := r.native()
		in, err := n.Ahead(ctx, []string{sha}, nil)
		if err != nil {
			return set
		}
		l, _ := n.reach(ctx, "refs/heads", func(tip string) (bool, error) { return in[tip], nil })
		for _, name := range l {
			set[name] = true
		}
		return set
	}
	out, _ := r.Git(ctx, "for-each-ref", "--format=%(refname:lstrip=2)", "--merged="+sha, "refs/heads")
	for _, n := range strings.Split(out, "\n") {
		set[n] = true
	}
	return set
}

// Containing lists the branches or tags which have a commit.
func (r Repo) Containing(ctx context.Context, sha, prefix string) []string {
	if r.Native != nil {
		n := r.native()
		l, _ := n.reach(ctx, prefix, func(tip string) (bool, error) { return n.IsAncestor(ctx, sha, tip) })
		return l
	}
	out, _ := r.Git(ctx, "for-each-ref", "--format=%(refname:lstrip=2)", "--contains="+sha, prefix)
	return strings.Fields(out)
}

// IsAncestor reports that a is in the history of b.
func (r Repo) IsAncestor(ctx context.Context, a, b string) bool {
	if r.Native != nil {
		ok, err := r.native().IsAncestor(ctx, a, b)
		return ok && err == nil
	}
	_, err := r.Git(ctx, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// MergeBase is the common ancestor, empty when there's none.
func (r Repo) MergeBase(ctx context.Context, a, b string) string {
	if r.Native != nil {
		if l, err := r.native().mergeBases(ctx, a, b); err == nil && len(l) > 0 {
			return l[0]
		}
		return ""
	}
	out, _ := r.Git(ctx, "merge-base", "--end-of-options", a, b)
	return out
}

// TreeEntry is a file or a directory.
type TreeEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Path string `json:"path"`
	Mode string `json:"mode"`
	Size int64  `json:"-"`
}

// Tree lists a directory: the directories first, like GitLab.
func (r Repo) Tree(ctx context.Context, rev, path string, recursive bool) ([]TreeEntry, error) {
	if r.Native != nil {
		return r.native().tree(ctx, rev, path, recursive)
	}
	sha, err := r.Resolve(ctx, rev)
	if err != nil {
		return nil, err
	}
	path = strings.Trim(path, "/")
	args := []string{"ls-tree", "-z", "--long", "--full-tree"}
	if recursive {
		args = append(args, "-r", "-t")
	}
	args = append(args, sha, "--")
	if path != "" {
		args = append(args, path+"/")
	}
	out, err := r.Git(ctx, args...)
	if err != nil {
		return nil, err
	}
	var dirs, files []TreeEntry
	for _, line := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) < 4 || (recursive && name == path) {
			continue
		}
		e := TreeEntry{Mode: f[0], Type: f[1], ID: f[2], Path: name, Name: filepath.Base(name)}
		e.Size, _ = strconv.ParseInt(f[3], 10, 64)
		if e.Type == "tree" {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	if len(dirs)+len(files) == 0 && path != "" {
		return nil, ErrNotFound
	}
	return append(dirs, files...), nil
}

// Blob is a file at a revision.
type Blob struct {
	ID, Mode, CommitID string
	Size               int64
}

// Stat finds a file.
func (r Repo) Stat(ctx context.Context, rev, path string) (Blob, error) {
	if r.Native != nil {
		return r.native().stat(ctx, rev, path)
	}
	sha, err := r.Resolve(ctx, rev)
	if err != nil {
		return Blob{}, err
	}
	out, err := r.Git(ctx, "ls-tree", "-z", "--long", "--full-tree", sha, "--", strings.Trim(path, "/"))
	f := strings.Fields(out)
	if err != nil || len(f) < 4 || f[1] != "blob" {
		return Blob{}, ErrNotFound
	}
	size, _ := strconv.ParseInt(f[3], 10, 64)
	return Blob{ID: f[2], Mode: f[0], Size: size, CommitID: sha}, nil
}

// CatFile writes an object's content.
func (r Repo) CatFile(ctx context.Context, id string, w io.Writer) error {
	if r.Native != nil {
		return r.native().catFile(ctx, id, w)
	}
	return Stream(ctx, r.Command(ctx, nil, "cat-file", "blob", id), w)
}

// ReadFile reads a file of at most max bytes (0: no limit).
func (r Repo) ReadFile(ctx context.Context, rev, path string, max int64) ([]byte, error) {
	b, err := r.Stat(ctx, rev, path)
	if err != nil {
		return nil, err
	}
	if max > 0 && b.Size > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	var buf bytes.Buffer
	err = r.CatFile(ctx, b.ID, &buf)
	return buf.Bytes(), err
}

// Archive writes the sources of a revision.
func (r Repo) Archive(ctx context.Context, sha, format, prefix, path string, w io.Writer) error {
	if r.Native != nil {
		return r.native().archive(ctx, sha, format, prefix, path, w)
	}
	args := []string{"archive", "--format=" + format, "--prefix=" + prefix + "/", sha}
	if path != "" {
		args = append(args, "--", path)
	}
	return Stream(ctx, r.Command(ctx, nil, args...), w)
}

// BlameLine is a group of lines last changed by the same commit.
type BlameLine struct {
	Commit Commit
	Lines  []string
}

// Blame tells which commit wrote each line.
func (r Repo) Blame(ctx context.Context, rev, path string) ([]BlameLine, error) {
	if r.Native != nil {
		return r.native().blame(ctx, rev, path)
	}
	sha, err := r.Resolve(ctx, rev)
	if err != nil {
		return nil, err
	}
	out, err := r.run(ctx, nil, nil, "blame", "--porcelain", sha, "--", path)
	if err != nil {
		return nil, ErrNotFound
	}
	commits := map[string]*Commit{}
	var groups []BlameLine
	var cur *Commit
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if strings.HasPrefix(line, "\t") {
			if n := len(groups); n > 0 && groups[n-1].Commit.ID == cur.ID {
				groups[n-1].Lines = append(groups[n-1].Lines, line[1:])
			} else {
				groups = append(groups, BlameLine{Commit: *cur, Lines: []string{line[1:]}})
			}
			continue
		}
		key, value, _ := strings.Cut(line, " ")
		if IsSHA(key) {
			if commits[key] == nil {
				commits[key] = &Commit{ID: key}
			}
			cur = commits[key]
			continue
		}
		at := func() time.Time { n, _ := strconv.ParseInt(value, 10, 64); return time.Unix(n, 0).UTC() }
		switch key {
		case "author":
			cur.AuthorName = value
		case "author-mail":
			cur.AuthorEmail = strings.Trim(value, "<>")
		case "author-time":
			cur.AuthoredDate = at()
		case "committer":
			cur.CommitterName = value
		case "committer-mail":
			cur.CommitterEmail = strings.Trim(value, "<>")
		case "committer-time":
			cur.CommittedDate = at()
		case "summary":
			cur.Message = value
		}
	}
	return groups, nil
}

// GrepMatch is a line found by Grep.
type GrepMatch struct {
	Path string
	Line int
	Text string
}

// GrepOptions tell what Grep looks for.
type GrepOptions struct {
	// Case and Word: with the same case, and only whole words.
	Case, Word bool
	// PerFile is the most lines of a file, 0 for all of them.
	PerFile, Limit int
}

// Grep searches a fixed string in the files of a revision.
func (r Repo) Grep(ctx context.Context, sha, term string, o GrepOptions) []GrepMatch {
	if r.Native != nil {
		return r.native().grep(ctx, sha, term, o)
	}
	args := []string{"grep", "-z", "-n", "-I", "--fixed-strings"}
	if !o.Case {
		args = append(args, "-i")
	}
	if o.Word {
		args = append(args, "-w")
	}
	if o.PerFile > 0 {
		args = append(args, "--max-count="+strconv.Itoa(o.PerFile))
	}
	out, _ := r.Git(ctx, append(args, "-e", term, sha)...)
	var list []GrepMatch
	for _, line := range strings.Split(out, "\n") {
		p := strings.SplitN(strings.TrimPrefix(line, sha+":"), "\x00", 3)
		if len(p) < 3 || len(list) >= o.Limit {
			continue
		}
		n, _ := strconv.Atoi(p[1])
		list = append(list, GrepMatch{Path: p[0], Line: n, Text: p[2]})
	}
	return list
}
