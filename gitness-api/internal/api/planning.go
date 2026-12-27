package api

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

type milestone struct {
	ID          int64
	IID         int64 `db:"iid"`
	ProjectID   *int64
	GroupID     *int64
	Title       string
	Description *string
	State       string
	DueDate     *time.Time
	StartDate   *time.Time
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
	Path        string
}

func (s *API) milestones(ctx context.Context, w *core.Where, tail string) ([]milestone, error) {
	return core.Rows[milestone](ctx, s.Pool, `SELECT m.id, coalesce(m.iid, 0) iid, m.project_id, m.group_id, m.title, m.description, coalesce(m.state, 'active') state, m.due_date, m.start_date, m.created_at, m.updated_at, coalesce(r.path, '') path
		FROM milestones m LEFT JOIN routes r ON (r.source_type = 'Project' AND r.source_id = m.project_id) OR (r.source_type = 'Namespace' AND r.source_id = m.group_id) WHERE `+w.SQL()+` `+tail, w.Args...)
}

func (s *API) milestoneView(m milestone) M {
	out := M{"id": m.ID, "iid": m.IID, "title": m.Title, "description": m.Description, "state": m.State, "created_at": httpx.Time(m.CreatedAt), "updated_at": httpx.Time(m.UpdatedAt), "due_date": httpx.Date(m.DueDate), "start_date": httpx.Date(m.StartDate),
		"expired": m.DueDate != nil && m.DueDate.Before(time.Now().Truncate(24*time.Hour))}
	if m.GroupID != nil {
		out["group_id"], out["web_url"] = *m.GroupID, s.WebURL("groups/%s/-/milestones/%d", m.Path, m.IID)
	} else {
		out["project_id"], out["web_url"] = m.ProjectID, s.WebURL("%s/-/milestones/%d", m.Path, m.IID)
	}
	return out
}

// owner is the project or the group which has labels, milestones, boards, variables, webhooks...
type owner struct {
	project *Project
	group   *Group
	level   int
}

func (o *owner) col() string {
	if o.group != nil {
		return "group_id"
	}
	return "project_id"
}

func (o *owner) id() int64 {
	if o.group != nil {
		return o.group.ID
	}
	return o.project.ID
}

func (o *owner) groups() []int64 {
	if o.group != nil {
		return o.group.TraversalIDs
	}
	return o.project.TraversalIDs
}

func (o *owner) user() *core.User {
	if o.group != nil {
		return o.group.User
	}
	return o.project.User
}

// owned adds a route for the projects and the same one for the groups.
func (s *API) owned(method, path, tag, summary, params, returns string, read Ability, level int, h func(c *C, o *owner) error) {
	s.Add(method, "/projects/:id"+path, tag, summary, params, returns, s.project(read, func(c *C, p *Project) error {
		if p.Level < level {
			if p.User == nil {
				return httpx.Unauthorized()
			}
			return httpx.Forbidden("")
		}
		return h(c, &owner{project: p, level: p.Level})
	}))
	s.Add(method, "/groups/:id"+path, tag, summary+" (group)", params, returns, s.group(level, func(c *C, g *Group) error {
		return h(c, &owner{group: g, level: g.Level})
	}))
}

var colorRe = regexp.MustCompile(`^#(?:[0-9A-Fa-f]{3}){1,2}$`)

// PlanningRoutes adds the labels, the milestones and the boards.
func (s *API) PlanningRoutes() {
	s.labelRoutes()
	s.milestoneRoutes()
	s.boardRoutes()
}

func (s *API) labelRoutes() {
	labels := func(c *C, o *owner, tail string, args ...any) ([]label, error) {
		var uid, pid int64
		if u := o.user(); u != nil {
			uid = u.ID
		}
		cond := "l.group_id = ANY($3)"
		if o.project != nil {
			pid = o.project.ID
			cond = "l.project_id = $2 OR l.group_id = ANY($3)"
		}
		if !c.P.Bool("include_ancestor_groups", true) {
			cond = map[bool]string{true: "l.project_id = $2 AND $3::bigint[] IS NOT NULL", false: "l.group_id = " + strconv.FormatInt(o.id(), 10) + " AND $3::bigint[] IS NOT NULL"}[o.project != nil]
		}
		return core.Rows[label](c.R.Context(), s.Pool, `SELECT l.id, l.title, l.color, l.description, l.project_id, l.group_id, l.archived, l.lock_on_merge, y.priority,
			EXISTS (SELECT 1 FROM subscriptions x WHERE x.user_id = $1 AND x.subscribable_type = 'Label' AND x.subscribable_id = l.id AND x.subscribed) subscribed
			FROM labels l LEFT JOIN label_priorities y ON y.label_id = l.id AND y.project_id = $2 WHERE (`+cond+`) `+tail, append([]any{uid, pid, o.groups()}, args...)...)
	}
	view := func(o *owner) func(l label) M {
		return func(l label) M {
			m := l.basic()
			m["subscribed"] = l.Subscribed
			if o.project != nil {
				m["priority"], m["is_project_label"] = l.Priority, l.ProjectID != nil
			}
			return m
		}
	}
	find := func(c *C, o *owner) (*label, error) {
		ref := c.Param("name")
		if ref == "" {
			ref = c.P.Str("label_id")
		}
		if ref == "" {
			ref = c.P.Str("name")
		}
		id, _ := strconv.ParseInt(ref, 10, 64)
		list, err := labels(c, o, "AND (l.id = $4 OR l.title = $5) ORDER BY (l.project_id IS NOT NULL) DESC LIMIT 1", id, ref)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, httpx.NotFound("Label")
		}
		return &list[0], nil
	}
	s.owned("GET", "/labels", "Labels", "List the labels", "search string Name\nwith_counts boolean With the number of issues and merge requests\ninclude_ancestor_groups boolean With the ones of the parent groups (default: true)\narchived boolean Archived ones", "Label[]", ReadProject, 0, func(c *C, o *owner) error {
		list, err := labels(c, o, "AND ($4 = '' OR l.title ILIKE $5) AND ($6 = '' OR l.archived = ($6 = 'true')) ORDER BY y.priority NULLS LAST, l.title", c.P.Str("search"), core.Like(c.P.Str("search")), c.P.Str("archived"))
		if err != nil {
			return err
		}
		out := views(list, view(o))
		if c.P.Bool("with_counts", false) {
			type count struct {
				LabelID               int64
				Opened, Closed, Merge int
			}
			scope := "x.project_id = " + strconv.FormatInt(o.id(), 10)
			mr := "x.target_project_id = " + strconv.FormatInt(o.id(), 10)
			if o.group != nil {
				in := " IN (SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE n.traversal_ids @> '{" + strconv.FormatInt(o.id(), 10) + "}')"
				scope, mr = "x.project_id"+in, "x.target_project_id"+in
			}
			counts, err := core.Rows[count](c.R.Context(), s.Pool, `SELECT k.label_id, count(x.id) FILTER (WHERE x.state_id = 1)::int opened, count(x.id) FILTER (WHERE x.state_id = 2)::int closed, 0 merge FROM label_links k JOIN issues x ON k.target_type = 'Issue' AND x.id = k.target_id AND `+scope+` GROUP BY 1
				UNION ALL SELECT k.label_id, 0, 0, count(*)::int FROM label_links k JOIN merge_requests x ON k.target_type = 'MergeRequest' AND x.id = k.target_id AND x.state_id = 1 AND `+mr+` GROUP BY 1`)
			if err != nil {
				return err
			}
			for _, m := range out {
				open, closed, merges := 0, 0, 0
				for _, n := range counts {
					if n.LabelID == m["id"] {
						open, closed, merges = open+n.Opened, closed+n.Closed, merges+n.Merge
					}
				}
				merge(m, M{"open_issues_count": open, "closed_issues_count": closed, "open_merge_requests_count": merges})
			}
		}
		return httpx.Slice(c, out)
	})
	s.owned("GET", "/labels/:name", "Labels", "A label, by id or by name", "", "Label", ReadProject, 0, func(c *C, o *owner) error {
		l, err := find(c, o)
		if err != nil {
			return err
		}
		return c.OK(view(o)(*l))
	})
	s.owned("POST", "/labels", "Labels", "Create a label", "name* string Name\ncolor* string #RRGGBB\ndescription string Description\npriority integer Priority, 0 is the highest", "Label", ReadProject, core.Developer, func(c *C, o *owner) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		color := colorOf(c.P.Str("color"))
		if color == "" {
			color = labelColor(name)
		}
		if !colorRe.MatchString(color) {
			return httpx.Invalid(M{"color": []string{"must be a valid color code"}})
		}
		kind := "ProjectLabel"
		if o.group != nil {
			kind = "GroupLabel"
		}
		ctx := c.R.Context()
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO labels (title, color, description, `+o.col()+`, type, created_at, updated_at) VALUES ($1, $2, nullif($3, ''), $4, $5, now(), now()) RETURNING id`, name, color, c.P.Str("description"), o.id(), kind).Scan(&id); err != nil {
				return err
			}
			if c.P.Str("priority") != "" && o.project != nil {
				_, err := tx.Exec(ctx, `INSERT INTO label_priorities (project_id, label_id, priority, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, o.id(), id, c.P.Int("priority", 0))
				return err
			}
			return nil
		})
		if db.UniqueViolation(err) {
			return httpx.Conflict("Label already exists")
		}
		if err != nil {
			return err
		}
		l, err := find(c, o)
		if err != nil {
			return err
		}
		return c.Created(view(o)(*l))
	})
	update := func(c *C, o *owner) error {
		l, err := find(c, o)
		if err != nil {
			return err
		}
		if o.group != nil && core.Deref(l.GroupID) != o.id() {
			return httpx.NotFound("Label")
		}
		ctx := c.R.Context()
		set := setter{table: "labels", key: "id", id: l.ID}
		if v := strings.TrimSpace(c.P.Str("new_name")); v != "" {
			set.add("title", v)
		}
		if v := colorOf(c.P.Str("color")); v != "" {
			if !colorRe.MatchString(v) {
				return httpx.Invalid(M{"color": []string{"must be a valid color code"}})
			}
			set.add("color", v)
		}
		set.str(c, "description", "description")
		set.bool(c, "archived", "archived")
		if len(set.cols) > 0 && l.GroupID != nil && o.project != nil {
			return httpx.Forbidden("this label belongs to a group")
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if len(set.cols) > 0 {
				set.add("updated_at", core.Now())
				if err := set.run(ctx, tx); err != nil {
					return err
				}
			}
			if o.project == nil || !c.P.Has("priority") {
				return nil
			}
			if _, err := tx.Exec(ctx, `DELETE FROM label_priorities WHERE project_id = $1 AND label_id = $2`, o.id(), l.ID); err != nil || c.P.Str("priority") == "" {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO label_priorities (project_id, label_id, priority, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, o.id(), l.ID, c.P.Int("priority", 0))
			return err
		}); err != nil {
			if db.UniqueViolation(err) {
				return httpx.Conflict("Label already exists")
			}
			return err
		}
		list, err := labels(c, o, "AND l.id = $4", l.ID)
		if err != nil || len(list) == 0 {
			return err
		}
		return c.OK(view(o)(list[0]))
	}
	remove := func(c *C, o *owner) error {
		l, err := find(c, o)
		if err != nil {
			return err
		}
		if l.GroupID != nil && o.project != nil {
			return httpx.Forbidden("this label belongs to a group")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM label_links WHERE label_id = $1`, l.ID); err != nil {
			return err
		}
		return s.deleted(c, "Label", `DELETE FROM labels WHERE id = $1`, l.ID)
	}
	const fields = "new_name string New name\ncolor string #RRGGBB\ndescription string Description\npriority integer Priority\narchived boolean Archived"
	s.owned("PUT", "/labels/:name", "Labels", "Change a label", fields, "Label", ReadProject, core.Developer, update)
	s.owned("PUT", "/labels", "Labels", "Change a label named in the parameters", "name* string Name\n"+fields, "Label", ReadProject, core.Developer, update)
	s.owned("DELETE", "/labels/:name", "Labels", "Delete a label", "", "", ReadProject, core.Developer, remove)
	s.owned("DELETE", "/labels", "Labels", "Delete a label named in the parameters", "name* string Name", "", ReadProject, core.Developer, remove)
	s.Add("PUT", "/projects/:id/labels/:name/promote", "Labels", "Make a project label a group label", "", "Label", s.project(Report, func(c *C, p *Project) error {
		o := &owner{project: p, level: p.Level}
		l, err := find(c, o)
		if err != nil {
			return err
		}
		if p.NamespaceKind != "Group" || l.ProjectID == nil {
			return httpx.BadRequest("Failed to promote project label to group label")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE labels SET project_id = NULL, group_id = $2, type = 'GroupLabel', updated_at = now() WHERE id = $1`, l.ID, p.NamespaceID); err != nil {
			if db.UniqueViolation(err) {
				return httpx.BadRequest("Failed to promote project label to group label")
			}
			return err
		}
		l.ProjectID, l.GroupID = nil, &p.NamespaceID
		return c.OK(view(o)(*l))
	}))
	for name, on := range map[string]bool{"subscribe": true, "unsubscribe": false} {
		s.owned("POST", "/labels/:name/"+name, "Labels", map[bool]string{true: "Follow", false: "Stop following"}[on]+" a label", "", "Label", ReadProject, core.Guest, func(c *C, o *owner) error {
			l, err := find(c, o)
			if err != nil {
				return err
			}
			if _, err := s.Pool.Exec(c.R.Context(), `WITH d AS (DELETE FROM subscriptions WHERE user_id = $1 AND subscribable_type = 'Label' AND subscribable_id = $2)
				SELECT 1`, o.user().ID, l.ID); err != nil {
				return err
			}
			if on {
				if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO subscriptions (user_id, subscribable_type, subscribable_id, subscribed, created_at, updated_at) VALUES ($1, 'Label', $2, true, now(), now())`, o.user().ID, l.ID); err != nil {
					return err
				}
			}
			l.Subscribed = on
			return c.Created(view(o)(*l))
		})
	}
}

func (s *API) milestoneRoutes() {
	find := func(c *C, o *owner) (*milestone, error) {
		id, err := c.ID("milestone_id")
		if err != nil {
			return nil, err
		}
		w := &core.Where{}
		w.Add("m.id = ? AND m."+o.col()+" = ?", id, o.id())
		list, err := s.milestones(c.R.Context(), w, "")
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, httpx.NotFound("Milestone")
		}
		return &list[0], nil
	}
	s.owned("GET", "/milestones", "Milestones", "List the milestones", "state active|closed State\ntitle string Exact title\nsearch string Text\niids integer[] Numbers\ninclude_ancestors boolean With the ones of the parent groups", "Milestone[]", ReadProject, 0, func(c *C, o *owner) error {
		w := &core.Where{}
		if c.P.Bool("include_ancestors", c.P.Bool("include_parent_milestones", false)) {
			if o.project != nil {
				w.Add("m.project_id = ? OR m.group_id = ANY(?)", o.id(), o.groups())
			} else {
				w.Add("m.group_id = ANY(?)", o.groups())
			}
		} else {
			w.Add("m."+o.col()+" = ?", o.id())
		}
		if v := c.P.Str("state"); v == "active" || v == "closed" {
			w.Add("coalesce(m.state, 'active') = ?", v)
		}
		if v := c.P.Str("title"); v != "" {
			w.Add("m.title = ?", v)
		}
		if v := c.P.Str("search"); v != "" {
			w.Add("m.title ILIKE ? OR m.description ILIKE ?", core.Like(v), core.Like(v))
		}
		if v := c.P.Ints("iids"); len(v) > 0 {
			w.Add("m.iid = ANY(?)", v)
		}
		list, err := s.milestones(c.R.Context(), w, "ORDER BY m.due_date NULLS LAST, m.id DESC")
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, s.milestoneView))
	})
	s.owned("GET", "/milestones/:milestone_id", "Milestones", "A milestone", "", "Milestone", ReadProject, 0, func(c *C, o *owner) error {
		m, err := find(c, o)
		if err != nil {
			return err
		}
		return c.OK(s.milestoneView(*m))
	})
	const fields = "description string Markdown\ndue_date date Due date\nstart_date date Start date"
	s.owned("POST", "/milestones", "Milestones", "Create a milestone", "title* string Title\n"+fields, "Milestone", ReadProject, core.Planner, func(c *C, o *owner) error {
		title, err := need(c, "title")
		if err != nil {
			return err
		}
		if err := datesInOrder(c, nil, nil); err != nil {
			return err
		}
		ctx := c.R.Context()
		var id int64
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			if n, err := core.One[int](ctx, tx, `SELECT count(*) FROM milestones WHERE title = $1 AND `+o.col()+` = $2`, title, o.id()); err != nil || n > 0 {
				if n > 0 {
					return httpx.Invalid(M{"title": []string{"has already been taken"}})
				}
				return err
			}
			scope := "project_id"
			if o.group != nil {
				scope = "namespace_id"
			}
			iid, err := db.NextIID(ctx, tx, scope, o.id(), db.IIDMilestones, "milestones", o.col(), o.id())
			if err != nil {
				return err
			}
			return tx.QueryRow(ctx, `INSERT INTO milestones (title, description, `+o.col()+`, iid, state, due_date, start_date, created_at, updated_at) VALUES ($1, $2, $3, $4, 'active', $5, $6, now(), now()) RETURNING id`,
				title, c.P.Str("description"), o.id(), iid, httpx.ParseTime(c.P.Str("due_date")), httpx.ParseTime(c.P.Str("start_date"))).Scan(&id)
		})
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("m.id = ?", id)
		list, err := s.milestones(ctx, w, "")
		if err != nil || len(list) == 0 {
			return err
		}
		return c.Created(s.milestoneView(list[0]))
	})
	s.owned("PUT", "/milestones/:milestone_id", "Milestones", "Change a milestone", "title string Title\n"+fields+"\nstate_event close|activate Close or reopen", "Milestone", ReadProject, core.Planner, func(c *C, o *owner) error {
		m, err := find(c, o)
		if err != nil {
			return err
		}
		if err := datesInOrder(c, m.StartDate, m.DueDate); err != nil {
			return err
		}
		set := setter{table: "milestones", key: "id", id: m.ID}
		if v := strings.TrimSpace(c.P.Str("title")); v != "" {
			set.add("title", v)
		}
		set.str(c, "description", "description")
		set.date(c, "due_date", "due_date")
		set.date(c, "start_date", "start_date")
		if v, ok := map[string]string{"close": "closed", "activate": "active"}[c.P.Str("state_event")]; ok {
			set.add("state", v)
		}
		set.add("title_html", nil)
		set.add("description_html", nil)
		set.add("updated_at", core.Now())
		if err := set.run(c.R.Context(), s.Pool); err != nil {
			return err
		}
		if m, err = find(c, o); err != nil {
			return err
		}
		return c.OK(s.milestoneView(*m))
	})
	s.owned("DELETE", "/milestones/:milestone_id", "Milestones", "Delete a milestone", "", "", ReadProject, core.Planner, func(c *C, o *owner) error {
		m, err := find(c, o)
		if err != nil {
			return err
		}
		return s.deleted(c, "Milestone", `DELETE FROM milestones WHERE id = $1`, m.ID)
	})
	s.owned("GET", "/milestones/:milestone_id/issues", "Milestones", "The issues of a milestone", "", "Issue[]", ReadProject, 0, func(c *C, o *owner) error {
		m, err := find(c, o)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("i.milestone_id = ?", m.ID)
		return s.listIssues(c, w)
	})
	s.owned("GET", "/milestones/:milestone_id/merge_requests", "Milestones", "The merge requests of a milestone", "", "MergeRequest[]", ReadProject, 0, func(c *C, o *owner) error {
		m, err := find(c, o)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("m.milestone_id = ?", m.ID)
		return s.listMerges(c, w)
	})
}

type boardList struct {
	ID       int64
	BoardID  int64
	LabelID  *int64
	Position *int
	ListType int
	MaxIssue int
}

func (s *API) boardRoutes() {
	type board struct {
		ID          int64
		Name        string
		HideBacklog bool
		HideClosed  bool
		MilestoneID *int64
		ProjectID   *int64
		GroupID     *int64
	}
	lists := func(ctx context.Context, boards ...int64) (map[int64][]M, error) {
		rows, err := core.Rows[boardList](ctx, s.Pool, `SELECT id, board_id, label_id, position, list_type, coalesce(max_issue_count, 0) max_issue FROM lists WHERE board_id = ANY($1) AND list_type = 1 ORDER BY position, id`, boards)
		if err != nil {
			return nil, err
		}
		labels, err := core.Rows[label](ctx, s.Pool, `SELECT id, title, color, description, project_id, group_id, archived, lock_on_merge, NULL::int priority, false subscribed FROM labels WHERE id = ANY($1)`, views(rows, func(l boardList) int64 { return core.Deref(l.LabelID) }))
		if err != nil {
			return nil, err
		}
		out := map[int64][]M{}
		for _, r := range rows {
			for _, l := range labels {
				if l.ID == core.Deref(r.LabelID) {
					out[r.BoardID] = append(out[r.BoardID], M{"id": r.ID, "label": l.basic(), "position": r.Position, "max_issue_count": r.MaxIssue, "max_issue_weight": 0, "limit_metric": nil})
				}
			}
		}
		return out, nil
	}
	fetch := func(c *C, o *owner, id int64) ([]M, error) {
		ctx := c.R.Context()
		rows, err := core.Rows[board](ctx, s.Pool, `SELECT id, name, hide_backlog_list hide_backlog, hide_closed_list hide_closed, milestone_id, project_id, group_id FROM boards WHERE `+o.col()+` = $1 AND ($2 = 0 OR id = $2) ORDER BY lower(name), id`, o.id(), id)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 && id == 0 { // like GitLab, the first visit creates a board
			if _, err := s.Pool.Exec(ctx, `INSERT INTO boards (name, `+o.col()+`, created_at, updated_at) VALUES ('Development', $1, now(), now())`, o.id()); err != nil {
				return nil, err
			}
			rows, err = core.Rows[board](ctx, s.Pool, `SELECT id, name, hide_backlog_list hide_backlog, hide_closed_list hide_closed, milestone_id, project_id, group_id FROM boards WHERE `+o.col()+` = $1`, o.id())
			if err != nil {
				return nil, err
			}
		}
		all, err := lists(ctx, views(rows, func(b board) int64 { return b.ID })...)
		if err != nil {
			return nil, err
		}
		return views(rows, func(b board) M {
			l := all[b.ID]
			if l == nil {
				l = []M{}
			}
			m := M{"id": b.ID, "name": b.Name, "hide_backlog_list": b.HideBacklog, "hide_closed_list": b.HideClosed, "lists": l, "milestone": nil}
			if o.project != nil {
				m["project"] = s.simpleProject(ctx, o.project.Project)
			} else {
				m["group"], m["project"] = M{"id": o.group.ID, "name": o.group.Name, "web_url": s.WebURL("groups/%s", o.group.FullPath)}, nil
			}
			return m
		}), nil
	}
	one := func(c *C, o *owner) (M, error) {
		id, err := c.ID("board_id")
		if err != nil {
			return nil, err
		}
		l, err := fetch(c, o, id)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, httpx.NotFound("Board")
		}
		return l[0], nil
	}
	list := func(c *C, o *owner) (M, error) {
		b, err := one(c, o)
		if err != nil {
			return nil, err
		}
		id, err := c.ID("list_id")
		if err != nil {
			return nil, err
		}
		for _, l := range b["lists"].([]M) {
			if l["id"] == id {
				return l, nil
			}
		}
		return nil, httpx.NotFound("List")
	}
	s.owned("GET", "/boards", "Boards", "List the boards", "", "Board[]", ReadIssues, 0, func(c *C, o *owner) error {
		l, err := fetch(c, o, 0)
		if err != nil {
			return err
		}
		return httpx.Slice(c, l)
	})
	s.owned("GET", "/boards/:board_id", "Boards", "A board", "", "Board", ReadIssues, 0, func(c *C, o *owner) error {
		b, err := one(c, o)
		if err != nil {
			return err
		}
		return c.OK(b)
	})
	s.owned("POST", "/boards", "Boards", "Create a board", "name* string Name", "Board", ReadIssues, core.Planner, func(c *C, o *owner) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		id, err := core.One[int64](c.R.Context(), s.Pool, `INSERT INTO boards (name, `+o.col()+`, created_at, updated_at) VALUES ($1, $2, now(), now()) RETURNING id`, name, o.id())
		if err != nil {
			return err
		}
		l, err := fetch(c, o, id)
		if err != nil || len(l) == 0 {
			return err
		}
		return c.Created(l[0])
	})
	s.owned("PUT", "/boards/:board_id", "Boards", "Change a board", "name string Name\nhide_backlog_list boolean Hide the open list\nhide_closed_list boolean Hide the closed list", "Board", ReadIssues, core.Planner, func(c *C, o *owner) error {
		b, err := one(c, o)
		if err != nil {
			return err
		}
		set := setter{table: "boards", key: "id", id: b["id"].(int64)}
		if v := strings.TrimSpace(c.P.Str("name")); v != "" {
			set.add("name", v)
		}
		set.bool(c, "hide_backlog_list", "hide_backlog_list")
		set.bool(c, "hide_closed_list", "hide_closed_list")
		set.add("updated_at", core.Now())
		if err := set.run(c.R.Context(), s.Pool); err != nil {
			return err
		}
		if b, err = one(c, o); err != nil {
			return err
		}
		return c.OK(b)
	})
	s.owned("DELETE", "/boards/:board_id", "Boards", "Delete a board", "", "", ReadIssues, core.Planner, func(c *C, o *owner) error {
		b, err := one(c, o)
		if err != nil {
			return err
		}
		return s.deleted(c, "Board", `DELETE FROM boards WHERE id = $1`, b["id"])
	})
	s.owned("GET", "/boards/:board_id/lists", "Boards", "The lists of a board", "", "BoardList[]", ReadIssues, 0, func(c *C, o *owner) error {
		b, err := one(c, o)
		if err != nil {
			return err
		}
		return httpx.Slice(c, b["lists"].([]M))
	})
	s.owned("GET", "/boards/:board_id/lists/:list_id", "Boards", "A list", "", "BoardList", ReadIssues, 0, func(c *C, o *owner) error {
		l, err := list(c, o)
		if err != nil {
			return err
		}
		return c.OK(l)
	})
	s.owned("POST", "/boards/:board_id/lists", "Boards", "Add the list of a label", "label_id* integer Label", "BoardList", ReadIssues, core.Planner, func(c *C, o *owner) error {
		b, err := one(c, o)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		var project int64
		if o.project != nil {
			project = o.id()
		}
		id, err := core.One[int64](ctx, s.Pool, `INSERT INTO lists (board_id, label_id, list_type, position, `+o.col()+`, created_at, updated_at)
			SELECT $1::bigint, l.id, 1, coalesce((SELECT max(position) + 1 FROM lists WHERE board_id = $1 AND list_type = 1), 0), $3, now(), now() FROM labels l WHERE l.id = $2 AND (l.project_id = $4 OR l.group_id = ANY($5)) RETURNING id`, b["id"], c.P.Int64("label_id", 0), o.id(), project, o.groups())
		switch {
		case db.NotFound(err):
			return httpx.BadRequest("Label not found!")
		case db.UniqueViolation(err):
			return httpx.BadRequest("Label has already been taken")
		case err != nil:
			return err
		}
		all, err := lists(ctx, b["id"].(int64))
		if err != nil {
			return err
		}
		for _, l := range all[b["id"].(int64)] {
			if l["id"] == id {
				return c.Created(l)
			}
		}
		return httpx.NotFound("List")
	})
	s.owned("PUT", "/boards/:board_id/lists/:list_id", "Boards", "Move a list", "position* integer Position, from 0", "BoardList", ReadIssues, core.Planner, func(c *C, o *owner) error {
		l, err := list(c, o)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		pos := c.P.Int("position", 0)
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			ids, err := core.Col[int64](ctx, tx, `SELECT id FROM lists WHERE board_id = (SELECT board_id FROM lists WHERE id = $1) AND list_type = 1 AND id <> $1 ORDER BY position, id`, l["id"])
			if err != nil {
				return err
			}
			pos = min(max(pos, 0), len(ids))
			ids = append(ids[:pos:pos], append([]int64{l["id"].(int64)}, ids[pos:]...)...)
			for n, id := range ids {
				if _, err := tx.Exec(ctx, `UPDATE lists SET position = $2, updated_at = now() WHERE id = $1`, id, n); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		l["position"] = pos
		return c.OK(l)
	})
	s.owned("DELETE", "/boards/:board_id/lists/:list_id", "Boards", "Remove a list", "", "", ReadIssues, core.Planner, func(c *C, o *owner) error {
		l, err := list(c, o)
		if err != nil {
			return err
		}
		return s.deleted(c, "List", `DELETE FROM lists WHERE id = $1`, l["id"])
	})
}

// datesInOrder refuses a due date which isn't after the start date.
func datesInOrder(c *C, start, due *time.Time) error {
	if c.P.Has("start_date") {
		start = httpx.ParseTime(c.P.Str("start_date"))
	}
	if c.P.Has("due_date") {
		due = httpx.ParseTime(c.P.Str("due_date"))
	}
	if start != nil && due != nil && !due.After(*start) {
		return httpx.Invalid(M{"due_date": []string{"must be greater than start date"}})
	}
	return nil
}
