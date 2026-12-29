package api

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	mdtext "github.com/yuin/goldmark/text"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

const (
	seoAbout  = "Git repositories, issues, merge requests and CI/CD."
	seoReadme = 256 << 10
	// The most addresses that a sitemap may have.
	sitemapMax = 50000
)

func (s *API) seoRoutes() {
	s.Add("GET", "/v1/seo", "System", "Page for the robots which don't run JavaScript, and for go get", "path string Address of the page", "", s.seo)
	s.Add("GET", "/sitemap.xml", "System", "The public pages of this instance, for the search engines", "", "", s.sitemap)
	s.Add("GET", "/robots.txt", "System", "What the robots may read", "", "", s.robots)
}

// robots leaves the pages open even when nothing may be indexed: a robot has to read "noindex".
//
//go:embed robots.txt
var robots string

// noindex tells whether the search engines are asked to leave the instance out.
func (s *API) noindex(l *instanceLook) bool {
	if l.Noindex != nil {
		return *l.Noindex
	}
	return s.Cfg.NoIndex
}

func (s *API) robots(c *C) error {
	l, err := s.look(c.R.Context())
	if err != nil {
		return err
	}
	text := robots
	if !s.noindex(l) {
		text += "\nSitemap: " + s.WebURL("sitemap.xml") + "\n"
	}
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err = c.W.Write([]byte(text))
	return err
}

func publicGroups() *core.Where {
	w := &core.Where{}
	w.Add("n.type = 'Group' AND n.visibility_level = 20")
	return w
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	Lastmod string `xml:"lastmod,omitempty"`
}

func (s *API) sitemap(c *C) error {
	l, err := s.look(c.R.Context())
	if err != nil {
		return err
	}
	if s.noindex(l) {
		return httpx.NotFound("")
	}
	w := &core.Where{}
	core.VisibleProjects(w, nil)
	// A fork repeats its project.
	w.Add("NOT EXISTS (SELECT 1 FROM fork_network_members fm WHERE fm.project_id = p.id AND fm.forked_from_project_id IS NOT NULL)")
	projects, err := s.Projects(c.R.Context(), w, fmt.Sprintf("ORDER BY p.last_activity_at DESC NULLS LAST, p.id LIMIT %d", sitemapMax-1000))
	if err != nil {
		return err
	}
	groups, err := s.Namespaces(c.R.Context(), publicGroups(), "ORDER BY n.id LIMIT 900")
	if err != nil {
		return err
	}
	list := []sitemapURL{{Loc: s.Cfg.ExternalURL + "/"}, {Loc: s.WebURL("explore")}, {Loc: s.WebURL("explore/groups")}}
	for _, g := range groups {
		list = append(list, sitemapURL{Loc: s.WebURL("%s", g.FullPath)})
	}
	for _, p := range projects {
		u := sitemapURL{Loc: s.WebURL("%s", p.FullPath)}
		if p.LastActivityAt != nil {
			u.Lastmod = p.LastActivityAt.UTC().Format(time.RFC3339)
		}
		list = append(list, u)
	}
	c.W.Header().Set("Content-Type", "application/xml; charset=utf-8")
	if _, err := c.W.Write([]byte(xml.Header)); err != nil {
		return err
	}
	return xml.NewEncoder(c.W).Encode(struct {
		XMLName xml.Name     `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
		URLs    []sitemapURL `xml:"url"`
	}{URLs: list})
}

// seoPage is what a robot reads: the same content as the page of the interface.
type seoPage struct {
	title, about, body, robots, image, meta string
}

func (s *API) seo(c *C) error {
	at, err := url.PathUnescape(c.P.Str("path"))
	if err != nil {
		at = "/"
	}
	at = path.Clean("/" + at)
	if !strings.Contains(at, "/-/") { // the address to clone
		at = strings.TrimSuffix(at, ".git")
	}
	p := &seoPage{title: "gitness", about: seoAbout, robots: "index, follow", image: s.Cfg.ExternalURL + "/og-image.png"}
	switch {
	case at == "/" || at == "/explore":
		if at == "/" {
			p.title = "gitness · Git repositories, issues, merge requests and CI/CD"
		} else {
			p.title, p.about = "Explore projects · gitness", "The public projects hosted on this gitness: source code, issues, merge requests and pipelines."
		}
		w := &core.Where{}
		core.VisibleProjects(w, nil)
		if p.body, err = s.seoProjects(c.R.Context(), w); err == nil {
			p.body = seoLink(s.WebURL("explore"), "Explore projects", "") + seoLink(s.WebURL("explore/groups"), "Explore groups", "") + p.body
		}
	case at == "/explore/groups":
		p.title, p.about = "Explore groups · gitness", "The public groups of this gitness."
		p.body, err = s.seoGroups(c.R.Context(), publicGroups())
	case strings.HasPrefix(at, "/-/"):
	default:
		err = s.seoNamed(c, p, strings.TrimPrefix(at, "/"))
	}
	if err != nil {
		return err
	}
	l, err := s.look(c.R.Context())
	if err != nil {
		return err
	}
	if s.noindex(l) {
		p.robots = "noindex, nofollow"
	}
	e := html.EscapeString
	link := s.Cfg.ExternalURL + (&url.URL{Path: at}).EscapedPath()
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.W.Header().Set("Content-Security-Policy", "default-src 'none'; img-src *; sandbox")
	_, err = fmt.Fprintf(c.W, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>%[1]s</title><meta name="description" content="%[2]s"><meta name="robots" content="%[5]s"><link rel="canonical" href="%[3]s">
<meta property="og:type" content="website"><meta property="og:site_name" content="gitness"><meta property="og:title" content="%[1]s"><meta property="og:description" content="%[2]s"><meta property="og:url" content="%[3]s"><meta property="og:image" content="%[4]s">
<meta name="twitter:card" content="summary_large_image"><meta name="twitter:title" content="%[1]s"><meta name="twitter:description" content="%[2]s"><meta name="twitter:image" content="%[4]s">
%[6]s
</head><body><h1>%[1]s</h1><p>%[2]s</p>%[7]s</body></html>
`, e(p.title), e(oneLine(p.about, 200)), e(link), e(p.image), p.robots, p.meta, p.body)
	return err
}

// seoNamed is the page of a project or of a group.
func (s *API) seoNamed(c *C, page *seoPage, at string) error {
	ctx := c.R.Context()
	name, _, inside := strings.Cut(at, "/-/")
	// go get asks for any path under a repository, without knowing where it ends.
	parts := strings.Split(name, "/")
	var p *core.Project
	var err error
	for n := len(parts); n >= 2; n-- {
		if p, err = s.ProjectByRef(ctx, strings.Join(parts[:n], "/")); err != nil {
			return err
		}
		if p != nil {
			break
		}
	}
	if len(parts) >= 2 {
		repo := strings.Join(parts[:2], "/")
		if p != nil && p.VisibilityLevel == core.Public {
			repo = p.FullPath
		}
		host := strings.TrimPrefix(strings.TrimPrefix(s.Cfg.ExternalURL, "https://"), "http://")
		page.meta = fmt.Sprintf(`<meta name="go-import" content="%s git %s">`, html.EscapeString(host+"/"+repo), html.EscapeString(s.WebURL("%s.git", repo)))
	}
	if p != nil && p.VisibilityLevel == core.Public && !p.PendingDelete && p.FullPath == name {
		s.seoProject(ctx, page, p, inside)
		return nil
	}
	w := publicGroups()
	w.Add("lower(r.path) = lower(?)", strings.TrimPrefix(name, "groups/"))
	list, err := s.Namespaces(ctx, w, "")
	if err != nil {
		return err
	}
	if len(list) == 0 || inside { // private, unknown, or a page which only repeats another one
		page.robots = "noindex, nofollow"
		return nil
	}
	g := list[0]
	page.title = g.FullName + " · gitness"
	page.about = "The projects of the group " + g.FullName + "."
	if d := strings.TrimSpace(core.Deref(g.Description)); d != "" {
		page.about = d
	}
	w = publicGroups()
	w.Add("n.parent_id = ?", g.ID)
	groups, err := s.seoGroups(ctx, w)
	if err != nil {
		return err
	}
	w = &core.Where{}
	core.VisibleProjects(w, nil)
	w.Add("? = ANY (n.traversal_ids)", g.ID)
	projects, err := s.seoProjects(ctx, w)
	page.body = groups + projects
	return err
}

func (s *API) seoProject(ctx context.Context, page *seoPage, p *core.Project, inside bool) {
	page.title = p.FullName + " · gitness"
	if a, ok := s.ProjectAvatar(p).(string); ok {
		page.image = a
	}
	about := strings.TrimSpace(core.Deref(p.Description))
	page.about = about
	if about == "" {
		page.about = "Source code, issues, merge requests and pipelines of " + p.FullName + "."
	}
	page.body = seoLink(s.WebURL("%s", p.FullPath), p.FullName, "")
	if inside { // the pages of the lists, of the files...: the project says enough
		page.robots = "noindex, follow"
		return
	}
	if visitor := (&Project{Project: p}); !visitor.Can(ReadCode) {
		return
	}
	readme, first := s.seoReadme(ctx, p)
	page.body += readme
	// A description which is only an address says nothing.
	if first != "" && (about == "" || !strings.Contains(about, " ") && strings.Contains(about, "://")) {
		page.about = first
	}
}

func seoLink(to, name, about string) string {
	if about != "" {
		about = ": " + html.EscapeString(oneLine(about, 200))
	}
	return `<p><a href="` + html.EscapeString(to) + `">` + html.EscapeString(name) + `</a>` + about + `</p>`
}

func (s *API) seoProjects(ctx context.Context, w *core.Where) (string, error) {
	list, err := s.Projects(ctx, w, "ORDER BY p.last_activity_at DESC NULLS LAST, p.id LIMIT 500")
	var b strings.Builder
	for _, p := range list {
		b.WriteString(seoLink(s.WebURL("%s", p.FullPath), p.FullName, core.Deref(p.Description)))
	}
	return b.String(), err
}

func (s *API) seoGroups(ctx context.Context, w *core.Where) (string, error) {
	list, err := s.Namespaces(ctx, w, "ORDER BY r.path LIMIT 500")
	var b strings.Builder
	for _, g := range list {
		b.WriteString(seoLink(s.WebURL("%s", g.FullPath), g.FullName, core.Deref(g.Description)))
	}
	return b.String(), err
}

var readmeName = regexp.MustCompile(`(?i)^readme(\.|$)`)

// seoReadme is the README of a project in HTML, and its first sentences. Without one, both are empty.
func (s *API) seoReadme(ctx context.Context, p *core.Project) (body, first string) {
	repo := s.Repo(p)
	branch := repo.DefaultBranch(ctx)
	tree, err := repo.Tree(ctx, branch, "", false)
	if err != nil {
		return "", "" // an empty repository
	}
	for _, f := range tree {
		if f.Type != "blob" || !readmeName.MatchString(f.Path) {
			continue
		}
		raw, err := repo.ReadFile(ctx, branch, f.Path, seoReadme)
		if err != nil {
			return "", ""
		}
		if ext := strings.ToLower(path.Ext(f.Path)); ext != ".md" && ext != ".markdown" {
			return "<pre>" + html.EscapeString(strings.ToValidUTF8(string(raw), "")) + "</pre>", ""
		}
		return readmeHTML(raw, s.WebURL("%s/-/blob/%s/", p.FullPath, branch), s.WebURL("%s/-/raw/%s/", p.FullPath, branch))
	}
	return "", ""
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// readmeHTML renders a Markdown file, without the HTML it contains. The links between the files of the
// repository go to their pages.
func readmeHTML(raw []byte, blob, files string) (body, first string) {
	raw = bytes.ToValidUTF8(raw, nil)
	doc := markdown.Parser().Parse(mdtext.NewReader(raw))
	to := func(base string, dest []byte) []byte {
		u, err := url.Parse(string(dest))
		if err != nil || u.IsAbs() || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") {
			return dest
		}
		return []byte(base + strings.TrimPrefix(path.Clean("/"+string(dest)), "/"))
	}
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			n.Destination = to(blob, n.Destination)
		case *ast.Image:
			n.Destination = to(files, n.Destination)
		case *ast.Paragraph:
			if t := paragraphText(n, raw); first == "" && len([]rune(t)) >= 40 {
				first = t
			}
		}
		return ast.WalkContinue, nil
	})
	var b bytes.Buffer
	if err := markdown.Renderer().Render(&b, raw, doc); err != nil {
		return "", first
	}
	return b.String(), first
}

// paragraphText is the text of a paragraph, without its images: the badges.
func paragraphText(n ast.Node, raw []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Image:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			b.Write(n.Value(raw))
			if n.SoftLineBreak() || n.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(n.Value)
		}
		return ast.WalkContinue, nil
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

func oneLine(s string, most int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > most {
		r = append(r[:most-1], '…')
	}
	return string(r)
}
