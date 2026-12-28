package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

type issue struct {
	Issuable
	DueDate, StartDate    *time.Time
	ClosedAt              *time.Time
	ClosedByID, MovedToID *int64
	RelativePosition      *int
	WorkItemTypeID        int64
	NamespaceID           int64
	UpdatedByID           *int64
	LastEditedAt          *time.Time
	LastEditedByID        *int64
	DuplicatedToID        *int64
	MergeRequestsCount    int
}

// GitLab's own identifiers of the work item types.
var issueTypes = map[int64]string{1: "issue", 2: "incident", 3: "test_case", 4: "requirement", 5: "task", 9: "ticket"}

const issueSelect = `SELECT i.id, i.iid, i.project_id, coalesce(i.title, '') title, i.description, i.state_id, i.author_id, i.milestone_id, i.created_at, i.updated_at, coalesce(i.time_estimate, 0) time_estimate, i.discussion_locked,
	coalesce(i.lock_version, 0) lock_version, 'Issue' kind, i.confidential, i.due_date, i.start_date, i.closed_at, i.closed_by_id, i.moved_to_id, i.relative_position, i.work_item_type_id, i.namespace_id, i.updated_by_id, i.last_edited_at,
	i.last_edited_by_id, i.duplicated_to_id, (SELECT count(*) FROM merge_requests_closing_issues z WHERE z.issue_id = i.id)::int merge_requests_count
	FROM issues i JOIN projects p ON p.id = i.project_id JOIN namespaces n ON n.id = p.namespace_id `

func (s *API) issueViews(ctx context.Context, list []issue, details bool) ([]M, error) {
	base, extra := []*Issuable{}, []int64{}
	for i := range list {
		base = append(base, &list[i].Issuable)
		extra = append(extra, core.Deref(list[i].ClosedByID))
	}
	r, err := s.related(ctx, issueKind, base, extra...)
	if err != nil {
		return nil, err
	}
	return views(list, func(i issue) M {
		m := s.issuableView(&i.Issuable, r, details)
		kind := issueTypes[i.WorkItemTypeID]
		api := s.WebURL("api/v4/projects/%d", i.ProjectID)
		self := fmt.Sprintf("%s/issues/%d", api, i.IID)
		merge(m, M{"closed_at": httpx.Time(i.ClosedAt), "closed_by": s.person(r.users, i.ClosedByID), "issue_type": kind, "type": strings.ToUpper(kind), "confidential": i.Confidential, "due_date": httpx.Date(i.DueDate), "start_date": httpx.Date(i.StartDate),
			"merge_requests_count": i.MergeRequestsCount, "moved_to_id": i.MovedToID, "has_tasks": m["task_completion_status"].(M)["count"] != 0, "severity": "UNKNOWN", "service_desk_reply_to": nil, "relative_position": i.RelativePosition,
			"_links": M{"self": self, "notes": self + "/notes", "award_emoji": self + "/award_emoji", "project": api, "closed_as_duplicate_of": nil}})
		return m
	}), nil
}

func (s *API) issues(ctx context.Context, w *core.Where, tail string) ([]issue, error) {
	return core.Rows[issue](ctx, s.Pool, issueSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

func (s *API) issueByID(ctx context.Context, q db.Q, id int64) (*issue, error) {
	return core.Row[issue](ctx, q, issueSelect+`WHERE i.id = $1`, id)
}

// visibleIssues hides the projects and the confidential issues the caller can't see.
func visibleIssues(w *core.Where, u *core.User) {
	core.VisibleProjects(w, u)
	if u == nil {
		w.Add("NOT i.confidential AND (SELECT f.issues_access_level FROM project_features f WHERE f.project_id = p.id) >= 20")
	} else if !u.Admin {
		w.Add(`NOT i.confidential OR i.author_id = ? OR EXISTS (SELECT 1 FROM issue_assignees a WHERE a.issue_id = i.id AND a.user_id = ?) OR (n.type <> 'Group' AND n.owner_id = ?) OR p.id IN (SELECT id FROM gitness_member_projects(?) WHERE level >= 15)`, u.ID, u.ID, u.ID, u.ID)
		w.Add(`(SELECT f.issues_access_level FROM project_features f WHERE f.project_id = p.id) >= 20 OR (n.type <> 'Group' AND n.owner_id = ?) OR p.id IN (SELECT id FROM gitness_member_projects(?))`, u.ID, u.ID)
	}
}

func (s *API) listIssues(c *C, w *core.Where) error {
	ctx := c.R.Context()
	visibleIssues(w, core.AuthOf(c).User)
	w.Add("i.work_item_type_id IN (1, 2, 3, 4, 5, 9)")
	if err := s.filterIssuables(c, w, issueKind, "i"); err != nil {
		return err
	}
	if c.P.Has("confidential") {
		w.Add("i.confidential = ?", c.P.Bool("confidential", false))
	}
	if v := c.P.Str("issue_type"); v != "" {
		for id, name := range issueTypes {
			if name == v {
				w.Add("i.work_item_type_id = ?", id)
			}
		}
	}
	const inEpic = "EXISTS (SELECT 1 FROM work_item_parent_links l JOIN epics e ON e.issue_id = l.work_item_parent_id WHERE l.work_item_id = i.id"
	switch v := c.P.Str("epic_id"); strings.ToLower(v) {
	case "":
	case "none", "0":
		w.Add("NOT " + inEpic + ")")
	case "any":
		w.Add(inEpic + ")")
	default:
		w.Add(inEpic+" AND e.id = ?)", c.P.Int64("epic_id", 0))
	}
	today := time.Now().Truncate(24 * time.Hour)
	switch c.P.Str("due_date") {
	case "0":
		w.Add("i.due_date IS NULL")
	case "any":
		w.Add("i.due_date IS NOT NULL")
	case "overdue":
		w.Add("i.due_date < ?", today)
	case "today":
		w.Add("i.due_date = ?", today)
	case "tomorrow":
		w.Add("i.due_date = ?", today.AddDate(0, 0, 1))
	case "week":
		w.Add("date_trunc('week', i.due_date) = date_trunc('week', current_date)")
	case "month":
		w.Add("date_trunc('month', i.due_date) = date_trunc('month', current_date)")
	}
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM issues i JOIN projects p ON p.id = i.project_id JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	pg := c.Page()
	list, err := s.issues(ctx, w, issuableOrder(c, "i")+fmt.Sprintf(" LIMIT %d OFFSET %d", pg.PerPage, pg.Offset()))
	if err != nil {
		return err
	}
	out, err := s.issueViews(ctx, list, c.P.Bool("with_labels_details", false))
	if err != nil {
		return err
	}
	if err := s.addEpics(ctx, core.AuthOf(c).User, out); err != nil {
		return err
	}
	return c.Paginated(pg, total, out)
}

func (s *API) issueView(c *C, p *Project, iid int64) (M, error) {
	w := &core.Where{}
	w.Add("i.project_id = ? AND i.iid = ?", p.ID, iid)
	list, err := s.issues(c.R.Context(), w, "")
	if err != nil || len(list) == 0 {
		return nil, err
	}
	out, err := s.issueViews(c.R.Context(), list, false)
	if err != nil {
		return nil, err
	}
	if err := s.addEpics(c.R.Context(), p.User, out); err != nil {
		return nil, err
	}
	m := out[0]
	m["subscribed"] = s.subscribed(c.R.Context(), p.User, &list[0].Issuable)
	m["user"] = M{"can_update": p.mayEdit(&list[0].Issuable), "can_admin": p.Can(Report)}
	return m, nil
}

// issueHook sends the webhook of an issue.
func (s *API) issueHook(ctx context.Context, u *core.User, p *core.Project, id int64, action string, changes M) {
	i, err := s.issueByID(ctx, s.Pool, id)
	if err != nil || i == nil {
		s.Warn("issue webhook", err)
		return
	}
	attrs, extra, err := s.issueHookData(ctx, p, i)
	if err != nil {
		s.Warn("issue webhook", err)
		return
	}
	kind, event := "issues_events", "issue"
	if i.Confidential {
		kind, event = "confidential_issues_events", "confidential_issue"
	}
	attrs["action"] = action
	if changes == nil {
		changes = M{}
	}
	s.Hook(ctx, p, kind, merge(M{"object_kind": "issue", "event_type": event, "user": s.HookUser(u), "project": s.HookProject(ctx, p), "object_attributes": attrs, "labels": attrs["labels"], "changes": changes, "repository": s.HookRepository(p)}, extra))
}

func (s *API) issueHookData(ctx context.Context, p *core.Project, i *issue) (attrs, people M, err error) {
	r, err := s.related(ctx, issueKind, []*Issuable{&i.Issuable})
	if err != nil {
		return nil, nil, err
	}
	labels := views(r.labels[i.ID], label.hook)
	ids := r.assignees[i.ID]
	if ids == nil {
		ids = []int64{}
	}
	var first any
	people = M{}
	if len(ids) > 0 {
		first = ids[0]
		people["assignees"] = views(ids, func(id int64) M {
			if u := r.users[id]; u != nil {
				return s.HookUser(u)
			}
			return M{}
		})
	}
	kind := issueTypes[i.WorkItemTypeID]
	spent := r.spent[i.ID]
	return M{"id": i.ID, "iid": i.IID, "project_id": i.ProjectID, "title": i.Title, "description": i.Description, "author_id": i.AuthorID, "assignee_id": first, "assignee_ids": ids, "milestone_id": i.MilestoneID, "state_id": i.StateID, "state": i.State(),
		"created_at": hookTime(i.CreatedAt), "updated_at": hookTime(i.UpdatedAt), "closed_at": hookTime(i.ClosedAt), "last_edited_at": hookTime(i.LastEditedAt), "last_edited_by_id": i.LastEditedByID, "updated_by_id": i.UpdatedByID, "confidential": i.Confidential,
		"discussion_locked": i.DiscussionLocked, "due_date": httpx.Date(i.DueDate), "start_date": httpx.Date(i.StartDate), "moved_to_id": i.MovedToID, "duplicated_to_id": i.DuplicatedToID, "relative_position": i.RelativePosition,
		"time_estimate": i.TimeEstimate, "total_time_spent": spent, "time_change": 0, "human_time_estimate": humanTime(i.TimeEstimate), "human_total_time_spent": humanTime(spent), "human_time_change": nil, "type": strings.ToUpper(kind[:1]) + kind[1:],
		"severity": "unknown", "customer_relations_contacts": []any{}, "url": s.WebURL("%s/-/issues/%d", p.FullPath, i.IID), "labels": labels}, people, nil
}

// hookTime is the date format of GitLab's webhooks.
func hookTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func (s *API) assigneeParam(c *C) ([]int64, bool) {
	if c.P.Has("assignee_ids") {
		return c.P.Ints("assignee_ids"), true
	}
	if c.P.Has("assignee_id") {
		return c.P.Ints("assignee_id"), true
	}
	return nil, false
}

func (s *API) createIssue(c *C, p *Project) error {
	ctx, u := c.R.Context(), p.User
	title, err := need(c, "title")
	if err != nil {
		return err
	}
	if len([]rune(title)) > 255 {
		return httpx.Invalid(M{"title": []string{"is too long (maximum is 255 characters)"}})
	}
	kind := int64(1)
	for id, name := range issueTypes {
		if name == c.P.Str("issue_type") {
			kind = id
		}
	}
	mile, err := s.milestoneParam(ctx, p.Project, c.P.Int64("milestone_id", 0))
	if err != nil {
		return err
	}
	parent, err := s.epicParam(c, u, "epic_id")
	if err != nil {
		return err
	}
	created := core.Now()
	if t := httpx.ParseTime(c.P.Str("created_at")); t != nil && p.Can(Own) {
		created = *t
	}
	desc := c.P.StrPtr("description")
	i := &Issuable{ProjectID: p.ID, Title: title, Description: desc, StateID: 1, AuthorID: &u.ID, MilestoneID: mile, Kind: issueKind, Confidential: c.P.Bool("confidential", false)}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		if i.IID, err = db.NextIID(ctx, tx, "namespace_id", p.ProjectNamespaceID, db.IIDIssues, "issues", "project_id", p.ID); err != nil {
			return err
		}
		if v := c.P.Int64("iid", 0); v > 0 && p.Can(Own) {
			i.IID = v
		}
		// New issues go last on the boards.
		if err := tx.QueryRow(ctx, `INSERT INTO issues (title, description, author_id, project_id, namespace_id, namespace_traversal_ids, iid, milestone_id, confidential, due_date, start_date, work_item_type_id, state_id, created_at, updated_at, relative_position)
			VALUES ($1, $2, $3, $4::bigint, $5, $6, $7, $8, $9, $10, $11, $12, 1, $13, $13, coalesce((SELECT max(relative_position) FROM issues WHERE project_id = $4), 0) + 513) RETURNING id`,
			title, desc, u.ID, p.ID, p.ProjectNamespaceID, append(slices.Clone(p.TraversalIDs), p.ProjectNamespaceID), i.IID, mile, i.Confidential, httpx.ParseTime(c.P.Str("due_date")), httpx.ParseTime(c.P.Str("start_date")), kind, created).Scan(&i.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO issue_metrics (issue_id, created_at, updated_at, namespace_id, first_associated_with_milestone_at) VALUES ($1, now(), now(), $2, CASE WHEN $3::bigint IS NULL THEN NULL ELSE now() END)`, i.ID, p.ProjectNamespaceID, mile); err != nil {
			return err
		}
		if p.Can(Report) || i.AuthorID != nil {
			if _, err := s.applyLabels(c, tx, u, p, i); err != nil {
				return err
			}
			if ids, ok := s.assigneeParam(c); ok {
				added, _, err := s.setPeople(ctx, tx, u, p.Project, i, "issue_assignees", ids)
				if err != nil {
					return err
				}
				if err := s.todo(ctx, tx, p.Project, i, u.ID, todoAssigned, nil, added...); err != nil {
					return err
				}
			}
		}
		if parent != nil {
			if err := s.setIssueEpic(ctx, tx, p, i, parent); err != nil {
				return err
			}
		}
		if err := s.mention(ctx, tx, p.Project, i, u.ID, nil, core.Deref(desc)); err != nil {
			return err
		}
		return s.Event(ctx, tx, core.Event{Project: &p.ID, Author: u.ID, Action: core.ActionCreated, TargetType: issueKind, TargetID: i.ID})
	})
	if err != nil {
		if db.UniqueViolation(err) {
			return httpx.Conflict("Duplicated issue")
		}
		return err
	}
	s.Later(ctx, "issue_created", core.Task{User: u.ID, Project: p.ID, ID: i.ID, Text: core.Deref(desc)}.With(i))
	m, err := s.issueView(c, p, i.IID)
	if err != nil {
		return err
	}
	return c.Created(m)
}

// setIssueState closes or reopens an issue, and tells everyone.
func (s *API) setIssueState(ctx context.Context, u *core.User, p *core.Project, i *Issuable, state int, commit string) error {
	if i.StateID == state {
		return nil
	}
	event, action, verb := 5, core.ActionReopened, "reopen"
	if state == 2 {
		event, action, verb = 2, core.ActionClosed, "close"
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE issues SET state_id = $2::smallint, closed_at = CASE WHEN $2 = 2 THEN now() END, closed_by_id = CASE WHEN $2 = 2 THEN $3::bigint END, updated_at = now(), lock_version = coalesce(lock_version, 0) + 1 WHERE id = $1`, i.ID, state, u.ID); err != nil {
			return err
		}
		if err := s.stateEvent(ctx, tx, u, p, i, event, commit); err != nil {
			return err
		}
		if state == 2 {
			if _, err := tx.Exec(ctx, `UPDATE todos SET state = 'done', updated_at = now() WHERE target_type = 'Issue' AND target_id = $1 AND user_id = $2 AND state = 'pending'`, i.ID, u.ID); err != nil {
				return err
			}
		}
		return s.Event(ctx, tx, core.Event{Project: &p.ID, Author: u.ID, Action: action, TargetType: issueKind, TargetID: i.ID})
	}); err != nil {
		return err
	}
	old := i.StateID
	i.StateID = state
	s.Later(ctx, "issue_hook", core.Task{User: u.ID, Project: p.ID, ID: i.ID, Action: verb, Changes: M{"state_id": M{"previous": old, "current": state}}})
	return nil
}

func (s *API) updateIssue(c *C, p *Project, i *Issuable) error {
	ctx, u := c.R.Context(), p.User
	if !p.mayEdit(i) {
		return httpx.Forbidden("")
	}
	if c.P.Has("lock_version") && c.P.Int("lock_version", 0) != i.LockVersion {
		return httpx.Conflict("the issue has been changed by someone else")
	}
	changes, set := M{}, setter{table: "issues", key: "id", id: i.ID}
	change := func(name string, old, now any) { changes[name] = M{"previous": old, "current": now} }
	title := strings.TrimSpace(c.P.Str("title"))
	if c.P.Has("title") && title == "" {
		return httpx.Invalid(M{"title": []string{"can't be blank"}})
	}
	if title != "" && title != i.Title {
		change("title", i.Title, title)
		set.add("title", title)
		set.add("title_html", nil)
	}
	if c.P.Has("description") && c.P.Str("description") != core.Deref(i.Description) {
		change("description", i.Description, c.P.Str("description"))
		set.add("description", c.P.Str("description"))
		set.add("description_html", nil)
		set.add("last_edited_at", core.Now())
		set.add("last_edited_by_id", u.ID)
	}
	if c.P.Has("confidential") && c.P.Bool("confidential", false) != i.Confidential {
		if !p.Can(Report) {
			return httpx.Forbidden("")
		}
		change("confidential", i.Confidential, !i.Confidential)
		set.add("confidential", !i.Confidential)
	}
	set.bool(c, "discussion_locked", "discussion_locked")
	set.date(c, "due_date", "due_date")
	set.date(c, "start_date", "start_date")
	if v := c.P.Str("issue_type"); v != "" {
		for id, name := range issueTypes {
			if name == v {
				set.add("work_item_type_id", id)
			}
		}
	}
	mile := i.MilestoneID
	if c.P.Has("milestone_id") {
		var err error
		if mile, err = s.milestoneParam(ctx, p.Project, c.P.Int64("milestone_id", 0)); err != nil {
			return err
		}
		if core.Deref(mile) != core.Deref(i.MilestoneID) {
			change("milestone_id", i.MilestoneID, mile)
			set.add("milestone_id", mile)
		}
	}
	parent, err := s.epicParam(c, u, "epic_id")
	if err != nil {
		return err
	}
	set.add("updated_by_id", u.ID)
	set.add("updated_at", core.Now())
	set.add("lock_version", i.LockVersion+1)
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if err := set.run(ctx, tx); err != nil {
			return err
		}
		if err := s.milestoneEvent(ctx, tx, u, p.Project, i, i.MilestoneID, mile); err != nil {
			return err
		}
		if changes["title"] != nil {
			if err := s.systemNote(ctx, tx, u, p.Project, i, "title", "changed title from **"+i.Title+"** to **"+title+"**"); err != nil {
				return err
			}
		}
		if changes["description"] != nil {
			if err := s.systemNote(ctx, tx, u, p.Project, i, "description", "changed the description"); err != nil {
				return err
			}
			if err := s.mention(ctx, tx, p.Project, i, u.ID, nil, c.P.Str("description")); err != nil {
				return err
			}
		}
		if c.P.Has("epic_id") {
			if err := s.setIssueEpic(ctx, tx, p, i, parent); err != nil {
				return err
			}
		}
		if ids, ok := s.assigneeParam(c); ok {
			added, removed, err := s.setPeople(ctx, tx, u, p.Project, i, "issue_assignees", ids)
			if err != nil {
				return err
			}
			if len(added)+len(removed) > 0 {
				change("assignees", removed, added)
			}
			if err := s.todo(ctx, tx, p.Project, i, u.ID, todoAssigned, nil, added...); err != nil {
				return err
			}
		}
		old, err := s.labelsOf(ctx, tx, issueKind, []int64{i.ID})
		if err != nil {
			return err
		}
		changed, err := s.applyLabels(c, tx, u, p, i)
		if err != nil || !changed {
			return err
		}
		now, err := s.labelsOf(ctx, tx, issueKind, []int64{i.ID})
		change("labels", views(old[i.ID], label.hook), views(now[i.ID], label.hook))
		return err
	}); err != nil {
		return err
	}
	if len(changes) > 0 {
		s.Later(ctx, "issue_hook", core.Task{User: u.ID, Project: p.ID, ID: i.ID, Action: "update", Changes: changes})
	}
	if changes["description"] != nil {
		s.callAI(c, p, i, 0, i.AuthorID, core.Deref(i.Description), c.P.Str("description"))
	}
	switch c.P.Str("state_event") {
	case "close":
		if err := s.setIssueState(ctx, u, p.Project, i, 2, ""); err != nil {
			return err
		}
	case "reopen":
		if err := s.setIssueState(ctx, u, p.Project, i, 1, ""); err != nil {
			return err
		}
	}
	m, err := s.issueView(c, p, i.IID)
	if err != nil {
		return err
	}
	return c.OK(m)
}

// moveIssue changes the rank of an issue between two others.
func (s *API) moveIssue(ctx context.Context, i *Issuable, after, before int64) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		pos := func(id int64) (int, error) {
			if id == 0 {
				return 0, nil
			}
			return core.One[int](ctx, tx, `SELECT coalesce(relative_position, 0) FROM issues WHERE id = $1`, id)
		}
		for try := 0; ; try++ {
			lo, err := pos(after)
			if err != nil {
				return err
			}
			hi, err := pos(before)
			if err != nil {
				return err
			}
			switch {
			case before == 0:
				hi = lo + 1026
			case after == 0:
				lo = hi - 1026
			}
			if mid := lo + (hi-lo)/2; mid != lo && mid != hi && hi > lo || try > 0 {
				_, err := tx.Exec(ctx, `UPDATE issues SET relative_position = $2, updated_at = now() WHERE id = $1`, i.ID, mid)
				return err
			}
			// No room left between them: spread the issues of the project again.
			if _, err := tx.Exec(ctx, `UPDATE issues i SET relative_position = r.n * 513 FROM (SELECT id, row_number() OVER (ORDER BY relative_position NULLS LAST, id) n FROM issues WHERE project_id = $1) r WHERE r.id = i.id`, i.ProjectID); err != nil {
				return err
			}
		}
	})
}

const issueFilters = "state opened|closed|all State\nlabels string[] Labels, None or Any\nmilestone string Title of the milestone, None or Any\nscope created_by_me|assigned_to_me|all Scope\nauthor_id integer Author\nauthor_username string Author\nassignee_id string Assignee id, None or Any\nassignee_username string[] Assignee\nsearch string Text of the title and the description\nin title|description|title,description Where to search\niids integer[] Numbers\ndue_date 0|any|today|tomorrow|overdue|week|month Due date\nconfidential boolean Confidential only\nissue_type issue|incident|task Type\nepic_id string Global id of an epic, None or Any\ncreated_after datetime Created after\ncreated_before datetime Created before\nupdated_after datetime Changed after\nupdated_before datetime Changed before\norder_by created_at|updated_at|due_date|relative_position|title Order\nsort asc|desc Direction\nwith_labels_details boolean Whole labels instead of their names"

const issueFields = "description string Markdown\nlabels string[] Labels, separated by commas (developers, ignored for the others)\nassignee_ids integer[] Assignees\nmilestone_id integer Milestone (0: none)\ndue_date date Due date\nconfidential boolean Confidential\nissue_type issue|incident|task Type\nepic_id integer Global id of an epic (0: none)"

// IssueRoutes adds the issues.
func (s *API) IssueRoutes() {
	s.Add("GET", "/issues", "Issues", "List the issues of every project (default: mine)", issueFilters, "Issue[]", s.signedIn(func(c *C, u *core.User) error {
		if c.P.Str("scope") == "" {
			c.P["scope"] = "created_by_me"
		}
		return s.listIssues(c, &core.Where{})
	}))
	s.Add("GET", "/groups/:id/issues", "Issues", "List the issues of a group", issueFilters, "Issue[]", s.group(0, func(c *C, g *Group) error {
		w := &core.Where{}
		w.Add("n.traversal_ids @> ? AND NOT p.archived", []int64{g.ID})
		return s.listIssues(c, w)
	}))
	s.Add("GET", "/projects/:id/issues", "Issues", "List the issues of a project", issueFilters, "Issue[]", s.project(ReadIssues, func(c *C, p *Project) error {
		w := &core.Where{}
		w.Add("i.project_id = ?", p.ID)
		return s.listIssues(c, w)
	}))
	stats := func(scope func(c *C) (*core.Where, error)) httpx.Handler {
		return func(c *C) error {
			w, err := scope(c)
			if err != nil {
				return err
			}
			visibleIssues(w, core.AuthOf(c).User)
			delete(c.P, "state")
			if err := s.filterIssuables(c, w, issueKind, "i"); err != nil {
				return err
			}
			type row struct{ Everything, Closed, Opened int }
			r, err := core.Row[row](c.R.Context(), s.Pool, `SELECT count(*)::int everything, count(*) FILTER (WHERE i.state_id = 2)::int closed, count(*) FILTER (WHERE i.state_id = 1)::int opened FROM issues i JOIN projects p ON p.id = i.project_id JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL(), w.Args...)
			if err != nil {
				return err
			}
			return c.OK(M{"statistics": M{"counts": M{"all": r.Everything, "closed": r.Closed, "opened": r.Opened}}})
		}
	}
	s.Add("GET", "/issues_statistics", "Issues", "Count the issues by state", issueFilters, "object", stats(func(c *C) (*core.Where, error) { return &core.Where{}, nil }))
	s.Add("GET", "/projects/:id/issues_statistics", "Issues", "Count the issues of a project by state", issueFilters, "object", stats(func(c *C) (*core.Where, error) {
		p, err := s.load(c, c.Param("id"))
		if err != nil {
			return nil, err
		}
		w := &core.Where{}
		w.Add("i.project_id = ?", p.ID)
		return w, nil
	}))
	s.Add("GET", "/issues/:issue_id", "Issues", "An issue by its global id (administrators)", "", "Issue", s.admin(func(c *C, u *core.User) error {
		id, err := c.ID("issue_id")
		if err != nil {
			return err
		}
		i, err := s.issueByID(c.R.Context(), s.Pool, id)
		if err != nil {
			return err
		}
		if i == nil {
			return httpx.NotFound("Issue")
		}
		out, err := s.issueViews(c.R.Context(), []issue{*i}, false)
		if err != nil {
			return err
		}
		return c.OK(out[0])
	}))
	const one = "/projects/:id/issues/:issue_iid"
	s.Add("GET", one, "Issues", "An issue", "", "Issue", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		m, err := s.issueView(c, p, i.IID)
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("POST", "/projects/:id/issues", "Issues", "Create an issue", "title* string Title\n"+issueFields, "Issue", s.project(ReadIssues, func(c *C, p *Project) error {
		if p.User == nil {
			return httpx.Unauthorized()
		}
		if p.Archived {
			return httpx.Forbidden("")
		}
		return s.createIssue(c, p)
	}))
	s.Add("PUT", one, "Issues", "Change an issue", "title string Title\n"+issueFields+"\nadd_labels string[] Labels to add (developers)\nremove_labels string[] Labels to remove (developers)\nstate_event close|reopen Close or reopen\ndiscussion_locked boolean Only the members comment", "Issue", s.anIssuable(issueKind, s.updateIssue))
	s.Add("PUT", one+"/reorder", "Issues", "Move an issue on the boards", "move_after_id integer Global id of the issue to put it after\nmove_before_id integer Global id of the issue to put it before", "Issue", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		if !p.mayEdit(i) {
			return httpx.Forbidden("")
		}
		if err := s.moveIssue(c.R.Context(), i, c.P.Int64("move_after_id", 0), c.P.Int64("move_before_id", 0)); err != nil {
			return err
		}
		m, err := s.issueView(c, p, i.IID)
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("DELETE", one, "Issues", "Delete an issue", "", "", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		if !p.Can(Own) {
			return httpx.Forbidden("")
		}
		ctx := c.R.Context()
		if err := s.Tx(ctx, func(tx pgx.Tx) error { return deleteIssuable(ctx, tx, i) }); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", one+"/move", "Issues", "Move an issue to another project", "to_project_id* integer Project", "Issue", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		to, err := s.load(c, c.P.Str("to_project_id"))
		if err != nil {
			return err
		}
		if !p.Can(Report) || !to.Can(Report) || to.ID == p.ID {
			return httpx.BadRequest("Cannot move issue to project it originates from, or due to insufficient permissions!")
		}
		return s.copyIssue(c, p, to, i)
	}))
	s.Add("GET", one+"/related_merge_requests", "Issues", "The merge requests which mention the issue", "", "MergeRequest[]", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		w := &core.Where{}
		w.Add(`m.target_project_id = ? AND (m.id IN (SELECT merge_request_id FROM merge_requests_closing_issues WHERE issue_id = ?) OR m.iid = ANY (SELECT substring(note FROM '^mentioned in merge request !(\d+)$')::int FROM notes WHERE noteable_type = 'Issue' AND noteable_id = ? AND system))`, p.ID, i.ID, i.ID)
		return s.listMerges(c, w)
	}))
	s.Add("GET", one+"/closed_by", "Issues", "The merge requests which close the issue", "", "MergeRequest[]", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		w := &core.Where{}
		w.Add(`m.id IN (SELECT merge_request_id FROM merge_requests_closing_issues WHERE issue_id = ?)`, i.ID)
		return s.listMerges(c, w)
	}))
	s.issueLinks(one)
	s.issuableRoutes(issueKind, s.issueView)
}

func deleteIssuable(ctx context.Context, tx pgx.Tx, i *Issuable) error {
	for _, sql := range []string{`DELETE FROM notes WHERE noteable_type = $1 AND noteable_id = $2`, `DELETE FROM label_links WHERE target_type = $1 AND target_id = $2`, `DELETE FROM todos WHERE target_type = $1 AND target_id = $2`,
		`DELETE FROM award_emoji WHERE awardable_type = $1 AND awardable_id = $2`, `DELETE FROM subscriptions WHERE subscribable_type = $1 AND subscribable_id = $2`, `DELETE FROM events WHERE target_type = $1 AND target_id = $2`} {
		if _, err := tx.Exec(ctx, sql, i.Kind, i.ID); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM `+i.table()+` WHERE id = $1`, i.ID)
	return err
}

// copyIssue recreates an issue with its notes in another project, and closes the first one.
func (s *API) copyIssue(c *C, p, to *Project, i *Issuable) error {
	ctx := c.R.Context()
	var iid, id int64
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		if iid, err = db.NextIID(ctx, tx, "namespace_id", to.ProjectNamespaceID, db.IIDIssues, "issues", "project_id", to.ID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO issues (title, description, author_id, project_id, namespace_id, namespace_traversal_ids, iid, confidential, due_date, start_date, work_item_type_id, state_id, created_at, updated_at, relative_position, time_estimate)
			SELECT title, description, author_id, $2::bigint, $3, $4, $5, confidential, due_date, start_date, work_item_type_id, state_id, created_at, now(), coalesce((SELECT max(relative_position) FROM issues WHERE project_id = $2), 0) + 513, time_estimate FROM issues WHERE id = $1 RETURNING id`,
			i.ID, to.ID, to.ProjectNamespaceID, append(slices.Clone(to.TraversalIDs), to.ProjectNamespaceID), iid).Scan(&id); err != nil {
			return err
		}
		copied := *i
		copied.ID, copied.IID, copied.ProjectID = id, iid, to.ID
		if to.Can(Develop) {
			names, err := s.labelsOf(ctx, tx, issueKind, []int64{i.ID})
			if err != nil {
				return err
			}
			if _, err := s.setLabels(ctx, tx, p.User, to.Project, &copied, titles(names[i.ID])); err != nil {
				return err
			}
		}
		for _, sql := range []string{
			`INSERT INTO notes (note, noteable_type, noteable_id, author_id, project_id, namespace_id, system, discussion_id, type, created_at, updated_at, confidential) SELECT note, noteable_type, $2, author_id, $3, $4, system, discussion_id, type, created_at, updated_at, confidential FROM notes WHERE noteable_type = 'Issue' AND noteable_id = $1 ORDER BY id`,
			`INSERT INTO issue_assignees (issue_id, user_id, namespace_id) SELECT $2, a.user_id, $4 FROM issue_assignees a WHERE a.issue_id = $1 AND $3::bigint > 0`,
			// The new issue takes the place of the first one in its epic.
			`UPDATE epic_issues SET issue_id = $2::bigint, namespace_id = $4 WHERE issue_id = $1 AND $3::bigint > 0`, `UPDATE work_item_parent_links SET work_item_id = $2::bigint, namespace_id = $4 WHERE work_item_id = $1 AND $3::bigint > 0`} {
			if _, err := tx.Exec(ctx, sql, i.ID, id, to.ID, to.ProjectNamespaceID); err != nil {
				return err
			}
		}
		if err := s.systemNote(ctx, tx, p.User, p.Project, i, "moved", fmt.Sprintf("moved to %s#%d", to.FullPath, iid)); err != nil {
			return err
		}
		if err := s.systemNote(ctx, tx, p.User, to.Project, &copied, "moved", fmt.Sprintf("moved from %s#%d", p.FullPath, i.IID)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE issues SET moved_to_id = $2 WHERE id = $1`, i.ID, id)
		return err
	}); err != nil {
		return err
	}
	if err := s.setIssueState(ctx, p.User, p.Project, i, 2, ""); err != nil {
		return err
	}
	m, err := s.issueView(c, to, iid)
	if err != nil {
		return err
	}
	return c.Created(m)
}

func (s *API) issueLinks(one string) {
	s.Add("GET", one+"/links", "Issues", "The linked issues", "", "Issue[]", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		type link struct {
			ID, Other int64
			LinkType  int
			CreatedAt *time.Time
		}
		links, err := core.Rows[link](c.R.Context(), s.Pool, `SELECT id, CASE WHEN source_id = $1 THEN target_id ELSE source_id END other, link_type, created_at FROM issue_links WHERE $1 IN (source_id, target_id) ORDER BY id`, i.ID)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("i.id = ANY(?)", views(links, func(l link) int64 { return l.Other }))
		visibleIssues(w, p.User)
		list, err := s.issues(c.R.Context(), w, "")
		if err != nil {
			return err
		}
		out, err := s.issueViews(c.R.Context(), list, false)
		if err != nil {
			return err
		}
		for _, m := range out {
			for _, l := range links {
				if l.Other == m["id"] {
					merge(m, M{"issue_link_id": l.ID, "link_type": map[int]string{0: "relates_to", 1: "blocks"}[l.LinkType], "link_created_at": httpx.Time(l.CreatedAt)})
				}
			}
		}
		return httpx.Slice(c, out)
	}))
	s.Add("POST", one+"/links", "Issues", "Link two issues", "target_project_id* string Project\ntarget_issue_iid* integer Issue", "object", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		to, err := s.load(c, c.P.Str("target_project_id"))
		if err != nil {
			return err
		}
		if !p.Can(ReadMembership) || !to.Can(ReadMembership) {
			return httpx.Forbidden("")
		}
		ctx := c.R.Context()
		target, err := s.issuable(ctx, s.Pool, issueKind, to.ID, c.P.Int64("target_issue_iid", 0))
		if err != nil {
			return err
		}
		if target == nil || target.ID == i.ID || target.Confidential && !s.seesConfidential(ctx, to, target) {
			return httpx.NotFound("No matching issue found. Make sure that you are adding a valid issue URL.")
		}
		tag, err := s.Pool.Exec(ctx, `INSERT INTO issue_links (source_id, target_id, link_type, created_at, updated_at, namespace_id) SELECT $1::bigint, $2::bigint, 0, now(), now(), $3 WHERE NOT EXISTS (SELECT 1 FROM issue_links WHERE (source_id, target_id) IN (($1, $2), ($2, $1)))`, i.ID, target.ID, p.ProjectNamespaceID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.Conflict("Issue(s) already assigned")
		}
		_ = s.systemNote(ctx, s.Pool, p.User, p.Project, i, "relate", fmt.Sprintf("marked this issue as related to %s#%d", to.FullPath, target.IID))
		a, err := s.issueView(c, p, i.IID)
		if err != nil {
			return err
		}
		b, err := s.issueView(c, to, target.IID)
		if err != nil {
			return err
		}
		return c.Created(M{"source_issue": a, "target_issue": b, "link_type": "relates_to"})
	}))
	s.Add("DELETE", one+"/links/:issue_link_id", "Issues", "Remove a link", "", "", s.anIssuable(issueKind, func(c *C, p *Project, i *Issuable) error {
		if !p.Can(ReadMembership) {
			return httpx.Forbidden("")
		}
		id, err := c.ID("issue_link_id")
		if err != nil {
			return err
		}
		return s.deleted(c, "", `DELETE FROM issue_links WHERE id = $1 AND $2 IN (source_id, target_id)`, id, i.ID)
	}))
}
