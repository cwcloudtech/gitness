package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

type release struct {
	ID          int64
	Tag         string
	Name        *string
	Description *string
	SHA         *string `db:"sha"`
	AuthorID    *int64
	CreatedAt   *time.Time
	ReleasedAt  *time.Time
}

type releaseLink struct {
	ID        int64
	ReleaseID int64
	LinkName  string
	LinkURL   string `db:"link_url"`
	Filepath  *string
	LinkType  int
}

var linkTypes = map[int]string{0: "other", 1: "runbook", 2: "package", 3: "image"}

func (s *API) releaseLinkView(p *core.Project, tag string, l releaseLink) M {
	direct := l.LinkURL
	if f := core.Deref(l.Filepath); f != "" {
		direct = s.WebURL("%s/-/releases/%s/downloads%s", p.FullPath, url.PathEscape(tag), f)
	}
	return M{"id": l.ID, "name": l.LinkName, "url": l.LinkURL, "direct_asset_url": direct, "link_type": linkTypes[l.LinkType]}
}

func (s *API) releases(ctx context.Context, p *Project, cond string, args ...any) ([]release, error) {
	return core.Rows[release](ctx, s.Pool, `SELECT id, tag, name, description, sha, author_id, created_at, released_at FROM releases WHERE project_id = $1 `+cond, append([]any{p.ID}, args...)...)
}

func (s *API) releaseViews(ctx context.Context, p *Project, list []release) ([]M, error) {
	ids := views(list, func(r release) int64 { return r.ID })
	users, err := s.UsersByID(ctx, views(list, func(r release) int64 { return core.Deref(r.AuthorID) }))
	if err != nil {
		return nil, err
	}
	links, err := core.Rows[releaseLink](ctx, s.Pool, `SELECT id, release_id, name link_name, url link_url, filepath, link_type FROM release_links WHERE release_id = ANY($1) ORDER BY id DESC`, ids)
	if err != nil {
		return nil, err
	}
	type mile struct {
		ReleaseID, MilestoneID int64
	}
	miles, err := core.Rows[mile](ctx, s.Pool, `SELECT release_id, milestone_id FROM milestone_releases WHERE release_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	w := &core.Where{}
	w.Add("m.id = ANY(?)", views(miles, func(m mile) int64 { return m.MilestoneID }))
	stones, err := s.milestones(ctx, w, "")
	if err != nil {
		return nil, err
	}
	repo := s.Repo(p.Project)
	return views(list, func(r release) M {
		page := s.WebURL("%s/-/releases/%s", p.FullPath, url.PathEscape(r.Tag))
		assets, sources, ms := []M{}, []M{}, []M{}
		for _, l := range links {
			if l.ReleaseID == r.ID {
				assets = append(assets, s.releaseLinkView(p.Project, r.Tag, l))
			}
		}
		if p.Can(ReadCode) {
			for _, f := range []string{"zip", "tar.gz", "tar.bz2", "tar"} {
				if f == "tar.bz2" {
					continue
				}
				sources = append(sources, M{"format": f, "url": s.WebURL("%s/-/archive/%s/%s-%s.%s", p.FullPath, r.Tag, p.Path, strings.ReplaceAll(r.Tag, "/", "-"), f)})
			}
		}
		for _, m := range miles {
			for _, x := range stones {
				if m.ReleaseID == r.ID && x.ID == m.MilestoneID {
					ms = append(ms, s.milestoneView(x))
				}
			}
		}
		name := core.Deref(r.Name)
		if name == "" {
			name = r.Tag
		}
		m := M{"name": name, "tag_name": r.Tag, "description": r.Description, "created_at": httpx.Time(r.CreatedAt), "released_at": httpx.Time(r.ReleasedAt), "upcoming_release": r.ReleasedAt != nil && r.ReleasedAt.After(time.Now()), "author": s.person(users, r.AuthorID),
			"assets": M{"count": len(assets) + len(sources), "sources": sources, "links": assets}, "evidences": []any{}, "_links": M{"self": page, "edit_url": page + "/edit"}}
		if len(ms) > 0 {
			m["milestones"] = ms
		}
		if p.Can(ReadCode) {
			if x, err := repo.CommitByRev(ctx, first(core.Deref(r.SHA), "refs/tags/"+r.Tag)); err == nil {
				m["commit"] = s.commitView(p.Project, x, false)
				m["commit_path"] = "/" + p.FullPath + "/-/commit/" + x.ID
			}
			m["tag_path"] = "/" + p.FullPath + "/-/tags/" + r.Tag
		}
		return m
	}), nil
}

func (s *API) releaseHook(ctx context.Context, p *Project, r release, action string) {
	v, err := s.releaseViews(ctx, p, []release{r})
	if err != nil {
		s.Warn("release webhook", err)
		return
	}
	assets := v[0]["assets"].(M)
	links := []M{}
	for _, l := range assets["links"].([]M) {
		links = append(links, M{"id": l["id"], "link_type": l["link_type"], "name": l["name"], "url": l["url"]})
	}
	var commit any
	if x, err := s.Repo(p.Project).CommitByRev(ctx, core.Deref(r.SHA)); err == nil {
		commit = s.HookCommit(p.Project, x)
	}
	s.Hook(ctx, p.Project, "releases_events", M{"object_kind": "release", "id": r.ID, "created_at": hookTime(r.CreatedAt), "description": r.Description, "name": v[0]["name"], "released_at": hookTime(r.ReleasedAt), "tag": r.Tag, "project": s.HookProject(ctx, p.Project),
		"url": s.WebURL("%s/-/releases/%s", p.FullPath, url.PathEscape(r.Tag)), "action": action, "assets": M{"count": assets["count"], "links": links, "sources": assets["sources"]}, "commit": commit})
}

// newRelease creates a release, and its tag when it's missing.
type newRelease struct {
	Tag, Ref, TagMessage, Name, Description string
	ReleasedAt                              *time.Time
	Milestones                              []string
	Links                                   []httpx.Params
}

func (s *API) CreateRelease(c *C, p *Project, n newRelease) (*release, error) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	sha := repo.Ref(ctx, "refs/tags/"+n.Tag)
	if sha == "" {
		if n.Ref == "" {
			return nil, httpx.Unprocessable("Ref is not specified")
		}
		if err := s.createTag(c, p, n.Tag, n.Ref, n.TagMessage); err != nil {
			return nil, err
		}
	}
	x, err := repo.CommitByRev(ctx, "refs/tags/"+n.Tag)
	if err != nil {
		return nil, gitErr(err, "Tag")
	}
	at := core.Now()
	if n.ReleasedAt != nil {
		at = *n.ReleasedAt
	}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO releases (tag, name, description, project_id, author_id, sha, released_at, created_at, updated_at) VALUES ($1, $2, nullif($3, ''), $4, $5, $6, $7, now(), now()) RETURNING id`, n.Tag, first(n.Name, n.Tag), n.Description, p.ID, p.User.ID, x.ID, at).Scan(&id); err != nil {
			return err
		}
		for _, l := range n.Links {
			if err := addReleaseLink(ctx, tx, p.ID, id, l); err != nil {
				return err
			}
		}
		return s.releaseMilestones(ctx, tx, p, id, n.Milestones)
	})
	if db.UniqueViolation(err) {
		return nil, httpx.Conflict("Release already exists")
	}
	if err != nil {
		return nil, err
	}
	list, err := s.releases(ctx, p, "AND tag = $2", n.Tag)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	s.Later(ctx, "release", core.Task{Project: p.ID, Action: "create"}.With(list[0]))
	s.Notify(":package: release created, project = " + p.FullPath + ", tag = " + n.Tag)
	return &list[0], nil
}

func (s *API) releaseMilestones(ctx context.Context, q db.Q, p *Project, id int64, names []string) error {
	for _, n := range names {
		tag, err := q.Exec(ctx, `INSERT INTO milestone_releases (release_id, milestone_id, project_id) SELECT $1, id, $2::bigint FROM milestones WHERE title = $3 AND (project_id = $2 OR group_id = ANY($4))`, id, p.ID, n, p.TraversalIDs)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.Invalid("Milestone(s) not found: " + n)
		}
	}
	return nil
}

func addReleaseLink(ctx context.Context, q db.Q, projectID, id int64, l httpx.Params) error {
	u, err := url.Parse(l.Str("url"))
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ftp" {
		return httpx.Invalid(M{"url": []string{"is blocked: Only allowed schemes are http, https, ftp"}})
	}
	if l.Str("name") == "" {
		return httpx.Missing("name")
	}
	kind := 0
	for n, v := range linkTypes {
		if v == l.Str("link_type") {
			kind = n
		}
	}
	file := first(l.Str("direct_asset_path"), l.Str("filepath"))
	if file != "" && !strings.HasPrefix(file, "/") {
		return httpx.Invalid(M{"filepath": []string{"is invalid"}})
	}
	_, err = q.Exec(ctx, `INSERT INTO release_links (release_id, name, url, filepath, link_type, project_id, created_at, updated_at) VALUES ($1, $2, $3, nullif($4, ''), $5, $6, now(), now())`, id, l.Str("name"), l.Str("url"), file, kind, projectID)
	if db.UniqueViolation(err) {
		return httpx.Invalid(M{"name": []string{"has already been taken"}})
	}
	return err
}

// releaseFile goes to the file of a link. The tag permalink/latest is the latest release.
func (s *API) releaseFile(c *C, p *Project, tag, file string) error {
	of, args := `tag = $3`, []any{p.ID, "/" + strings.TrimPrefix(file, "/"), tag}
	if tag == "permalink/latest" {
		of, args = `released_at <= now() ORDER BY released_at DESC LIMIT 1`, args[:2]
	}
	to, err := core.Rows[struct{ URL string }](c.R.Context(), s.Pool, `SELECT url FROM release_links WHERE filepath = $2 AND release_id = (SELECT id FROM releases WHERE project_id = $1 AND `+of+`)`, args...)
	if err != nil {
		return err
	}
	if len(to) == 0 {
		return httpx.NotFound("")
	}
	http.Redirect(c.W, c.R, to[0].URL, http.StatusFound)
	return nil
}

// ReleaseRoutes adds the releases and their links.
func (s *API) ReleaseRoutes() {
	const base, one = "/projects/:id/releases", "/projects/:id/releases/:tag_name"
	find := func(c *C, p *Project) (*release, error) {
		list, err := s.releases(c.R.Context(), p, "AND tag = $2", c.Param("tag_name"))
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, httpx.NotFound("")
		}
		return &list[0], nil
	}
	show := func(c *C, p *Project, status int, r *release) error {
		v, err := s.releaseViews(c.R.Context(), p, []release{*r})
		if err != nil {
			return err
		}
		return c.JSON(status, v[0])
	}
	s.Add("GET", base, "Releases", "List the releases", "order_by released_at|created_at Order\nsort asc|desc Direction", "Release[]", s.project(ReadReleases, func(c *C, p *Project) error {
		order, dir := "released_at", "DESC"
		if c.P.Str("order_by") == "created_at" {
			order = "created_at"
		}
		if c.P.Str("sort") == "asc" {
			dir = "ASC"
		}
		list, err := s.releases(c.R.Context(), p, "ORDER BY "+order+" "+dir)
		if err != nil {
			return err
		}
		v, err := s.releaseViews(c.R.Context(), p, list)
		if err != nil {
			return err
		}
		return httpx.Slice(c, v)
	}))
	latest := func(c *C, p *Project) (*release, error) {
		list, err := s.releases(c.R.Context(), p, "AND released_at <= now() ORDER BY released_at DESC LIMIT 1")
		if err == nil && len(list) == 0 {
			err = httpx.NotFound("")
		}
		if err != nil {
			return nil, err
		}
		return &list[0], nil
	}
	s.Add("GET", base+"/permalink/latest", "Releases", "The latest release", "", "Release", s.project(ReadReleases, func(c *C, p *Project) error {
		r, err := latest(c, p)
		if err != nil {
			return err
		}
		return show(c, p, 200, r)
	}))
	s.Add("GET", one, "Releases", "A release", "", "Release", s.project(ReadReleases, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		return show(c, p, 200, r)
	}))
	const fields = "name string Name\ndescription string Markdown\nmilestones string[] Titles of the milestones\nreleased_at datetime Date"
	s.Add("POST", base, "Releases", "Create a release, with its tag when it doesn't exist", "tag_name* string Tag\nref string Branch or commit of a new tag\ntag_message string Message of a new annotated tag\n"+fields+"\nassets object Links: {links: [{name, url, direct_asset_path, link_type}]}", "Release", s.project(Develop, func(c *C, p *Project) error {
		tag, err := need(c, "tag_name")
		if err != nil {
			return err
		}
		r, err := s.CreateRelease(c, p, newRelease{Tag: tag, Ref: c.P.Str("ref"), TagMessage: c.P.Str("tag_message"), Name: c.P.Str("name"), Description: c.P.Str("description"), ReleasedAt: httpx.ParseTime(c.P.Str("released_at")), Milestones: c.P.List("milestones"), Links: c.P.Map("assets").Maps("links")})
		if err != nil {
			return err
		}
		return show(c, p, 201, r)
	}))
	s.Add("PUT", one, "Releases", "Change a release", fields, "Release", s.project(Develop, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		set := setter{table: "releases", key: "id", id: r.ID}
		set.str(c, "name", "name")
		if c.P.Has("description") {
			set.str(c, "description", "description")
			set.add("description_html", nil)
		}
		if t := httpx.ParseTime(c.P.Str("released_at")); t != nil {
			set.add("released_at", *t)
		}
		set.add("updated_at", core.Now())
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if err := set.run(ctx, tx); err != nil || !c.P.Has("milestones") {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM milestone_releases WHERE release_id = $1`, r.ID); err != nil {
				return err
			}
			return s.releaseMilestones(ctx, tx, p, r.ID, c.P.List("milestones"))
		}); err != nil {
			return err
		}
		if r, err = find(c, p); err != nil {
			return err
		}
		s.Later(c.R.Context(), "release", core.Task{Project: p.ID, Action: "update"}.With(*r))
		return show(c, p, 200, r)
	}))
	s.Add("DELETE", one, "Releases", "Delete a release. Its tag stays", "", "Release", s.project(Develop, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		v, err := s.releaseViews(c.R.Context(), p, []release{*r})
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM releases WHERE id = $1`, r.ID); err != nil {
			return err
		}
		s.Later(c.R.Context(), "release", core.Task{Project: p.ID, Action: "delete"}.With(*r))
		return c.OK(v[0])
	}))
	links := func(c *C, p *Project, r *release, id int64) ([]releaseLink, error) {
		return core.Rows[releaseLink](c.R.Context(), s.Pool, `SELECT id, release_id, name link_name, url link_url, filepath, link_type FROM release_links WHERE release_id = $1 AND ($2 = 0 OR id = $2) ORDER BY id DESC`, r.ID, id)
	}
	withLink := func(level Ability, h func(c *C, p *Project, r *release, l releaseLink) error) httpx.Handler {
		return s.project(level, func(c *C, p *Project) error {
			r, err := find(c, p)
			if err != nil {
				return err
			}
			id, err := c.ID("link_id")
			if err != nil {
				return err
			}
			l, err := links(c, p, r, id)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return httpx.NotFound("")
			}
			return h(c, p, r, l[0])
		})
	}
	const linkFields = "direct_asset_path string Path of a permanent address\nlink_type other|runbook|image|package Type"
	s.Add("GET", one+"/assets/links", "Releases", "The links of a release", "", "ReleaseLink[]", s.project(ReadReleases, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		l, err := links(c, p, r, 0)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(l, func(l releaseLink) M { return s.releaseLinkView(p.Project, r.Tag, l) }))
	}))
	s.Add("GET", one+"/assets/links/:link_id", "Releases", "A link of a release", "", "ReleaseLink", withLink(ReadReleases, func(c *C, p *Project, r *release, l releaseLink) error {
		return c.OK(s.releaseLinkView(p.Project, r.Tag, l))
	}))
	s.Add("POST", one+"/assets/links", "Releases", "Add a link to a release", "name* string Name\nurl* string Address\n"+linkFields, "ReleaseLink", s.project(Develop, func(c *C, p *Project) error {
		r, err := find(c, p)
		if err != nil {
			return err
		}
		if err := addReleaseLink(c.R.Context(), s.Pool, p.ID, r.ID, c.P); err != nil {
			return err
		}
		l, err := links(c, p, r, 0)
		if err != nil || len(l) == 0 {
			return err
		}
		return c.Created(s.releaseLinkView(p.Project, r.Tag, l[0]))
	}))
	s.Add("PUT", one+"/assets/links/:link_id", "Releases", "Change a link", "name string Name\nurl string Address\n"+linkFields, "ReleaseLink", withLink(Develop, func(c *C, p *Project, r *release, l releaseLink) error {
		n := httpx.Params{"name": first(c.P.Str("name"), l.LinkName), "url": first(c.P.Str("url"), l.LinkURL), "filepath": first(c.P.Str("direct_asset_path"), c.P.Str("filepath"), core.Deref(l.Filepath)), "link_type": first(c.P.Str("link_type"), linkTypes[l.LinkType])}
		ctx := c.R.Context()
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM release_links WHERE id = $1`, l.ID); err != nil {
				return err
			}
			if err := addReleaseLink(ctx, tx, p.ID, r.ID, n); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE release_links SET id = $2 WHERE release_id = $1 AND url = $3 AND name = $4`, r.ID, l.ID, n["url"], n["name"])
			return err
		}); err != nil {
			return err
		}
		now, err := links(c, p, r, l.ID)
		if err != nil || len(now) == 0 {
			return err
		}
		return c.OK(s.releaseLinkView(p.Project, r.Tag, now[0]))
	}))
	s.Add("DELETE", one+"/assets/links/:link_id", "Releases", "Delete a link", "", "ReleaseLink", withLink(Develop, func(c *C, p *Project, r *release, l releaseLink) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM release_links WHERE id = $1`, l.ID); err != nil {
			return err
		}
		return c.OK(s.releaseLinkView(p.Project, r.Tag, l))
	}))
	s.Add("GET", one+"/downloads/:filepath", "Releases", "Go to the file of a link, by its permanent path", "", "", s.project(ReadReleases, func(c *C, p *Project) error {
		return s.releaseFile(c, p, c.Param("tag_name"), c.Param("filepath"))
	}))
	s.Add("GET", base[:len(base)-len("/releases")]+"/repository/changelog", "Releases", "The changelog of a version, from the Changelog: trailers of the commits", "version* string Version\nfrom string First commit, excluded\nto string Last commit\ntrailer string Trailer (default: Changelog)", "object", s.project(ReadCode, func(c *C, p *Project) error {
		version, err := need(c, "version")
		if err != nil {
			return err
		}
		repo := s.Repo(p.Project)
		rng := first(c.P.Str("to"), repo.DefaultBranch(c.R.Context()))
		if f := c.P.Str("from"); f != "" {
			rng = f + ".." + rng
		}
		list, err := repo.Log(c.R.Context(), rng, gitx.LogOptions{Limit: 5000})
		if err != nil {
			return gitErr(err, "Commit")
		}
		trailer, groups, order := first(c.P.Str("trailer"), "Changelog")+":", map[string][]string{}, []string{}
		for _, x := range list {
			for _, line := range strings.Split(x.Message, "\n") {
				if v, ok := strings.CutPrefix(line, trailer); ok {
					v = strings.TrimSpace(v)
					if groups[v] == nil {
						order = append(order, v)
					}
					groups[v] = append(groups[v], "- ["+x.Title()+"]("+s.WebURL("%s/-/commit/%s", p.FullPath, x.ID)+")")
				}
			}
		}
		text := "## " + version + " (" + time.Now().Format("2006-01-02") + ")\n\n"
		if len(order) == 0 {
			text += "No changes.\n"
		}
		for _, k := range order {
			text += "### " + k + "\n\n" + strings.Join(groups[k], "\n") + "\n\n"
		}
		return c.OK(M{"notes": text})
	}))
}
