package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

func (s *API) groupView(g *core.Namespace) M {
	creation := map[int]string{0: "noone", 1: "maintainer", 2: "developer", 3: "administrator", 4: "owner"}[core.Deref(g.ProjectCreationLevel)]
	if g.ProjectCreationLevel == nil {
		creation = "developer"
	}
	sub := "maintainer"
	if g.SubgroupCreationLevel != nil && *g.SubgroupCreationLevel == 0 {
		sub = "owner"
	}
	return M{"id": g.ID, "web_url": s.WebURL("groups/%s", g.FullPath), "name": g.Name, "path": g.Path, "description": core.Deref(g.Description), "visibility": core.VisibilityName(g.VisibilityLevel), "share_with_group_lock": g.ShareWithGroupLock,
		"require_two_factor_authentication": g.RequireTwoFactorAuthentication, "two_factor_grace_period": g.TwoFactorGracePeriod, "project_creation_level": creation, "auto_devops_enabled": g.AutoDevopsEnabled, "subgroup_creation_level": sub, "emails_disabled": false, "emails_enabled": true,
		"mentions_disabled": nil, "lfs_enabled": g.LfsEnabled == nil || *g.LfsEnabled, "avatar_url": s.Picture("group", g.ID, g.Avatar, g.UpdatedAt), "request_access_enabled": g.RequestAccessEnabled, "full_name": g.FullName, "full_path": g.FullPath, "created_at": httpx.Time(g.CreatedAt),
		"parent_id": g.ParentID, "organization_id": g.OrganizationID, "shared_runners_setting": map[bool]string{true: "enabled", false: "disabled_and_unoverridable"}[g.SharedRunnersEnabled]}
}

func (s *API) listGroups(c *C, w *core.Where) error {
	ctx, u := c.R.Context(), core.AuthOf(c).User
	w.Add("n.type = 'Group'")
	visibleGroups(w, u)
	if v := c.P.Str("search"); v != "" {
		w.Add("n.name ILIKE ? OR r.path ILIKE ?", core.Like(v), core.Like(v))
	}
	if c.P.Bool("top_level_only", false) {
		w.Add("n.parent_id IS NULL")
	}
	if v := c.P.Ints("skip_groups"); len(v) > 0 {
		w.Add("NOT n.id = ANY(?)", v)
	}
	if v := c.P.Str("visibility"); v != "" {
		w.Add("n.visibility_level = ?", core.VisibilityLevel(v, 0))
	}
	if u != nil {
		if c.P.Bool("owned", false) {
			w.Add("gitness_group_level(?, n.id) >= 50", u.ID)
		}
		if n := c.P.Int("min_access_level", 0); n > 0 && !u.Admin {
			w.Add("gitness_group_level(?, n.id) >= ?", u.ID, n)
		}
	}
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM namespaces n JOIN routes r ON r.source_id = n.id AND r.source_type = 'Namespace' WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	order := map[string]string{"path": "lower(r.path)", "id": "n.id"}[c.P.Str("order_by")]
	if order == "" {
		order = "lower(n.name)"
	}
	dir := "ASC"
	if c.P.Str("sort") == "desc" {
		dir = "DESC"
	}
	pg := c.Page()
	list, err := s.Namespaces(ctx, w, fmt.Sprintf("ORDER BY %s %s, n.id LIMIT %d OFFSET %d", order, dir, pg.PerPage, pg.Offset()))
	if err != nil {
		return err
	}
	return c.Paginated(pg, total, views(list, func(g core.Namespace) M { return s.groupView(&g) }))
}

const groupListParams = "search string Name or path\nowned boolean Only the ones I own\nmin_access_level integer Lowest role\ntop_level_only boolean Without the sub-groups\nvisibility public|internal|private Visibility\norder_by name|path|id Order\nsort asc|desc Direction"

// GroupRoutes adds the groups, the namespaces and the members.
func (s *API) GroupRoutes() {
	s.Add("GET", "/groups", "Groups", "List the visible groups", groupListParams, "Group[]", func(c *C) error { return s.listGroups(c, &core.Where{}) })
	s.Add("POST", "/groups", "Groups", "Create a group", "name* string Name\npath* string Path\ndescription string Description\nvisibility public|internal|private Visibility\nparent_id integer Parent group\navatar binary Picture, 200 KiB at most", "Group", s.signedIn(func(c *C, u *core.User) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		g := core.NewGroup{Name: name, Path: c.P.Str("path"), Description: c.P.Str("description"), Visibility: core.VisibilityLevel(c.P.Str("visibility"), core.Private)}
		if ref := c.P.Str("parent_id"); ref != "" && ref != "0" {
			parent, err := s.loadGroup(c, ref)
			if err != nil {
				return err
			}
			if parent.Level < core.Maintainer {
				return httpx.Forbidden("")
			}
			g.Parent = parent.Namespace
		} else if !u.OwnsGroups() {
			return httpx.Forbidden("you can't create a group")
		}
		picture, err := avatarOf(c)
		if err != nil {
			return err
		}
		n, err := s.CreateGroup(c.R.Context(), u, g)
		if err != nil {
			if err == core.ErrTaken {
				return httpx.Invalid("Failed to save group {:path=>[\"has already been taken\"]}")
			}
			return asHTTP(err)
		}
		s.Notify(fmt.Sprintf(":busts_in_silhouette: group created, id = %d, user = %s", n.ID, u.Username))
		if picture.content != nil {
			if err := s.saveAvatar(c.R.Context(), "group", n.ID, picture); err != nil {
				return err
			}
			if n, err = s.NamespaceByRef(c.R.Context(), fmt.Sprint(n.ID)); err != nil {
				return err
			}
		}
		return c.Created(s.groupView(n))
	}))
	s.Add("GET", "/groups/:id", "Groups", "A group, by id or by path", "with_projects boolean With its projects (default: true)", "Group", s.group(0, func(c *C, g *Group) error {
		m := s.groupView(g.Namespace)
		shared, err := s.sharedWith(c.R.Context(), "group_group_links", "shared_group_id", "shared_with_group_id", g.ID)
		if err != nil {
			return err
		}
		m["shared_with_groups"], m["prevent_sharing_groups_outside_hierarchy"] = shared, false
		if c.P.Bool("with_projects", true) {
			w := &core.Where{}
			w.Add("p.namespace_id = ?", g.ID)
			core.VisibleProjects(w, g.User)
			list, err := s.Projects(c.R.Context(), w, "ORDER BY p.id DESC LIMIT 100")
			if err != nil {
				return err
			}
			m["projects"], m["shared_projects"] = views(list, func(p core.Project) M { return s.simpleProject(c.R.Context(), &p) }), []any{}
		}
		if g.Level >= core.Owner {
			m["runners_token"] = s.runnersToken(c.R.Context(), "namespaces", g.ID)
		}
		if m["packages_enabled"], err = s.artifactsOn(c.R.Context()); err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("PUT", "/groups/:id", "Groups", "Change a group", "name string Name\npath string Path\ndescription string Description\nvisibility public|internal|private Visibility\nrequest_access_enabled boolean Access requests\nauto_devops_enabled boolean Auto DevOps\nproject_creation_level noone|owner|maintainer|developer Who creates projects\nrequire_two_factor_authentication boolean The members need a second factor\ntwo_factor_grace_period integer Hours left to add it\navatar binary Picture, 200 KiB at most: an empty one removes it", "Group", s.group(core.Owner, func(c *C, g *Group) error {
		ctx := c.R.Context()
		name, path := g.Name, g.Path
		if v := strings.TrimSpace(c.P.Str("name")); v != "" {
			name = v
		}
		if v := c.P.Str("path"); v != "" {
			path = v
		}
		if !core.ValidPath(path, g.ParentID == nil) {
			return httpx.Invalid(M{"path": []string{"is invalid"}})
		}
		picture, err := avatarOf(c)
		if err != nil {
			return err
		}
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			if name != g.Name || path != g.Path {
				if err := s.RenameNamespace(ctx, tx, g.FullPath, strings.TrimSuffix(g.FullPath, g.Path)+path, g.FullName, strings.TrimSuffix(g.FullName, g.Name)+name); err != nil {
					return err
				}
			}
			set := setter{table: "namespaces", key: "id", id: g.ID}
			set.add("name", name)
			set.add("path", path)
			set.add("visibility_level", core.VisibilityLevel(c.P.Str("visibility"), g.VisibilityLevel))
			set.bool(c, "request_access_enabled", "request_access_enabled")
			set.bool(c, "auto_devops_enabled", "auto_devops_enabled")
			set.bool(c, "lfs_enabled", "lfs_enabled")
			set.bool(c, "require_two_factor_authentication", "require_two_factor_authentication")
			if hours := c.P.Int("two_factor_grace_period", -1); hours >= 0 && hours <= 24*365 {
				set.add("two_factor_grace_period", hours)
			}
			if v, ok := map[string]int{"noone": 0, "maintainer": 1, "developer": 2, "administrator": 3, "owner": 4}[c.P.Str("project_creation_level")]; ok {
				set.add("project_creation_level", v)
			}
			set.add("updated_at", core.Now())
			if err := set.run(ctx, tx); err != nil {
				return err
			}
			d := setter{table: "namespace_details", key: "namespace_id", id: g.ID}
			d.str(c, "description", "description")
			return d.run(ctx, tx)
		})
		if err != nil {
			return asHTTP(err)
		}
		if err := s.saveAvatar(ctx, "group", g.ID, picture); err != nil {
			return err
		}
		n, err := s.loadGroup(c, fmt.Sprint(g.ID))
		if err != nil {
			return err
		}
		return c.OK(s.groupView(n.Namespace))
	}))
	s.Add("GET", "/groups/:id/avatar", "Groups", "Download the picture of a group", "", "File", s.group(0, func(c *C, g *Group) error {
		return s.sendAvatar(c, "group", g.ID, g.Avatar)
	}))
	s.Add("DELETE", "/groups/:id", "Groups", "Delete a group with its sub-groups and its projects, in the background", "", "Message", s.group(core.Owner, func(c *C, g *Group) error {
		ctx := c.R.Context()
		if _, err := s.Pool.Exec(ctx, `UPDATE projects SET pending_delete = true WHERE namespace_id IN (SELECT id FROM namespaces WHERE traversal_ids @> $1)`, []int64{g.ID}); err != nil {
			return err
		}
		s.LaterDelete(ctx, "group_delete", core.Task{ID: g.ID})
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
	s.Add("GET", "/groups/:id/projects", "Groups", "The projects of a group", "include_subgroups boolean With the ones of the sub-groups\n"+listParams, "Project[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		if c.P.Bool("include_subgroups", false) {
			w.Add("n.traversal_ids @> ?", []int64{g.ID})
		} else {
			w.Add("p.namespace_id = ?", g.ID)
		}
		return s.listProjects(c, w)
	}))
	s.Add("GET", "/groups/:id/subgroups", "Groups", "The direct sub-groups", groupListParams, "Group[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		w.Add("n.parent_id = ?", g.ID)
		return s.listGroups(c, w)
	}))
	s.Add("GET", "/groups/:id/descendant_groups", "Groups", "All the sub-groups", groupListParams, "Group[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		w.Add("n.traversal_ids @> ? AND n.id <> ?", []int64{g.ID}, g.ID)
		return s.listGroups(c, w)
	}))
	s.Add("GET", "/namespaces", "Groups", "The namespaces where I may work", "search string Name or path", "Namespace[]", s.signedIn(func(c *C, u *core.User) error {
		w := &core.Where{}
		w.Add("(n.type = 'User' AND n.owner_id = ?) OR (n.type = 'Group' AND (? OR gitness_group_level(?, n.id) >= 30))", u.ID, u.Admin, u.ID)
		if v := c.P.Str("search"); v != "" {
			w.Add("n.name ILIKE ? OR r.path ILIKE ?", core.Like(v), core.Like(v))
		}
		list, err := s.Namespaces(c.R.Context(), w, "ORDER BY n.type DESC, lower(r.path) LIMIT 1000")
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(n core.Namespace) M {
			m := s.namespaceView(n.ID, n.Name, n.FullPath, strings.ToLower(n.Type), n.FullPath, n.OwnerID)
			m["parent_id"] = n.ParentID
			return m
		}))
	}))
	s.memberRoutes()
}

func (s *API) destroyGroup(ctx context.Context, id int64) error {
	w := &core.Where{}
	w.Add("n.traversal_ids @> ?", []int64{id})
	projects, err := s.Projects(ctx, w, "")
	if err != nil {
		return err
	}
	for i := range projects {
		if err := s.DestroyProject(ctx, &projects[i]); err != nil {
			return err
		}
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		ids, err := core.Col[int64](ctx, tx, `SELECT id FROM namespaces WHERE traversal_ids @> $1 ORDER BY cardinality(traversal_ids) DESC`, []int64{id})
		if err != nil {
			return err
		}
		for _, sql := range []string{`DELETE FROM members WHERE source_type = 'Namespace' AND source_id = ANY($1)`, `DELETE FROM routes WHERE source_type = 'Namespace' AND source_id = ANY($1)`,
			`DELETE FROM redirect_routes WHERE source_type = 'Namespace' AND source_id = ANY($1)`, `DELETE FROM ci_group_variables WHERE group_id = ANY($1)`, `DELETE FROM web_hooks WHERE group_id = ANY($1)`,
			`DELETE FROM labels WHERE group_id = ANY($1)`, `DELETE FROM ci_runner_namespaces WHERE namespace_id = ANY($1)`,
			`DELETE FROM oauth_applications WHERE owner_type = 'Namespace' AND owner_id = ANY($1)`} {
			if _, err := tx.Exec(ctx, sql, ids); err != nil {
				return err
			}
		}
		for _, id := range ids { // the deepest first
			if _, err := tx.Exec(ctx, `DELETE FROM namespaces WHERE id = $1`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

type member struct {
	UserID      int64
	AccessLevel int
	CreatedAt   *time.Time
	ExpiresAt   *time.Time
	CreatedByID *int64
	SourceID    int64
}

// memberSource is a project or a group whose members are managed.
type memberSource struct {
	kind      string // Project or Namespace
	id, nsID  int64
	traversal []int64
	level     int
	owner     *int64
	caller    *core.User
	project   *core.Project
}

func (s *API) memberViews(ctx context.Context, list []member) ([]M, error) {
	ids := make([]int64, 0, 2*len(list))
	for _, m := range list {
		ids = append(ids, m.UserID, core.Deref(m.CreatedByID))
	}
	users, err := s.UsersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, m := range list {
		u := users[m.UserID]
		if u == nil {
			continue
		}
		v := s.UserView(u)
		merge(v, M{"access_level": m.AccessLevel, "created_at": httpx.Time(m.CreatedAt), "expires_at": httpx.Date(m.ExpiresAt), "membership_state": "active", "source_id": m.SourceID})
		if by := users[core.Deref(m.CreatedByID)]; by != nil {
			v["created_by"] = s.UserView(by)
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *API) members(ctx context.Context, src *memberSource, all bool, userID int64) ([]member, error) {
	w := &core.Where{}
	if all {
		w.Add("(m.source_type = 'Namespace' AND m.source_id = ANY(?)) OR (m.source_type = ? AND m.source_id = ?)", src.traversal, src.kind, src.id)
	} else {
		w.Add("m.source_type = ? AND m.source_id = ?", src.kind, src.id)
	}
	w.Add("m.user_id IS NOT NULL AND m.requested_at IS NULL")
	if userID > 0 {
		w.Add("m.user_id = ?", userID)
	}
	return core.Rows[member](ctx, s.Pool, `SELECT DISTINCT ON (m.user_id) m.user_id, m.access_level, m.created_at, m.expires_at, m.created_by_id, m.source_id FROM members m WHERE `+w.SQL()+` ORDER BY m.user_id, m.access_level DESC`, w.Args...)
}

func (s *API) memberRoutes() {
	type loader func(c *C, need int) (*memberSource, error)
	sources := map[string]loader{
		"projects": func(c *C, min int) (*memberSource, error) {
			p, err := s.load(c, c.Param("id"))
			if err != nil {
				return nil, err
			}
			if p.Level < min {
				return nil, httpx.Forbidden("")
			}
			return &memberSource{kind: "Project", id: p.ID, nsID: p.ProjectNamespaceID, traversal: p.TraversalIDs, level: p.Level, owner: p.NamespaceOwnerID, caller: p.User, project: p.Project}, nil
		},
		"groups": func(c *C, min int) (*memberSource, error) {
			g, err := s.loadGroup(c, c.Param("id"))
			if err != nil {
				return nil, err
			}
			if g.Level < min {
				return nil, httpx.Forbidden("")
			}
			return &memberSource{kind: "Namespace", id: g.ID, nsID: g.ID, traversal: g.TraversalIDs, level: g.Level, caller: g.User}, nil
		},
	}
	for kind, load := range sources {
		base, admin := "/"+kind+"/:id", core.Owner
		if kind == "projects" {
			admin = core.Maintainer
		}
		list := func(all bool) httpx.Handler {
			return func(c *C) error {
				src, err := load(c, 0)
				if err != nil {
					return err
				}
				ms, err := s.members(c.R.Context(), src, all, 0)
				if err != nil {
					return err
				}
				out, err := s.memberViews(c.R.Context(), ms)
				if err != nil {
					return err
				}
				if q := strings.ToLower(c.P.Str("query")); q != "" {
					keep := []M{}
					for _, m := range out {
						if strings.Contains(strings.ToLower(m["name"].(string)+" "+m["username"].(string)), q) {
							keep = append(keep, m)
						}
					}
					out = keep
				}
				return httpx.Slice(c, out)
			}
		}
		one := func(all bool) httpx.Handler {
			return func(c *C) error {
				src, err := load(c, 0)
				if err != nil {
					return err
				}
				id, err := c.ID("user_id")
				if err != nil {
					return err
				}
				ms, err := s.members(c.R.Context(), src, all, id)
				if err != nil {
					return err
				}
				out, err := s.memberViews(c.R.Context(), ms)
				if err != nil {
					return err
				}
				if len(out) == 0 {
					return httpx.NotFound("")
				}
				return c.OK(out[0])
			}
		}
		s.Add("GET", base+"/members", "Members", "List the direct members", "query string Name or username", "Member[]", list(false))
		s.Add("GET", base+"/members/all", "Members", "List the members, with the inherited ones", "query string Name or username", "Member[]", list(true))
		s.Add("GET", base+"/members/:user_id", "Members", "A direct member", "", "Member", one(false))
		s.Add("GET", base+"/members/all/:user_id", "Members", "A member, direct or inherited", "", "Member", one(true))
		put := func(create bool) httpx.Handler {
			return func(c *C) error {
				src, err := load(c, admin)
				if err != nil {
					return err
				}
				ctx := c.R.Context()
				level := c.P.Int("access_level", -1)
				if level < 0 {
					return httpx.Missing("access_level")
				}
				if _, ok := map[int]bool{5: true, 10: true, 15: true, 20: true, 25: true, 30: true, 40: true, 50: true}[level]; !ok {
					return httpx.BadRequest("access_level does not have a valid value")
				}
				if level > src.level {
					return httpx.Forbidden("you can't give a role above yours")
				}
				ids := c.P.Ints("user_id")
				if !create {
					id, err := c.ID("user_id")
					if err != nil {
						return err
					}
					ids = []int64{id}
				}
				if v := c.P.Str("username"); create && v != "" {
					u, err := s.UserByUsername(ctx, v)
					if err != nil {
						return err
					}
					if u == nil {
						return httpx.NotFound("User")
					}
					ids = append(ids, u.ID)
				}
				if len(ids) == 0 {
					return httpx.Missing("user_id")
				}
				for _, id := range ids {
					u, err := s.UserByID(ctx, id)
					if err != nil {
						return err
					}
					if u == nil {
						return httpx.NotFound("User")
					}
					old, err := s.members(ctx, src, false, id)
					if err != nil {
						return err
					}
					switch {
					case create && len(old) > 0:
						return httpx.Conflict("Member already exists")
					case !create && len(old) == 0:
						return httpx.NotFound("")
					case len(old) > 0 && old[0].AccessLevel > src.level:
						return httpx.Forbidden("")
					}
					if !create && level < core.Owner && src.kind == "Namespace" {
						if err := s.lastOwner(ctx, src, id); err != nil {
							return err
						}
					}
					if err := core.AddMember(ctx, s.Pool, src.kind, src.id, src.nsID, id, level, httpx.ParseTime(c.P.Str("expires_at")), &src.caller.ID); err != nil {
						return err
					}
					if create && id != src.caller.ID {
						if err := s.memberMail(ctx, src, id, level); err != nil {
							return err
						}
					}
					if create && src.project != nil {
						_ = s.Event(ctx, s.Pool, core.Event{Project: &src.id, Author: id, Action: core.ActionJoined})
					}
				}
				ms, err := s.members(ctx, src, false, ids[0])
				if err != nil {
					return err
				}
				out, err := s.memberViews(ctx, ms)
				if err != nil || len(out) == 0 {
					return err
				}
				if create {
					return c.Created(out[0])
				}
				return c.OK(out[0])
			}
		}
		s.Add("POST", base+"/members", "Members", "Add a member", "user_id string User id, or several separated by commas\nusername string Username, instead of the id\naccess_level* integer 10 guest, 15 planner, 20 reporter, 30 developer, 40 maintainer, 50 owner\nexpires_at date End of the membership", "Member", put(true))
		s.Add("PUT", base+"/members/:user_id", "Members", "Change the role of a member", "access_level* integer Role\nexpires_at date End of the membership", "Member", put(false))
		s.Add("DELETE", base+"/members/:user_id", "Members", "Remove a member, or leave", "", "", func(c *C) error {
			src, err := load(c, core.Guest)
			if err != nil {
				return err
			}
			id, err := c.ID("user_id")
			if err != nil {
				return err
			}
			old, err := s.members(c.R.Context(), src, false, id)
			if err != nil {
				return err
			}
			if len(old) == 0 {
				return httpx.NotFound("")
			}
			if id != src.caller.ID && (src.level < admin || old[0].AccessLevel > src.level) {
				return httpx.Forbidden("")
			}
			if src.kind == "Namespace" {
				if err := s.lastOwner(c.R.Context(), src, id); err != nil {
					return err
				}
			}
			return s.deleted(c, "", `DELETE FROM members WHERE source_type = $1 AND source_id = $2 AND user_id = $3`, src.kind, src.id, id)
		})
		s.shareRoutes(kind, load0(func(c *C) (int64, int, error) {
			src, err := load(c, admin)
			if err != nil {
				return 0, 0, err
			}
			return src.id, src.level, nil
		}))
		s.accessTokenRoutes(kind, func(c *C) (*memberSource, error) { return load(c, admin) })
	}
}

type load0 func(c *C) (id int64, level int, err error)

// lastOwner refuses to leave a group without any owner.
func (s *API) lastOwner(ctx context.Context, src *memberSource, userID int64) error {
	n, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM members WHERE source_type = 'Namespace' AND source_id = $1 AND access_level = 50 AND user_id <> $2 AND requested_at IS NULL`, src.id, userID)
	if err != nil {
		return err
	}
	if n == 0 && len(src.traversal) == 1 {
		return httpx.Forbidden("a group needs at least one owner")
	}
	return nil
}

func (s *API) shareRoutes(kind string, load load0) {
	table, col, target := "project_group_links", "project_id", "group_id"
	if kind == "groups" {
		table, col, target = "group_group_links", "shared_group_id", "shared_with_group_id"
	}
	s.Add("POST", "/"+kind+"/:id/share", "Members", "Invite a whole group", "group_id* integer Group\ngroup_access* integer Highest role given\nexpires_at date End", "object", func(c *C) error {
		id, level, err := load(c)
		if err != nil {
			return err
		}
		g, err := s.loadGroup(c, c.P.Str("group_id"))
		if err != nil {
			return err
		}
		access := c.P.Int("group_access", 0)
		if access <= 0 || access > level {
			return httpx.BadRequest("group_access does not have a valid value")
		}
		if g.ID == id && kind == "groups" {
			return httpx.BadRequest("a group can't be invited in itself")
		}
		exp := httpx.ParseTime(c.P.Str("expires_at"))
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO `+table+` (`+col+`, `+target+`, group_access, expires_at, created_at, updated_at) VALUES ($1, $2, $3, $4, now(), now())`, id, g.ID, access, exp); err != nil {
			if db.UniqueViolation(err) {
				return httpx.Conflict("The group is already invited")
			}
			return err
		}
		return c.Created(M{"group_id": g.ID, "group_access": access, "expires_at": httpx.Date(exp), col: id})
	})
	s.Add("DELETE", "/"+kind+"/:id/share/:group_id", "Members", "Remove an invited group", "", "", func(c *C) error {
		id, _, err := load(c)
		if err != nil {
			return err
		}
		gid, err := c.ID("group_id")
		if err != nil {
			return err
		}
		return s.deleted(c, "", `DELETE FROM `+table+` WHERE `+col+` = $1 AND `+target+` = $2`, id, gid)
	})
}

// accessTokenRoutes are the project and group access tokens: each one is a bot member.
func (s *API) accessTokenRoutes(kind string, load func(c *C) (*memberSource, error)) {
	base := "/" + kind + "/:id/access_tokens"
	bots := func(ctx context.Context, src *memberSource) ([]core.Token, map[int64]int, error) {
		type row struct {
			UserID      int64
			AccessLevel int
		}
		rows, err := core.Rows[row](ctx, s.Pool, `SELECT m.user_id, m.access_level FROM members m JOIN users u ON u.id = m.user_id WHERE u.user_type = 6 AND m.source_type = $1 AND m.source_id = $2`, src.kind, src.id)
		if err != nil {
			return nil, nil, err
		}
		levels, ids := map[int64]int{}, []int64{}
		for _, r := range rows {
			levels[r.UserID], ids = r.AccessLevel, append(ids, r.UserID)
		}
		w := &core.Where{}
		w.Add("user_id = ANY(?)", ids)
		list, err := s.Tokens(ctx, w)
		return list, levels, err
	}
	find := func(c *C) (*core.Token, int, error) {
		src, err := load(c)
		if err != nil {
			return nil, 0, err
		}
		id, err := c.ID("token_id")
		if err != nil {
			return nil, 0, err
		}
		list, levels, err := bots(c.R.Context(), src)
		if err != nil {
			return nil, 0, err
		}
		for i := range list {
			if list[i].ID == id {
				return &list[i], levels[list[i].UserID], nil
			}
		}
		return nil, 0, httpx.NotFound("Token")
	}
	view := func(t core.Token, level int) M {
		return merge(tokenView(t), M{"access_level": level, "resource_type": strings.TrimSuffix(kind, "s")})
	}
	s.Add("GET", base, "Access tokens", "List the access tokens of a "+strings.TrimSuffix(kind, "s"), "", "AccessToken[]", func(c *C) error {
		src, err := load(c)
		if err != nil {
			return err
		}
		list, levels, err := bots(c.R.Context(), src)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(t core.Token) M { return view(t, levels[t.UserID]) }))
	})
	s.Add("GET", base+"/:token_id", "Access tokens", "An access token of a "+strings.TrimSuffix(kind, "s"), "", "AccessToken", func(c *C) error {
		t, level, err := find(c)
		if err != nil {
			return err
		}
		return c.OK(view(*t, level))
	})
	s.Add("POST", base, "Access tokens", "Create an access token for a "+strings.TrimSuffix(kind, "s"), "name* string Name\nscopes* string[] Scopes\naccess_level integer Role (default: maintainer)\nexpires_at date Without it the token never expires", "AccessToken", func(c *C) error {
		src, err := load(c)
		if err != nil {
			return err
		}
		if src.caller.IsBot() {
			return httpx.Forbidden("")
		}
		level := c.P.Int("access_level", core.Maintainer)
		if level > src.level {
			return httpx.Forbidden("you can't give a role above yours")
		}
		if len(c.P.List("scopes")) == 0 {
			return httpx.Missing("scopes")
		}
		name := fmt.Sprintf("%s_%d_bot_%s", strings.TrimSuffix(kind, "s"), src.id, strings.ToLower(crypt.RandomToken("", 12)))
		ctx := c.R.Context()
		bot, err := s.CreateUser(ctx, core.NewUser{Username: name, Name: c.P.Str("name"), Email: name + "@noreply.localhost", Type: 6, Confirmed: true, External: false})
		if err != nil {
			return inputOr(err)
		}
		if err := core.AddMember(ctx, s.Pool, src.kind, src.id, src.nsID, bot.ID, level, nil, &src.caller.ID); err != nil {
			return err
		}
		m, err := s.newToken(c, src.caller, bot.ID, nil)
		if err != nil {
			return err
		}
		return c.Created(merge(m, M{"access_level": level}))
	})
	s.Add("POST", base+"/:token_id/rotate", "Access tokens", "Replace an access token", "expires_at date Without it the token never expires", "AccessToken", func(c *C) error {
		t, _, err := find(c)
		if err != nil {
			return err
		}
		return s.rotate(c, t)
	})
	s.Add("DELETE", base+"/:token_id", "Access tokens", "Revoke an access token", "", "", func(c *C) error {
		t, _, err := find(c)
		if err != nil {
			return err
		}
		return s.deleted(c, "Token", `UPDATE personal_access_tokens SET revoked = true, updated_at = now() WHERE id = $1`, t.ID)
	})
}
