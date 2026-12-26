package gitx

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitness-api/internal/gitn"
)

// Remote is a repository on another server.
type Remote struct {
	URL, Token string
	User       string // oauth2 when it's empty
	VerifyTLS  bool
}

// env gives the token to git without writing it anywhere: neither in the arguments, which every
// process may read, nor in the configuration. A redirection is refused, it would get the token.
func (m Remote) env() []string {
	basic := base64.StdEncoding.EncodeToString([]byte(cmp.Or(m.User, "oauth2") + ":" + m.Token))
	return []string{"GIT_CONFIG_COUNT=7", "GIT_CONFIG_KEY_2=http.extraHeader", "GIT_CONFIG_VALUE_2=Authorization: Basic " + basic,
		"GIT_CONFIG_KEY_3=http.followRedirects", "GIT_CONFIG_VALUE_3=false",
		"GIT_CONFIG_KEY_4=http.sslVerify", fmt.Sprintf("GIT_CONFIG_VALUE_4=%t", m.VerifyTLS),
		// A server which says nothing anymore doesn't hold the job.
		"GIT_CONFIG_KEY_5=http.lowSpeedLimit", "GIT_CONFIG_VALUE_5=100", "GIT_CONFIG_KEY_6=http.lowSpeedTime", "GIT_CONFIG_VALUE_6=300"}
}

// Fetch copies refs of another repository under the ones given (from, to), and removes there the ones which are gone.
// Nothing else changes.
func (r Repo) Fetch(ctx context.Context, m Remote, refs ...[2]string) error {
	if r.Native != nil {
		return r.fetchBeside(ctx, m, refs)
	}
	args := append([]string{}, fetchArgs(m)...)
	args = slices.Insert(args, slices.Index(args, "fetch")+1, "--prune")
	for _, ref := range refs {
		args = append(args, "+"+ref[0]+":"+ref[1])
	}
	_, err := r.run(ctx, nil, m.env(), args...)
	return err
}

// RefMap gives the object of each ref under a prefix (with its slash), by name.
func (r Repo) RefMap(ctx context.Context, prefix string) (map[string]string, error) {
	if r.Native != nil {
		refs, err := r.native().refs(ctx, prefix)
		out := map[string]string{}
		for name, sha := range refs {
			out[strings.TrimPrefix(name, prefix)] = sha
		}
		return out, err
	}
	out, err := r.Git(ctx, "for-each-ref", "--format=%(objectname) %(refname)", prefix)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, " "); ok {
			refs[strings.TrimPrefix(name, prefix)] = sha
		}
	}
	return refs, nil
}

// RefUpdate changes a ref, unless it isn't at Old anymore. Without Old, the ref must not exist.
type RefUpdate struct{ Ref, New, Old string }

// UpdateRefs changes refs, all or none.
func (r Repo) UpdateRefs(ctx context.Context, list ...RefUpdate) error {
	if r.Native != nil {
		moves := make([]gitn.Update, 0, len(list))
		for _, u := range list {
			moves = append(moves, update(u, true))
		}
		return nativeError(r.Native.Move(ctx, moves))
	}
	var in bytes.Buffer
	for _, u := range list {
		old := u.Old
		if old == "" {
			old = strings.Repeat("0", len(u.New))
		}
		fmt.Fprintf(&in, "update %s\x00%s\x00%s\x00", u.Ref, u.New, old)
	}
	if len(list) == 0 {
		return nil
	}
	_, err := r.run(ctx, &in, nil, "update-ref", "-z", "--stdin")
	return err
}

// Authors are the names and the addresses of the commits of all the branches, the most active first.
func (r Repo) Authors(ctx context.Context) ([]Signature, error) {
	if r.Native != nil {
		return r.native().authors(ctx)
	}
	out, err := r.Git(ctx, "shortlog", "-s", "-n", "-e", "--branches")
	if err != nil {
		return nil, err
	}
	list := []Signature{}
	for _, line := range strings.Split(out, "\n") {
		_, who, _ := strings.Cut(line, "\t")
		name, email, ok := strings.Cut(who, " <")
		if ok && strings.HasSuffix(email, ">") {
			list = append(list, Signature{Name: strings.TrimSpace(name), Email: strings.ToLower(strings.TrimSuffix(email, ">"))})
		}
	}
	return list, nil
}

// SmallBlobs are the ids of the blobs of all the history whose size is between two limits.
func (r Repo) SmallBlobs(ctx context.Context, from, to int) ([]string, error) {
	if r.Native != nil {
		ids := []string{}
		err := r.Native.All(ctx, func(sha string, s gitn.Size) error {
			if s.Kind == gitn.Blob && s.Size >= int64(from) && s.Size <= int64(to) {
				ids = append(ids, sha)
			}
			return nil
		})
		return ids, err
	}
	cmd := r.Command(ctx, nil, "cat-file", "--batch-all-objects", "--unordered", "--batch-check=%(objecttype) %(objectsize) %(objectname)")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ids := []string{}
	for scan := bufio.NewScanner(out); scan.Scan(); {
		var kind, id string
		var size int
		if n, _ := fmt.Sscanf(scan.Text(), "%s %d %s", &kind, &size, &id); n == 3 && kind == "blob" && size >= from && size <= to {
			ids = append(ids, id)
		}
	}
	if err := cmd.Wait(); err != nil {
		return nil, &Error{Args: []string{"cat-file"}, Stderr: stderr.String(), Err: err}
	}
	return ids, nil
}

// FetchCommits takes commits which no ref has anymore, when the server still gives them.
func (r Repo) FetchCommits(ctx context.Context, m Remote, shas ...string) error {
	if r.Native != nil {
		return r.beside(ctx, nil, func(git Repo) error {
			if err := git.FetchCommits(ctx, m, shas...); err != nil {
				return err
			}
			for _, sha := range shas {
				if err := r.FetchFrom(ctx, git, sha); err != nil {
					return err
				}
			}
			return nil
		})
	}
	args := append(fetchArgs(m), shas...)
	_, err := r.run(ctx, nil, m.env(), args...)
	return err
}

// FetchLast copies the last commit of a branch, without its history. An empty branch is the default one: its name is given back.
func (r Repo) FetchLast(ctx context.Context, m Remote, branch string) (name, sha string, err error) {
	if branch == "" {
		out, err := r.run(ctx, nil, m.env(), append(onlyHTTP(), "ls-remote", "--symref", "--", m.URL, "HEAD")...)
		if err != nil {
			return "", "", err
		}
		ref, _, _ := strings.Cut(strings.TrimPrefix(string(out), "ref: "), "\t")
		if branch = strings.TrimPrefix(ref, "refs/heads/"); branch == ref {
			return "", "", fmt.Errorf("%w: the default branch", ErrNotFound)
		}
	}
	const here = "refs/heads/fetched"
	args := append(fetchArgs(m), "+refs/heads/"+branch+":"+here)
	args = slices.Insert(args, slices.Index(args, "fetch")+1, "--depth=1")
	if _, err := r.run(ctx, nil, m.env(), args...); err != nil {
		return "", "", err
	}
	sha, err = r.Resolve(ctx, here)
	return branch, sha, err
}

// RemoteBranches are the branches of another repository, and its default one.
func (r Repo) RemoteBranches(ctx context.Context, m Remote) (names []string, head string, err error) {
	out, err := r.run(ctx, nil, m.env(), append(onlyHTTP(), "ls-remote", "--symref", "--", m.URL, "HEAD", "refs/heads/*")...)
	if err != nil {
		return nil, "", err
	}
	for line := range strings.Lines(string(out)) {
		left, ref, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if target, ok := strings.CutPrefix(left, "ref: refs/heads/"); ok {
			head = target
		} else if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			names = append(names, name)
		}
	}
	return names, head, nil
}

// ErrMoved is a push refused because the branch has other commits.
var ErrMoved = errors.New("the branch has moved")

// PushTo sends a commit to a branch of another repository, never by force.
func (r Repo) PushTo(ctx context.Context, m Remote, sha, branch string) error {
	err := r.push(ctx, m, sha, branch)
	var e *Error
	if errors.As(err, &e) && (strings.Contains(e.Stderr, "(fetch first)") || strings.Contains(e.Stderr, "(non-fast-forward)") || strings.Contains(e.Stderr, "cannot lock ref")) {
		return fmt.Errorf("%w: %w", ErrMoved, err)
	}
	return err
}

// Overwrite puts a branch of another repository on a commit, whatever it has.
func (r Repo) Overwrite(ctx context.Context, m Remote, sha, branch string) error {
	return r.push(ctx, m, "+"+sha, branch)
}

func (r Repo) push(ctx context.Context, m Remote, what, branch string) error {
	_, err := r.run(ctx, nil, m.env(), append(onlyHTTP(), "push", "--quiet", "--no-verify", "--", m.URL, what+":refs/heads/"+branch)...)
	return err
}

// RemoteBranch is the last commit of a branch of another repository, empty when it isn't there.
func (r Repo) RemoteBranch(ctx context.Context, m Remote, branch string) (string, error) {
	out, err := r.run(ctx, nil, m.env(), append(onlyHTTP(), "ls-remote", "--", m.URL, "refs/heads/"+branch)...)
	sha, _, _ := strings.Cut(string(out), "\t")
	return sha, err
}

func onlyHTTP() []string {
	return []string{"-c", "protocol.allow=never", "-c", "protocol.http.allow=always", "-c", "protocol.https.allow=always"}
}

func fetchArgs(m Remote) []string {
	return append(onlyHTTP(), "fetch", "--quiet", "--force", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", "--", m.URL)
}
