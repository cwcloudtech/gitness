package api

import (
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
