package api

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/google/licensecheck"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

// license is the one of a repository, as GitLab's API shows it.
type license struct{ key, name, nickname, path string }

// The names of the licenses which are common enough to have one; the others show their SPDX identifier.
var licenseNames = map[string][2]string{
	"0BSD": {"BSD Zero Clause License"}, "AFL-3.0": {"Academic Free License v3.0"}, "AGPL-3.0": {"GNU Affero General Public License v3.0", "GNU AGPLv3"}, "Apache-2.0": {"Apache License 2.0"},
	"Artistic-2.0": {"Artistic License 2.0"}, "BSD-2-Clause": {`BSD 2-Clause "Simplified" License`}, "BSD-3-Clause": {`BSD 3-Clause "New" or "Revised" License`}, "BSD-4-Clause": {`BSD 4-Clause "Original" or "Old" License`},
	"BSL-1.0": {"Boost Software License 1.0"}, "BUSL-1.1": {"Business Source License 1.1"}, "CC-BY-4.0": {"Creative Commons Attribution 4.0 International"}, "CC-BY-SA-4.0": {"Creative Commons Attribution Share Alike 4.0 International"},
	"CC0-1.0": {"Creative Commons Zero v1.0 Universal"}, "EPL-1.0": {"Eclipse Public License 1.0"}, "EPL-2.0": {"Eclipse Public License 2.0"}, "EUPL-1.1": {"European Union Public License 1.1"}, "EUPL-1.2": {"European Union Public License 1.2"},
	"GPL-2.0": {"GNU General Public License v2.0", "GNU GPLv2"}, "GPL-3.0": {"GNU General Public License v3.0", "GNU GPLv3"}, "ISC": {"ISC License"},
	"LGPL-2.1": {"GNU Lesser General Public License v2.1", "GNU LGPLv2.1"}, "LGPL-3.0": {"GNU Lesser General Public License v3.0", "GNU LGPLv3"}, "MIT": {"MIT License"}, "MIT-0": {"MIT No Attribution"},
	"MPL-2.0": {"Mozilla Public License 2.0"}, "MS-PL": {"Microsoft Public License"}, "OFL-1.1": {"SIL Open Font License 1.1"}, "OSL-3.0": {"Open Software License 3.0"}, "PostgreSQL": {"PostgreSQL License"},
	"Unlicense": {"The Unlicense"}, "UPL-1.0": {"Universal Permissive License v1.0"}, "WTFPL": {`"Do What The F*ck You Want To Public License"`}, "Zlib": {"zlib License"},
}

// LICENSE, LICENCE.md, LICENSE-MIT, COPYING.txt... and not license.go, a source file.
var (
	licenseFile   = regexp.MustCompile(`(?i)^(licen[cs]es?|un-?licen[cs]e|copying)([-_.][a-z0-9][-_.a-z0-9+]*)?$`)
	licenseSource = regexp.MustCompile(`(?i)\.(go|c|h|cc|cpp|cs|java|js|jsx|mjs|ts|tsx|py|rb|rs|php|sh|json|ya?ml|toml|xml|lock|key|png|svg|css|spdx|sum|csv)$`)
	sspl          = regexp.MustCompile(`(?i)^\s*server side public license`)
	versionSuffix = regexp.MustCompile(`-(only|or-later)$`)
)

// licenseRank sorts the files: LICENSE, then LICENSE.md, then LICENSE-MIT, then COPYING.
func licenseRank(name string) int {
	n := strings.ToLower(name)
	base, rest := n, ""
	if i := strings.IndexAny(n, "-_."); i > 0 {
		base, rest = n[:i], n[i:]
	}
	rank := 0
	switch {
	case rest == "":
	case slices.Contains([]string{".md", ".markdown", ".txt", ".rst", ".adoc", ".html"}, rest):
		rank = 1
	default:
		rank = 2
	}
	if base == "copying" {
		rank += 3
	}
	return rank
}

// readLicense names the license of a text, "other" when it isn't a known one.
func readLicense(text []byte) license {
	best := licensecheck.Match{}
	for _, m := range licensecheck.Scan(text).Match {
		if !m.IsURL && m.End-m.Start > best.End-best.Start {
			best = m
		}
	}
	// A text which only quotes a license isn't this license.
	if sspl.Match(text[:min(len(text), 400)]) { // the library doesn't know it
		return license{key: "sspl-1.0", name: "Server Side Public License v1"}
	}
	if best.ID == "" || (best.End-best.Start)*2 < len(strings.TrimSpace(string(text))) {
		return license{key: "other", name: "Other"}
	}
	id := versionSuffix.ReplaceAllString(best.ID, "")
	names, ok := licenseNames[id]
	if !ok {
		names[0] = id
	}
	return license{key: strings.ToLower(id), name: names[0], nickname: names[1]}
}

type licenseAt struct {
	sha   string
	found *license
}

// licenseCache keeps the license of the last commit of each project.
var licenseCache = struct {
	sync.Mutex
	of map[int64]licenseAt
}{of: map[int64]licenseAt{}}

// license reads the license at the root of the default branch, nil without any.
func (s *API) license(ctx context.Context, p *core.Project) *license {
	repo := s.Repo(p)
	sha, err := repo.Resolve(ctx, "HEAD")
	if err != nil { // nothing was pushed
		return nil
	}
	licenseCache.Lock()
	known := licenseCache.of[p.ID]
	licenseCache.Unlock()
	if known.sha == sha {
		return known.found
	}
	found, err := findLicense(ctx, repo, sha)
	if err != nil {
		slog.Warn("license not detected", "project", p.ID, "error", err)
		return nil
	}
	licenseCache.Lock()
	defer licenseCache.Unlock()
	if len(licenseCache.of) >= 5000 {
		clear(licenseCache.of)
	}
	licenseCache.of[p.ID] = licenseAt{sha, found}
	return found
}

func findLicense(ctx context.Context, repo gitx.Repo, sha string) (*license, error) {
	files, err := repo.Tree(ctx, sha, "", false)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(e gitx.TreeEntry) bool {
		return e.Type != "blob" || e.Mode == "120000" || !licenseFile.MatchString(e.Name) || licenseSource.MatchString(e.Name)
	})
	slices.SortStableFunc(files, func(a, b gitx.TreeEntry) int { return licenseRank(a.Name) - licenseRank(b.Name) })
	var first *license
	for _, e := range files[:min(len(files), 5)] {
		text, err := repo.ReadFile(ctx, sha, e.Path, 256<<10)
		if err != nil {
			continue // too big to be a license
		}
		l := readLicense(text)
		l.path = e.Path
		if l.key != "other" {
			return &l, nil
		}
		if first == nil {
			first = &l
		}
	}
	return first, nil
}

// withLicense adds the license of a project to its view.
func (s *API) withLicense(ctx context.Context, p *Project, m M) M {
	m["license_url"], m["license"] = nil, nil
	if !p.Can(ReadCode) {
		return m
	}
	l := s.license(ctx, p.Project)
	if l == nil {
		return m
	}
	var nickname, link any
	if l.nickname != "" {
		nickname = l.nickname
	}
	if _, ok := licenseNames[l.id()]; ok {
		link = "http://choosealicense.com/licenses/" + l.key + "/"
	}
	m["license_url"] = s.WebURL("%s/-/blob/%s/%s", p.FullPath, s.Repo(p.Project).DefaultBranch(ctx), l.path)
	m["license"] = M{"key": l.key, "name": l.name, "nickname": nickname, "html_url": link, "source_url": nil}
	return m
}

func (l license) id() string {
	for id := range licenseNames {
		if strings.EqualFold(id, l.key) {
			return id
		}
	}
	return ""
}
