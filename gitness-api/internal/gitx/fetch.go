package gitx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
)

// Remote is a repository on another server.
type Remote struct {
	URL, Token string
	VerifyTLS  bool
}

// env gives the token to git without writing it anywhere: neither in the arguments, which every
// process may read, nor in the configuration. A redirection is refused, it would get the token.
func (m Remote) env() []string {
	basic := base64.StdEncoding.EncodeToString([]byte("oauth2:" + m.Token))
	return []string{"GIT_CONFIG_COUNT=7", "GIT_CONFIG_KEY_2=http.extraHeader", "GIT_CONFIG_VALUE_2=Authorization: Basic " + basic,
		"GIT_CONFIG_KEY_3=http.followRedirects", "GIT_CONFIG_VALUE_3=false",
		"GIT_CONFIG_KEY_4=http.sslVerify", fmt.Sprintf("GIT_CONFIG_VALUE_4=%t", m.VerifyTLS),
		// A server which says nothing anymore doesn't hold the job.
		"GIT_CONFIG_KEY_5=http.lowSpeedLimit", "GIT_CONFIG_VALUE_5=100", "GIT_CONFIG_KEY_6=http.lowSpeedTime", "GIT_CONFIG_VALUE_6=300"}
}

// Fetch copies refs of another repository under the ones given (from, to), and removes there the ones which are gone.
// Nothing else changes.
func (r Repo) Fetch(ctx context.Context, m Remote, refs ...[2]string) error {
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
	if r.Shared != nil && len(list) > 0 {
		return r.Shared.Change(ctx, list, func(c Repo) error { return c.UpdateRefs(ctx, list...) })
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
	args := append(fetchArgs(m), shas...)
	_, err := r.run(ctx, nil, m.env(), args...)
	return err
}

func fetchArgs(m Remote) []string {
	return []string{"-c", "protocol.allow=never", "-c", "protocol.http.allow=always", "-c", "protocol.https.allow=always",
		"fetch", "--quiet", "--force", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", "--", m.URL}
}
