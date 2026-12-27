package api

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// The epics of the groups, in the tables of GitLab. An epic is a row of epics and one of issues, its
// work item. The tree is in work_item_parent_links, and once more in epics.parent_id and epic_issues:
// both are written, work_item_parent_links is read.

const (
	epicType     = 8
	epicLevels   = 7
	epicChildren = 5000
)

type epic struct {
	ID, WorkItemID         int64
	IID                    int64 `db:"iid"`
	GroupID                int64
	GroupPath              string
	TraversalIDs           []int64
	Title                  string
	Description            *string
	StateID                int
	AuthorID               *int64
	Confidential           bool
	Color                  string
	StartFixed, DueFixed   *time.Time
	StartIsFixed, DueFixes bool
	ParentWorkItem         *int64
	CreatedAt, UpdatedAt   *time.Time
	ClosedAt               *time.Time
	ClosedByID             *int64
	LockVersion            int
}

const epicFrom = ` FROM epics e JOIN namespaces n ON n.id = e.group_id JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = n.id LEFT JOIN work_item_parent_links l ON l.work_item_id = e.issue_id `

const epicSelect = `SELECT e.id, e.issue_id work_item_id, e.iid, e.group_id, r.path group_path, n.traversal_ids::bigint[] traversal_ids, e.title, e.description, e.state_id, e.author_id, e.confidential, coalesce(e.color, '#1068bf') color,
	e.start_date_fixed start_fixed, e.due_date_fixed due_fixed, coalesce(e.start_date_is_fixed, false) start_is_fixed, coalesce(e.due_date_is_fixed, false) due_fixes, l.work_item_parent_id parent_work_item,
	e.created_at, e.updated_at, e.closed_at, e.closed_by_id, coalesce(e.lock_version, 0) lock_version` + epicFrom

func (e *epic) state() string { return map[int]string{1: "opened", 2: "closed"}[e.StateID] }

func (e *epic) reference() string { return e.GroupPath + "&" + strconv.FormatInt(e.IID, 10) }

// item is the work item of the epic: its labels, its notes and its events are those of an issue.
func (e *epic) item() *Issuable {
	return &Issuable{ID: e.WorkItemID, IID: e.IID, Title: e.Title, StateID: e.StateID, AuthorID: e.AuthorID, Kind: issueKind, Confidential: e.Confidential}
}

// place gives the group of the epic to what expects the project of an issue.
func (e *epic) place() *core.Project {
	return &core.Project{ProjectNamespaceID: e.GroupID, TraversalIDs: e.TraversalIDs, FullPath: e.GroupPath}
}

func (s *API) epics(ctx context.Context, q db.Q, w *core.Where, tail string) ([]epic, error) {
	return core.Rows[epic](ctx, q, epicSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

// visibleGroups hides the groups the caller can't see. n is the alias of the namespaces.
func visibleGroups(w *core.Where, u *core.User) {
	switch {
	case u == nil:
		w.Add("n.visibility_level = 20")
	case u.Admin:
	default:
		w.Add(`n.visibility_level >= ? OR gitness_group_level(?, n.id) > 0 OR EXISTS (SELECT 1 FROM gitness_member_projects(?) m JOIN projects p ON p.id = m.id JOIN namespaces x ON x.id = p.namespace_id WHERE n.id = ANY (x.traversal_ids))`,
			map[bool]int{true: 20, false: 10}[u.External], u.ID, u.ID)
	}
}

// visibleEpics hides the groups and the confidential epics the caller can't see.
func visibleEpics(w *core.Where, u *core.User) {
	visibleGroups(w, u)
	if u == nil {
		w.Add("NOT e.confidential")
	} else if !u.Admin {
		w.Add("NOT e.confidential OR gitness_group_level(?, n.id) >= 15", u.ID)
	}
}

func (s *API) epicWhere(ctx context.Context, u *core.User, cond string, args ...any) (*epic, error) {
	w := &core.Where{}
	w.Add(cond, args...)
	visibleEpics(w, u)
	list, err := s.epics(ctx, s.Pool, w, "")
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// treeNode is a child in the tree of the epics, with what gives the dates and the progress of its parents.
type treeNode struct {
	Parent, ID         int64
	Epic               bool
	StateID            int
	Start, Due         *time.Time
	StartFixed         bool
	DueFixed           bool
	MileStart, MileDue *time.Time
}

type epicTree map[int64][]treeNode

// treeOf loads everything below some work items.
func (s *API) treeOf(ctx context.Context, q db.Q, ids []int64) (epicTree, error) {
	rows, err := core.Rows[treeNode](ctx, q, `WITH RECURSIVE t (parent, id) AS (
			SELECT work_item_parent_id, work_item_id FROM work_item_parent_links WHERE work_item_parent_id = ANY($1)
			UNION SELECT l.work_item_parent_id, l.work_item_id FROM work_item_parent_links l JOIN t ON l.work_item_parent_id = t.id)
		SELECT t.parent, t.id, i.work_item_type_id = 8 AS epic, i.state_id, CASE WHEN e.id IS NULL THEN i.start_date ELSE e.start_date_fixed END AS start, CASE WHEN e.id IS NULL THEN i.due_date ELSE e.due_date_fixed END AS due,
			coalesce(e.start_date_is_fixed, false) start_fixed, coalesce(e.due_date_is_fixed, false) due_fixed, m.start_date mile_start, m.due_date mile_due
		FROM t JOIN issues i ON i.id = t.id LEFT JOIN epics e ON e.issue_id = i.id LEFT JOIN milestones m ON m.id = i.milestone_id ORDER BY t.id`, ids)
	out := epicTree{}
	for _, r := range rows {
		out[r.Parent] = append(out[r.Parent], r)
	}
	return out, err
}

// walk visits everything below a work item, the parents before their children. A tree which GitLab
// left with a loop doesn't stop it.
func (t epicTree) walk(id int64, visit func(n treeNode)) {
	seen := map[int64]bool{id: true}
	var down func(id int64)
	down = func(id int64) {
		for _, n := range t[id] {
			if !seen[n.ID] {
				seen[n.ID] = true
				visit(n)
				down(n.ID)
			}
		}
	}
	down(id)
}

// levels is the number of levels of epics below a work item.
func (t epicTree) levels(id int64, most int) int {
	n := 0
	for _, x := range t[id] {
		if x.Epic && most > 0 {
			n = max(n, 1+t.levels(x.ID, most-1))
		}
	}
	return n
}

// inherited are the first start and the last due date of the children: those of a milestone count
// for the issues without their own.
func (t epicTree) inherited(id int64) (start, due *time.Time) {
	seen := map[int64]bool{}
	var of func(id int64) (start, due *time.Time)
	of = func(id int64) (start, due *time.Time) {
		seen[id] = true
		for _, n := range t[id] {
			if seen[n.ID] {
				continue
			}
			a, b := n.Start, n.Due
			if n.Epic {
				first, last := of(n.ID)
				if !n.StartFixed {
					a = first
				}
				if !n.DueFixed {
					b = last
				}
			} else {
				if a == nil {
					a = n.MileStart
				}
				if b == nil {
					b = n.MileDue
				}
			}
			if a != nil && (start == nil || a.Before(*start)) {
				start = a
			}
			if b != nil && (due == nil || b.After(*due)) {
				due = b
			}
		}
		return start, due
	}
	return of(id)
}

// dates are the ones an epic shows: its own when they are fixed, else the ones of its children.
func (e *epic) dates(t epicTree) (start, due *time.Time) {
	start, due = t.inherited(e.WorkItemID)
	if e.StartIsFixed {
		start = e.StartFixed
	}
	if e.DueFixes {
		due = e.DueFixed
	}
	return start, due
}

// visibleItems are the work items of a list which the caller may see.
func (s *API) visibleItems(ctx context.Context, u *core.User, ids []int64) (map[int64]bool, error) {
	w := &core.Where{}
	w.Add("i.id = ANY(?)", ids)
	visibleIssues(w, u)
	issues, err := core.Col[int64](ctx, s.Pool, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return nil, err
	}
	w = &core.Where{}
	w.Add("e.issue_id = ANY(?)", ids)
	visibleEpics(w, u)
	epics, err := core.Col[int64](ctx, s.Pool, `SELECT e.issue_id`+epicFrom+`WHERE `+w.SQL(), w.Args...)
	out := map[int64]bool{}
	for _, id := range append(issues, epics...) {
		out[id] = true
	}
	return out, err
}

func (s *API) epicLabels(ctx context.Context, q db.Q, list []epic) (map[int64][]label, error) {
	ids, items := []int64{}, []int64{}
	for _, e := range list {
		ids, items = append(ids, e.ID), append(items, e.WorkItemID)
	}
	out, err := s.labelsOf(ctx, q, issueKind, items)
	if err != nil {
		return nil, err
	}
	// The epics from before the work items have theirs under their own kind.
	old, err := s.labelsOf(ctx, q, "Epic", ids)
	for _, e := range list {
		for _, l := range old[e.ID] {
			if !slices.ContainsFunc(out[e.WorkItemID], func(x label) bool { return x.ID == l.ID }) {
				out[e.WorkItemID] = append(out[e.WorkItemID], l)
			}
		}
	}
	return out, err
}

// epicViews writes epics for someone. from is the group they are read from.
func (s *API) epicViews(ctx context.Context, u *core.User, from int64, list []epic, details bool) ([]M, error) {
	items, people, parents := []int64{}, []int64{}, []int64{}
	for _, e := range list {
		items, people = append(items, e.WorkItemID), append(people, core.Deref(e.AuthorID), core.Deref(e.ClosedByID))
		if e.ParentWorkItem != nil {
			parents = append(parents, *e.ParentWorkItem)
		}
	}
	users, err := s.UsersByID(ctx, people)
	if err != nil {
		return nil, err
	}
	labels, err := s.epicLabels(ctx, s.Pool, list)
	if err != nil {
		return nil, err
	}
	tree, err := s.treeOf(ctx, s.Pool, items)
	if err != nil {
		return nil, err
	}
	below := []int64{}
	for _, l := range tree {
		for _, n := range l {
			below = append(below, n.ID)
		}
	}
	visible, err := s.visibleItems(ctx, u, below)
	if err != nil {
		return nil, err
	}
	above, err := s.epicsOf(ctx, u, parents)
	if err != nil {
		return nil, err
	}
	return views(list, func(e epic) M {
		counts := map[bool]map[int]int{true: {}, false: {}}
		tree.walk(e.WorkItemID, func(n treeNode) {
			if visible[n.ID] {
				counts[n.Epic][n.StateID]++
			}
		})
		var names any = titles(labels[e.WorkItemID])
		if details {
			names = views(labels[e.WorkItemID], label.basic)
		}
		start, due := e.dates(tree)
		first, last := tree.inherited(e.WorkItemID)
		api := s.WebURL("api/v4/groups/%d", e.GroupID)
		self := fmt.Sprintf("%s/epics/%d", api, e.IID)
		short := "&" + strconv.FormatInt(e.IID, 10)
		relative := short
		if e.GroupID != from {
			relative = e.reference()
		}
		var parentID, parentIID, parent, up any
		if e.ParentWorkItem != nil {
			if p, ok := above[*e.ParentWorkItem]; ok {
				parentID, parentIID, up = p.ID, p.IID, s.WebURL("api/v4/groups/%d/epics/%d", p.GroupID, p.IID)
				parent = s.epicBrief(&p)
			}
		}
		return M{"id": e.ID, "work_item_id": e.WorkItemID, "iid": e.IID, "group_id": e.GroupID, "parent_id": parentID, "parent_iid": parentIID, "parent": parent, "title": e.Title, "description": e.Description, "state": e.state(), "confidential": e.Confidential,
			"web_url": s.WebURL("groups/%s/-/epics/%d", e.GroupPath, e.IID), "reference": short, "references": M{"short": short, "relative": relative, "full": e.reference()}, "author": s.person(users, e.AuthorID),
			"start_date": httpx.Date(start), "start_date_is_fixed": e.StartIsFixed, "start_date_fixed": httpx.Date(e.StartFixed), "start_date_from_inherited_source": httpx.Date(first), "start_date_from_milestones": httpx.Date(first),
			"end_date": httpx.Date(due), "due_date": httpx.Date(due), "due_date_is_fixed": e.DueFixes, "due_date_fixed": httpx.Date(e.DueFixed), "due_date_from_inherited_source": httpx.Date(last), "due_date_from_milestones": httpx.Date(last),
			"created_at": httpx.Time(e.CreatedAt), "updated_at": httpx.Time(e.UpdatedAt), "closed_at": httpx.Time(e.ClosedAt), "closed_by": s.person(users, e.ClosedByID), "labels": names, "color": e.Color, "text_color": textColor(e.Color), "imported": false, "imported_from": "none",
			"descendant_counts": M{"opened_epics": counts[true][1], "closed_epics": counts[true][2], "opened_issues": counts[false][1], "closed_issues": counts[false][2]},
			"_links":            M{"self": self, "epic_issues": self + "/issues", "group": api, "parent": up}}
	}), nil
}

// epicBrief is the epic of an issue, or the parent of an epic.
func (s *API) epicBrief(e *epic) M {
	return M{"id": e.ID, "iid": e.IID, "title": e.Title, "group_id": e.GroupID, "url": s.WebURL("groups/%s/-/epics/%d", e.GroupPath, e.IID), "reference": e.reference()}
}

// epicsOf are the visible epics of some work items, by work item.
func (s *API) epicsOf(ctx context.Context, u *core.User, items []int64) (map[int64]epic, error) {
	w := &core.Where{}
	w.Add("e.issue_id = ANY(?)", items)
	visibleEpics(w, u)
	list, err := s.epics(ctx, s.Pool, w, "")
	out := map[int64]epic{}
	for _, e := range list {
		out[e.WorkItemID] = e
	}
	return out, err
}

// addEpics tells the epic of each issue of a list.
func (s *API) addEpics(ctx context.Context, u *core.User, out []M) error {
	ids := views(out, func(m M) int64 { return m["id"].(int64) })
	links, err := core.Rows[pair](ctx, s.Pool, `SELECT work_item_id id, work_item_parent_id AS value FROM work_item_parent_links WHERE work_item_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	parents := map[int64]int64{}
	for _, l := range links {
		parents[l.ID] = l.Value
	}
	found, err := s.epicsOf(ctx, u, views(links, func(l pair) int64 { return l.Value }))
	for _, m := range out {
		m["epic"], m["epic_iid"] = nil, nil
		if e, ok := found[parents[m["id"].(int64)]]; ok {
			m["epic"], m["epic_iid"] = s.epicBrief(&e), e.IID
		}
	}
	return err
}

// epicParam reads epic_id, the global id of an epic. Zero, or nothing, is none.
func (s *API) epicParam(c *C, u *core.User, name string) (*epic, error) {
	id := c.P.Int64(name, 0)
	if id == 0 {
		return nil, nil
	}
	e, err := s.epicWhere(c.R.Context(), u, "e.id = ?", id)
	if err == nil && e == nil {
		err = httpx.NotFound("Epic")
	}
	return e, err
}

func (s *API) lockTree(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('gitness_epics'))`)
	return err
}

func detach(ctx context.Context, tx pgx.Tx, item int64) error {
	for _, sql := range []string{`DELETE FROM epic_issues WHERE issue_id = $1`, `UPDATE epics SET parent_id = NULL, work_item_parent_link_id = NULL, updated_at = now() WHERE issue_id = $1`, `DELETE FROM work_item_parent_links WHERE work_item_id = $1`} {
		if _, err := tx.Exec(ctx, sql, item); err != nil {
			return err
		}
	}
	return nil
}

// attach puts an epic or an issue in an epic, after its other children. child is nil for an issue.
func (s *API) attach(ctx context.Context, tx pgx.Tx, parent, child *epic, item int64, confidential bool, namespace int64) error {
	if err := s.lockTree(ctx, tx); err != nil {
		return err
	}
	if parent.Confidential && !confidential {
		return httpx.Invalid("a confidential epic only takes confidential epics and issues")
	}
	if n, err := core.One[int](ctx, tx, `SELECT count(*)::int FROM work_item_parent_links WHERE work_item_parent_id = $1`, parent.WorkItemID); err != nil {
		return err
	} else if n >= epicChildren {
		return httpx.Invalid(fmt.Sprintf("an epic has at most %d children", epicChildren))
	}
	if child != nil {
		above, err := core.Col[int64](ctx, tx, `WITH RECURSIVE t (id) AS (SELECT $1::bigint UNION SELECT l.work_item_parent_id FROM work_item_parent_links l JOIN t ON l.work_item_id = t.id) SELECT id FROM t`, parent.WorkItemID)
		if err != nil {
			return err
		}
		if slices.Contains(above, item) {
			return httpx.Invalid("an epic can't be inside itself")
		}
		tree, err := s.treeOf(ctx, tx, []int64{item})
		if err != nil {
			return err
		}
		if len(above)+1+tree.levels(item, epicLevels) > epicLevels {
			return httpx.Invalid(fmt.Sprintf("the epics have at most %d levels", epicLevels))
		}
	}
	if err := detach(ctx, tx, item); err != nil {
		return err
	}
	var link int64
	var at int
	if err := tx.QueryRow(ctx, `INSERT INTO work_item_parent_links (work_item_id, work_item_parent_id, relative_position, created_at, updated_at, namespace_id)
		VALUES ($1, $2, coalesce((SELECT max(relative_position) FROM work_item_parent_links WHERE work_item_parent_id = $2), 0) + 513, now(), now(), $3) RETURNING id, relative_position`, item, parent.WorkItemID, namespace).Scan(&link, &at); err != nil {
		return err
	}
	if child != nil {
		_, err := tx.Exec(ctx, `UPDATE epics SET parent_id = $2, work_item_parent_link_id = $3, relative_position = $4, updated_at = now() WHERE id = $1`, child.ID, parent.ID, link, at)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO epic_issues (epic_id, issue_id, relative_position, namespace_id, work_item_parent_link_id) VALUES ($1, $2, $3, $4, $5)`, parent.ID, item, at, namespace, link)
	return err
}

// setIssueEpic puts an issue in an epic, or takes it out of its epic. It takes a role on both sides.
func (s *API) setIssueEpic(ctx context.Context, tx pgx.Tx, p *Project, i *Issuable, e *epic) error {
	now, err := core.One[int64](ctx, tx, `SELECT coalesce((SELECT work_item_parent_id FROM work_item_parent_links l JOIN epics e ON e.issue_id = l.work_item_parent_id WHERE l.work_item_id = $1), 0)`, i.ID)
	if err != nil || e == nil && now == 0 || e != nil && e.WorkItemID == now {
		return err
	}
	if p.Level < core.Planner {
		return httpx.Forbidden("")
	}
	old, err := s.epicsOf(ctx, p.User, []int64{now})
	if err != nil {
		return err
	}
	if was, ok := old[now]; ok && e == nil {
		if err := detach(ctx, tx, i.ID); err != nil {
			return err
		}
		return s.systemNote(ctx, tx, p.User, p.Project, i, "issue_removed_from_epic", "removed from epic "+was.reference())
	}
	if e == nil {
		return httpx.NotFound("Epic")
	}
	if level, err := s.GroupAccess(ctx, p.User, e.GroupID); err != nil {
		return err
	} else if level < core.Guest {
		return httpx.Forbidden("")
	}
	if err := s.attach(ctx, tx, e, nil, i.ID, i.Confidential, p.ProjectNamespaceID); err != nil {
		return err
	}
	return s.systemNote(ctx, tx, p.User, p.Project, i, "issue_added_to_epic", "added to epic "+e.reference())
}

// saveDates writes the dates of an epic where GitLab reads them.
func (s *API) saveDates(ctx context.Context, tx pgx.Tx, id int64) error {
	e, err := core.Row[epic](ctx, tx, epicSelect+`WHERE e.id = $1`, id)
	if err != nil || e == nil {
		return err
	}
	tree, err := s.treeOf(ctx, tx, []int64{e.WorkItemID})
	if err != nil {
		return err
	}
	start, due := e.dates(tree)
	if _, err := tx.Exec(ctx, `UPDATE epics SET start_date = $2, end_date = $3 WHERE id = $1`, e.ID, start, due); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE issues SET start_date = $2, due_date = $3 WHERE id = $1`, e.WorkItemID, start, due); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO work_item_dates_sources (issue_id, namespace_id, created_at, updated_at, start_date_is_fixed, due_date_is_fixed, start_date, due_date, start_date_fixed, due_date_fixed) VALUES ($1, $2, now(), now(), $3, $4, $5, $6, $7, $8)
		ON CONFLICT (issue_id) DO UPDATE SET updated_at = now(), start_date_is_fixed = $3, due_date_is_fixed = $4, start_date = $5, due_date = $6, start_date_fixed = $7, due_date_fixed = $8`, e.WorkItemID, e.GroupID, e.StartIsFixed, e.DueFixes, start, due, e.StartFixed, e.DueFixed)
	return err
}

// epicLabelParams applies labels, add_labels and remove_labels, for the developers. The missing ones are made in the group.
func (s *API) epicLabelParams(c *C, tx pgx.Tx, u *core.User, e *epic) error {
	if !c.P.Has("labels") && !c.P.Has("add_labels") && !c.P.Has("remove_labels") {
		return nil
	}
	ctx := c.R.Context()
	if level, err := s.GroupAccess(ctx, u, e.GroupID); err != nil || level < core.Developer {
		return err
	}
	now, err := s.epicLabels(ctx, tx, []epic{*e})
	if err != nil {
		return err
	}
	names := titles(now[e.WorkItemID])
	if c.P.Has("labels") {
		names = c.P.List("labels")
	}
	names = append(names, c.P.List("add_labels")...)
	drop := c.P.List("remove_labels")
	names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(drop, n) })
	for _, n := range names {
		if _, err := tx.Exec(ctx, `INSERT INTO labels (title, color, group_id, type, created_at, updated_at) SELECT $1::varchar, $2, $3::bigint, 'GroupLabel', now(), now() WHERE NOT EXISTS (SELECT 1 FROM labels WHERE title = $1 AND group_id = ANY($4))`, n, labelColor(n), e.GroupID, e.TraversalIDs); err != nil {
			return err
		}
	}
	if _, err := s.setLabels(ctx, tx, u, e.place(), e.item(), names); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM label_links WHERE target_type = 'Epic' AND target_id = $1`, e.ID)
	return err
}

func (s *API) createEpic(c *C, g *Group, parent *epic) (*epic, error) {
	ctx, u := c.R.Context(), g.User
	title, err := epicTitle(c)
	if err != nil {
		return nil, err
	}
	created := core.Now()
	if t := httpx.ParseTime(c.P.Str("created_at")); t != nil && g.Level >= core.Owner {
		created = *t
	}
	secret := c.P.Bool("confidential", parent != nil && parent.Confidential)
	start, due := httpx.ParseTime(c.P.Str("start_date_fixed")), httpx.ParseTime(c.P.Str("due_date_fixed"))
	if err := inOrder(start, due); err != nil {
		return nil, err
	}
	desc := c.P.StrPtr("description")
	e := &epic{GroupID: g.ID, GroupPath: g.FullPath, TraversalIDs: g.TraversalIDs, Title: title, Confidential: secret, StateID: 1}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		// GitLab counts the epics and the work items of a group apart, and gives them the same number.
		a, err := db.NextIID(ctx, tx, "namespace_id", g.ID, db.IIDIssues, "issues", "namespace_id", g.ID)
		if err != nil {
			return err
		}
		b, err := db.NextIID(ctx, tx, "namespace_id", g.ID, db.IIDEpics, "epics", "group_id", g.ID)
		if err != nil {
			return err
		}
		e.IID = max(a, b)
		if _, err := tx.Exec(ctx, `UPDATE internal_ids SET last_value = $2 WHERE namespace_id = $1 AND usage IN ($3, $4)`, g.ID, e.IID, db.IIDIssues, db.IIDEpics); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO issues (title, description, author_id, namespace_id, namespace_traversal_ids, iid, confidential, work_item_type_id, state_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9, $9) RETURNING id`,
			title, desc, u.ID, g.ID, g.TraversalIDs, e.IID, secret, epicType, created).Scan(&e.WorkItemID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO epics (group_id, author_id, iid, title, title_html, description, confidential, issue_id, start_date_fixed, due_date_fixed, start_date_is_fixed, due_date_is_fixed, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13) RETURNING id`,
			g.ID, u.ID, e.IID, title, html.EscapeString(title), desc, secret, e.WorkItemID, start, due, c.P.Bool("start_date_is_fixed", start != nil), c.P.Bool("due_date_is_fixed", due != nil), created).Scan(&e.ID); err != nil {
			return err
		}
		if err := s.epicLabelParams(c, tx, u, e); err != nil {
			return err
		}
		if parent != nil {
			if err := s.attach(ctx, tx, parent, e, e.WorkItemID, secret, g.ID); err != nil {
				return err
			}
		}
		return s.saveDates(ctx, tx, e.ID)
	})
	return e, err
}

func epicTitle(c *C) (string, error) {
	title, err := need(c, "title")
	if err == nil && len([]rune(title)) > 255 {
		err = httpx.Invalid(M{"title": []string{"is too long (maximum is 255 characters)"}})
	}
	return title, err
}

func inOrder(start, due *time.Time) error {
	if start != nil && due != nil && due.Before(*start) {
		return httpx.Invalid(M{"due_date": []string{"must be greater than or equal to start date"}})
	}
	return nil
}

func (s *API) updateEpic(c *C, g *Group, e *epic) error {
	ctx, u := c.R.Context(), g.User
	mine, item := setter{table: "epics", key: "id", id: e.ID}, setter{table: "issues", key: "id", id: e.WorkItemID}
	both := func(col string, v any) { mine.add(col, v); item.add(col, v) }
	var said []string
	if c.P.Has("title") {
		title, err := epicTitle(c)
		if err != nil {
			return err
		}
		if title != e.Title {
			both("title", title)
			mine.add("title_html", html.EscapeString(title))
			item.add("title_html", nil)
			said = append(said, "changed title from **"+e.Title+"** to **"+title+"**")
		}
	}
	if c.P.Has("description") && c.P.Str("description") != core.Deref(e.Description) {
		both("description", c.P.Str("description"))
		both("description_html", nil)
		both("last_edited_at", core.Now())
		both("last_edited_by_id", u.ID)
		said = append(said, "changed the description")
	}
	secret := c.P.Bool("confidential", e.Confidential)
	if secret != e.Confidential {
		both("confidential", secret)
	}
	start, due := e.StartFixed, e.DueFixed
	if c.P.Has("start_date_fixed") {
		start = httpx.ParseTime(c.P.Str("start_date_fixed"))
		mine.add("start_date_fixed", start)
	}
	if c.P.Has("due_date_fixed") {
		due = httpx.ParseTime(c.P.Str("due_date_fixed"))
		mine.add("due_date_fixed", due)
	}
	if c.P.Bool("start_date_is_fixed", e.StartIsFixed) && c.P.Bool("due_date_is_fixed", e.DueFixes) {
		if err := inOrder(start, due); err != nil {
			return err
		}
	}
	mine.bool(c, "start_date_is_fixed", "start_date_is_fixed")
	mine.bool(c, "due_date_is_fixed", "due_date_is_fixed")
	parent, err := s.epicParam(c, u, "parent_id")
	if err != nil {
		return err
	}
	if parent != nil {
		if err := s.needGroup(ctx, u, parent.GroupID, core.Planner); err != nil {
			return err
		}
	}
	both("updated_at", core.Now())
	both("updated_by_id", u.ID)
	both("lock_version", e.LockVersion+1)
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if secret && !e.Confidential {
			if n, err := core.One[int](ctx, tx, `SELECT count(*)::int FROM work_item_parent_links l JOIN issues i ON i.id = l.work_item_id WHERE l.work_item_parent_id = $1 AND NOT i.confidential`, e.WorkItemID); err != nil {
				return err
			} else if n > 0 {
				return httpx.Invalid("a confidential epic only takes confidential epics and issues")
			}
		}
		if !secret && e.Confidential {
			if n, err := core.One[int](ctx, tx, `SELECT count(*)::int FROM work_item_parent_links l JOIN issues i ON i.id = l.work_item_parent_id WHERE l.work_item_id = $1 AND i.confidential`, e.WorkItemID); err != nil {
				return err
			} else if n > 0 {
				return httpx.Invalid("a confidential epic only takes confidential epics and issues")
			}
		}
		if err := mine.run(ctx, tx); err != nil {
			return err
		}
		if err := item.run(ctx, tx); err != nil {
			return err
		}
		if err := s.epicLabelParams(c, tx, u, e); err != nil {
			return err
		}
		if parent != nil {
			if err := s.attach(ctx, tx, parent, e, e.WorkItemID, secret, e.GroupID); err != nil {
				return err
			}
		} else if c.P.Has("parent_id") {
			if err := detach(ctx, tx, e.WorkItemID); err != nil {
				return err
			}
		}
		for _, text := range said {
			if err := s.epicNote(ctx, tx, u, e, map[bool]string{true: "description", false: "title"}[strings.HasSuffix(text, "the description")], text); err != nil {
				return err
			}
		}
		return s.saveDates(ctx, tx, e.ID)
	}); err != nil {
		return err
	}
	switch c.P.Str("state_event") {
	case "close":
		return s.setEpicState(ctx, u, e, 2)
	case "reopen":
		return s.setEpicState(ctx, u, e, 1)
	}
	return nil
}

// epicNote tells on the epic what changed.
func (s *API) epicNote(ctx context.Context, q db.Q, u *core.User, e *epic, action, text string) error {
	_, err := q.Exec(ctx, `WITH n AS (INSERT INTO notes (note, noteable_type, noteable_id, author_id, namespace_id, system, discussion_id, created_at, updated_at) VALUES ($1, 'Issue', $2, $3, $4::bigint, true, $5, now(), now()) RETURNING id)
		INSERT INTO system_note_metadata (note_id, action, created_at, updated_at, namespace_id) SELECT id, $6, now(), now(), $4::bigint FROM n`, text, e.WorkItemID, u.ID, e.GroupID, newDiscussionID(), action)
	return err
}

func (s *API) needGroup(ctx context.Context, u *core.User, group int64, level int) error {
	have, err := s.GroupAccess(ctx, u, group)
	if err == nil && have < level {
		err = httpx.Forbidden("")
	}
	return err
}

// setEpicState closes or reopens an epic alone.
func (s *API) setEpicState(ctx context.Context, u *core.User, e *epic, state int) error {
	if e.StateID == state {
		return nil
	}
	event := map[int]int{1: 5, 2: 2}[state]
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		for table, id := range map[string]int64{"epics": e.ID, "issues": e.WorkItemID} {
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET state_id = $2::smallint, closed_at = CASE WHEN $2 = 2 THEN now() END, closed_by_id = CASE WHEN $2 = 2 THEN $3::bigint END, updated_at = now(), lock_version = coalesce(lock_version, 0) + 1 WHERE id = $1`, id, state, u.ID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO resource_state_events (user_id, epic_id, created_at, state, namespace_id) VALUES ($1, $2, now(), $3, $4)`, u.ID, e.ID, event, e.GroupID)
		return err
	})
	if err == nil {
		e.StateID = state
	}
	return err
}

// closeEpic closes an epic with everything below it, the epic itself last: when it's interrupted, it
// goes on from there the next time. What the user can't change stays open.
func (s *API) closeEpic(ctx context.Context, u *core.User, e *epic) (M, error) {
	tree, err := s.treeOf(ctx, s.Pool, []int64{e.WorkItemID})
	if err != nil {
		return nil, err
	}
	epics, issues := []int64{}, []int64{}
	tree.walk(e.WorkItemID, func(n treeNode) {
		switch {
		case n.StateID != 1:
		case n.Epic:
			epics = append(epics, n.ID)
		default:
			issues = append(issues, n.ID)
		}
	})
	closed := map[string]int{}
	w := &core.Where{}
	w.Add("i.id = ANY(?)", issues)
	visibleIssues(w, u)
	list, err := s.issues(ctx, w, "ORDER BY i.id")
	if err != nil {
		return nil, err
	}
	places := map[int64]*Project{}
	for i := range list {
		p := places[list[i].ProjectID]
		if p == nil {
			found, err := s.ProjectByID(ctx, list[i].ProjectID)
			if err != nil || found == nil {
				return nil, err
			}
			p = &Project{Project: found, User: u}
			if p.Level, err = s.ProjectAccess(ctx, u, found); err != nil {
				return nil, err
			}
			places[list[i].ProjectID] = p
		}
		if p.mayEdit(&list[i].Issuable) {
			if err := s.setIssueState(ctx, u, p.Project, &list[i].Issuable, 2, ""); err != nil {
				return nil, err
			}
			closed["issues"]++
		}
	}
	found, err := s.epicsOf(ctx, u, epics)
	if err != nil {
		return nil, err
	}
	for _, id := range slices.Backward(epics) {
		child, ok := found[id]
		if !ok {
			continue
		}
		if level, err := s.GroupAccess(ctx, u, child.GroupID); err != nil {
			return nil, err
		} else if level >= core.Planner {
			if err := s.setEpicState(ctx, u, &child, 2); err != nil {
				return nil, err
			}
			closed["epics"]++
		}
	}
	return M{"closed_epics": closed["epics"], "closed_issues": closed["issues"], "still_open": len(epics) + len(issues) - closed["epics"] - closed["issues"]}, s.setEpicState(ctx, u, e, 2)
}

const epicFilters = "state opened|closed|all State\nsearch string Text of the title and the description\nlabels string[] Labels, None or Any\nauthor_id integer Author\nauthor_username string Author\nparent_id string Global id of the parent epic, None or Any\ninclude_descendant_groups boolean With the ones of the sub-groups (default: true)\ninclude_ancestor_groups boolean With the ones of the groups above\ncreated_after datetime Created after\ncreated_before datetime Created before\nupdated_after datetime Changed after\nupdated_before datetime Changed before\norder_by created_at|updated_at|title Order\nsort asc|desc Direction\nwith_labels_details boolean Whole labels instead of their names"

const epicFields = "description string Markdown\nlabels string[] Labels, separated by commas\nconfidential boolean Only for the members, from planner\nparent_id integer Global id of the parent epic (0: none)\nstart_date_is_fixed boolean start_date_fixed is the start date, instead of the first one of the children\nstart_date_fixed date Start date\ndue_date_is_fixed boolean due_date_fixed is the due date, instead of the last one of the children\ndue_date_fixed date Due date"

func (s *API) listEpics(c *C, g *Group) error {
	ctx, w := c.R.Context(), &core.Where{}
	below, above := c.P.Bool("include_descendant_groups", true), c.P.Bool("include_ancestor_groups", false)
	places, args := []string{"e.group_id = ?"}, []any{g.ID}
	if below {
		places, args = append(places, "n.traversal_ids @> ?"), append(args, []int64{g.ID})
	}
	if above {
		places, args = append(places, "e.group_id = ANY(?)"), append(args, g.TraversalIDs)
	}
	w.Add(strings.Join(places, " OR "), args...)
	visibleEpics(w, g.User)
	if state, ok := map[string]int{"opened": 1, "closed": 2}[c.P.Str("state")]; ok {
		w.Add("e.state_id = ?", state)
	}
	if v := c.P.Str("search"); v != "" {
		w.Add("e.title ILIKE ? OR e.description ILIKE ?", core.Like(v), core.Like(v))
	}
	const labelled = `EXISTS (SELECT 1 FROM label_links k JOIN labels b ON b.id = k.label_id WHERE (k.target_type = 'Issue' AND k.target_id = e.issue_id OR k.target_type = 'Epic' AND k.target_id = e.id)`
	for _, name := range c.P.List("labels") {
		switch strings.ToLower(name) {
		case "none":
			w.Add("NOT " + labelled + ")")
		case "any":
			w.Add(labelled + ")")
		default:
			w.Add(labelled+" AND b.title = ?)", name)
		}
	}
	if v := c.P.Int64("author_id", 0); v > 0 {
		w.Add("e.author_id = ?", v)
	}
	if v := c.P.Str("author_username"); v != "" {
		w.Add("e.author_id = (SELECT id FROM users WHERE lower(username) = lower(?))", v)
	}
	switch v := c.P.Str("parent_id"); strings.ToLower(v) {
	case "":
	case "none", "0":
		w.Add("l.id IS NULL")
	case "any":
		w.Add("l.id IS NOT NULL")
	default:
		w.Add("l.work_item_parent_id = (SELECT issue_id FROM epics WHERE id = ?)", c.P.Int64("parent_id", 0))
	}
	for _, f := range [][3]string{{"created_after", "created_at", ">="}, {"created_before", "created_at", "<="}, {"updated_after", "updated_at", ">="}, {"updated_before", "updated_at", "<="}} {
		if t := httpx.ParseTime(c.P.Str(f[0])); t != nil {
			w.Add("e."+f[1]+" "+f[2]+" ?", *t)
		}
	}
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int`+epicFrom+`WHERE `+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	col, dir := "created_at", "DESC"
	if v := c.P.Str("order_by"); v == "updated_at" || v == "title" {
		col = v
	}
	if c.P.Str("sort") == "asc" {
		dir = "ASC"
	}
	page := c.Page()
	list, err := s.epics(ctx, s.Pool, w, fmt.Sprintf("ORDER BY e.%s %s, e.id %s LIMIT %d OFFSET %d", col, dir, dir, page.PerPage, page.Offset()))
	if err != nil {
		return err
	}
	out, err := s.epicViews(ctx, g.User, g.ID, list, c.P.Bool("with_labels_details", false))
	if err != nil {
		return err
	}
	return c.Paginated(page, total, out)
}

// EpicRoutes adds the epics.
func (s *API) EpicRoutes() {
	const tag, all, one = "Epics", "/groups/:id/epics", "/groups/:id/epics/:epic_iid"
	an := func(level int, h func(c *C, g *Group, e *epic) error) httpx.Handler {
		return s.group(level, func(c *C, g *Group) error {
			iid, err := c.ID("epic_iid")
			if err != nil {
				return err
			}
			e, err := s.epicWhere(c.R.Context(), g.User, "e.group_id = ? AND e.iid = ?", g.ID, iid)
			if err != nil {
				return err
			}
			if e == nil {
				return httpx.NotFound("Epic")
			}
			return h(c, g, e)
		})
	}
	show := func(c *C, g *Group, id int64, status int) error {
		e, err := s.epicWhere(c.R.Context(), g.User, "e.id = ?", id)
		if err != nil {
			return err
		}
		if e == nil {
			return httpx.NotFound("Epic")
		}
		out, err := s.epicViews(c.R.Context(), g.User, g.ID, []epic{*e}, false)
		if err != nil {
			return err
		}
		return c.JSON(status, out[0])
	}
	// child is the epic of the path, which has to be directly in the other one unless it's added.
	child := func(c *C, g *Group, e *epic, added bool) (*epic, error) {
		id, err := c.ID("child_epic_id")
		if err != nil {
			return nil, err
		}
		x, err := s.epicWhere(c.R.Context(), g.User, "e.id = ?", id)
		if err != nil {
			return nil, err
		}
		if x == nil || !added && core.Deref(x.ParentWorkItem) != e.WorkItemID {
			return nil, httpx.NotFound("Epic")
		}
		return x, s.needGroup(c.R.Context(), g.User, x.GroupID, core.Planner)
	}

	s.Add("GET", all, tag, "List the epics of a group", epicFilters, "Epic[]", s.group(0, s.listEpics))
	s.Add("GET", one, tag, "An epic", "", "Epic", an(0, func(c *C, g *Group, e *epic) error { return show(c, g, e.ID, 200) }))
	s.Add("POST", all, tag, "Create an epic", "title* string Title\n"+epicFields, "Epic", s.group(core.Planner, func(c *C, g *Group) error {
		parent, err := s.epicParam(c, g.User, "parent_id")
		if err != nil {
			return err
		}
		if parent != nil {
			if err := s.needGroup(c.R.Context(), g.User, parent.GroupID, core.Planner); err != nil {
				return err
			}
		}
		e, err := s.createEpic(c, g, parent)
		if err != nil {
			return err
		}
		return show(c, g, e.ID, 201)
	}))
	s.Add("PUT", one, tag, "Change an epic. Closing it leaves its children open", "title string Title\n"+epicFields+"\nadd_labels string[] Labels to add\nremove_labels string[] Labels to remove\nstate_event close|reopen Close or reopen", "Epic", an(core.Planner, func(c *C, g *Group, e *epic) error {
		if err := s.updateEpic(c, g, e); err != nil {
			return err
		}
		return show(c, g, e.ID, 200)
	}))
	s.Add("DELETE", one, tag, "Delete an epic. Its children stay, without it", "", "", an(core.Owner, func(c *C, g *Group, e *epic) error {
		ctx := c.R.Context()
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM label_links WHERE target_type = 'Epic' AND target_id = $1`, e.ID); err != nil {
				return err
			}
			return deleteIssuable(ctx, tx, e.item())
		}); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", "/v1"+one+"/close", tag, "Close an epic with all the epics and the issues below it. Each one is reopened on its own", "", "object", an(core.Planner, func(c *C, g *Group, e *epic) error {
		out, err := s.closeEpic(c.R.Context(), g.User, e)
		if err != nil {
			return err
		}
		return c.OK(out)
	}))

	s.Add("GET", one+"/epics", tag, "The epics directly in an epic", "", "Epic[]", an(0, func(c *C, g *Group, e *epic) error {
		w := &core.Where{}
		w.Add("l.work_item_parent_id = ?", e.WorkItemID)
		visibleEpics(w, g.User)
		list, err := s.epics(c.R.Context(), s.Pool, w, "ORDER BY l.relative_position NULLS LAST, l.id")
		if err != nil {
			return err
		}
		out, err := s.epicViews(c.R.Context(), g.User, g.ID, list, false)
		if err != nil {
			return err
		}
		return httpx.Slice(c, out)
	}))
	s.Add("POST", one+"/epics", tag, "Create an epic in an epic", "title* string Title\n"+strings.Replace(epicFields, "parent_id integer Global id of the parent epic (0: none)\n", "", 1), "Epic", an(core.Planner, func(c *C, g *Group, e *epic) error {
		x, err := s.createEpic(c, g, e)
		if err != nil {
			return err
		}
		return show(c, g, x.ID, 201)
	}))
	s.Add("POST", one+"/epics/:child_epic_id", tag, "Put an epic, by its global id, in an epic", "", "Epic", an(core.Planner, func(c *C, g *Group, e *epic) error {
		ctx := c.R.Context()
		x, err := child(c, g, e, true)
		if err != nil {
			return err
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error { return s.attach(ctx, tx, e, x, x.WorkItemID, x.Confidential, x.GroupID) }); err != nil {
			return err
		}
		return show(c, g, x.ID, 201)
	}))
	s.Add("DELETE", one+"/epics/:child_epic_id", tag, "Take an epic, by its global id, out of an epic", "", "Epic", an(core.Planner, func(c *C, g *Group, e *epic) error {
		ctx := c.R.Context()
		x, err := child(c, g, e, false)
		if err != nil {
			return err
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error { return detach(ctx, tx, x.WorkItemID) }); err != nil {
			return err
		}
		return show(c, g, x.ID, 200)
	}))

	s.Add("GET", one+"/issues", tag, "The issues directly in an epic", "", "Issue[]", an(0, func(c *C, g *Group, e *epic) error {
		ctx, page, w := c.R.Context(), c.Page(), &core.Where{}
		w.Add("i.id IN (SELECT work_item_id FROM work_item_parent_links WHERE work_item_parent_id = ?)", e.WorkItemID)
		visibleIssues(w, g.User)
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*)::int FROM issues i JOIN projects p ON p.id = i.project_id JOIN namespaces n ON n.id = p.namespace_id WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := s.issues(ctx, w, fmt.Sprintf(`ORDER BY (SELECT relative_position FROM work_item_parent_links WHERE work_item_id = i.id) NULLS LAST, i.id LIMIT %d OFFSET %d`, page.PerPage, page.Offset()))
		if err != nil {
			return err
		}
		out, err := s.issueViews(ctx, list, false)
		if err != nil {
			return err
		}
		links, err := core.Rows[pair](ctx, s.Pool, `SELECT issue_id id, id AS value FROM epic_issues WHERE epic_id = $1`, e.ID)
		if err != nil {
			return err
		}
		for _, m := range out {
			m["epic"], m["epic_iid"], m["epic_issue_id"] = s.epicBrief(e), e.IID, nil
			for _, l := range links {
				if l.ID == m["id"] {
					m["epic_issue_id"] = l.Value
				}
			}
		}
		return c.Paginated(page, total, out)
	}))
	// linked gives the issue of the path with its project.
	linked := func(c *C, g *Group, id int64) (*Project, *issue, error) {
		ctx, w := c.R.Context(), &core.Where{}
		w.Add("i.id = ?", id)
		visibleIssues(w, g.User)
		list, err := s.issues(ctx, w, "")
		if err != nil {
			return nil, nil, err
		}
		if len(list) == 0 {
			return nil, nil, httpx.NotFound("Issue")
		}
		p, err := s.load(c, strconv.FormatInt(list[0].ProjectID, 10))
		return p, &list[0], err
	}
	link := func(c *C, g *Group, e, to *epic, id, epicIssue int64, status int) error {
		ctx := c.R.Context()
		p, i, err := linked(c, g, id)
		if err != nil {
			return err
		}
		if err := s.Tx(ctx, func(tx pgx.Tx) error { return s.setIssueEpic(ctx, tx, p, &i.Issuable, to) }); err != nil {
			return err
		}
		if epicIssue == 0 {
			if epicIssue, err = core.One[int64](ctx, s.Pool, `SELECT id FROM epic_issues WHERE issue_id = $1`, i.ID); err != nil {
				return err
			}
		}
		m, err := s.issueView(c, p, i.IID)
		if err != nil {
			return err
		}
		return c.JSON(status, M{"id": epicIssue, "epic": s.epicBrief(e), "issue": m})
	}
	s.Add("POST", one+"/issues/:issue_id", tag, "Put an issue, by its global id, in an epic", "", "object", an(core.Guest, func(c *C, g *Group, e *epic) error {
		id, err := c.ID("issue_id")
		if err != nil {
			return err
		}
		return link(c, g, e, e, id, 0, 201)
	}))
	s.Add("DELETE", one+"/issues/:epic_issue_id", tag, "Take an issue out of an epic, by the epic_issue_id of the list", "", "object", an(core.Guest, func(c *C, g *Group, e *epic) error {
		id, err := c.ID("epic_issue_id")
		if err != nil {
			return err
		}
		issue, err := core.One[int64](c.R.Context(), s.Pool, `SELECT coalesce((SELECT issue_id FROM epic_issues WHERE id = $1 AND epic_id = $2), 0)`, id, e.ID)
		if err != nil {
			return err
		}
		return link(c, g, e, nil, issue, id, 200)
	}))
}
