package skills

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"gitness-api/internal/ai"
	"gitness-api/internal/gitx"
)

// Found is a skill of a source, and the directories of the repository where it goes.
type Found struct {
	Skill
	Source, Revision string
	Dirs             []string
}

// search finds the directories of the skills below a path, as pollen does: the path itself, else
// its children, or everything below with recurse. A skill is never searched.
func (e Entry) search(entries []gitx.TreeEntry) []string {
	var dirs []string
	for _, f := range entries {
		if f.Name != Main || !isFile(&f) {
			continue
		}
		dir := path.Dir(f.Path)
		if dir == e.Path {
			return []string{dir}
		}
		if !inside(dir, e.Path) {
			continue
		}
		rel := dir
		if e.Path != "." {
			rel = strings.TrimPrefix(dir, e.Path+"/")
		}
		if (e.Recurse || !strings.Contains(rel, "/")) && (e.exclude == nil || !e.exclude.MatchString(rel)) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs) // a parent comes before what it holds
	var out []string
	for _, dir := range dirs {
		if !slices.ContainsFunc(out, func(d string) bool { return inside(dir, d) }) {
			out = append(out, dir)
		}
	}
	return out
}

// FromRepo reads the skills of a repository at a commit.
func (c *Config) FromRepo(ctx context.Context, r Repo, repo gitx.Repo, sha string) ([]Found, error) {
	entries, err := repo.Tree(ctx, sha, "", true)
	if err != nil {
		return nil, err
	}
	var out []Found
	for _, e := range r.Skills {
		found := 0
		for _, dir := range e.search(entries) {
			files, err := readDir(ctx, repo, entries, dir)
			if err != nil {
				return nil, refuse("%s: %v", r, err)
			}
			if i := slices.IndexFunc(files, func(f File) bool { return f.Path == Main }); i >= 0 && isLink(files[i].Content) {
				continue // the skill itself is elsewhere in this repository
			}
			k, err := New(files)
			if err != nil {
				return nil, refuse("%s, %s: %v", r, dir, err)
			}
			if out, found = append(out, Found{k, r.Repo, sha, c.dirs(e.destination)}), found+1; len(out) > maxSkills {
				return nil, refuse("%s: there are more than %d skills", r, maxSkills)
			}
		}
		if found == 0 {
			return nil, refuse("%s: there is no skill in %s", r, e.Path)
		}
	}
	return out, nil
}

func inside(p, dir string) bool { return dir == "." || strings.HasPrefix(p, dir+"/") }

// readDir reads the files of a skill. At the root of a repository, only the directories which a
// skill may have are its own.
func readDir(ctx context.Context, repo gitx.Repo, entries []gitx.TreeEntry, dir string) ([]File, error) {
	var files []File
	size := int64(0)
	for _, e := range entries {
		if e.Type == "tree" || !inside(e.Path, dir) {
			continue
		}
		name := e.Path
		if dir != "." {
			name = strings.TrimPrefix(e.Path, dir+"/")
		} else if top, _, nested := strings.Cut(name, "/"); nested && !slices.Contains([]string{"scripts", "references", "assets"}, top) {
			continue
		}
		if e.Type != "blob" || e.Mode == "120000" {
			return nil, refuse("%s is a link, which a skill can't have", e.Path)
		}
		if size += e.Size; size > maxSkillSize || len(files) >= maxSkillFiles {
			return nil, refuse("%s has more than %d files or %d MiB", dir, maxSkillFiles, maxSkillSize>>20)
		}
		var b bytes.Buffer
		if err := repo.CatFile(ctx, e.ID, &b); err != nil {
			return nil, err
		}
		files = append(files, File{name, b.Bytes(), e.Mode == "100755"})
	}
	return files, nil
}

// FromGit reads the skills of a repository of another server.
func (c *Config) FromGit(ctx context.Context, r Repo, allowPrivate bool) ([]Found, error) {
	pin, err := pinned(ctx, r.Repo, allowPrivate)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "gitness-skills-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	repo, err := gitx.Init(ctx, filepath.Join(dir, "repo.git"), "main")
	if err != nil {
		return nil, err
	}
	// Neither a redirection nor another answer of the DNS leads to an address which wasn't checked.
	cmd := repo.Command(ctx, []string{"GIT_ALLOW_PROTOCOL=http:https"}, "-c", "http.followRedirects=false", "-c", "http.curloptResolve="+pin,
		"fetch", "--quiet", "--depth=1", "--no-tags", "--", r.Repo, r.Revision)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		slog.Warn("the skills of a repository aren't read", "address", r.Repo, "revision", r.Revision, "error", err, "stderr", strings.TrimSpace(stderr.String()))
		return nil, refuse("%s can't be read. Check the address and the revision; the repository must be public", r)
	}
	sha, err := repo.Git(ctx, "rev-parse", "FETCH_HEAD^{commit}")
	if err != nil {
		return nil, refuse("%s isn't a commit", r)
	}
	return c.FromRepo(ctx, r, repo, sha)
}

// pinned resolves the host of an address once, in the form of curl: host:port:address.
func pinned(ctx context.Context, raw string, allowPrivate bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", refuse("%q is invalid", raw)
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		ips = []netip.Addr{ip}
	} else if ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname()); err != nil || len(ips) == 0 {
		return "", refuse("%s: unknown host", u.Hostname())
	}
	var list []string
	for _, ip := range ips {
		if !ai.Allowed(ip, allowPrivate) {
			return "", refuse("%s: this address isn't allowed", u.Hostname())
		}
		if ip = ip.Unmap(); ip.Is6() {
			list = append(list, "["+ip.String()+"]")
		} else {
			list = append(list, ip.String())
		}
	}
	return u.Hostname() + ":" + port + ":" + strings.Join(list, ","), nil
}
