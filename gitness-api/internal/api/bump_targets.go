package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/scion"
	"gitness-api/internal/scionclient"
)

// bumpTarget is a branch of the repository which a bump rule changes.
type bumpTarget interface {
	// last reads the last state of the branch: its files.
	last(ctx context.Context) (map[string]targetFile, error)
	read(ctx context.Context, path string) ([]byte, error)
	// commit writes files on top of this state, without changing the branch yet. False when nothing changes.
	commit(ctx context.Context, files []gitx.NewFile, by gitx.Signature, message string) (bool, error)
	// send puts the commit on the branch: gitx.ErrMoved when it has to be done again on a new state.
	send(ctx context.Context) (string, error)
	close()
}

// targetFile has the mode of git, and the id of its content there when it's known.
type targetFile struct{ mode, sha string }

const errLocalBump = core.InputError("This repository is on the local network: allow the requests to the local network from the webhooks and the integrations first")

const errNotScion = core.InputError("This repository isn't a scion project: its protocol is git")

// own reports an address of this very instance, which may be on the local network.
func (s *API) own(link string) bool {
	u, err := url.Parse(link)
	for _, x := range []string{s.Cfg.ExternalURL, s.Cfg.ScionURL} {
		if o, e := url.Parse(x); err == nil && e == nil && o.Host == u.Host && o.Scheme == u.Scheme {
			return true
		}
	}
	return false
}

// client speaks to a server given by a rule: as for the webhooks, the local network is refused.
func (s *API) client(ctx context.Context, link string) *http.Client {
	h := s.outbound(ctx, true)
	if s.own(link) {
		h.Transport = &http.Transport{DisableKeepAlives: true}
	}
	return h
}

type gitTarget struct {
	repo   gitx.Repo
	remote gitx.Remote
	dir    string
	wanted string // the branch of the rule, empty for the default one

	branch, tip, made string
}

// reach refuses a repository of the local network, which git itself would call.
func (s *API) reach(ctx context.Context, link string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(link, "/")+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return err
	}
	resp, err := s.client(ctx, link).Do(req)
	if errors.Is(err, errLocal) {
		return errLocalBump
	}
	if err == nil { // otherwise, git tells it better
		_ = resp.Body.Close()
	}
	return nil
}

func (s *API) gitTarget(ctx context.Context, link, user, password, branch string) (*gitTarget, error) {
	if err := s.reach(ctx, link); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "gitness-bump-*")
	if err != nil {
		return nil, err
	}
	t := &gitTarget{dir: dir, wanted: branch, remote: gitx.Remote{URL: link, User: user, Token: password, VerifyTLS: true}}
	if t.repo, err = gitx.Init(ctx, dir+"/repo.git", "main"); err != nil {
		t.close()
		return nil, err
	}
	return t, nil
}

func (t *gitTarget) close() { _ = os.RemoveAll(t.dir) }

func (t *gitTarget) last(ctx context.Context) (map[string]targetFile, error) {
	var err error
	if t.branch, t.tip, err = t.repo.FetchLast(ctx, t.remote, t.wanted); err != nil {
		return nil, err
	}
	list, err := t.repo.Tree(ctx, t.tip, "", true)
	files := map[string]targetFile{}
	for _, e := range list {
		if e.Type != "tree" {
			files[e.Path] = targetFile{e.Mode, e.ID}
		}
	}
	return files, err
}

func (t *gitTarget) read(ctx context.Context, path string) ([]byte, error) {
	return t.repo.ReadFile(ctx, t.tip, path, maxBumpFile)
}

func (t *gitTarget) commit(ctx context.Context, files []gitx.NewFile, by gitx.Signature, message string) (bool, error) {
	var err error
	t.made, err = t.repo.Replace(ctx, t.tip, message, by, nil, files)
	if errors.Is(err, gitx.ErrEmpty) {
		return false, nil
	}
	return err == nil, err
}

func (t *gitTarget) send(ctx context.Context) (string, error) {
	return t.made, t.repo.PushTo(ctx, t.remote, t.made, t.branch)
}

type scionTarget struct {
	c      *scionclient.Client
	branch string

	tip, made scion.ID
	files     map[string]scion.Info
}

// scionTarget opens a scion project of a gitness, whose address has its path, or another scion server.
func (s *API) scionTarget(ctx context.Context, link, user, password, branch string) (bumpTarget, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	server := u.Scheme + "://" + u.Host
	endpoint, token := server, ""
	if project := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"); project != "" {
		var p struct {
			Type   string `json:"repository_type"`
			Branch string `json:"default_branch"`
		}
		api := server + "/api/v4/projects/" + url.PathEscape(project)
		if err := s.askGitness(ctx, http.MethodGet, api, password, &p); err != nil {
			return nil, err
		}
		if p.Type != core.ScionRepository {
			return nil, errNotScion
		}
		var x struct{ Token, Endpoint string }
		if err := s.askGitness(ctx, http.MethodPost, api+"/scion/token", password, &x); err != nil {
			return nil, err
		}
		endpoint, token = x.Endpoint, x.Token
		if branch == "" {
			branch = p.Branch
		}
	} else {
		c, err := s.dialScion(ctx, endpoint, "")
		if err != nil {
			return nil, err
		}
		token, err = c.Login(ctx, user, password)
		c.Close()
		if err != nil {
			return nil, err
		}
	}
	if branch == "" {
		branch = "main"
	}
	c, err := s.dialScion(ctx, endpoint, token)
	if err != nil {
		return nil, err
	}
	return &scionTarget{c: c, branch: branch}, nil
}

func (s *API) dialScion(ctx context.Context, endpoint, token string) (*scionclient.Client, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !s.own(endpoint) {
		d = s.dialer(ctx)
	}
	c, err := scionclient.Dial(endpoint, token, d.DialContext)
	if err != nil {
		return nil, core.InputError(err.Error())
	}
	return c, nil
}

// askGitness calls the API of the gitness which has a scion project. The password is an access token.
func (s *API) askGitness(ctx context.Context, method, link, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, link, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Private-Token", token)
	resp, err := s.client(ctx, link).Do(req)
	if errors.Is(err, errLocal) {
		return errLocalBump
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &scionclient.Error{Code: scion.Unauthenticated}
	case resp.StatusCode == http.StatusNotFound:
		return core.InputError("There is no such scion project, or the credentials don't see it")
	case resp.StatusCode >= 300:
		return core.InputError("The server of the scion project answers " + resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (t *scionTarget) close() { t.c.Close() }

func (t *scionTarget) last(ctx context.Context) (map[string]targetFile, error) {
	var err error
	if t.tip, t.files, err = t.c.Tip(ctx, t.branch); err != nil {
		return nil, err
	}
	files := map[string]targetFile{}
	for name, i := range t.files {
		files[name] = targetFile{mode: map[scion.Mode]string{scion.File: "100644", scion.Executable: "100755", scion.Symlink: "120000"}[i.Mode]}
	}
	return files, nil
}

func (t *scionTarget) read(ctx context.Context, path string) ([]byte, error) {
	return t.c.Blob(ctx, t.files[path].ID)
}

func (t *scionTarget) commit(ctx context.Context, files []gitx.NewFile, by gitx.Signature, message string) (ok bool, err error) {
	list := []scionclient.File{}
	for _, f := range files {
		list = append(list, scionclient.File{Path: f.Path, Content: f.Content, Executable: f.Executable})
	}
	t.made, ok, err = t.c.Send(ctx, t.tip, t.files, list, by.Name+" <"+by.Email+">", message)
	return ok, err
}

func (t *scionTarget) send(ctx context.Context) (string, error) {
	id, err := t.c.Land(ctx, t.branch, t.made)
	if scionclient.Is(err, scion.MergeConflict) || scionclient.Is(err, scion.RefVersionMismatch) {
		return "", errors.Join(gitx.ErrMoved, err)
	}
	return id.String(), err
}

// targetBranches lists the protected branches of another repository, or all of them when its server doesn't tell
// which are (protected is false).
func (s *API) targetBranches(ctx context.Context, link, user, password string, scion bool) (names []string, head string, protected bool, err error) {
	names = []string{}
	u, err := url.Parse(link)
	if err != nil {
		return nil, "", false, err
	}
	project := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	if project == "" { // a scion server which isn't gitness doesn't list them
		return names, "main", false, nil
	}
	api := u.Scheme + "://" + u.Host + "/api/v4/projects/" + url.PathEscape(project) + "/repository/branches?per_page=100&page="
	for page := 1; page <= 20; page++ {
		var list []struct {
			Name      string
			Default   bool
			Protected bool
		}
		if err = s.askGitness(ctx, http.MethodGet, api+strconv.Itoa(page), password, &list); err != nil {
			break
		}
		for _, b := range list {
			if b.Default {
				head = b.Name
			}
			if b.Protected {
				names = append(names, b.Name)
			}
		}
		if len(list) < 100 {
			return names, head, true, nil
		}
	}
	if err == nil {
		return names, head, true, nil
	}
	if scion || errors.Is(err, errLocalBump) {
		return nil, "", false, err
	}
	// Not a GitLab nor a Gitness, or the password isn't an access token which reads the API.
	t, err := s.gitTarget(ctx, link, user, password, "")
	if err != nil {
		return nil, "", false, err
	}
	defer t.close()
	names, head, err = t.repo.RemoteBranches(ctx, t.remote)
	return names, head, false, err
}
