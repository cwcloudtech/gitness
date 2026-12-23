package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

const maxCIFile = 2 << 20

// ciSource reads the configuration files with the rights of the author of the pipeline.
type ciSource struct {
	s     *API
	user  *core.User
	known map[string]*core.Project
	// from is the parent, whose jobs may have made the configuration.
	from *pipeline
}

func (s *API) source(u *core.User, p *core.Project) *ciSource {
	return &ciSource{s: s, user: u, known: map[string]*core.Project{p.FullPath: p}}
}

func (x *ciSource) repo(at ci.Place) (gitx.Repo, error) {
	p := x.known[at.Project]
	if p == nil {
		return gitx.Repo{}, fmt.Errorf("the project %s was not checked", at.Project)
	}
	return x.s.Repo(p), nil
}

func (x *ciSource) File(ctx context.Context, at ci.Place, name string) (string, bool, error) {
	r, err := x.repo(at)
	if err != nil {
		return "", false, err
	}
	raw, err := r.ReadFile(ctx, at.SHA, strings.TrimPrefix(name, "/"), maxCIFile)
	var g *gitx.Error
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, gitx.ErrNotFound) || errors.As(err, &g) {
		return "", false, nil
	}
	return string(raw), err == nil, err
}

// Artifact reads a file in the archive of a job of the parent pipeline.
func (x *ciSource) Artifact(ctx context.Context, job, name string) (string, bool, error) {
	if x.from == nil {
		return "", false, nil
	}
	id, err := core.One[int64](ctx, x.s.Pool, `SELECT coalesce((SELECT id FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND name = $3 AND NOT coalesce(retried, false) ORDER BY id DESC LIMIT 1), 0)`, x.from.ID, x.from.PartitionID, job)
	if err != nil || id == 0 {
		return "", false, err
	}
	raw, err := x.s.artifactEntry(ctx, id, strings.TrimPrefix(name, "/"), maxCIFile)
	return string(raw), raw != nil, err
}

func (x *ciSource) List(ctx context.Context, at ci.Place) ([]string, error) {
	r, err := x.repo(at)
	if err != nil {
		return nil, err
	}
	out, err := r.Git(ctx, "ls-tree", "-r", "-z", "--name-only", at.SHA)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.Trim(out, "\x00"), "\x00"), nil
}

func (x *ciSource) find(ctx context.Context, path string) (*core.Project, error) {
	if p := x.known[path]; p != nil {
		return p, nil
	}
	if _, err := strconv.ParseInt(path, 10, 64); err == nil {
		return nil, nil // a number isn't a path here
	}
	p, err := x.s.ProjectByRef(ctx, path)
	if err != nil || p == nil {
		return nil, err
	}
	level, err := x.s.ProjectAccess(ctx, x.user, p)
	if err != nil || !(&Project{Project: p, Level: level, User: x.user}).Can(ReadCode) {
		return nil, err
	}
	x.known[p.FullPath] = p
	return p, nil
}

func (x *ciSource) Resolve(ctx context.Context, project, ref string) (ci.Place, error) {
	p, err := x.find(ctx, project)
	if err != nil || p == nil {
		return ci.Place{}, err
	}
	if ref == "" {
		ref = "HEAD"
	}
	sha, err := x.s.Repo(p).Resolve(ctx, ref)
	if err != nil {
		sha = ""
	}
	return ci.Place{Project: p.FullPath, SHA: sha}, nil
}

func (x *ciSource) Remote(ctx context.Context, address string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return "", err
	}
	res, err := x.s.outbound(ctx, true).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("the server answered %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxCIFile))
	return string(raw), err
}

var semver = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

func (x *ciSource) Component(ctx context.Context, address string) (ci.Place, string, error) {
	path, version, ok := strings.Cut(address, "@")
	host, rest, _ := strings.Cut(path, "/")
	ext, err := url.Parse(x.s.Cfg.ExternalURL)
	if err != nil || !ok || host != ext.Host {
		return ci.Place{}, "", err
	}
	i := strings.LastIndex(rest, "/")
	if i < 0 {
		return ci.Place{}, "", nil
	}
	project, name := rest[:i], rest[i+1:]
	p, err := x.find(ctx, project)
	if err != nil || p == nil {
		return ci.Place{}, "", err
	}
	repo := x.s.Repo(p)
	if sha, err := repo.Resolve(ctx, version); err == nil && version != "~latest" {
		return ci.Place{Project: p.FullPath, SHA: sha}, name, nil
	}
	// ~latest, 1 and 1.2 are the last tag which matches.
	tags, err := repo.Refs(ctx, "refs/tags/", "", "")
	if err != nil {
		return ci.Place{}, "", err
	}
	best, num := "", []int{}
	for _, t := range tags {
		m := semver.FindStringSubmatch(t.Name)
		if m == nil || version != "~latest" && !strings.HasPrefix(strings.Join(m[1:], ".")+".", version+".") {
			continue
		}
		n := make([]int, 3)
		for i := range n {
			n[i], _ = strconv.Atoi(m[i+1])
		}
		if best == "" || slices.Compare(n, num) > 0 {
			best, num = t.Name, n
		}
	}
	if best == "" {
		return ci.Place{Project: p.FullPath}, name, nil
	}
	sha, err := repo.Resolve(ctx, "refs/tags/"+best)
	return ci.Place{Project: p.FullPath, SHA: sha}, name, err
}

const (
	configRepository = 1
	configAutoDevOps = 2
	configRemote     = 4
	configExternal   = 5
	configBridge     = 6
	configParameter  = 7
)

// configContent finds the configuration of a project: the file set in its settings when
// there's one, else .gitness-ci.yml, .gitlab-ci.yml, then Auto DevOps. The content is
// empty when there's none.
func (s *API) configContent(ctx context.Context, src *ciSource, p *core.Project, sha string) (content, name string, kind int, err error) {
	at := ci.Place{Project: p.FullPath, SHA: sha}
	set := strings.TrimSpace(core.Deref(p.CiConfigPath))
	if set == "" {
		if set, err = core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT default_ci_config_path FROM application_settings ORDER BY id DESC LIMIT 1), '')`); err != nil {
			return "", "", 0, err
		}
	}
	include := func(kv ...any) string {
		return ci.ToYAML(ci.NewMap("include", []any{ci.NewMap(kv...)}))
	}
	switch {
	case strings.HasPrefix(set, "http://"), strings.HasPrefix(set, "https://"):
		return include("remote", set), set, configRemote, nil
	case strings.Contains(set, "@"):
		file, project, _ := strings.Cut(set, "@")
		project, ref, _ := strings.Cut(project, ":")
		if ref != "" {
			return include("project", project, "file", file, "ref", ref), set, configExternal, nil
		}
		return include("project", project, "file", file), set, configExternal, nil
	}
	names := ci.DefaultNames
	if set != "" {
		names = []string{set}
	}
	for _, n := range names {
		content, ok, err := src.File(ctx, at, n)
		if err != nil {
			return "", "", 0, err
		}
		if ok {
			return content, n, configRepository, nil
		}
	}
	on := p.AutoDevops
	if on == nil { // of the groups, then of the instance
		if on, err = core.One[*bool](ctx, s.Pool, `SELECT coalesce((SELECT n.auto_devops_enabled FROM unnest($1::bigint[]) WITH ORDINALITY AS t(id, n) JOIN namespaces n ON n.id = t.id WHERE n.auto_devops_enabled IS NOT NULL ORDER BY t.n DESC LIMIT 1),
			(SELECT auto_devops_enabled FROM application_settings ORDER BY id DESC LIMIT 1))`, p.TraversalIDs); err != nil {
			return "", "", 0, err
		}
	}
	if on != nil && *on {
		content, _ := ci.Template(ci.AutoDevOps)
		return content, "", configAutoDevOps, nil
	}
	return "", "", 0, nil
}
