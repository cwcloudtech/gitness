package api

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

var wikiFormats = map[string]string{"md": "markdown", "markdown": "markdown", "rdoc": "rdoc", "asciidoc": "asciidoc", "adoc": "asciidoc", "org": "org"}

func (s *API) wikiPages(ctx context.Context, p *Project) ([]M, gitx.Repo, error) {
	repo := s.WikiRepo(p.Project)
	if !repo.Exists() || repo.IsEmpty(ctx) {
		return nil, repo, nil
	}
	tree, err := repo.Tree(ctx, repo.DefaultBranch(ctx), "", true)
	if err != nil {
		return nil, repo, err
	}
	out := []M{}
	for _, e := range tree {
		ext := strings.TrimPrefix(extOf(e.Path), ".")
		if e.Type != "blob" || wikiFormats[ext] == "" || strings.HasPrefix(e.Path, "uploads/") {
			continue
		}
		slug := strings.TrimSuffix(e.Path, "."+ext)
		out = append(out, M{"slug": slug, "title": strings.ReplaceAll(lastPart(slug), "-", " "), "format": wikiFormats[ext], "wiki_page_meta_id": nil, "path": e.Path})
	}
	return out, repo, nil
}

// WikiRoutes adds the wiki of the projects.
func (s *API) WikiRoutes() {
	const base = "/projects/:id/wikis"
	may := func(p *Project) error {
		if !p.feature(p.WikiAccess, core.Guest) {
			return httpx.NotFound("Wiki")
		}
		return nil
	}
	page := func(c *C, p *Project, slug string) (M, gitx.Repo, error) {
		ctx := c.R.Context()
		list, repo, err := s.wikiPages(ctx, p)
		if err != nil {
			return nil, repo, err
		}
		for _, m := range list {
			if m["slug"] == slug {
				b, err := repo.ReadFile(ctx, first(c.P.Str("version"), repo.DefaultBranch(ctx)), m["path"].(string), 10<<20)
				if err != nil {
					return nil, repo, gitErr(err, "Wiki Page")
				}
				m["content"], m["encoding"] = string(b), "UTF-8"
				return m, repo, nil
			}
		}
		return nil, repo, httpx.NotFound("Wiki Page")
	}
	view := func(m M) M { delete(m, "path"); return m }
	write := func(c *C, p *Project, repo gitx.Repo, message string, actions ...gitx.Action) error {
		ctx := c.R.Context()
		if !repo.Exists() {
			var err error
			if repo, err = gitx.Init(ctx, repo.Dir, "main"); err != nil {
				return err
			}
		}
		branch := repo.DefaultBranch(ctx)
		old := repo.Ref(ctx, "refs/heads/"+branch)
		by := signature(p.User)
		sha, err := repo.CommitActions(ctx, old, message, by, by, actions)
		if err != nil {
			return gitErr(err, "Wiki Page")
		}
		if err := repo.UpdateRef(ctx, "refs/heads/"+branch, sha, old); err != nil {
			return err
		}
		a := actions[0]
		slug := strings.TrimSuffix(a.FilePath, extOf(a.FilePath))
		s.Hook(ctx, p.Project, "wiki_page_events", M{"object_kind": "wiki_page", "user": s.HookUser(p.User), "project": s.HookProject(ctx, p.Project), "wiki": M{"web_url": s.WebURL("%s/-/wikis/home", p.FullPath), "default_branch": branch, "path_with_namespace": p.FullPath + ".wiki"},
			"object_attributes": M{"slug": slug, "title": lastPart(slug), "format": "markdown", "message": message, "action": a.Action, "content": a.Content, "url": s.WebURL("%s/-/wikis/%s", p.FullPath, slug), "version_id": sha}})
		return nil
	}
	slugOf := func(c *C) string {
		v, err := url.PathUnescape(c.Param("slug"))
		if err != nil {
			return c.Param("slug")
		}
		return v
	}
	pathFor := func(title, format string) string {
		ext := map[string]string{"rdoc": "rdoc", "asciidoc": "asciidoc", "org": "org"}[format]
		if ext == "" {
			ext = "md"
		}
		return strings.ReplaceAll(strings.TrimSpace(title), " ", "-") + "." + ext
	}
	s.Add("GET", base, "Wikis", "List the pages of the wiki", "with_content boolean With their content", "WikiPage[]", s.project(ReadProject, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		list, repo, err := s.wikiPages(c.R.Context(), p)
		if err != nil {
			return err
		}
		for _, m := range list {
			if c.P.Bool("with_content", false) {
				b, err := repo.ReadFile(c.R.Context(), repo.DefaultBranch(c.R.Context()), m["path"].(string), 10<<20)
				if err != nil {
					return err
				}
				m["content"], m["encoding"] = string(b), "UTF-8"
			}
			view(m)
		}
		if list == nil {
			list = []M{}
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/:slug/versions", "Wikis", "The history of a page", "", "object[]", s.project(ReadProject, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		m, repo, err := page(c, p, slugOf(c))
		if err != nil {
			return err
		}
		pg := c.Page()
		list, err := repo.Log(c.R.Context(), repo.DefaultBranch(c.R.Context()), gitx.LogOptions{Path: m["path"].(string), Skip: pg.Offset(), Limit: pg.PerPage})
		if err != nil {
			return gitErr(err, "Wiki Page")
		}
		return c.OK(views(list, func(x gitx.Commit) M {
			return M{"id": x.ID, "short_id": x.ID[:8], "message": strings.TrimSpace(x.Message), "author_name": x.AuthorName, "author_email": x.AuthorEmail, "created_at": httpx.Time(&x.AuthoredDate)}
		}))
	}))
	s.Add("GET", base+"/:slug", "Wikis", "A page of the wiki", "version string Commit", "WikiPage", s.project(ReadProject, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		m, _, err := page(c, p, slugOf(c))
		if err != nil {
			return err
		}
		return c.OK(view(m))
	}))
	s.Add("POST", base, "Wikis", "Create a page", "title* string Title, with / for the directories\ncontent* string Content\nformat markdown|rdoc|asciidoc|org Format", "WikiPage", s.project(Develop, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		title, err := need(c, "title")
		if err != nil {
			return err
		}
		file := pathFor(title, c.P.Str("format"))
		slug := strings.TrimSuffix(file, extOf(file))
		_, repo, err := page(c, p, slug)
		if err == nil {
			return httpx.Invalid("Duplicate page: A page with that title already exists")
		}
		var missing *httpx.Error
		if !errors.As(err, &missing) {
			return err
		}
		if err := write(c, p, repo, first(c.P.Str("message"), "Create "+title), gitx.Action{Action: "create", FilePath: file, Content: c.P.Str("content"), HasContent: true}); err != nil {
			return err
		}
		m, _, err := page(c, p, slug)
		if err != nil {
			return err
		}
		return c.Created(view(m))
	}))
	s.Add("PUT", base+"/:slug", "Wikis", "Change a page", "title string New title\ncontent string Content\nformat markdown|rdoc|asciidoc|org Format", "WikiPage", s.project(Develop, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		m, repo, err := page(c, p, slugOf(c))
		if err != nil {
			return err
		}
		old, slug := m["path"].(string), slugOf(c)
		a := gitx.Action{Action: "update", FilePath: old, Content: m["content"].(string), HasContent: true}
		if c.P.Has("content") {
			a.Content = c.P.Str("content")
		}
		if t := c.P.Str("title"); t != "" {
			if file := pathFor(t, c.P.Str("format")); file != old {
				a.Action, a.FilePath, a.PreviousPath = "move", file, old
				slug = strings.TrimSuffix(file, extOf(file))
			}
		}
		if err := write(c, p, repo, first(c.P.Str("message"), "Update "+m["title"].(string)), a); err != nil {
			return err
		}
		if m, _, err = page(c, p, slug); err != nil {
			return err
		}
		return c.OK(view(m))
	}))
	s.Add("DELETE", base+"/:slug", "Wikis", "Delete a page", "", "", s.project(Develop, func(c *C, p *Project) error {
		if err := may(p); err != nil {
			return err
		}
		m, repo, err := page(c, p, slugOf(c))
		if err != nil {
			return err
		}
		if err := write(c, p, repo, "Delete "+m["title"].(string), gitx.Action{Action: "delete", FilePath: m["path"].(string)}); err != nil {
			return err
		}
		return c.NoContent()
	}))
}
