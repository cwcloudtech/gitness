package api

import (
	"context"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// moveLegacyRepo follows a renamed project whose repository isn't in the hashed storage.
func (s *API) moveLegacyRepo(oldDir string, p *core.Project) error {
	newDir := s.Repo(p).Dir
	if newDir == oldDir {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(newDir), 0o2770); err != nil {
		return err
	}
	if err := os.Rename(oldDir, newDir); err != nil {
		return err
	}
	if wiki := strings.TrimSuffix(oldDir, ".git") + ".wiki.git"; exists(wiki) {
		return os.Rename(wiki, s.WikiRepo(p).Dir)
	}
	return nil
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// checkRemote refuses the addresses which would make the server read itself.
func checkRemote(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return httpx.Invalid("import_url must be an http or https address")
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil {
		return httpx.Invalid("import_url: unknown host")
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return httpx.Invalid("import_url is blocked: requests to the local host are not allowed")
		}
	}
	return nil
}

var languageOf = map[string]string{".go": "Go", ".js": "JavaScript", ".jsx": "JavaScript", ".mjs": "JavaScript", ".ts": "TypeScript", ".tsx": "TypeScript", ".py": "Python", ".rb": "Ruby", ".java": "Java", ".kt": "Kotlin",
	".rs": "Rust", ".c": "C", ".h": "C", ".cpp": "C++", ".cc": "C++", ".hpp": "C++", ".cs": "C#", ".php": "PHP", ".sh": "Shell", ".bash": "Shell", ".html": "HTML", ".css": "CSS", ".scss": "SCSS", ".vue": "Vue",
	".swift": "Swift", ".dart": "Dart", ".scala": "Scala", ".lua": "Lua", ".tf": "HCL", ".sql": "PLpgSQL", ".r": "R", ".ex": "Elixir", ".exs": "Elixir", ".erl": "Erlang", ".hs": "Haskell", ".pl": "Perl", ".groovy": "Groovy"}

func (s *API) languages(ctx context.Context, p *Project) M {
	repo, out := s.Repo(p.Project), M{}
	entries, err := repo.Tree(ctx, "HEAD", "", true)
	if err != nil {
		return out
	}
	sizes, total := map[string]int64{}, int64(0)
	for _, e := range entries {
		if e.Type != "blob" || strings.Contains(e.Path, "node_modules/") || strings.Contains(e.Path, "vendor/") {
			continue
		}
		l := languageOf[strings.ToLower(filepath.Ext(e.Name))]
		if e.Name == "Dockerfile" {
			l = "Dockerfile"
		}
		if l != "" {
			sizes[l], total = sizes[l]+e.Size, total+e.Size
		}
	}
	for l, n := range sizes {
		if pct := math.Round(float64(n)*10000/float64(total)) / 100; pct > 0 {
			out[l] = pct
		}
	}
	return out
}
