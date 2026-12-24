package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// CIRoutes adds the pipelines, the jobs, the runners, the schedules, the triggers, the
// environments and the deployments.
func (s *API) CIRoutes() {
	s.runnerRoutes()
	s.jobRoutes()
	s.pipelineRoutes()
	s.runnerAdminRoutes()
	s.scheduleRoutes()
	s.triggerRoutes()
	s.environmentRoutes()
	s.resourceRoutes()
	s.statusRoutes()
	s.idTokenRoutes()
	s.ciJobs()
}

func (s *API) runnerDetails(ctx context.Context, r *runner) (M, error) {
	v := s.runnerView(r)
	level := "not_protected"
	if r.AccessLevel == 1 {
		level = "ref_protected"
	}
	projects, groups := []M{}, []M{}
	for _, id := range r.ProjectIDs {
		p, err := s.ProjectByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if p != nil {
			projects = append(projects, M{"id": p.ID, "description": p.Description, "name": p.Name, "name_with_namespace": p.FullName, "path": p.Path, "path_with_namespace": p.FullPath, "created_at": p.CreatedAt, "web_url": s.WebURL("%s", p.FullPath)})
		}
	}
	for _, id := range r.GroupIDs {
		w := &core.Where{}
		w.Add("n.id = ?", id)
		list, err := s.Namespaces(ctx, w, "")
		if err != nil {
			return nil, err
		}
		for _, g := range list {
			groups = append(groups, M{"id": g.ID, "name": g.Name, "web_url": s.WebURL("groups/%s", g.FullPath), "full_path": g.FullPath})
		}
	}
	tags := r.TagList
	if tags == nil {
		tags = []string{}
	}
	return merge(v, M{"tag_list": tags, "run_untagged": r.RunUntagged, "locked": r.Locked, "maximum_timeout": r.MaximumTimeout, "access_level": level, "token_expires_at": r.TokenExpiresAt, "version": r.Version, "revision": r.Revision, "platform": r.Platform, "architecture": r.Architecture, "contacted_at": r.ContactedAt,
		"maintenance_note": r.Note, "projects": projects, "groups": groups}), nil
}

// runnerLevel is the role someone has on a runner: the best one on what it serves.
func (s *API) runnerLevel(ctx context.Context, r *runner, u *core.User) (int, error) {
	if u.Admin {
		return core.Owner, nil
	}
	best := 0
	for _, id := range r.ProjectIDs {
		p, err := s.ProjectByID(ctx, id)
		if err != nil {
			return 0, err
		}
		if p != nil {
			l, err := s.ProjectAccess(ctx, u, p)
			if err != nil {
				return 0, err
			}
			best = max(best, l)
		}
	}
	for _, id := range r.GroupIDs {
		l, err := s.GroupAccess(ctx, u, id)
		if err != nil {
			return 0, err
		}
		best = max(best, l)
	}
	return best, nil
}

// ownedRunners are the runners, among some of them, that someone owns: the administrators own all of them, and
// the owners of a group or of a project own the ones which belong to it.
func (s *API) ownedRunners(ctx context.Context, u *core.User, ids ...int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if u == nil {
		return out, nil
	}
	if u.Admin {
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	list, err := core.Col[int64](ctx, s.Pool, `SELECT x.runner_id::bigint FROM ci_runner_namespaces x WHERE x.runner_id = ANY($1) AND gitness_group_level($2::bigint, x.namespace_id::bigint) >= $3
		UNION SELECT x.runner_id::bigint FROM ci_runner_projects x JOIN gitness_member_projects($2::bigint) m ON m.id = x.project_id WHERE x.runner_id = ANY($1) AND m.level >= $3
		UNION SELECT x.runner_id::bigint FROM ci_runner_projects x JOIN projects p ON p.id = x.project_id JOIN namespaces n ON n.id = p.namespace_id WHERE x.runner_id = ANY($1) AND n.type <> 'Group' AND n.owner_id = $2`, ids, u.ID, core.Owner)
	for _, id := range list {
		out[id] = true
	}
	return out, err
}

// runningJobs are the jobs that runners do now, by runner. Someone only sees the ones of the
// projects they are a member of: a runner of the instance works for everyone.
func (s *API) runningJobs(ctx context.Context, u *core.User, list []runner) (map[int64][]M, error) {
	type row struct {
		RunnerID, ID, PipelineID int64
		Name, Project            string
		StartedAt                *time.Time
	}
	ids := []int64{}
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	found, err := core.Rows[row](ctx, s.Pool, `SELECT x.runner_id, b.id, b.commit_id AS pipeline_id, coalesce(b.name, '') AS name, r.path AS project, b.started_at
		FROM ci_running_builds x JOIN p_ci_builds b ON b.id = x.build_id AND b.partition_id = x.partition_id JOIN routes r ON r.source_type = 'Project' AND r.source_id = b.project_id
		WHERE x.runner_id = ANY($1) AND ($2 OR EXISTS (SELECT 1 FROM gitness_member_projects($3) m WHERE m.id = b.project_id AND m.level >= $4)) ORDER BY b.id`, ids, u.Admin, u.ID, core.Reporter)
	out := map[int64][]M{}
	for _, j := range found {
		out[j.RunnerID] = append(out[j.RunnerID], M{"id": j.ID, "name": j.Name, "project": j.Project, "started_at": j.StartedAt, "web_url": s.WebURL("%s/-/jobs/%d", j.Project, j.ID),
			"pipeline": M{"id": j.PipelineID, "web_url": s.WebURL("%s/-/pipelines/%d", j.Project, j.PipelineID)}})
	}
	return out, err
}

func (s *API) runnerAdminRoutes() {
	const tag = "Runners"
	const filters = "type instance_type|group_type|project_type Type\nstatus online|offline|stale|never_contacted Status\npaused boolean Paused\ntag_list string[] Tags, all of them\nversion_prefix string Beginning of the version\ncreator_username string Who created it\nsearch string Description"
	list := func(c *C, more func(w *core.Where)) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("true")
		if more != nil {
			more(w)
		}
		kind, status := c.P.Str("type"), c.P.Str("status")
		if scope := c.P.Str("scope"); strings.HasSuffix(scope, "_type") {
			kind = scope
		} else if scope != "" && status == "" {
			status = scope
		}
		for n, name := range runnerTypes {
			if name == kind {
				w.Add("r.runner_type = ?", n)
			}
		}
		if status == "paused" || status == "active" {
			w.Add("r.active = ?", status == "active")
		}
		if c.P.Has("paused") {
			w.Add("r.active = ?", !c.P.Bool("paused", false))
		}
		switch status {
		case "online":
			w.Add("r.contacted_at > now() - interval '2 hours'")
		case "offline":
			w.Add("r.contacted_at <= now() - interval '2 hours'")
		case "stale":
			w.Add("coalesce(r.contacted_at, r.created_at) <= now() - interval '7 days'")
		case "never_contacted":
			w.Add("r.contacted_at IS NULL")
		}
		if v := c.P.Str("search"); v != "" {
			w.Add("(r.description ILIKE ? OR r.name ILIKE ?)", core.Like(v), core.Like(v))
		}
		for _, t := range c.P.List("tag_list") {
			w.Add("EXISTS (SELECT 1 FROM ci_runner_taggings g WHERE g.runner_id = r.id AND g.tag_name = ?)", t)
		}
		if v := c.P.Str("version_prefix"); v != "" {
			w.Add("starts_with(m.version, ?)", v)
		}
		if v := c.P.Str("creator_username"); v != "" {
			w.Add("r.creator_id IN (SELECT id FROM users WHERE lower(username) = lower(?))", v)
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int `+runnerFrom+`WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		found, err := core.Rows[runner](ctx, s.Pool, runnerSelect+`WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY r.id DESC LIMIT %d OFFSET %d`, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		busy, err := s.runningJobs(ctx, core.AuthOf(c).User, found)
		if err != nil {
			return err
		}
		ids := []int64{}
		for i := range found {
			ids = append(ids, found[i].ID)
		}
		owned, err := s.ownedRunners(ctx, core.AuthOf(c).User, ids...)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range found {
			v := s.runnerView(&found[i])
			v["user_is_owner"] = owned[found[i].ID]
			v["running_jobs"] = append([]M{}, busy[found[i].ID]...)
			v["tag_list"], v["contacted_at"], v["version"] = found[i].TagList, found[i].ContactedAt, found[i].Version
			out = append(out, v)
		}
		return c.Paginated(page, total, out)
	}
	one := func(level int, h func(c *C, u *core.User, r *runner) error) httpx.Handler {
		return s.signedIn(func(c *C, u *core.User) error {
			id, err := intParam(c, "id")
			if err != nil {
				return err
			}
			r, err := s.runnerByID(c.R.Context(), id)
			if err != nil {
				return err
			}
			if r == nil {
				return httpx.NotFound("Runner")
			}
			l, err := s.runnerLevel(c.R.Context(), r, u)
			if err != nil {
				return err
			}
			if l < level && !(r.RunnerType == 1 && level == core.Developer) { // everyone may see the ones of the instance
				return httpx.Forbidden("No access granted")
			}
			return h(c, u, r)
		})
	}
	show := func(c *C, id int64, status int) error {
		r, err := s.runnerByID(c.R.Context(), id)
		if err != nil || r == nil {
			return err
		}
		v, err := s.runnerDetails(c.R.Context(), r)
		if err != nil {
			return err
		}
		owned, err := s.ownedRunners(c.R.Context(), core.AuthOf(c).User, id)
		if err != nil {
			return err
		}
		v["user_is_owner"] = owned[id]
		return c.JSON(status, v)
	}
	s.Add("GET", "/runners", tag, "List the runners one can manage", filters, "Runner[]", s.signedIn(func(c *C, u *core.User) error {
		return list(c, func(w *core.Where) {
			w.Add("(EXISTS (SELECT 1 FROM ci_runner_projects x JOIN projects p ON p.id = x.project_id JOIN project_authorizations a ON a.project_id = p.id WHERE x.runner_id = r.id AND a.user_id = ? AND a.access_level >= 40) OR EXISTS (SELECT 1 FROM ci_runner_namespaces x JOIN namespaces n ON n.id = x.namespace_id JOIN members m ON m.source_type = 'Namespace' AND m.source_id = ANY (n.traversal_ids) WHERE x.runner_id = r.id AND m.user_id = ? AND m.access_level >= 40 AND m.requested_at IS NULL))", u.ID, u.ID)
		})
	}))
	s.Add("GET", "/runners/all", tag, "List all the runners (administrators)", filters, "Runner[]", s.admin(func(c *C, _ *core.User) error { return list(c, nil) }))
	s.Add("GET", "/v1/runners/tags", tag, "List the tags of all the runners, with their names only (administrators)", "search string Part of the name", "", s.admin(func(c *C, _ *core.User) error {
		page, v := c.Page(), core.Like(c.P.Str("search"))
		total, err := core.One[int](c.R.Context(), s.Pool, `SELECT count(DISTINCT tag_name)::int FROM ci_runner_taggings WHERE tag_name ILIKE $1`, v)
		if err != nil {
			return err
		}
		names, err := core.Col[string](c.R.Context(), s.Pool, `SELECT DISTINCT tag_name FROM ci_runner_taggings WHERE tag_name ILIKE $1 ORDER BY 1 LIMIT $2 OFFSET $3`, v, page.PerPage, page.Offset())
		if err != nil {
			return err
		}
		return c.Paginated(page, total, names)
	}))
	s.Add("GET", "/runners/:id", tag, "Get a runner", "", "Runner", one(core.Developer, func(c *C, _ *core.User, r *runner) error { return show(c, r.ID, 200) }))
	s.Add("GET", "/runners/:id/managers", tag, "List the machines of a runner", "", "", one(core.Developer, func(c *C, _ *core.User, r *runner) error {
		list, err := core.Rows[manager](c.R.Context(), s.Pool, `SELECT `+managerCols+` FROM ci_runner_machines m WHERE m.runner_id = $1 ORDER BY m.contacted_at DESC NULLS LAST, m.id DESC`, r.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			out = append(out, list[i].view())
		}
		return c.OK(out)
	}))
	s.Add("GET", "/runners/:id/projects", tag, "List the projects of a runner", "", "", one(core.Maintainer, func(c *C, _ *core.User, r *runner) error {
		v, err := s.runnerDetails(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.OK(v["projects"])
	}))
	s.Add("GET", "/runners/:id/jobs", tag, "List the jobs of a runner", "status string Status\nsystem_id string Machine\nsort asc|desc Direction", "Job[]", one(core.Maintainer, func(c *C, u *core.User, r *runner) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("b.runner_id = ?", r.ID)
		if !u.Admin { // the runner may also work for projects that they don't see
			w.Add("b.project_id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= ?) OR b.project_id IN (SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE n.type <> 'Group' AND n.owner_id = ?)", u.ID, core.Reporter, u.ID)
		}
		if v := c.P.Str("status"); v != "" {
			w.Add("b.status = ?", v)
		}
		if v := c.P.Str("system_id"); v != "" {
			w.Add("EXISTS (SELECT 1 FROM p_ci_runner_machine_builds x JOIN ci_runner_machines m ON m.id = x.runner_machine_id WHERE x.build_id = b.id AND m.system_xid = ?)", v)
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds b WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		dir := "DESC"
		if c.P.Str("sort") == "asc" {
			dir = "ASC"
		}
		found, err := builds(ctx, s.Pool, w, fmt.Sprintf("ORDER BY b.id %s LIMIT %d OFFSET %d", dir, page.PerPage, page.Offset()))
		if err != nil {
			return err
		}
		out := []M{}
		for _, b := range found {
			p, err := s.ProjectByID(ctx, b.ProjectID)
			if err != nil {
				return err
			}
			if p == nil {
				continue
			}
			v, err := s.jobViews(ctx, p, []build{b})
			if err != nil {
				return err
			}
			for _, m := range v {
				m["project"] = M{"id": p.ID, "description": p.Description, "name": p.Name, "name_with_namespace": p.FullName, "path": p.Path, "path_with_namespace": p.FullPath, "created_at": p.CreatedAt}
				out = append(out, m)
			}
		}
		return c.Paginated(page, total, out)
	}))
	const fields = "description string Description\nmaintenance_note string Note\npaused boolean Doesn't take jobs\nlocked boolean Only for this project\naccess_level not_protected|ref_protected Protected branches only\nrun_untagged boolean Takes the jobs without tags\ntag_list string[] Tags\nmaximum_timeout integer Longest job in seconds"
	s.Add("PUT", "/runners/:id", tag, "Update a runner", fields, "Runner", one(core.Maintainer, func(c *C, _ *core.User, r *runner) error {
		ctx := c.R.Context()
		n := newRunner{Type: r.RunnerType, Description: r.Description, Name: r.Name, Note: r.Note, Active: r.Active, RunUntagged: r.RunUntagged, Locked: r.Locked, AccessLevel: r.AccessLevel, Tags: r.TagList}
		if r.MaximumTimeout != nil {
			n.MaximumTimeout = core.Ptr(int64(*r.MaximumTimeout))
		}
		if err := readRunner(c, &n); err != nil {
			return err
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE ci_runners SET description = $2, name = $3, maintainer_note = $4, active = $5, run_untagged = $6, locked = $7, access_level = $8, maximum_timeout = $9, updated_at = now() WHERE id = $1`, r.ID, n.Description, n.Name, n.Note, n.Active, n.RunUntagged, n.Locked, n.AccessLevel, n.MaximumTimeout); err != nil {
				return err
			}
			return setRunnerTags(ctx, tx, r.ID, r.RunnerType, n.Tags)
		}); err != nil {
			return err
		}
		return show(c, r.ID, 200)
	}))
	s.Add("DELETE", "/runners/:id", tag, "Delete a runner", "", "", one(core.Maintainer, func(c *C, u *core.User, r *runner) error {
		if len(r.ProjectIDs) > 1 && !u.Admin {
			return httpx.Forbidden("Runner associated with more than one project")
		}
		if err := s.deleteRunner(c.R.Context(), r.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", "/runners/:id/reset_authentication_token", tag, "Change the token of a runner", "", "RunnerToken", one(core.Maintainer, func(c *C, _ *core.User, r *runner) error {
		token, err := s.resetRunnerToken(c.R.Context(), r)
		if err != nil {
			return err
		}
		return c.Created(M{"token": token, "token_expires_at": nil})
	}))
	s.Add("POST", "/user/runners", tag, "Create a runner", "runner_type* instance_type|group_type|project_type Type\ngroup_id integer Group of the runner\nproject_id integer Project of the runner\n"+fields, "RunnerToken", s.signedIn(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		n := newRunner{Creator: &u.ID, Active: true, RunUntagged: true, Registration: 1}
		switch kind := c.P.Str("runner_type"); kind {
		case "instance_type":
			if !u.Admin {
				return httpx.Forbidden("")
			}
			n.Type = 1
		case "group_type":
			g, err := s.loadGroup(c, c.P.Str("group_id"))
			if err != nil {
				return err
			}
			if g.Level < core.Owner {
				return httpx.Forbidden("")
			}
			n.Type, n.Owner = 2, g.ID
		case "project_type":
			p, err := s.load(c, c.P.Str("project_id"))
			if err != nil {
				return err
			}
			if !p.Can(Maintain) {
				return httpx.Forbidden("")
			}
			n.Type, n.Owner = 3, p.ID
		default:
			return httpx.Invalid(M{"error": "runner_type does not have a valid value"})
		}
		if err := readRunner(c, &n); err != nil {
			return err
		}
		n.Token = newRunnerToken(n.Type)
		r, err := s.createRunner(ctx, n)
		if err != nil {
			return err
		}
		return c.Created(M{"id": r.ID, "token": n.Token, "token_expires_at": nil})
	}))
	s.Add("GET", "/projects/:id/runners", tag, "List the runners a project may use", filters, "Runner[]", s.project(Maintain, func(c *C, p *Project) error {
		return list(c, func(w *core.Where) {
			w.Add("(EXISTS (SELECT 1 FROM ci_runner_projects x WHERE x.runner_id = r.id AND x.project_id = ?) OR ? AND r.runner_type = 1 OR ? AND EXISTS (SELECT 1 FROM ci_runner_namespaces x WHERE x.runner_id = r.id AND x.namespace_id = ANY(?)))", p.ID, p.SharedRunnersEnabled, p.GroupRunnersEnabled, p.TraversalIDs)
		})
	}))
	s.Add("GET", "/groups/:id/runners", tag, "List the runners of a group", filters, "Runner[]", s.group(core.Maintainer, func(c *C, g *Group) error {
		return list(c, func(w *core.Where) {
			w.Add("(r.runner_type = 1 OR EXISTS (SELECT 1 FROM ci_runner_namespaces x WHERE x.runner_id = r.id AND x.namespace_id = ANY (SELECT unnest(traversal_ids) FROM namespaces WHERE id = ?)))", g.ID)
		})
	}))
	s.Add("POST", "/projects/:id/runners", tag, "Give a runner to a project", "runner_id* integer Runner", "Runner", s.project(Maintain, func(c *C, p *Project) error {
		ctx := c.R.Context()
		r, err := s.runnerByID(ctx, c.P.Int64("runner_id", 0))
		if err != nil {
			return err
		}
		if r == nil {
			return httpx.NotFound("Runner")
		}
		level, err := s.runnerLevel(ctx, r, p.User)
		if err != nil {
			return err
		}
		if r.RunnerType != 3 || level < core.Maintainer || r.Locked && !p.User.Admin {
			return httpx.Forbidden("Runner is locked, or isn't one of a project")
		}
		if slices.Contains(r.ProjectIDs, p.ID) {
			return httpx.Invalid(M{"runner_id": []string{"has already been taken"}})
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO ci_runner_projects (runner_id, project_id, created_at, updated_at) VALUES ($1, $2, now(), now())`, r.ID, p.ID); err != nil {
			return err
		}
		return show(c, r.ID, 201)
	}))
	s.Add("DELETE", "/projects/:id/runners/:runner_id", tag, "Take a runner from a project", "", "", s.project(Maintain, func(c *C, p *Project) error {
		id, err := intParam(c, "runner_id")
		if err != nil {
			return err
		}
		r, err := s.runnerByID(c.R.Context(), id)
		if err != nil {
			return err
		}
		if r == nil || !slices.Contains(r.ProjectIDs, p.ID) {
			return httpx.NotFound("Runner")
		}
		if len(r.ProjectIDs) == 1 {
			return httpx.Forbidden("Only one project associated with the runner. Please remove the runner instead")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM ci_runner_projects WHERE runner_id = $1 AND project_id = $2`, r.ID, p.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	// GitLab has no route for the groups: a runner stays with the one it was made for.
	s.Add("POST", "/v1/groups/:id/runners", tag, "Give a group runner to one more group", "runner_id* integer Runner", "Runner", s.group(core.Owner, func(c *C, g *Group) error {
		ctx := c.R.Context()
		r, err := s.runnerByID(ctx, c.P.Int64("runner_id", 0))
		if err != nil {
			return err
		}
		if r == nil {
			return httpx.NotFound("Runner")
		}
		level, err := s.runnerLevel(ctx, r, g.User)
		if err != nil {
			return err
		}
		if r.RunnerType != 2 || level < core.Owner || r.Locked && !g.User.Admin {
			return httpx.Forbidden("Runner is locked, or isn't one of a group")
		}
		if slices.Contains(r.GroupIDs, g.ID) {
			return httpx.Invalid(M{"runner_id": []string{"has already been taken"}})
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO ci_runner_namespaces (runner_id, namespace_id) VALUES ($1, $2)`, r.ID, g.ID); err != nil {
			return err
		}
		return show(c, r.ID, 201)
	}))
	s.Add("DELETE", "/v1/groups/:id/runners/:runner_id", tag, "Take a runner from a group", "", "", s.group(core.Owner, func(c *C, g *Group) error {
		id, err := intParam(c, "runner_id")
		if err != nil {
			return err
		}
		r, err := s.runnerByID(c.R.Context(), id)
		if err != nil {
			return err
		}
		if r == nil || !slices.Contains(r.GroupIDs, g.ID) {
			return httpx.NotFound("Runner")
		}
		if len(r.GroupIDs) == 1 {
			return httpx.Forbidden("Only one group associated with the runner. Please remove the runner instead")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM ci_runner_namespaces WHERE runner_id = $1 AND namespace_id = $2`, r.ID, g.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	reset := func(c *C, query string, args ...any) error {
		token := crypt.RandomToken("GR1348941", 20)
		if _, err := s.Pool.Exec(c.R.Context(), query, append([]any{s.Box.EncryptToken(token)}, args...)...); err != nil {
			return err
		}
		return c.Created(M{"token": token, "token_expires_at": nil})
	}
	s.Add("POST", "/runners/reset_registration_token", tag, "Change the registration token of the instance", "", "RunnerToken", s.admin(func(c *C, _ *core.User) error {
		return reset(c, `UPDATE application_settings SET runners_registration_token_encrypted = $1 WHERE id = (SELECT max(id) FROM application_settings)`)
	}))
	s.Add("POST", "/projects/:id/runners/reset_registration_token", tag, "Change the registration token of a project", "", "RunnerToken", s.project(Maintain, func(c *C, p *Project) error {
		return reset(c, `UPDATE projects SET runners_token_encrypted = $1, runners_token = NULL WHERE id = $2`, p.ID)
	}))
	s.Add("POST", "/groups/:id/runners/reset_registration_token", tag, "Change the registration token of a group", "", "RunnerToken", s.group(core.Owner, func(c *C, g *Group) error {
		return reset(c, `UPDATE namespaces SET runners_token_encrypted = $1, runners_token = NULL WHERE id = $2`, g.ID)
	}))
}

// The schedules.

type schedule struct {
	ID                                   int64
	Description, Ref, Cron, CronTimezone *string
	NextRunAt, CreatedAt, UpdatedAt      *time.Time
	ProjectID, OwnerID                   *int64
	Active                               bool
}

const scheduleSelect = `SELECT id, description, ref, cron, cron_timezone, next_run_at, created_at, updated_at, project_id, owner_id, coalesce(active, false) AS active FROM ci_pipeline_schedules `

func (s *API) schedule(ctx context.Context, projectID, id int64) (*schedule, error) {
	return core.Row[schedule](ctx, s.Pool, scheduleSelect+`WHERE id = $1 AND project_id = $2`, id, projectID)
}

func (s *API) scheduleVariables(ctx context.Context, id int64) (varList, error) {
	type row struct {
		Key                 string
		Encrypted, IV, Salt *string
		VariableType        int
		Raw                 bool
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT key, encrypted_value AS encrypted, encrypted_value_iv AS iv, encrypted_value_salt AS salt, variable_type, raw FROM ci_pipeline_schedule_variables WHERE pipeline_schedule_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	out := varList{}
	for _, v := range list {
		value := ""
		if v.Encrypted != nil {
			if value, err = s.Box.OpenSalted(*v.Encrypted, core.Deref(v.IV), core.Deref(v.Salt)); err != nil {
				return nil, fmt.Errorf("variable %s: %w", v.Key, err)
			}
		}
		out = append(out, ciVar{Key: v.Key, Value: value, File: v.VariableType == 2, Raw: v.Raw})
	}
	return out, nil
}

// nextRun is the next time of a schedule: never twice in the same five minutes.
func nextRun(expr, zone string) (time.Time, error) {
	loc, err := timeZone(zone)
	if err != nil {
		return time.Time{}, httpx.Invalid(M{"cron_timezone": []string{"syntax is invalid"}})
	}
	plan, err := cron.ParseStandard(strings.TrimSpace(expr))
	if err != nil {
		return time.Time{}, httpx.Invalid(M{"cron": []string{"syntax is invalid"}})
	}
	next := plan.Next(time.Now().In(loc))
	if next.IsZero() {
		return time.Time{}, httpx.Invalid(M{"cron": []string{"syntax is invalid"}})
	}
	return next.UTC(), nil
}

// dueSchedules starts the pipelines whose time has come.
func (s *API) dueSchedules(ctx context.Context) error {
	list, err := core.Rows[schedule](ctx, s.Pool, scheduleSelect+`WHERE active AND next_run_at <= timezone('UTC', now()) ORDER BY next_run_at LIMIT 200`)
	if err != nil {
		return err
	}
	for _, x := range list {
		next, err := nextRun(core.Deref(x.Cron), core.Deref(x.CronTimezone))
		if err != nil {
			if _, err := s.Pool.Exec(ctx, `UPDATE ci_pipeline_schedules SET active = false WHERE id = $1`, x.ID); err != nil {
				return err
			}
			continue
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			t, err := tx.Exec(ctx, `UPDATE ci_pipeline_schedules SET next_run_at = $2 WHERE id = $1 AND next_run_at <= timezone('UTC', now())`, x.ID, next)
			if err != nil || t.RowsAffected() == 0 {
				return err
			}
			return s.Enqueue(ctx, tx, "ci_schedule", core.Task{ID: x.ID}, core.Options{Attempts: 1})
		}); err != nil {
			return err
		}
	}
	return nil
}

func shortRef(ref string) string {
	return strings.TrimPrefix(ref, "refs/heads/")
}

func (s *API) runSchedule(ctx context.Context, id int64) error {
	x, err := core.Row[schedule](ctx, s.Pool, scheduleSelect+`WHERE id = $1`, id)
	if err != nil || x == nil || x.ProjectID == nil {
		return err
	}
	p, err := s.ProjectByID(ctx, *x.ProjectID)
	if err != nil || p == nil {
		return err
	}
	u, err := s.UserByID(ctx, core.Deref(x.OwnerID))
	if err != nil {
		return err
	}
	if u == nil || !u.Active() {
		_, err := s.Pool.Exec(ctx, `UPDATE ci_pipeline_schedules SET active = false WHERE id = $1`, id)
		return err
	}
	_, err = s.startPipeline(ctx, p, u, shortRef(core.Deref(x.Ref)), "schedule", nil, nil, func(n *newPipeline) { n.ScheduleID = &x.ID })
	s.warnPipeline(p, err)
	return nil
}

func (s *API) scheduleView(ctx context.Context, p *Project, x *schedule, details bool) (M, error) {
	owner, err := s.maybeUser(ctx, x.OwnerID)
	if err != nil {
		return nil, err
	}
	v := M{"id": x.ID, "description": x.Description, "ref": x.Ref, "cron": x.Cron, "cron_timezone": x.CronTimezone, "next_run_at": x.NextRunAt, "active": x.Active, "created_at": x.CreatedAt, "updated_at": x.UpdatedAt, "owner": owner, "inputs": []M{}}
	w := &core.Where{}
	w.Add("p.pipeline_schedule_id = ? AND p.project_id = ?", x.ID, p.ID)
	last, err := pipelines(ctx, s.Pool, w, "ORDER BY p.id DESC LIMIT 1")
	if err != nil {
		return nil, err
	}
	v["last_pipeline"] = nil
	if len(last) > 0 {
		v["last_pipeline"] = s.shortPipeline(p.FullPath, &last[0])
	}
	if details && (p.Can(Maintain) || p.User != nil && core.Deref(x.OwnerID) == p.User.ID) {
		list, err := s.scheduleVariables(ctx, x.ID)
		if err != nil {
			return nil, err
		}
		vars := []M{}
		for _, y := range list {
			vars = append(vars, varView(y))
		}
		v["variables"] = vars
	}
	return v, nil
}

func (s *API) scheduleRoutes() {
	const tag = "Pipeline schedules"
	const base = "/projects/:id/pipeline_schedules"
	one := func(h func(c *C, p *Project, x *schedule) error) httpx.Handler {
		return s.project(ReadBuilds, func(c *C, p *Project) error {
			id, err := intParam(c, "schedule_id")
			if err != nil {
				return err
			}
			x, err := s.schedule(c.R.Context(), p.ID, id)
			if err != nil {
				return err
			}
			if x == nil {
				return httpx.NotFound("Pipeline Schedule")
			}
			return h(c, p, x)
		})
	}
	// The owner of a schedule and the maintainers change it.
	mine := func(h func(c *C, p *Project, x *schedule) error) httpx.Handler {
		return one(func(c *C, p *Project, x *schedule) error {
			if !p.Can(Develop) || !p.Can(Maintain) && core.Deref(x.OwnerID) != p.User.ID {
				return httpx.Forbidden("")
			}
			return h(c, p, x)
		})
	}
	show := func(c *C, p *Project, id int64, status int) error {
		x, err := s.schedule(c.R.Context(), p.ID, id)
		if err != nil || x == nil {
			return err
		}
		v, err := s.scheduleView(c.R.Context(), p, x, true)
		if err != nil {
			return err
		}
		return c.JSON(status, v)
	}
	s.Add("GET", base, tag, "List the schedules", "scope active|inactive Scope", "PipelineSchedule[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("project_id = ?", p.ID)
		if v := c.P.Str("scope"); v != "" {
			w.Add("coalesce(active, false) = ?", v == "active")
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM ci_pipeline_schedules WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := core.Rows[schedule](ctx, s.Pool, scheduleSelect+`WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY id LIMIT %d OFFSET %d`, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			v, err := s.scheduleView(ctx, p, &list[i], false)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return c.Paginated(page, total, out)
	}))
	s.Add("GET", base+"/:schedule_id", tag, "Get a schedule", "", "PipelineSchedule", one(func(c *C, p *Project, x *schedule) error { return show(c, p, x.ID, 200) }))
	s.Add("GET", base+"/:schedule_id/pipelines", tag, "List the pipelines of a schedule", "", "Pipeline[]", one(func(c *C, p *Project, x *schedule) error {
		w := &core.Where{}
		w.Add("p.project_id = ? AND p.pipeline_schedule_id = ?", p.ID, x.ID)
		return s.listPipelines(c, p, w)
	}))
	const fields = "description string Description\nref string Branch or tag\ncron string Cron expression, like 0 1 * * *\ncron_timezone string Time zone (default: UTC)\nactive boolean Active"
	save := func(c *C, p *Project, x *schedule) error {
		ctx := c.R.Context()
		for name, to := range map[string]**string{"description": &x.Description, "ref": &x.Ref, "cron": &x.Cron, "cron_timezone": &x.CronTimezone} {
			if v := c.P.Str(name); v != "" {
				*to = &v
			}
		}
		x.Active = c.P.Bool("active", x.Active)
		ref, _, isTag, err := s.refFor(ctx, p.Project, core.Deref(x.Ref))
		if err != nil {
			return httpx.Invalid(M{"ref": []string{"is ambiguous or does not exist"}})
		}
		full := "refs/heads/" + ref
		if isTag {
			full = "refs/tags/" + ref
		}
		x.Ref = &full
		ok, err := s.mayRunOn(ctx, p.Project, p.User, ref, isTag)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.Forbidden("")
		}
		next, err := nextRun(core.Deref(x.Cron), core.Deref(x.CronTimezone))
		if err != nil {
			return err
		}
		x.NextRunAt = &next
		return nil
	}
	s.Add("POST", base, tag, "Create a schedule", strings.NewReplacer("description string", "description* string", "ref string", "ref* string", "cron string", "cron* string").Replace(fields), "PipelineSchedule", s.project(Develop, func(c *C, p *Project) error {
		x := &schedule{Active: true, CronTimezone: core.Ptr("UTC")}
		for _, k := range []string{"description", "ref", "cron"} {
			if _, err := need(c, k); err != nil {
				return err
			}
		}
		if err := save(c, p, x); err != nil {
			return err
		}
		if err := s.Pool.QueryRow(c.R.Context(), `INSERT INTO ci_pipeline_schedules (description, ref, cron, cron_timezone, next_run_at, project_id, owner_id, active, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), now()) RETURNING id`, x.Description, x.Ref, x.Cron, x.CronTimezone, x.NextRunAt, p.ID, p.User.ID, x.Active).Scan(&x.ID); err != nil {
			return err
		}
		return show(c, p, x.ID, 201)
	}))
	s.Add("PUT", base+"/:schedule_id", tag, "Update a schedule", fields, "PipelineSchedule", mine(func(c *C, p *Project, x *schedule) error {
		if core.Deref(x.OwnerID) != p.User.ID {
			return httpx.Forbidden("take the ownership of the schedule first: its pipelines run with the rights of its owner")
		}
		if err := save(c, p, x); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE ci_pipeline_schedules SET description = $2, ref = $3, cron = $4, cron_timezone = $5, next_run_at = $6, active = $7, updated_at = now() WHERE id = $1`, x.ID, x.Description, x.Ref, x.Cron, x.CronTimezone, x.NextRunAt, x.Active); err != nil {
			return err
		}
		return show(c, p, x.ID, 200)
	}))
	s.Add("POST", base+"/:schedule_id/take_ownership", tag, "Become the owner of a schedule", "", "PipelineSchedule", one(func(c *C, p *Project, x *schedule) error {
		if !p.Can(Maintain) {
			return httpx.Forbidden("")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE ci_pipeline_schedules SET owner_id = $2, updated_at = now() WHERE id = $1`, x.ID, p.User.ID); err != nil {
			return err
		}
		return show(c, p, x.ID, 201)
	}))
	s.Add("DELETE", base+"/:schedule_id", tag, "Delete a schedule", "", "", mine(func(c *C, _ *Project, x *schedule) error {
		if err := s.Tx(c.R.Context(), func(tx pgx.Tx) error {
			for _, q := range []string{`UPDATE p_ci_pipelines SET pipeline_schedule_id = NULL WHERE pipeline_schedule_id = $1`, `DELETE FROM ci_pipeline_schedule_variables WHERE pipeline_schedule_id = $1`, `DELETE FROM ci_pipeline_schedules WHERE id = $1`} {
				if _, err := tx.Exec(c.R.Context(), q, x.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", base+"/:schedule_id/play", tag, "Start the pipeline of a schedule now", "", "", one(func(c *C, p *Project, x *schedule) error {
		if !p.Can(Develop) {
			return httpx.Forbidden("")
		}
		name := shortRef(core.Deref(x.Ref))
		short, _, isTag, err := s.refFor(c.R.Context(), p.Project, name)
		if err != nil {
			return httpx.Invalid(M{"ref": []string{"does not exist"}})
		}
		ok, err := s.mayRunOn(c.R.Context(), p.Project, p.User, short, isTag)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.Forbidden("")
		}
		_, err = s.startPipeline(c.R.Context(), p.Project, p.User, name, "schedule", nil, nil, func(n *newPipeline) { n.ScheduleID = &x.ID })
		if err != nil {
			return refusal422(err)
		}
		return c.Created(M{"message": "201 Created"})
	}))
	write := func(c *C, x *schedule, key string, create bool) error {
		ctx := c.R.Context()
		v := ciVar{Key: key}
		list, err := s.scheduleVariables(ctx, x.ID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(list, func(y ciVar) bool { return y.Key == key })
		switch {
		case create && !keyRe.MatchString(key):
			return httpx.Invalid(M{"key": []string{"can contain only letters, digits and '_'."}})
		case create && i >= 0:
			return httpx.Invalid(M{"key": []string{"has already been taken"}})
		case !create && i < 0:
			return httpx.NotFound("Pipeline Schedule Variable")
		case !create:
			v = list[i]
		}
		if c.P.Has("value") {
			v.Value = c.P.Str("value")
		}
		if t := c.P.Str("variable_type"); t != "" {
			v.File = t == "file"
		}
		v.Raw = c.P.Bool("raw", v.Raw)
		value, iv, salt := s.Box.SealSalted(v.Value)
		kind := map[bool]int{false: 1, true: 2}[v.File]
		if create {
			_, err = s.Pool.Exec(ctx, `INSERT INTO ci_pipeline_schedule_variables (key, encrypted_value, encrypted_value_iv, encrypted_value_salt, pipeline_schedule_id, variable_type, raw, project_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), now())`, key, value, iv, salt, x.ID, kind, v.Raw, x.ProjectID)
		} else {
			_, err = s.Pool.Exec(ctx, `UPDATE ci_pipeline_schedule_variables SET encrypted_value = $3, encrypted_value_iv = $4, encrypted_value_salt = $5, variable_type = $6, raw = $7, updated_at = now() WHERE pipeline_schedule_id = $1 AND key = $2`, x.ID, key, value, iv, salt, kind, v.Raw)
		}
		if err != nil {
			return err
		}
		return c.JSON(map[bool]int{true: 201, false: 200}[create], varView(v))
	}
	s.Add("POST", base+"/:schedule_id/variables", tag, "Add a variable to a schedule", "key* string Name\nvalue* string Value\nvariable_type env_var|file Type", "Variable", mine(func(c *C, _ *Project, x *schedule) error {
		key, err := need(c, "key")
		if err != nil {
			return err
		}
		return write(c, x, key, true)
	}))
	s.Add("GET", base+"/:schedule_id/variables/:key", tag, "Get a variable of a schedule", "", "Variable", mine(func(c *C, _ *Project, x *schedule) error {
		list, err := s.scheduleVariables(c.R.Context(), x.ID)
		if err != nil {
			return err
		}
		for _, v := range list {
			if v.Key == c.Param("key") {
				return c.OK(varView(v))
			}
		}
		return httpx.NotFound("Pipeline Schedule Variable")
	}))
	s.Add("PUT", base+"/:schedule_id/variables/:key", tag, "Update a variable of a schedule", "value string Value\nvariable_type env_var|file Type", "Variable", mine(func(c *C, _ *Project, x *schedule) error { return write(c, x, c.Param("key"), false) }))
	s.Add("DELETE", base+"/:schedule_id/variables/:key", tag, "Delete a variable of a schedule", "", "Variable", mine(func(c *C, _ *Project, x *schedule) error {
		t, err := s.Pool.Exec(c.R.Context(), `DELETE FROM ci_pipeline_schedule_variables WHERE pipeline_schedule_id = $1 AND key = $2`, x.ID, c.Param("key"))
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return httpx.NotFound("Pipeline Schedule Variable")
		}
		return c.JSON(202, M{"message": "202 Accepted"})
	}))
}

// The triggers.

type trigger struct {
	ID                              int64
	ProjectID                       int64
	OwnerID                         int64
	Description                     *string
	TokenEncrypted                  *string
	CreatedAt, UpdatedAt, ExpiresAt *time.Time
	LastUsed                        *time.Time
}

const triggerSelect = `SELECT t.id, t.project_id, t.owner_id, t.description, t.token_encrypted, t.created_at, t.updated_at, t.expires_at, (SELECT max(p.created_at) FROM p_ci_pipelines p WHERE p.trigger_id = t.id) AS last_used FROM ci_triggers t `

func (s *API) triggerRoutes() {
	const tag = "Pipeline triggers"
	view := func(c *C, p *Project, t *trigger) (M, error) {
		token, err := s.Box.DecryptToken(core.Deref(t.TokenEncrypted))
		if err != nil {
			return nil, err
		}
		if p.User.ID != t.OwnerID { // only its owner sees it whole
			short := strings.TrimPrefix(token, "glptt-")
			token = short[:min(4, len(short))]
		}
		owner, err := s.maybeUser(c.R.Context(), &t.OwnerID)
		return M{"id": t.ID, "token": token, "description": t.Description, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt, "last_used": t.LastUsed, "expires_at": t.ExpiresAt, "owner": owner}, err
	}
	one := func(h func(c *C, p *Project, t *trigger) error) httpx.Handler {
		return s.project(Maintain, func(c *C, p *Project) error {
			id, err := intParam(c, "trigger_id")
			if err != nil {
				return err
			}
			t, err := core.Row[trigger](c.R.Context(), s.Pool, triggerSelect+`WHERE t.id = $1 AND t.project_id = $2`, id, p.ID)
			if err != nil {
				return err
			}
			if t == nil {
				return httpx.NotFound("Trigger")
			}
			return h(c, p, t)
		})
	}
	show := func(status int) func(c *C, p *Project, t *trigger) error {
		return func(c *C, p *Project, t *trigger) error {
			v, err := view(c, p, t)
			if err != nil {
				return err
			}
			return c.JSON(status, v)
		}
	}
	run := func(c *C) error {
		ctx := c.R.Context()
		p, err := s.ProjectByRef(ctx, c.Param("id"))
		if err != nil {
			return err
		}
		if p == nil {
			return httpx.NotFound("")
		}
		token, err := need(c, "token")
		if err != nil {
			return err
		}
		ref := first(c.P.Str("ref"), c.Param("ref"))
		if ref == "" {
			return httpx.Missing("ref")
		}
		given, err := readVariables(c, "variables")
		if err != nil {
			return err
		}
		if strings.HasPrefix(token, "glcbt-") { // a job of another project
			j, err := s.JobByToken(ctx, token)
			if err != nil {
				return err
			}
			if j == nil || j.UserID == nil {
				return httpx.NotFound("")
			}
			ok, err := s.JobMayRead(ctx, j, p)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.NotFound("")
			}
			b, err := buildByID(ctx, s.Pool, j.ID)
			if err != nil {
				return err
			}
			from, err := pipelineByID(ctx, s.Pool, j.PipelineID)
			if err != nil {
				return err
			}
			u, err := s.UserByID(ctx, *j.UserID)
			if err != nil {
				return err
			}
			x, err := s.startPipeline(ctx, p, u, ref, "pipeline", given, readInputs(c), func(n *newPipeline) { n.Bridge, n.From = b, from })
			return s.triggered(c, p, x, err)
		}
		t, err := core.Row[trigger](ctx, s.Pool, triggerSelect+`WHERE t.project_id = $1 AND t.token_encrypted IN ($2, $3) AND (t.expires_at IS NULL OR t.expires_at > now())`, p.ID, s.Box.EncryptToken(token), s.Box.EncryptTokenLegacy(token))
		if err != nil {
			return err
		}
		if t == nil {
			return httpx.NotFound("")
		}
		u, err := s.UserByID(ctx, t.OwnerID)
		if err != nil {
			return err
		}
		if u == nil || !u.Active() {
			return httpx.NotFound("")
		}
		// The payload of a webhook, for the jobs.
		body := httpx.Params{}
		for k, v := range c.P {
			if k != "token" && k != "id" {
				body[k] = v
			}
		}
		given = append(given, ciVar{Key: "TRIGGER_PAYLOAD", Value: jsonText(map[string]any(body)), File: true})
		x, err := s.startPipeline(ctx, p, u, ref, "trigger", given, readInputs(c), func(n *newPipeline) { n.TriggerID = &t.ID })
		return s.triggered(c, p, x, err)
	}
	const params = "token* string Token of the trigger, or of a job\nvariables object Variables of the pipeline\ninputs object Inputs of the configuration"
	s.Add("POST", "/projects/:id/trigger/pipeline", tag, "Start a pipeline with a trigger", "ref* string Branch or tag\n"+params, "Pipeline", run)
	s.Add("POST", "/projects/:id/ref/:ref/trigger/pipeline", tag, "Start a pipeline with a trigger (webhooks)", params, "Pipeline", run)
	s.Add("GET", "/projects/:id/triggers", tag, "List the triggers", "", "Trigger[]", s.project(Maintain, func(c *C, p *Project) error {
		list, err := core.Rows[trigger](c.R.Context(), s.Pool, triggerSelect+`WHERE t.project_id = $1 ORDER BY t.id`, p.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			v, err := view(c, p, &list[i])
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return httpx.Slice(c, out)
	}))
	s.Add("GET", "/projects/:id/triggers/:trigger_id", tag, "Get a trigger", "", "Trigger", one(show(200)))
	s.Add("POST", "/projects/:id/triggers", tag, "Create a trigger", "description* string Description\nexpires_at datetime End (default: never)", "Trigger", s.project(Maintain, func(c *C, p *Project) error {
		description, err := need(c, "description")
		if err != nil {
			return err
		}
		t := &trigger{OwnerID: p.User.ID, Description: &description, TokenEncrypted: core.Ptr(s.Box.EncryptToken(crypt.RandomToken("glptt-", 20))), ExpiresAt: httpx.ParseTime(c.P.Str("expires_at"))}
		if err := s.Pool.QueryRow(c.R.Context(), `INSERT INTO ci_triggers (created_at, updated_at, project_id, owner_id, description, expires_at, token_encrypted) VALUES (now(), now(), $1, $2, $3, $4, $5) RETURNING id, created_at, updated_at`, p.ID, t.OwnerID, description, t.ExpiresAt, t.TokenEncrypted).Scan(&t.ID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return err
		}
		return show(201)(c, p, t)
	}))
	s.Add("PUT", "/projects/:id/triggers/:trigger_id", tag, "Update a trigger", "description string Description", "Trigger", one(func(c *C, p *Project, t *trigger) error {
		if v := c.P.Str("description"); v != "" {
			t.Description = &v
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE ci_triggers SET description = $2, updated_at = now() WHERE id = $1`, t.ID, v); err != nil {
				return err
			}
		}
		return show(200)(c, p, t)
	}))
	s.Add("DELETE", "/projects/:id/triggers/:trigger_id", tag, "Delete a trigger", "", "", one(func(c *C, _ *Project, t *trigger) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM ci_triggers WHERE id = $1`, t.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
}

func (s *API) triggered(c *C, p *core.Project, x *pipeline, err error) error {
	if err != nil {
		return refusal422(err)
	}
	if x.YAMLErrors != nil {
		return httpx.Invalid(M{"base": strings.Split(*x.YAMLErrors, "\n")})
	}
	v, err := s.fullPipeline(c.R.Context(), p.FullPath, x)
	if err != nil {
		return err
	}
	return c.Created(v)
}

// The environments and the deployments.

type environment struct {
	ID, ProjectID        int64
	Name, Slug, State    string
	ExternalURL          *string `db:"external_url"`
	Tier                 *int
	CreatedAt, UpdatedAt *time.Time
	AutoStopAt           *time.Time
	Description          *string
}

const environmentSelect = `SELECT e.id, e.project_id, e.name, e.slug, e.state, e.external_url, e.tier::int AS tier, e.created_at, e.updated_at, e.auto_stop_at, e.description FROM environments e `

type deployment struct {
	ID, IID              int64
	EnvironmentID        int64
	Environment, Slug    string
	ExternalURL          *string `db:"external_url"`
	Tier                 *int
	Ref, SHA             string
	Tag                  bool
	UserID, DeployableID *int64
	CreatedAt, UpdatedAt *time.Time
	FinishedAt           *time.Time
	OnStop               *string
	Status               int
}

const deploymentSelect = `SELECT d.id, d.iid, d.environment_id, e.name AS environment, e.slug, e.external_url, e.tier::int AS tier, d.ref, d.sha, d.tag, d.user_id, d.deployable_id, d.created_at, d.updated_at, d.finished_at, d.on_stop, d.status::int AS status FROM deployments d JOIN environments e ON e.id = d.environment_id `

func (s *API) deploymentByID(ctx context.Context, id int64) (*deployment, error) {
	return core.Row[deployment](ctx, s.Pool, deploymentSelect+`WHERE d.id = $1`, id)
}

func (s *API) deploymentView(ctx context.Context, p *core.Project, d *deployment) (M, error) {
	user, err := s.maybeUser(ctx, d.UserID)
	if err != nil {
		return nil, err
	}
	var job any
	if d.DeployableID != nil {
		b, err := buildByID(ctx, s.Pool, *d.DeployableID)
		if err != nil {
			return nil, err
		}
		if b != nil {
			v, err := s.jobViews(ctx, p, []build{*b})
			if err != nil {
				return nil, err
			}
			if len(v) > 0 {
				job = v[0]
			}
		}
	}
	return M{"id": d.ID, "iid": d.IID, "ref": d.Ref, "sha": d.SHA, "created_at": d.CreatedAt, "updated_at": d.UpdatedAt, "user": user, "environment": M{"id": d.EnvironmentID, "name": d.Environment, "slug": d.Slug, "external_url": d.ExternalURL}, "deployable": job, "status": nameOf(deploymentStatuses, d.Status)}, nil
}

func (s *API) environmentView(ctx context.Context, p *core.Project, e *environment, last bool) (M, error) {
	v := M{"id": e.ID, "name": e.Name, "slug": e.Slug, "external_url": e.ExternalURL, "created_at": e.CreatedAt, "updated_at": e.UpdatedAt, "tier": nameOf(environmentTiers, core.Deref(e.Tier)), "state": e.State, "auto_stop_at": e.AutoStopAt, "description": e.Description,
		"project": M{"id": p.ID, "description": p.Description, "name": p.Name, "name_with_namespace": p.FullName, "path": p.Path, "path_with_namespace": p.FullPath, "created_at": p.CreatedAt}}
	if last {
		v["last_deployment"] = nil
		d, err := core.Row[deployment](ctx, s.Pool, deploymentSelect+`WHERE d.environment_id = $1 AND d.status = 2 ORDER BY d.id DESC LIMIT 1`, e.ID)
		if err != nil {
			return nil, err
		}
		if d != nil {
			if v["last_deployment"], err = s.deploymentView(ctx, p, d); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

// stopEnvironment starts the job which stops an environment, or closes it at once when there's none.
func (s *API) stopEnvironment(ctx context.Context, e *environment, u *core.User, force bool) error {
	if !force {
		id, err := core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT stop.id FROM deployments d JOIN p_ci_builds b ON b.id = d.deployable_id AND d.deployable_type = 'CommitStatus' JOIN p_ci_builds stop ON stop.commit_id = b.commit_id AND stop.partition_id = b.partition_id AND stop.name = d.on_stop AND NOT coalesce(stop.retried, false)
			WHERE d.environment_id = $1 AND d.status = 2 AND d.on_stop IS NOT NULL ORDER BY d.id DESC LIMIT 1), 0)`, e.ID)
		if err != nil {
			return err
		}
		if id != 0 {
			b, err := buildByID(ctx, s.Pool, id)
			if err != nil {
				return err
			}
			if b != nil && (b.Status == "manual" || b.Status == "skipped" || slices.Contains(retryable, b.Status)) {
				if u == nil {
					if u, err = s.UserByID(ctx, core.Deref(b.UserID)); err != nil || u == nil {
						return err
					}
				}
				if _, err := s.Pool.Exec(ctx, `UPDATE environments SET state = 'stopping', auto_stop_at = NULL, updated_at = now() WHERE id = $1`, e.ID); err != nil {
					return err
				}
				_, err := s.playJob(ctx, b, u, nil)
				return err
			}
		}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE environments SET state = 'stopped', auto_stop_at = NULL, updated_at = now() WHERE id = $1`, e.ID)
	return err
}

// stopEnvironments stops the ones whose time is over, and the ones of the deleted branches.
func (s *API) stopEnvironments(ctx context.Context) error {
	list, err := core.Rows[environment](ctx, s.Pool, environmentSelect+`WHERE e.auto_stop_at < now() AND e.state = 'available' ORDER BY e.auto_stop_at LIMIT 100`)
	if err != nil {
		return err
	}
	for i := range list {
		if err := s.stopEnvironment(ctx, &list[i], nil, false); err != nil {
			s.Warn("stop of the environment "+list[i].Name, err)
			if _, err := s.Pool.Exec(ctx, `UPDATE environments SET auto_stop_at = NULL WHERE id = $1`, list[i].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *API) environmentRoutes() {
	const tag = "Environments"
	const base = "/projects/:id/environments"
	one := func(ability Ability, h func(c *C, p *Project, e *environment) error) httpx.Handler {
		return s.project(ability, func(c *C, p *Project) error {
			id, err := intParam(c, "environment_id")
			if err != nil {
				return err
			}
			e, err := core.Row[environment](c.R.Context(), s.Pool, environmentSelect+`WHERE e.id = $1 AND e.project_id = $2`, id, p.ID)
			if err != nil {
				return err
			}
			if e == nil {
				return httpx.NotFound("Environment")
			}
			return h(c, p, e)
		})
	}
	show := func(c *C, p *Project, id int64, status int) error {
		e, err := core.Row[environment](c.R.Context(), s.Pool, environmentSelect+`WHERE e.id = $1`, id)
		if err != nil || e == nil {
			return err
		}
		v, err := s.environmentView(c.R.Context(), p.Project, e, true)
		if err != nil {
			return err
		}
		return c.JSON(status, v)
	}
	s.Add("GET", base, tag, "List the environments", "name string Name\nsearch string Text in the name\nstates available|stopping|stopped State", "Environment[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("e.project_id = ?", p.ID)
		if v := c.P.Str("name"); v != "" {
			w.Add("e.name = ?", v)
		}
		if v := c.P.Str("search"); v != "" {
			w.Add("e.name ILIKE ?", core.Like(v))
		}
		if v := c.P.Str("states"); v != "" {
			w.Add("e.state = ?", v)
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM environments e WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := core.Rows[environment](ctx, s.Pool, environmentSelect+`WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY e.name LIMIT %d OFFSET %d`, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			v, err := s.environmentView(ctx, p.Project, &list[i], true)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return c.Paginated(page, total, out)
	}))
	s.Add("GET", base+"/:environment_id", tag, "Get an environment", "", "Environment", one(ReadBuilds, func(c *C, p *Project, e *environment) error { return show(c, p, e.ID, 200) }))
	const fields = "external_url string Address\ntier production|staging|testing|development|other Tier\ndescription string Description"
	tier := func(c *C, now string) (int, error) {
		if v := c.P.Str("tier"); v != "" {
			n, ok := environmentTiers[v]
			if !ok {
				return 0, httpx.Invalid(M{"error": "tier does not have a valid value"})
			}
			return n, nil
		}
		return environmentTiers[now], nil
	}
	external := func(c *C) (*string, error) {
		v := c.P.StrPtr("external_url")
		if v != nil && *v != "" && !strings.HasPrefix(*v, "http://") && !strings.HasPrefix(*v, "https://") {
			return nil, httpx.Invalid(M{"external_url": []string{"javascript scheme is not allowed"}})
		}
		return v, nil
	}
	s.Add("POST", base, tag, "Create an environment", "name* string Name\n"+fields, "Environment", s.project(Develop, func(c *C, p *Project) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		t, err := tier(c, tierOf(nil, name))
		if err != nil {
			return err
		}
		u, err := external(c)
		if err != nil {
			return err
		}
		var kind *string
		if folder, _, ok := strings.Cut(name, "/"); ok {
			kind = &folder
		}
		var id int64
		err = s.Pool.QueryRow(c.R.Context(), `INSERT INTO environments (project_id, name, created_at, updated_at, external_url, environment_type, state, slug, tier, description) VALUES ($1, $2, now(), now(), $3, $4, 'available', $5, $6, $7) RETURNING id`, p.ID, name, u, kind, environmentSlug(name), t, c.P.StrPtr("description")).Scan(&id)
		if db.UniqueViolation(err) {
			return httpx.Invalid(M{"name": []string{"has already been taken"}})
		}
		if err != nil {
			return err
		}
		return show(c, p, id, 201)
	}))
	s.Add("PUT", base+"/:environment_id", tag, "Update an environment", fields, "Environment", one(Develop, func(c *C, p *Project, e *environment) error {
		t, err := tier(c, nameOf(environmentTiers, core.Deref(e.Tier)))
		if err != nil {
			return err
		}
		u := e.ExternalURL
		if c.P.Has("external_url") {
			if u, err = external(c); err != nil {
				return err
			}
		}
		d := e.Description
		if c.P.Has("description") {
			d = c.P.StrPtr("description")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE environments SET external_url = $2, tier = $3, description = $4, updated_at = now() WHERE id = $1`, e.ID, u, t, d); err != nil {
			return err
		}
		return show(c, p, e.ID, 200)
	}))
	s.Add("DELETE", base+"/:environment_id", tag, "Delete a stopped environment", "", "", one(Develop, func(c *C, _ *Project, e *environment) error {
		if e.State != "stopped" {
			return httpx.Forbidden("Environment must be stopped first")
		}
		if err := s.Tx(c.R.Context(), func(tx pgx.Tx) error {
			for _, q := range []string{`DELETE FROM job_environments WHERE environment_id = $1`, `DELETE FROM deployments WHERE environment_id = $1`, `DELETE FROM environments WHERE id = $1`} {
				if _, err := tx.Exec(c.R.Context(), q, e.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", base+"/:environment_id/stop", tag, "Stop an environment", "force boolean Without its on_stop job", "Environment", one(Develop, func(c *C, p *Project, e *environment) error {
		if e.State == "stopped" {
			return show(c, p, e.ID, 200)
		}
		if err := s.stopEnvironment(c.R.Context(), e, p.User, c.P.Bool("force", false)); err != nil {
			return refusal422(err)
		}
		return show(c, p, e.ID, 200)
	}))
	s.Add("POST", base+"/stop_stale", tag, "Stop the environments nobody deployed to for long", "before* datetime Last deployment before", "", s.project(Maintain, func(c *C, p *Project) error {
		t := httpx.ParseTime(c.P.Str("before"))
		if t == nil {
			return httpx.Missing("before")
		}
		if t.After(time.Now().AddDate(0, 0, -7)) {
			return httpx.Invalid("Invalid Date")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE environments e SET auto_stop_at = now() WHERE project_id = $1 AND state = 'available' AND updated_at < $2 AND NOT EXISTS (SELECT 1 FROM deployments d WHERE d.environment_id = e.id AND d.created_at >= $2) AND NOT EXISTS (SELECT 1 FROM protected_environments x WHERE x.project_id = e.project_id AND x.name = e.name)`, p.ID, *t); err != nil {
			return err
		}
		return c.OK(M{"message": "Successfully requested stop for all stale environments"})
	}))

	const dep = "Deployments"
	oneD := func(ability Ability, h func(c *C, p *Project, d *deployment) error) httpx.Handler {
		return s.project(ability, func(c *C, p *Project) error {
			id, err := intParam(c, "deployment_id")
			if err != nil {
				return err
			}
			d, err := core.Row[deployment](c.R.Context(), s.Pool, deploymentSelect+`WHERE d.id = $1 AND d.project_id = $2`, id, p.ID)
			if err != nil {
				return err
			}
			if d == nil {
				return httpx.NotFound("Deployment")
			}
			return h(c, p, d)
		})
	}
	showD := func(c *C, p *Project, id int64, status int) error {
		d, err := s.deploymentByID(c.R.Context(), id)
		if err != nil || d == nil {
			return err
		}
		v, err := s.deploymentView(c.R.Context(), p.Project, d)
		if err != nil {
			return err
		}
		return c.JSON(status, v)
	}
	s.Add("GET", "/projects/:id/deployments", dep, "List the deployments", "environment string Name of the environment\nstatus created|running|success|failed|canceled|skipped|blocked Status\nupdated_after datetime After\nupdated_before datetime Before\norder_by id|iid|created_at|updated_at|finished_at|ref Order\nsort asc|desc Direction", "Deployment[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		ctx, page := c.R.Context(), c.Page()
		w := &core.Where{}
		w.Add("d.project_id = ?", p.ID)
		if v := c.P.Str("environment"); v != "" {
			w.Add("e.name = ?", v)
		}
		if v := c.P.List("status"); len(v) > 0 {
			var n []int
			for _, x := range v {
				k, ok := deploymentStatuses[x]
				if !ok {
					return httpx.Invalid(M{"error": "status does not have a valid value"})
				}
				n = append(n, k)
			}
			w.Add("d.status = ANY(?)", n)
		}
		for name, cond := range map[string]string{"updated_before": "d.updated_at < ?", "updated_after": "d.updated_at > ?", "finished_before": "d.finished_at < ?", "finished_after": "d.finished_at > ?"} {
			if t := httpx.ParseTime(c.P.Str(name)); t != nil {
				w.Add(cond, t.UTC())
			}
		}
		col := map[string]string{"iid": "d.iid", "created_at": "d.created_at", "updated_at": "d.updated_at", "finished_at": "d.finished_at", "ref": "d.ref"}[c.P.Str("order_by")]
		if col == "" {
			col = "d.id"
		}
		dir := "ASC"
		if c.P.Str("sort") == "desc" {
			dir = "DESC"
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM deployments d JOIN environments e ON e.id = d.environment_id WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := core.Rows[deployment](ctx, s.Pool, deploymentSelect+`WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY %s %s, d.id %s LIMIT %d OFFSET %d`, col, dir, dir, page.PerPage, page.Offset()), w.Args...)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			v, err := s.deploymentView(ctx, p.Project, &list[i])
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return c.Paginated(page, total, out)
	}))
	s.Add("GET", "/projects/:id/deployments/:deployment_id", dep, "Get a deployment", "", "Deployment", oneD(ReadBuilds, func(c *C, p *Project, d *deployment) error { return showD(c, p, d.ID, 200) }))
	s.Add("POST", "/projects/:id/deployments", dep, "Tell a deployment made elsewhere", "environment* string Environment\nsha* string Commit\nref* string Branch or tag\ntag* boolean It's a tag\nstatus* running|success|failed|canceled Status", "Deployment", s.project(Develop, func(c *C, p *Project) error {
		ctx := c.R.Context()
		for _, k := range []string{"environment", "sha", "ref", "status"} {
			if _, err := need(c, k); err != nil {
				return err
			}
		}
		name := c.P.Str("environment")
		n, ok := deploymentStatuses[c.P.Str("status")]
		if !ok {
			return httpx.Invalid(M{"error": "status does not have a valid value"})
		}
		sha, err := s.Repo(p.Project).Resolve(ctx, c.P.Str("sha"))
		if err != nil {
			return httpx.Invalid(M{"sha": []string{"The commit does not exist"}})
		}
		var id int64
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			var env int64
			if err := tx.QueryRow(ctx, `INSERT INTO environments (project_id, name, created_at, updated_at, state, slug, tier) VALUES ($1, $2, now(), now(), 'available', $3, $4) ON CONFLICT (project_id, name) DO UPDATE SET updated_at = now(), state = 'available' RETURNING id`, p.ID, name, environmentSlug(name), environmentTiers[tierOf(nil, name)]).Scan(&env); err != nil {
				return err
			}
			iid, err := db.NextIID(ctx, tx, "project_id", p.ID, 2, "deployments", "project_id", p.ID)
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO deployments (iid, project_id, environment_id, ref, tag, sha, user_id, created_at, updated_at, status, finished_at) VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now(), $8::int, CASE WHEN $8::int > 1 THEN now() END) RETURNING id`, iid, p.ID, env, c.P.Str("ref"), c.P.Bool("tag", false), sha, p.User.ID, n).Scan(&id); err != nil {
				return err
			}
			return s.Enqueue(ctx, tx, "ci_deployment", core.Task{Project: p.ID, ID: id, Action: c.P.Str("status")}, core.Options{})
		})
		if err != nil {
			return err
		}
		return showD(c, p, id, 201)
	}))
	s.Add("PUT", "/projects/:id/deployments/:deployment_id", dep, "Update a deployment made elsewhere", "status* running|success|failed|canceled Status", "Deployment", oneD(Develop, func(c *C, p *Project, d *deployment) error {
		if d.DeployableID != nil {
			return httpx.Forbidden("the job of the deployment gives its status")
		}
		n, ok := deploymentStatuses[c.P.Str("status")]
		if !ok {
			return httpx.Invalid(M{"error": "status does not have a valid value"})
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE deployments SET status = $2::int, updated_at = now(), finished_at = CASE WHEN $2::int > 1 THEN now() END WHERE id = $1`, d.ID, n); err != nil {
			return err
		}
		s.Later(c.R.Context(), "ci_deployment", core.Task{Project: p.ID, ID: d.ID, Action: c.P.Str("status")})
		return showD(c, p, d.ID, 200)
	}))
	s.Add("DELETE", "/projects/:id/deployments/:deployment_id", dep, "Delete a deployment", "", "", oneD(Develop, func(c *C, _ *Project, d *deployment) error {
		last, err := core.One[bool](c.R.Context(), s.Pool, `SELECT $2 = coalesce((SELECT max(id) FROM deployments WHERE environment_id = $1 AND status = 2), 0)`, d.EnvironmentID, d.ID)
		if err != nil {
			return err
		}
		if last || d.Status == 1 {
			return httpx.Invalid("Cannot destroy running deployment, or the last one of the environment")
		}
		if err := s.Tx(c.R.Context(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(c.R.Context(), `UPDATE job_environments SET deployment_id = NULL WHERE deployment_id = $1`, d.ID); err != nil {
				return err
			}
			_, err := tx.Exec(c.R.Context(), `DELETE FROM deployments WHERE id = $1`, d.ID)
			return err
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/projects/:id/deployments/:deployment_id/merge_requests", dep, "List the merge requests of a deployment", "", "MergeRequest[]", oneD(ReadBuilds, func(c *C, _ *Project, d *deployment) error {
		w := &core.Where{}
		w.Add("m.id IN (SELECT merge_request_id FROM deployment_merge_requests WHERE deployment_id = ?)", d.ID)
		return s.listMerges(c, w)
	}))
}

// The resource groups.

func (s *API) resourceRoutes() {
	const tag = "Resource groups"
	modes := []string{"unordered", "oldest_first", "newest_first", "newest_ready_first"}
	type group struct {
		ID                   int64
		Key                  string
		ProcessMode          int
		CreatedAt, UpdatedAt time.Time
	}
	const cols = `SELECT id, key, process_mode::int AS process_mode, created_at, updated_at FROM ci_resource_groups `
	view := func(g group) M {
		return M{"id": g.ID, "key": g.Key, "process_mode": modes[min(g.ProcessMode, 3)], "created_at": g.CreatedAt, "updated_at": g.UpdatedAt}
	}
	one := func(ability Ability, h func(c *C, p *Project, g *group) error) httpx.Handler {
		return s.project(ability, func(c *C, p *Project) error {
			g, err := core.Row[group](c.R.Context(), s.Pool, cols+`WHERE project_id = $1 AND key = $2`, p.ID, c.Param("key"))
			if err != nil {
				return err
			}
			if g == nil {
				return httpx.NotFound("Resource Group")
			}
			return h(c, p, g)
		})
	}
	const base = "/projects/:id/resource_groups"
	s.Add("GET", base, tag, "List the resource groups", "", "", s.project(Develop, func(c *C, p *Project) error {
		list, err := core.Rows[group](c.R.Context(), s.Pool, cols+`WHERE project_id = $1 ORDER BY id`, p.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, g := range list {
			out = append(out, view(g))
		}
		return httpx.Slice(c, out)
	}))
	s.Add("GET", base+"/:key", tag, "Get a resource group", "", "", one(Develop, func(c *C, _ *Project, g *group) error { return c.OK(view(*g)) }))
	s.Add("GET", base+"/:key/current_job", tag, "Get the job which holds a resource group", "", "Job", one(Develop, func(c *C, p *Project, g *group) error {
		id, err := core.One[int64](c.R.Context(), s.Pool, `SELECT coalesce((SELECT build_id FROM ci_resources WHERE resource_group_id = $1 AND build_id IS NOT NULL LIMIT 1), 0)`, g.ID)
		if err != nil {
			return err
		}
		if id == 0 {
			return httpx.NotFound("Job")
		}
		return s.oneJob(c, p, &build{ID: id}, 200)
	}))
	s.Add("GET", base+"/:key/upcoming_jobs", tag, "List the jobs which wait for a resource group", "", "Job[]", one(Develop, func(c *C, p *Project, g *group) error {
		w := &core.Where{}
		w.Add("b.resource_group_id = ? AND b.status = 'waiting_for_resource'", g.ID)
		return s.listJobs(c, p, w, "ORDER BY b.id", nil)
	}))
	s.Add("PUT", base+"/:key", tag, "Change the order of a resource group", "process_mode unordered|oldest_first|newest_first|newest_ready_first Order", "", one(Develop, func(c *C, _ *Project, g *group) error {
		if v := c.P.Str("process_mode"); v != "" {
			n := slices.Index(modes, v)
			if n < 0 {
				return httpx.Invalid(M{"error": "process_mode does not have a valid value"})
			}
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE ci_resource_groups SET process_mode = $2, updated_at = now() WHERE id = $1`, g.ID, n); err != nil {
				return err
			}
			g.ProcessMode = n
		}
		return c.OK(view(*g))
	}))
}

// The statuses given by other tools.

func (s *API) statusViews(ctx context.Context, list []build, shas map[int64]string) ([]M, error) {
	out := []M{}
	for i := range list {
		b := &list[i]
		author, err := s.maybeUser(ctx, b.UserID)
		if err != nil {
			return nil, err
		}
		out = append(out, M{"id": b.ID, "sha": shas[b.PipelineID], "ref": b.Ref, "status": b.Status, "name": b.Name, "target_url": b.TargetURL, "description": b.Description, "created_at": b.CreatedAt, "started_at": b.StartedAt, "finished_at": b.FinishedAt, "allow_failure": b.AllowFailure, "coverage": b.Coverage, "pipeline_id": b.PipelineID, "author": author})
	}
	return out, nil
}

func (s *API) statusRoutes() {
	const tag = "Commit statuses"
	s.Add("GET", "/projects/:id/repository/commits/:sha/statuses", tag, "List the statuses of a commit", "ref string Branch or tag\nstage string Stage\nname string Name\npipeline_id integer Pipeline\nall boolean With the former ones", "CommitStatus[]", s.project(ReadBuilds, func(c *C, p *Project) error {
		ctx, page := c.R.Context(), c.Page()
		sha, err := s.Repo(p.Project).Resolve(ctx, c.Param("sha"))
		if err != nil {
			return httpx.NotFound("Commit")
		}
		w := &core.Where{}
		w.Add("b.commit_id IN (SELECT id FROM p_ci_pipelines WHERE project_id = ? AND sha = ?)", p.ID, sha)
		if !c.P.Bool("all", false) {
			w.Add("NOT coalesce(b.retried, false)")
		}
		if v := c.P.Str("ref"); v != "" {
			w.Add("b.ref = ?", v)
		}
		if v := c.P.Str("name"); v != "" {
			w.Add("b.name = ?", v)
		}
		if v := c.P.Str("stage"); v != "" {
			w.Add("b.stage_id IN (SELECT id FROM p_ci_stages WHERE name = ? AND project_id = ?)", v, p.ID)
		}
		if v := c.P.Int64("pipeline_id", 0); v > 0 {
			w.Add("b.commit_id = ?", v)
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM p_ci_builds b WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := builds(ctx, s.Pool, w, fmt.Sprintf("ORDER BY b.id LIMIT %d OFFSET %d", page.PerPage, page.Offset()))
		if err != nil {
			return err
		}
		shas := map[int64]string{}
		for _, b := range list {
			shas[b.PipelineID] = sha
		}
		v, err := s.statusViews(ctx, list, shas)
		if err != nil {
			return err
		}
		return c.Paginated(page, total, v)
	}))
	s.Add("POST", "/projects/:id/statuses/:sha", tag, "Set the status of a commit", "state* pending|running|success|failed|canceled|skipped Status\nref string Branch or tag\nname string Name (default: default)\ncontext string Same as name\ntarget_url string Link\ndescription string Description\ncoverage number Coverage\npipeline_id integer Pipeline", "CommitStatus", s.project(Develop, func(c *C, p *Project) error {
		return s.setStatus(c, p)
	}))
}

func (s *API) setStatus(c *C, p *Project) error {
	ctx := c.R.Context()
	state, err := need(c, "state")
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"pending", "running", "success", "failed", "canceled", "skipped"}, state) {
		return httpx.Invalid(M{"error": "state does not have a valid value"})
	}
	repo := s.Repo(p.Project)
	sha, err := repo.Resolve(ctx, c.Param("sha"))
	if err != nil {
		return httpx.NotFound("Commit")
	}
	name := first(c.P.Str("name"), c.P.Str("context"), "default")
	ref := c.P.Str("ref")
	w := &core.Where{}
	w.Add("p.project_id = ? AND p.sha = ? AND p.source <> 12", p.ID, sha)
	if ref != "" {
		w.Add("p.ref = ?", ref)
	}
	if v := c.P.Int64("pipeline_id", 0); v > 0 {
		w.Add("p.id = ?", v)
	}
	var id int64
	// Two tools may tell a status of the same new commit at the same time.
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7205, hashtext($1))`, fmt.Sprint(p.ID, sha)); err != nil {
			return err
		}
		found, err := pipelines(ctx, tx, w, "ORDER BY p.id DESC LIMIT 1")
		if err != nil {
			return err
		}
		if len(found) > 0 && found[0].YAMLErrors != nil {
			if c.P.Has("pipeline_id") {
				return httpx.BadRequest("Cannot add status to pipeline with configuration errors")
			}
			found = nil
		}
		var x *pipeline
		if len(found) > 0 {
			x = &found[0]
			if _, err := tx.Exec(ctx, `SELECT 1 FROM p_ci_pipelines WHERE id = $1 FOR NO KEY UPDATE`, x.ID); err != nil {
				return err
			}
		} else {
			if c.P.Has("pipeline_id") {
				return httpx.NotFound("Pipeline for pipeline_id, sha and ref")
			}
			if ref == "" {
				out, err := repo.Git(ctx, "for-each-ref", "--contains", sha, "--format=%(refname:short)", "--count=1", "refs/heads/")
				if ref = strings.TrimSpace(out); err != nil || ref == "" {
					return httpx.NotFound("References for commit")
				}
			}
			isTag := repo.Ref(ctx, "refs/heads/"+ref) == "" && repo.Ref(ctx, "refs/tags/"+ref) != ""
			protected, err := s.ProtectedRef(ctx, p.Project, ref, isTag)
			if err != nil {
				return err
			}
			part, err := db.CurrentCIPartition(ctx, tx)
			if err != nil {
				return err
			}
			iid, err := db.NextIID(ctx, tx, "project_id", p.ID, 5, "p_ci_pipelines", "project_id", p.ID)
			if err != nil {
				return err
			}
			var pid int64
			if err := tx.QueryRow(ctx, `INSERT INTO p_ci_pipelines (ref, sha, before_sha, tag, created_at, updated_at, committed_at, project_id, status, user_id, source, protected, iid, partition_id, lock_version) VALUES ($1, $2, $3, $4, now(), now(), now(), $5, 'created', $6, 6, $7, $8, $9, 0) RETURNING id`, ref, sha, noSHA, isTag, p.ID, p.User.ID, protected, iid, part).Scan(&pid); err != nil {
				return err
			}
			if x, err = pipelineByID(ctx, tx, pid); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE merge_requests m SET head_pipeline_id = $1::bigint FROM merge_request_diffs d WHERE d.id = m.latest_merge_request_diff_id AND d.head_commit_sha = $2 AND m.state_id = 1 AND m.source_project_id = $3 AND m.source_branch = $4 AND m.head_pipeline_id IS DISTINCT FROM $1`, pid, sha, p.ID, ref); err != nil {
				return err
			}
		}
		b := &build{}
		w := &core.Where{}
		w.Add("b.commit_id = ? AND b.partition_id = ? AND b.name = ? AND NOT coalesce(b.retried, false)", x.ID, x.PartitionID, name)
		old, err := builds(ctx, tx, w, "ORDER BY b.id DESC LIMIT 1")
		if err != nil {
			return err
		}
		if len(old) > 0 {
			if old[0].Type != "GenericCommitStatus" {
				return httpx.Invalid(M{"name": []string{"has already been taken"}})
			}
			b = &old[0]
		}
		if len(old) == 0 || finished(b.Status) && !finished(state) {
			var stage int64
			if err := tx.QueryRow(ctx, `INSERT INTO p_ci_stages (project_id, pipeline_id, partition_id, name, position, status, created_at, updated_at, lock_version) VALUES ($1, $2, $3, 'external', 1000000, 0, now(), now(), 0) ON CONFLICT (pipeline_id, name, partition_id) DO UPDATE SET updated_at = now() RETURNING id`, p.ID, x.ID, x.PartitionID).Scan(&stage); err != nil {
				return err
			}
			if len(old) > 0 {
				if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET retried = true, processed = true WHERE id = $1`, b.ID); err != nil {
					return err
				}
			}
			var bid int64
			if err := tx.QueryRow(ctx, `INSERT INTO p_ci_builds (status, created_at, updated_at, name, allow_failure, stage_idx, tag, ref, type, protected, scheduling_type, stage_id, partition_id, commit_id, project_id, user_id, retried, processed, lock_version) VALUES ('created', now(), now(), $1, false, 1000000, $2, $3, 'GenericCommitStatus', $4, 0, $5, $6, $7, $8, $9, false, false, 0) RETURNING id`,
				name, x.Tag, x.Ref, x.Protected, stage, x.PartitionID, x.ID, p.ID, p.User.ID).Scan(&bid); err != nil {
				return err
			}
			if b, err = buildByID(ctx, tx, bid); err != nil {
				return err
			}
		} else if b.Status == state && state != "running" && state != "pending" {
			return httpx.Invalid(M{"message": fmt.Sprintf("Cannot transition status via :%s from :%s", map[string]string{"success": "success", "failed": "drop", "canceled": "cancel", "skipped": "skip"}[state], b.Status)})
		}
		id = b.ID
		set := func(name, col string) error {
			if !c.P.Has(name) {
				return nil
			}
			v := c.P.Str(name)
			if len([]rune(v)) > 255 {
				return httpx.Invalid(M{name: []string{"is too long (maximum is 255 characters)"}})
			}
			_, err := tx.Exec(ctx, `UPDATE p_ci_builds SET `+col+` = nullif($2, '') WHERE id = $1`, b.ID, v)
			return err
		}
		if err := errors.Join(set("target_url", "target_url"), set("description", "description")); err != nil {
			return err
		}
		if v := c.P.Str("coverage"); v != "" {
			if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET coverage = $2::text::double precision WHERE id = $1`, b.ID, v); err != nil {
				return err
			}
		}
		if state == "failed" {
			b.FailureReason = core.Ptr(0)
		}
		if finished(state) && b.StartedAt == nil {
			b.StartedAt = core.Ptr(core.Now())
		}
		if b.Status != state {
			if err := s.setJob(ctx, tx, x, b, state); err != nil {
				return err
			}
		}
		return s.advance(ctx, tx, x)
	})
	if err != nil {
		return err
	}
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil || b == nil {
		return err
	}
	v, err := s.statusViews(ctx, []build{*b}, map[int64]string{b.PipelineID: sha})
	if err != nil {
		return err
	}
	return c.Created(v[0])
}
