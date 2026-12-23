package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

func asText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// trimFloat writes an id read from JSON.
func trimFloat(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatInt(int64(f), 10)
	}
	return asText(v)
}

type todo struct {
	ID                 int64
	ProjectID, GroupID *int64
	TargetID           *int64
	TargetType         string
	AuthorID           int64
	Action             int
	State              string
	CreatedAt          *time.Time
	UpdatedAt          *time.Time
	NoteID             *int64
	NoteBody           *string
}

var todoActions = map[int]string{1: "assigned", 2: "mentioned", 3: "build_failed", 4: "marked", 5: "approval_required", 6: "unmergeable", 7: "directly_addressed", 8: "merge_train_removed", 9: "review_requested", 10: "member_access_requested", 11: "review_submitted"}

func (s *API) todos(ctx context.Context, u *core.User, state, tail string) ([]M, error) {
	return s.todosWhere(ctx, []any{u.ID, state}, tail)
}

func (s *API) todosWhere(ctx context.Context, args []any, tail string) ([]M, error) {
	list, err := core.Rows[todo](ctx, s.Pool, `SELECT t.id, t.project_id, t.group_id, t.target_id, t.target_type, t.author_id, t.action, t.state, t.created_at, t.updated_at, t.note_id, n.note note_body
		FROM todos t LEFT JOIN notes n ON n.id = t.note_id WHERE t.user_id = $1 AND t.state = $2 `+tail, args...)
	if err != nil {
		return nil, err
	}
	users, err := s.UsersByID(ctx, views(list, func(t todo) int64 { return t.AuthorID }))
	if err != nil {
		return nil, err
	}
	targets := map[string]M{}
	issues, merges, projects := []int64{}, []int64{}, []int64{}
	for _, t := range list {
		switch t.TargetType {
		case issueKind, "WorkItem":
			issues = append(issues, core.Deref(t.TargetID))
		case mrKind:
			merges = append(merges, core.Deref(t.TargetID))
		}
		projects = append(projects, core.Deref(t.ProjectID))
	}
	w := &core.Where{}
	w.Add("i.id = ANY(?)", issues)
	is, err := s.issues(ctx, w, "")
	if err != nil {
		return nil, err
	}
	iv, err := s.issueViews(ctx, is, false)
	if err != nil {
		return nil, err
	}
	for _, v := range iv {
		targets[fmt.Sprint(issueKind, v["id"])] = v
	}
	w = &core.Where{}
	w.Add("m.id = ANY(?)", merges)
	ms, err := s.merges(ctx, w, "")
	if err != nil {
		return nil, err
	}
	mv, err := s.mergeViews(ctx, ms, false)
	if err != nil {
		return nil, err
	}
	for _, v := range mv {
		targets[fmt.Sprint(mrKind, v["id"])] = v
	}
	w = &core.Where{}
	w.Add("p.id = ANY(?)", projects)
	ps, err := s.Projects(ctx, w, "")
	if err != nil {
		return nil, err
	}
	return views(list, func(t todo) M {
		target := targets[fmt.Sprint(strings.Replace(t.TargetType, "WorkItem", issueKind, 1), core.Deref(t.TargetID))]
		body, link := "", ""
		if target != nil {
			body, link = asText(target["title"]), asText(target["web_url"])
		}
		if t.NoteID != nil {
			body = core.Deref(t.NoteBody)
			link += "#note_" + strconv.FormatInt(*t.NoteID, 10)
		}
		m := M{"id": t.ID, "author": s.person(users, &t.AuthorID), "action_name": todoActions[t.Action], "target_type": t.TargetType, "target": target, "target_url": link, "body": body, "state": t.State, "created_at": httpx.Time(t.CreatedAt), "updated_at": httpx.Time(t.UpdatedAt)}
		for _, p := range ps {
			if p.ID == core.Deref(t.ProjectID) {
				m["project"] = M{"id": p.ID, "description": p.Description, "name": p.Name, "name_with_namespace": p.FullName, "path": p.Path, "path_with_namespace": p.FullPath, "created_at": httpx.Time(p.CreatedAt)}
			}
		}
		return m
	}), nil
}

type event struct {
	ID           int64
	ProjectID    *int64
	Action       int
	TargetID     *int64
	TargetType   *string
	AuthorID     int64
	CreatedAt    *time.Time
	CommitCount  *int64
	PushAction   *int16
	RefType      *int16
	CommitFrom   []byte
	CommitTo     []byte
	Ref          *string
	CommitTitle  *string
	IID          *int64 `db:"iid"`
	Title        *string
	NoteType     *string
	NoteBody     *string
	Path         *string
	ProjectName  *string
	Confidential bool
}

var eventNames = map[int]string{1: "opened", 2: "updated", 3: "closed", 4: "reopened", 5: "pushed to", 6: "commented on", 7: "accepted", 8: "joined", 9: "left", 10: "deleted", 11: "removed due to membership expiration from", 12: "approved"}

// events lists the activity of the projects the caller may see.
func (s *API) events(c *C, w *core.Where) error {
	ctx, u, pg := c.R.Context(), core.AuthOf(c).User, c.Page()
	if u == nil || !u.Admin {
		v := &core.Where{}
		core.VisibleProjects(v, u)
		w.Add("e.project_id IN (SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE "+v.Raw()+")", v.Args...)
		var id int64
		if u != nil {
			id = u.ID
		}
		// The titles of confidential issues and the private features stay hidden.
		w.Add("NOT coalesce(i.confidential, false) AND NOT coalesce(ni.confidential, false) AND NOT coalesce(nt.confidential, nt.internal, false) AND (SELECT (i.id IS NULL AND ni.id IS NULL OR f.issues_access_level >= 20) AND (m.id IS NULL AND nm.id IS NULL OR f.merge_requests_access_level >= 20) FROM project_features f WHERE f.project_id = e.project_id) OR e.author_id = ? OR e.project_id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= 15)", id, id)
		w.Add("(e.action <> 5 OR (SELECT f.repository_access_level FROM project_features f WHERE f.project_id = e.project_id) >= 20) OR e.project_id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= 20)", id)
	}
	if v := c.P.Str("action"); v != "" {
		for n, name := range map[int]string{1: "created", 2: "updated", 3: "closed", 4: "reopened", 5: "pushed", 6: "commented", 7: "merged", 8: "joined", 9: "left", 10: "destroyed", 12: "approved"} {
			if name == v {
				w.Add("e.action = ?", n)
			}
		}
	}
	if v := map[string]string{"issue": "Issue", "milestone": "Milestone", "merge_request": "MergeRequest", "note": "Note", "project": "Project", "snippet": "Snippet", "user": "User"}[c.P.Str("target_type")]; v != "" {
		w.Add("e.target_type LIKE '%' || ?", v)
	}
	if t := httpx.ParseTime(c.P.Str("before")); t != nil {
		w.Add("e.created_at < ?", *t)
	}
	if t := httpx.ParseTime(c.P.Str("after")); t != nil {
		w.Add("e.created_at >= ?", t.AddDate(0, 0, 1))
	}
	dir := "DESC"
	if c.P.Str("sort") == "asc" {
		dir = "ASC"
	}
	list, err := core.Rows[event](ctx, s.Pool, `SELECT e.id, e.project_id, e.action, e.target_id, e.target_type, e.author_id, e.created_at, y.commit_count, y.action push_action, y.ref_type, y.commit_from, y.commit_to, y.ref, y.commit_title,
		coalesce(i.iid, m.iid, ni.iid, nm.iid)::bigint iid, coalesce(i.title, m.title, ni.title, nm.title) title, nt.noteable_type note_type, nt.note note_body, r.path, r.name project_name, coalesce(i.confidential, ni.confidential, false) confidential
		FROM events e LEFT JOIN push_event_payloads y ON y.event_id = e.id LEFT JOIN issues i ON e.target_type IN ('Issue', 'WorkItem') AND i.id = e.target_id LEFT JOIN merge_requests m ON e.target_type = 'MergeRequest' AND m.id = e.target_id
		LEFT JOIN notes nt ON e.target_type LIKE '%Note' AND nt.id = e.target_id LEFT JOIN issues ni ON nt.noteable_type = 'Issue' AND ni.id = nt.noteable_id LEFT JOIN merge_requests nm ON nt.noteable_type = 'MergeRequest' AND nm.id = nt.noteable_id
		LEFT JOIN routes r ON r.source_type = 'Project' AND r.source_id = e.project_id WHERE `+w.SQL()+fmt.Sprintf(` ORDER BY e.id %s LIMIT %d OFFSET %d`, dir, pg.PerPage, pg.Offset()), w.Args...)
	if err != nil {
		return err
	}
	users, err := s.UsersByID(ctx, views(list, func(e event) int64 { return e.AuthorID }))
	if err != nil {
		return err
	}
	c.W.Header().Set("X-Page", strconv.Itoa(pg.Page))
	c.W.Header().Set("X-Per-Page", strconv.Itoa(pg.PerPage))
	next := ""
	if len(list) == pg.PerPage {
		next = strconv.Itoa(pg.Page + 1)
	}
	c.W.Header().Set("X-Next-Page", next)
	return c.OK(views(list, func(e event) M {
		name := eventNames[e.Action]
		if e.Action == core.ActionCreated && e.TargetType == nil {
			name = "created"
		}
		m := M{"id": e.ID, "project_id": e.ProjectID, "action_name": name, "target_id": e.TargetID, "target_iid": e.IID, "target_type": e.TargetType, "author_id": e.AuthorID, "target_title": e.Title, "created_at": httpx.Time(e.CreatedAt), "author": s.person(users, &e.AuthorID), "imported": false, "imported_from": "none"}
		if u := users[e.AuthorID]; u != nil {
			m["author_username"] = u.Username
		}
		if e.Path != nil {
			m["project"] = M{"path_with_namespace": e.Path, "name_with_namespace": e.ProjectName}
		}
		if e.NoteBody != nil {
			m["note"] = M{"id": e.TargetID, "body": e.NoteBody, "noteable_type": e.NoteType, "noteable_iid": e.IID, "author": m["author"], "created_at": m["created_at"], "system": false}
		}
		if e.CommitCount != nil {
			action := map[int16]string{0: "created", 1: "removed", 2: "pushed"}[core.Deref(e.PushAction)]
			if action != "pushed" {
				m["action_name"] = map[string]string{"created": "pushed new", "removed": "deleted"}[action]
			}
			m["push_data"] = M{"commit_count": e.CommitCount, "action": action, "ref_type": map[int16]string{0: "branch", 1: "tag"}[core.Deref(e.RefType)], "commit_from": hexOrNil(e.CommitFrom), "commit_to": hexOrNil(e.CommitTo), "ref": e.Ref, "commit_title": e.CommitTitle, "ref_count": nil}
		}
		return m
	}))
}

func hexOrNil(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return fmt.Sprintf("%x", b)
}

// ActivityRoutes adds the events, the to-do list and the search.
func (s *API) ActivityRoutes() {
	const filters = "action string created, updated, closed, reopened, pushed, commented, merged...\ntarget_type issue|milestone|merge_request|note|project Target\nbefore date Before\nafter date After\nsort asc|desc Direction"
	s.Add("GET", "/events", "Activity", "My activity", "scope all With the one of my projects\n"+filters, "Event[]", s.signedIn(func(c *C, u *core.User) error {
		w := &core.Where{}
		if c.P.Str("scope") == "all" {
			w.Add("e.author_id = ? OR e.project_id IN (SELECT id FROM gitness_member_projects(?))", u.ID, u.ID)
		} else {
			w.Add("e.author_id = ?", u.ID)
		}
		return s.events(c, w)
	}))
	s.Add("GET", "/users/:id/events", "Activity", "The activity of a user", filters, "Event[]", func(c *C) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("e.author_id = ?", u.ID)
		return s.events(c, w)
	})
	s.Add("GET", "/projects/:id/events", "Activity", "The activity of a project", filters, "Event[]", s.project(ReadProject, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("e.project_id = ?", p.ID)
		return s.events(c, w)
	}))
	s.Add("GET", "/v1/groups/:id/events", "Activity", "The activity of a group", filters, "Event[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		w.Add("e.project_id IN (SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE n.traversal_ids @> ARRAY[?::bigint])", g.ID)
		return s.events(c, w)
	}))
	s.Add("GET", "/todos", "Activity", "My to-do list", "state pending|done State\naction string assigned, mentioned, build_failed, marked, review_requested...\ntype Issue|MergeRequest Target\nproject_id integer Project", "Todo[]", s.signedIn(func(c *C, u *core.User) error {
		ctx, pg := c.R.Context(), c.Page()
		state := "pending"
		if c.P.Str("state") == "done" {
			state = "done"
		}
		w := &core.Where{Args: []any{u.ID, state}}
		for n, name := range todoActions {
			if name == c.P.Str("action") {
				w.Add("t.action = ?", n)
			}
		}
		if v := c.P.Str("type"); v != "" {
			w.Add("t.target_type = ?", v)
		}
		if v := c.P.Int64("project_id", 0); v > 0 {
			w.Add("t.project_id = ?", v)
		}
		cond := ""
		if len(w.Args) > 2 {
			cond = "AND " + w.SQL()
		}
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM todos t WHERE t.user_id = $1 AND t.state = $2 `+cond, w.Args...)
		if err != nil {
			return err
		}
		list, err := s.todosWhere(ctx, w.Args, cond+fmt.Sprintf(" ORDER BY t.id DESC LIMIT %d OFFSET %d", pg.PerPage, pg.Offset()))
		if err != nil {
			return err
		}
		return c.Paginated(pg, total, list)
	}))
	s.Add("POST", "/todos/:todo_id/mark_as_done", "Activity", "Tick an entry of the to-do list", "", "Todo", s.signedIn(func(c *C, u *core.User) error {
		id, err := c.ID("todo_id")
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE todos SET state = 'done', updated_at = now() WHERE id = $1 AND user_id = $2`, id, u.ID); err != nil {
			return err
		}
		l, err := s.todos(c.R.Context(), u, "done", "AND t.id = "+strconv.FormatInt(id, 10))
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return httpx.NotFound("Todo")
		}
		return c.Created(l[0])
	}))
	s.Add("POST", "/todos/mark_as_done", "Activity", "Tick the whole to-do list", "", "", s.signedIn(func(c *C, u *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE todos SET state = 'done', updated_at = now() WHERE user_id = $1 AND state = 'pending'`, u.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/user_counts", "Activity", "My counters: to-do list, merge requests, issues", "", "object", s.signedIn(func(c *C, u *core.User) error {
		type row struct{ Data json.RawMessage }
		r, err := core.Row[row](c.R.Context(), s.Pool, `SELECT json_build_object('todos', (SELECT count(*) FROM todos WHERE user_id = $1 AND state = 'pending'),
			'assigned_issues', (SELECT count(*) FROM issue_assignees a JOIN issues i ON i.id = a.issue_id WHERE a.user_id = $1 AND i.state_id = 1),
			'assigned_merge_requests', (SELECT count(*) FROM merge_request_assignees a JOIN merge_requests m ON m.id = a.merge_request_id WHERE a.user_id = $1 AND m.state_id = 1),
			'merge_requests', (SELECT count(*) FROM merge_request_assignees a JOIN merge_requests m ON m.id = a.merge_request_id WHERE a.user_id = $1 AND m.state_id = 1),
			'review_requested_merge_requests', (SELECT count(*) FROM merge_request_reviewers a JOIN merge_requests m ON m.id = a.merge_request_id WHERE a.user_id = $1 AND m.state_id = 1)) AS data`, u.ID)
		if err != nil {
			return err
		}
		return c.OK(r.Data)
	}))

	search := func(scope func(c *C) (project *Project, group *Group, err error)) httpx.Handler {
		return func(c *C) error {
			p, g, err := scope(c)
			if err != nil {
				return err
			}
			term, err := need(c, "search")
			if err != nil {
				return err
			}
			ctx, u := c.R.Context(), core.AuthOf(c).User
			w := &core.Where{}
			within := func(col string) {
				switch {
				case p != nil:
					w.Add(col+" = ?", p.ID)
				case g != nil:
					w.Add("n.traversal_ids @> ARRAY[?::bigint]", g.ID)
				}
			}
			switch c.P.Str("scope") {
			case "projects":
				within("p.id")
				return s.listProjects(c, w)
			case "issues", "work_items":
				if n, ok := strings.CutPrefix(term, "#"); ok {
					delete(c.P, "search")
					c.P["iids"] = n
				}
				within("i.project_id")
				return s.listIssues(c, w)
			case "merge_requests":
				if n, ok := strings.CutPrefix(term, "!"); ok {
					delete(c.P, "search")
					c.P["iids"] = n
				}
				within("m.target_project_id")
				return s.listMerges(c, w)
			case "milestones":
				v := &core.Where{}
				core.VisibleProjects(v, u)
				w.Add("m.title ILIKE ? AND m.project_id IS NOT NULL", core.Like(term))
				w.Add("m.project_id IN (SELECT p.id FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE "+v.Raw()+")", v.Args...)
				if p != nil {
					w.Add("m.project_id = ?", p.ID)
				}
				list, err := s.milestones(ctx, w, "ORDER BY m.id DESC LIMIT 500")
				if err != nil {
					return err
				}
				return httpx.Slice(c, views(list, s.milestoneView))
			case "users":
				if u == nil {
					return httpx.Unauthorized()
				}
				w.Add("u.user_type = 0 AND u.state = 'active' AND (u.name ILIKE ? OR u.username ILIKE ?)", core.Like(term), core.Like(term))
				list, err := s.FindUsers(ctx, w, "ORDER BY u.name LIMIT 500")
				if err != nil {
					return err
				}
				return httpx.Slice(c, views(list, func(x core.User) M { return s.UserView(&x) }))
			case "blobs", "commits":
				if p == nil {
					return httpx.BadRequest("Scope supported only with advanced search or exact code search")
				}
				if !p.Can(ReadCode) {
					return httpx.Forbidden("")
				}
				repo := s.Repo(p.Project)
				if repo.IsEmpty(ctx) {
					return httpx.Slice(c, []M{})
				}
				ref := s.ref(c, p, "ref")
				sha, err := repo.Resolve(ctx, ref)
				if err != nil {
					return httpx.NotFound("Ref")
				}
				if c.P.Str("scope") == "commits" {
					list, err := repo.Log(ctx, sha, gitx.LogOptions{Search: term, Limit: 500})
					if err != nil {
						return err
					}
					return httpx.Slice(c, views(list, func(x gitx.Commit) M { return s.commitView(p.Project, x, false) }))
				}
				return httpx.Slice(c, views(repo.Grep(ctx, sha, term, 500), func(m gitx.GrepMatch) M {
					return M{"basename": strings.TrimSuffix(m.Path, extOf(m.Path)), "data": m.Text, "path": m.Path, "filename": m.Path, "id": nil, "ref": ref, "startline": m.Line, "project_id": p.ID}
				}))
			}
			return httpx.BadRequest("scope does not have a valid value")
		}
	}
	const params = "scope* projects|issues|merge_requests|milestones|users|blobs|commits What to search\nsearch* string Text\nref string Branch, for blobs and commits"
	s.Add("GET", "/search", "Search", "Search the whole instance", params, "object[]", search(func(c *C) (*Project, *Group, error) { return nil, nil, nil }))
	s.Add("GET", "/groups/:id/search", "Search", "Search a group", params, "object[]", search(func(c *C) (*Project, *Group, error) {
		g, err := s.loadGroup(c, c.Param("id"))
		return nil, g, err
	}))
	s.Add("GET", "/projects/:id/search", "Search", "Search a project", params, "object[]", search(func(c *C) (*Project, *Group, error) {
		p, err := s.load(c, c.Param("id"))
		return p, nil, err
	}))
}

func extOf(p string) string {
	if i := strings.LastIndexByte(p, '.'); i > strings.LastIndexByte(p, '/') {
		return p[i:]
	}
	return ""
}
