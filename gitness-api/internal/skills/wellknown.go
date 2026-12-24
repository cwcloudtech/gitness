package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"

	"gitness-api/internal/ai"
)

// The discovery of skills: https://github.com/cloudflare/agent-skills-discovery-rfc, version 0.2.0.
const (
	wellKnownPath   = "/.well-known/agent-skills/index.json"
	wellKnownSchema = "https://schemas.agentskills.io/discovery/0.2.0/schema.json"
	maxIndex        = 2 << 20
	maxArtifact     = 10 << 20
)

type indexEntry struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Digest string `json:"digest"`
}

// FromDiscovery reads the skills which an address publishes.
func (c *Config) FromDiscovery(ctx context.Context, d Discovery, allowPrivate bool) ([]Found, error) {
	s := d.URL
	client := &http.Client{Transport: ai.Transport(allowPrivate), CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return errors.New("redirection refused")
		}
		return nil
	}}
	get := func(address string, limit int64) ([]byte, string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, "", refuse("%s: %q is invalid", s, address)
		}
		req.Header.Set("User-Agent", "gitness")
		resp, err := client.Do(req)
		if err != nil {
			slog.Warn("the skills of an address aren't read", "address", address, "error", err)
			return nil, "", refuse("%s: %s can't be reached", s, address)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, "", refuse("%s: %s answers %d", s, address, resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || int64(len(raw)) > limit {
			return nil, "", refuse("%s: %s can't be read whole, or is larger than %d MiB", s, address, limit>>20)
		}
		return raw, resp.Header.Get("Content-Type"), nil
	}
	base, err := url.Parse(strings.TrimRight(s, "/") + wellKnownPath)
	if err != nil {
		return nil, refuse("%q is invalid", s)
	}
	raw, _, err := get(base.String(), maxIndex)
	if err != nil {
		return nil, err
	}
	var index struct {
		Schema string       `json:"$schema"`
		Skills []indexEntry `json:"skills"`
	}
	if json.Unmarshal(raw, &index) != nil || index.Schema != wellKnownSchema {
		return nil, refuse("%s: the index isn't in the version 0.2.0 of the format", s)
	}
	pins := map[string]string{}
	for _, k := range d.Skills {
		pins[k.Name] = k.Digest
	}
	var list []Found
	seen := map[string]bool{}
	for _, e := range index.Skills {
		pin, listed := pins[e.Name]
		if seen[e.Name] || len(pins) > 0 && !listed || d.exclude != nil && d.exclude.MatchString(e.Name) {
			continue
		}
		if e.Type != "skill-md" && e.Type != "archive" {
			if listed {
				return nil, refuse("%s: %s has an unknown type", s, e.Name)
			}
			continue
		}
		if pin != "" && pin != e.Digest {
			return nil, refuse("%s: %s was changed since its digest was written in %s", s, e.Name, ConfigPaths[0])
		}
		if len(list) == maxSkills {
			return nil, refuse("%s: there are more than %d skills", s, maxSkills)
		}
		u, err := base.Parse(e.URL)
		if err != nil || u.Scheme != "https" && u.Scheme != base.Scheme {
			return nil, refuse("%s: the address of %s is invalid", s, e.Name)
		}
		raw, kind, err := get(u.String(), maxArtifact)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		if e.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
			return nil, refuse("%s: %s isn't what the index describes, its digest is different", s, e.Name)
		}
		files := []File{{Path: Main, Content: raw}}
		if e.Type == "archive" {
			if files, err = unpack(raw, kind, u.Path); err != nil {
				return nil, refuse("%s, %s: %v", s, e.Name, err)
			}
		}
		k, err := New(files)
		if err != nil {
			return nil, refuse("%s, %s: %v", s, e.Name, err)
		}
		if k.Name != e.Name {
			return nil, refuse("%s: %s is named %s in its %s", s, e.Name, k.Name, Main)
		}
		seen[e.Name], list = true, append(list, Found{k, s, e.Digest, c.dirs(d.destination)})
	}
	for name := range pins {
		if !seen[name] {
			return nil, refuse("%s: there is no skill named %s", s, name)
		}
	}
	if len(list) == 0 {
		return nil, refuse("%s: no skill was found", s)
	}
	return list, nil
}

// unpack reads an archive in memory: nothing is written, whatever its paths are.
func unpack(raw []byte, kind, name string) ([]File, error) {
	var files []File
	size := 0
	add := func(name string, r io.Reader, executable bool) error {
		name = strings.TrimPrefix(name, "./")
		if !safePath(name) {
			return refuse("the archive has an invalid path: %q", name)
		}
		content, err := io.ReadAll(io.LimitReader(r, int64(maxSkillSize-size)+1))
		if err != nil {
			return refuse("the archive is damaged")
		}
		if size += len(content); size > maxSkillSize || len(files) >= maxSkillFiles {
			return refuse("the archive has more than %d files or %d MiB", maxSkillFiles, maxSkillSize>>20)
		}
		files = append(files, File{path.Clean(name), content, executable})
		return nil
	}
	kind, _, _ = strings.Cut(kind, ";")
	if kind == "application/zip" || kind != "application/gzip" && strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, refuse("the archive is damaged")
		}
		for _, f := range z.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if !f.Mode().IsRegular() {
				return nil, refuse("the archive has a link: %q", f.Name)
			}
			r, err := f.Open()
			if err != nil {
				return nil, refuse("the archive is damaged")
			}
			err = add(f.Name, r, f.Mode()&0o100 != 0)
			_ = r.Close()
			if err != nil {
				return nil, err
			}
		}
		return files, nil
	}
	g, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, refuse("the archive is neither a tar.gz nor a zip")
	}
	for t := tar.NewReader(g); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, refuse("the archive is damaged")
		}
		switch h.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader:
		case tar.TypeReg:
			if err := add(h.Name, t, h.Mode&0o100 != 0); err != nil {
				return nil, err
			}
		default:
			return nil, refuse("the archive has a link: %q", h.Name)
		}
	}
}
