package api

import (
	"cmp"
	"context"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/go-enry/go-enry/v2"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

type languageShare struct {
	Name  string
	Share float64
}

// languageHead is what is read of each file: enough to recognize it.
const languageHead = 16 << 10

// languageCache keeps the languages of the last commit of each project.
var languageCache = struct {
	sync.Mutex
	of map[int64]languagesAt
}{of: map[int64]languagesAt{}}

type languagesAt struct {
	sha  string
	list []languageShare
}

// languages gives the languages of the default branch, the first one being the most used.
func (s *API) languages(ctx context.Context, p *core.Project) []languageShare {
	repo := s.Repo(p)
	sha, err := repo.Resolve(ctx, "HEAD")
	if err != nil { // nothing was pushed
		return nil
	}
	languageCache.Lock()
	known := languageCache.of[p.ID]
	languageCache.Unlock()
	if known.sha == sha {
		return known.list
	}
	list, err := detectLanguages(ctx, repo, sha)
	if err != nil {
		slog.Warn("languages not detected", "project", p.ID, "error", err)
		return nil
	}
	languageCache.Lock()
	defer languageCache.Unlock()
	if len(languageCache.of) >= 5000 {
		clear(languageCache.of)
	}
	languageCache.of[p.ID] = languagesAt{sha, list}
	return list
}

// detectLanguages does what Gitaly does, with the same library, a port of GitHub's Linguist: only the
// programming and markup languages, without what is vendored, generated or documentation. The
// linguist-* attributes of .gitattributes have the last word.
func detectLanguages(ctx context.Context, repo gitx.Repo, sha string) ([]languageShare, error) {
	entries, err := repo.Tree(ctx, sha, "", true)
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e gitx.TreeEntry) bool { return e.Type != "blob" || e.Mode == "120000" || e.Size == 0 })
	attrs := map[string]map[string]string{}
	if slices.ContainsFunc(entries, func(e gitx.TreeEntry) bool { return e.Name == ".gitattributes" }) {
		paths := make([]string, len(entries))
		for i, e := range entries {
			paths[i] = e.Path
		}
		if attrs, err = repo.Attributes(ctx, sha, paths, "linguist-vendored", "linguist-generated", "linguist-documentation", "linguist-detectable", "linguist-language"); err != nil {
			return nil, err
		}
	}
	// A file whose name is enough to leave it out isn't read.
	excluded := func(path, name string, otherwise func() bool) bool {
		if v := attrs[path][name]; v != "" {
			return v == "set" || v == "true"
		}
		return otherwise()
	}
	entries = slices.DeleteFunc(entries, func(e gitx.TreeEntry) bool {
		return excluded(e.Path, "linguist-vendored", func() bool { return enry.IsVendor(e.Path) }) ||
			excluded(e.Path, "linguist-documentation", func() bool { return enry.IsDocumentation(e.Path) }) ||
			excluded(e.Path, "linguist-generated", func() bool { return false }) || !mayCount(e.Path, attrs[e.Path])
	})
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	sizes, total := map[string]int64{}, int64(0)
	err = repo.Heads(ctx, ids, languageHead, func(i int, head []byte) {
		e, at := entries[i], attrs[entries[i].Path]
		if enry.IsBinary(head) || excluded(e.Path, "linguist-generated", func() bool { return enry.IsGenerated(e.Path, head) }) {
			return
		}
		name := chosenLanguage(at)
		if name == "" {
			name = enry.GetLanguage(e.Path, head)
		}
		if group := enry.GetLanguageGroup(name); group != "" { // JSX counts as JavaScript
			name = group
		}
		if name != "" && counts(name, at) {
			sizes[name], total = sizes[name]+e.Size, total+e.Size
		}
	})
	if err != nil {
		return nil, err
	}
	var out []languageShare
	for name, n := range sizes {
		if pct := math.Round(float64(n)*10000/float64(total)) / 100; pct > 0 {
			out = append(out, languageShare{name, pct})
		}
	}
	slices.SortFunc(out, func(a, b languageShare) int {
		return cmp.Or(cmp.Compare(b.Share, a.Share), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

func chosenLanguage(at map[string]string) string {
	v := at["linguist-language"]
	if v == "" || v == "set" || v == "unset" {
		return ""
	}
	if name, ok := enry.GetLanguageByAlias(v); ok {
		return name
	}
	return v
}

func counts(name string, at map[string]string) bool {
	switch at["linguist-detectable"] {
	case "set", "true":
		return true
	case "unset", "false":
		return false
	}
	t := enry.GetLanguageType(name)
	return t == enry.Programming || t == enry.Markup
}

// mayCount says whether one of the languages which use this name of file is counted.
func mayCount(path string, at map[string]string) bool {
	if name := chosenLanguage(at); name != "" {
		return counts(name, at)
	}
	names := enry.GetLanguagesByFilename(path, nil, nil)
	if len(names) == 0 {
		names = enry.GetLanguagesByExtension(path, nil, nil)
	}
	return len(names) == 0 || slices.ContainsFunc(names, func(name string) bool { return counts(name, at) })
}
