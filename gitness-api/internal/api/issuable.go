package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// What issues and merge requests have in common: labels, people, milestone, notes...

const (
	issueKind = "Issue"
	mrKind    = "MergeRequest"
)

// Issuable is an issue or a merge request.
type Issuable struct {
	ID               int64
	IID              int64 `db:"iid"`
	ProjectID        int64
	Title            string
	Description      *string
	StateID          int
	AuthorID         *int64
	MilestoneID      *int64
	CreatedAt        *time.Time
	UpdatedAt        *time.Time
	TimeEstimate     int
	DiscussionLocked *bool
	LockVersion      int
	Kind             string
	Confidential     bool
}

func (i *Issuable) State() string {
	return map[int]string{1: "opened", 2: "closed", 3: "merged", 4: "locked"}[i.StateID]
}

func (i *Issuable) table() string {
	if i.Kind == mrKind {
		return "merge_requests"
	}
	return "issues"
}

func (i *Issuable) column() string {
	if i.Kind == mrKind {
		return "merge_request_id"
	}
	return "issue_id"
}

func (i *Issuable) path() string {
	if i.Kind == mrKind {
		return "merge_requests"
	}
	return "issues"
}

type label struct {
	ID          int64
	Title       string
	Color       string
	Description *string
	ProjectID   *int64
	GroupID     *int64
	Priority    *int
	Archived    bool
	LockOnMerge bool
	Subscribed  bool
}

func textColor(hex string) string {
	n, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		return "#FFFFFF"
	}
	// The perceived brightness, as GitLab does.
	if r, g, b := n>>16&255, n>>8&255, n&255; r+g+b > 500 {
		return "#1F1E24"
	}
	return "#FFFFFF"
}

func (l label) basic() M {
	return M{"id": l.ID, "name": l.Title, "description": l.Description, "description_html": core.Deref(l.Description), "text_color": textColor(l.Color), "color": l.Color, "archived": l.Archived}
}

func (l label) hook() M {
	kind := "ProjectLabel"
	if l.GroupID != nil {
		kind = "GroupLabel"
	}
	return M{"id": l.ID, "title": l.Title, "color": l.Color, "project_id": l.ProjectID, "group_id": l.GroupID, "description": l.Description, "type": kind, "template": false}
}

func titles(list []label) []string {
	return views(list, func(l label) string { return l.Title })
}

// related has what goes around a list of issuables, loaded at once.
type related struct {
	labels    map[int64][]label
	assignees map[int64][]int64
	reviewers map[int64][]int64
	notes     map[int64]int
	up, down  map[int64]int
	spent     map[int64]int
	miles     map[int64]M
	users     map[int64]*core.User
	projects  map[int64]*core.Project
}

type pair struct {
	ID    int64
	Value int64
}

func (s *API) pairs(ctx context.Context, sql string, args ...any) (map[int64][]int64, error) {
	rows, err := core.Rows[pair](ctx, s.Pool, sql, args...)
	out := map[int64][]int64{}
	for _, r := range rows {
		out[r.ID] = append(out[r.ID], r.Value)
	}
	return out, err
}

func (s *API) counts(ctx context.Context, sql string, args ...any) (map[int64]int, error) {
	rows, err := core.Rows[pair](ctx, s.Pool, sql, args...)
	out := map[int64]int{}
	for _, r := range rows {
		out[r.ID] = int(r.Value)
	}
	return out, err
}

func (s *API) labelsOf(ctx context.Context, q db.Q, kind string, ids []int64) (map[int64][]label, error) {
	type row struct {
		label
		TargetID int64
	}
	rows, err := core.Rows[row](ctx, q, `SELECT l.id, l.title, l.color, l.description, l.project_id, l.group_id, l.archived, l.lock_on_merge, NULL::int priority, false subscribed, k.target_id
		FROM label_links k JOIN labels l ON l.id = k.label_id WHERE k.target_type = $1 AND k.target_id = ANY($2) ORDER BY l.title`, kind, ids)
	out := map[int64][]label{}
	for _, r := range rows {
		out[r.TargetID] = append(out[r.TargetID], r.label)
	}
	return out, err
}

func (s *API) related(ctx context.Context, kind string, list []*Issuable, extraUsers ...int64) (*related, error) {
	r := &related{}
	ids, projects, miles := []int64{}, []int64{}, []int64{}
	users := extraUsers
	for _, i := range list {
		ids = append(ids, i.ID)
		projects = append(projects, i.ProjectID)
		users = append(users, core.Deref(i.AuthorID))
		if i.MilestoneID != nil {
			miles = append(miles, *i.MilestoneID)
		}
	}
	var err error
	step := func(f func() error) {
		if err == nil {
			err = f()
		}
	}
	step(func() (e error) { r.labels, e = s.labelsOf(ctx, s.Pool, kind, ids); return })
	step(func() (e error) {
		if kind == mrKind {
			if r.assignees, e = s.pairs(ctx, `SELECT merge_request_id id, user_id AS value FROM merge_request_assignees WHERE merge_request_id = ANY($1) ORDER BY id`, ids); e == nil {
				r.reviewers, e = s.pairs(ctx, `SELECT merge_request_id id, user_id AS value FROM merge_request_reviewers WHERE merge_request_id = ANY($1) ORDER BY id`, ids)
			}
			return
		}
		r.assignees, e = s.pairs(ctx, `SELECT issue_id id, user_id AS value FROM issue_assignees WHERE issue_id = ANY($1) ORDER BY user_id`, ids)
		return
	})
	step(func() (e error) {
		r.notes, e = s.counts(ctx, `SELECT noteable_id id, count(*) AS value FROM notes WHERE noteable_type = $1 AND noteable_id = ANY($2) AND NOT system GROUP BY 1`, kind, ids)
		return
	})
	for name, m := range map[string]*map[int64]int{"thumbsup": &r.up, "thumbsdown": &r.down} {
		step(func() (e error) {
			*m, e = s.counts(ctx, `SELECT awardable_id id, count(*) AS value FROM award_emoji WHERE awardable_type = $1 AND awardable_id = ANY($2) AND name = $3 GROUP BY 1`, kind, ids, name)
			return
		})
	}
	step(func() (e error) {
		col := (&Issuable{Kind: kind}).column()
		r.spent, e = s.counts(ctx, `SELECT `+col+` id, sum(time_spent) AS value FROM timelogs WHERE `+col+` = ANY($1) GROUP BY 1`, ids)
		return
	})
	step(func() (e error) {
		w := &core.Where{}
		w.Add("m.id = ANY(?)", miles)
		var ms []milestone
		ms, e = s.milestones(ctx, w, "")
		r.miles = map[int64]M{}
		for _, m := range ms {
			r.miles[m.ID] = s.milestoneView(m)
		}
		return
	})
	step(func() (e error) {
		w := &core.Where{}
		w.Add("p.id = ANY(?)", projects)
		var ps []core.Project
		ps, e = s.Projects(ctx, w, "")
		r.projects = map[int64]*core.Project{}
		for i := range ps {
			r.projects[ps[i].ID] = &ps[i]
		}
		return
	})
	step(func() (e error) {
		for _, m := range []map[int64][]int64{r.assignees, r.reviewers} {
			for _, l := range m {
				users = append(users, l...)
			}
		}
		r.users, e = s.UsersByID(ctx, users)
		return
	})
	return r, err
}

func (s *API) person(users map[int64]*core.User, id *int64) any {
	if id == nil || users[*id] == nil {
		return nil
	}
	return s.UserView(users[*id])
}

func (s *API) people(users map[int64]*core.User, ids []int64) []M {
	out := []M{}
	for _, id := range ids {
		if users[id] != nil {
			out = append(out, s.UserView(users[id]))
		}
	}
	return out
}

var taskRe = regexp.MustCompile(`(?m)^\s*(?:[-*+]|\d+[.)])\s+\[([ xX])\]\s`)

func humanTime(seconds int) any {
	if seconds == 0 {
		return nil
	}
	out, sign := []string{}, ""
	if seconds < 0 {
		sign, seconds = "-", -seconds
	}
	for _, u := range []struct {
		name string
		n    int
	}{{"mo", 576000}, {"w", 144000}, {"d", 28800}, {"h", 3600}, {"m", 60}, {"s", 1}} {
		if v := seconds / u.n; v > 0 {
			out, seconds = append(out, strconv.Itoa(v)+u.name), seconds%u.n
		}
	}
	return sign + strings.Join(out, " ")
}

var durationRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(mo|w|d|h|m|s)`)

// parseDuration reads GitLab's durations: 1w 3d 2h 30m, with days of 8 hours.
func parseDuration(v string) (int, bool) {
	total, neg := 0.0, strings.HasPrefix(strings.TrimSpace(v), "-")
	found := durationRe.FindAllStringSubmatch(v, -1)
	for _, m := range found {
		n, _ := strconv.ParseFloat(m[1], 64)
		total += n * map[string]float64{"mo": 576000, "w": 144000, "d": 28800, "h": 3600, "m": 60, "s": 1}[m[2]]
	}
	if neg {
		total = -total
	}
	return int(total), len(found) > 0
}

func timeStats(estimate, spent int) M {
	return M{"time_estimate": estimate, "total_time_spent": spent, "human_time_estimate": humanTime(estimate), "human_total_time_spent": humanTime(spent)}
}

// issuableView is the part shared by issues and merge requests.
func (s *API) issuableView(i *Issuable, r *related, details bool) M {
	p := r.projects[i.ProjectID]
	full := ""
	if p != nil {
		full = p.FullPath
	}
	sign := "#"
	if i.Kind == mrKind {
		sign = "!"
	}
	var labels any = titles(r.labels[i.ID])
	if details {
		labels = views(r.labels[i.ID], label.basic)
	}
	assignees := s.people(r.users, r.assignees[i.ID])
	var assignee, mile any
	if len(assignees) > 0 {
		assignee = assignees[0]
	}
	if i.MilestoneID != nil && r.miles[*i.MilestoneID] != nil {
		mile = r.miles[*i.MilestoneID]
	}
	done, tasks := 0, taskRe.FindAllStringSubmatch(core.Deref(i.Description), -1)
	for _, t := range tasks {
		if t[1] != " " {
			done++
		}
	}
	return M{"id": i.ID, "iid": i.IID, "project_id": i.ProjectID, "title": i.Title, "description": i.Description, "state": i.State(), "created_at": httpx.Time(i.CreatedAt), "updated_at": httpx.Time(i.UpdatedAt),
		"labels": labels, "milestone": mile, "assignees": assignees, "assignee": assignee, "author": s.person(r.users, i.AuthorID), "user_notes_count": r.notes[i.ID], "upvotes": r.up[i.ID], "downvotes": r.down[i.ID],
		"discussion_locked": i.DiscussionLocked, "web_url": s.WebURL("%s/-/%s/%d", full, i.path(), i.IID), "time_stats": timeStats(i.TimeEstimate, r.spent[i.ID]),
		"task_completion_status": M{"count": len(tasks), "completed_count": done}, "imported": false, "imported_from": "none",
		"references": M{"short": sign + strconv.FormatInt(i.IID, 10), "relative": sign + strconv.FormatInt(i.IID, 10), "full": full + sign + strconv.FormatInt(i.IID, 10)}}
}

// filterIssuables applies the filters shared by the lists. x is the alias of the table.
func (s *API) filterIssuables(c *C, w *core.Where, kind, x string) error {
	u, p := core.AuthOf(c).User, c.P
	var me int64
	if u != nil {
		me = u.ID
	}
	assigned := `EXISTS (SELECT 1 FROM issue_assignees a WHERE a.issue_id = ` + x + `.id AND a.user_id = ANY(?))`
	if kind == mrKind {
		assigned = `EXISTS (SELECT 1 FROM merge_request_assignees a WHERE a.merge_request_id = ` + x + `.id AND a.user_id = ANY(?))`
	}
	labelled := `EXISTS (SELECT 1 FROM label_links k JOIN labels l ON l.id = k.label_id WHERE k.target_type = '` + kind + `' AND k.target_id = ` + x + `.id AND l.title = ?)`
	anyLabel := `EXISTS (SELECT 1 FROM label_links k WHERE k.target_type = '` + kind + `' AND k.target_id = ` + x + `.id)`
	userIDs := func(names []string) ([]int64, error) {
		for i := range names {
			names[i] = strings.ToLower(names[i])
		}
		return core.Col[int64](c.R.Context(), s.Pool, `SELECT id FROM users WHERE lower(username) = ANY($1)`, names)
	}
	if state, ok := map[string]int{"opened": 1, "closed": 2, "merged": 3, "locked": 4}[p.Str("state")]; ok {
		w.Add(x+".state_id = ?", state)
	}
	if v := p.Ints("iids"); len(v) > 0 {
		w.Add(x+".iid = ANY(?)", v)
	}
	if v := p.Str("search"); v != "" {
		in, conds, args := p.Str("in"), []string{}, []any{}
		for _, col := range []string{"title", "description"} {
			if in == "" || strings.Contains(in, col) {
				conds, args = append(conds, x+"."+col+" ILIKE ?"), append(args, core.Like(v))
			}
		}
		if len(conds) > 0 {
			w.Add(strings.Join(conds, " OR "), args...)
		}
	}
	switch strings.ReplaceAll(p.Str("scope"), "-", "_") {
	case "created_by_me":
		w.Add(x+".author_id = ?", me)
	case "assigned_to_me":
		w.Add(assigned, []int64{me})
	case "reviews_for_me":
		w.Add(`EXISTS (SELECT 1 FROM merge_request_reviewers a WHERE a.merge_request_id = `+x+`.id AND a.user_id = ?)`, me)
	}
	apply := func(q httpx.Params, not string) error {
		if v := q.Ints("author_id"); len(v) > 0 {
			w.Add(not+"("+x+".author_id = ANY(?))", v)
		}
		if v := q.List("author_username"); len(v) > 0 {
			ids, err := userIDs(v)
			if err != nil {
				return err
			}
			w.Add(not+"("+x+".author_id = ANY(?))", ids)
		}
		switch v := q.Str("assignee_id"); strings.ToLower(v) {
		case "":
		case "none", "0":
			w.Add(not + "(NOT " + strings.ReplaceAll(assigned, " AND a.user_id = ANY(?)", "") + ")")
		case "any":
			w.Add(not + strings.ReplaceAll(assigned, " AND a.user_id = ANY(?)", ""))
		default:
			w.Add(not+assigned, q.Ints("assignee_id"))
		}
		if v := q.List("assignee_username"); len(v) > 0 {
			ids, err := userIDs(v)
			if err != nil {
				return err
			}
			w.Add(not+assigned, ids)
		}
		for _, l := range q.List("labels") {
			switch strings.ToLower(l) {
			case "none":
				w.Add(not + "(NOT " + anyLabel + ")")
			case "any":
				w.Add(not + anyLabel)
			default:
				w.Add(not+labelled, l)
			}
		}
		switch v := q.Str("milestone"); strings.ToLower(v) {
		case "":
		case "none":
			w.Add(not + "(" + x + ".milestone_id IS NULL)")
		case "any":
			w.Add(not + "(" + x + ".milestone_id IS NOT NULL)")
		default:
			w.Add(not+"("+x+".milestone_id IN (SELECT id FROM milestones WHERE title = ?))", v)
		}
		if v := q.Int64("milestone_id", 0); v > 0 {
			w.Add(not+"("+x+".milestone_id = ?)", v)
		}
		return nil
	}
	if err := apply(p, ""); err != nil {
		return err
	}
	if n := p.Map("not"); len(n) > 0 {
		if err := apply(n, "NOT "); err != nil {
			return err
		}
	}
	if v := p.Str("my_reaction_emoji"); v != "" {
		w.Add(`EXISTS (SELECT 1 FROM award_emoji a WHERE a.awardable_type = '`+kind+`' AND a.awardable_id = `+x+`.id AND a.user_id = ? AND a.name = ?)`, me, v)
	}
	for _, f := range [][3]string{{"created_after", "created_at", ">="}, {"created_before", "created_at", "<="}, {"updated_after", "updated_at", ">="}, {"updated_before", "updated_at", "<="}} {
		if t := httpx.ParseTime(p.Str(f[0])); t != nil {
			w.Add(x+"."+f[1]+" "+f[2]+" ?", *t)
		}
	}
	return nil
}

func issuableOrder(c *C, x string) string {
	dir := "DESC"
	if c.P.Str("sort") == "asc" {
		dir = "ASC"
	}
	col, ok := map[string]string{"updated_at": "updated_at", "title": "title", "relative_position": "relative_position", "due_date": "due_date"}[c.P.Str("order_by")]
	if !ok || x == "m" && (col == "relative_position" || col == "due_date") {
		col = "created_at"
	}
	return fmt.Sprintf("ORDER BY %s.%s %s NULLS LAST, %s.id %s", x, col, dir, x, dir)
}

// availableLabels are the labels of a project with the ones of its groups.
func (s *API) availableLabels(ctx context.Context, q db.Q, p *core.Project) ([]label, error) {
	return core.Rows[label](ctx, q, `SELECT l.id, l.title, l.color, l.description, l.project_id, l.group_id, l.archived, l.lock_on_merge, y.priority, false subscribed FROM labels l
		LEFT JOIN label_priorities y ON y.label_id = l.id AND y.project_id = $1 WHERE l.project_id = $1 OR l.group_id = ANY($2) ORDER BY l.title`, p.ID, p.TraversalIDs)
}

// setLabels gives an issuable exactly these labels, and creates the missing ones.
func (s *API) setLabels(ctx context.Context, tx pgx.Tx, u *core.User, p *core.Project, i *Issuable, names []string) (changed bool, err error) {
	all, err := s.availableLabels(ctx, tx, p)
	if err != nil {
		return false, err
	}
	byName := map[string]int64{}
	for _, l := range all {
		byName[l.Title] = l.ID
	}
	want := map[int64]bool{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		id, ok := byName[n]
		if !ok {
			if err := tx.QueryRow(ctx, `INSERT INTO labels (title, color, project_id, type, created_at, updated_at) VALUES ($1, $2, $3, 'ProjectLabel', now(), now()) RETURNING id`, n, labelColor(), p.ID).Scan(&id); err != nil {
				return false, err
			}
			byName[n] = id
		}
		want[id] = true
	}
	// A scoped label replaces the one of the same scope.
	scopes := map[string]int64{}
	for _, n := range names {
		if at := strings.LastIndex(n, "::"); at > 0 {
			if old, ok := scopes[n[:at]]; ok {
				delete(want, old)
			}
			scopes[n[:at]] = byName[strings.TrimSpace(n)]
		}
	}
	have, err := core.Col[int64](ctx, tx, `SELECT label_id FROM label_links WHERE target_type = $1 AND target_id = $2`, i.Kind, i.ID)
	if err != nil {
		return false, err
	}
	event := func(id int64, action int) error {
		changed = true
		_, err := tx.Exec(ctx, `INSERT INTO resource_label_events (action, `+i.column()+`, label_id, user_id, created_at, namespace_id) VALUES ($1, $2, $3, $4, now(), $5)`, action, i.ID, id, u.ID, p.ProjectNamespaceID)
		return err
	}
	for _, id := range have {
		if !want[id] {
			if _, err := tx.Exec(ctx, `DELETE FROM label_links WHERE target_type = $1 AND target_id = $2 AND label_id = $3`, i.Kind, i.ID, id); err != nil {
				return false, err
			}
			if err := event(id, 2); err != nil {
				return false, err
			}
		}
		delete(want, id)
	}
	for id := range want {
		if _, err := tx.Exec(ctx, `INSERT INTO label_links (label_id, target_id, target_type, created_at, updated_at, namespace_id) VALUES ($1, $2, $3, now(), now(), $4)`, id, i.ID, i.Kind, p.ProjectNamespaceID); err != nil {
			return false, err
		}
		if err := event(id, 1); err != nil {
			return false, err
		}
	}
	return changed, nil
}

// labelColor is a random one, for a label which is created without any.
func labelColor() string {
	palette := []string{"#6699cc", "#dc143c", "#ed9121", "#009966", "#9400d3", "#36454f", "#cd5b45", "#8fbc8f", "#00b140", "#808080"}
	return palette[rand.IntN(len(palette))] // #nosec G404 -- a color isn't a secret
}

// applyLabels reads the labels, add_labels and remove_labels parameters. They are ignored below developer: a label can call
// an agent.
func (s *API) applyLabels(c *C, tx pgx.Tx, u *core.User, p *Project, i *Issuable) (bool, error) {
	if !p.Can(Develop) || !c.P.Has("labels") && !c.P.Has("add_labels") && !c.P.Has("remove_labels") {
		return false, nil
	}
	ctx := c.R.Context()
	now, err := s.labelsOf(ctx, tx, i.Kind, []int64{i.ID})
	if err != nil {
		return false, err
	}
	names := titles(now[i.ID])
	if c.P.Has("labels") {
		names = c.P.List("labels")
	}
	names = append(names, c.P.List("add_labels")...)
	drop := c.P.List("remove_labels")
	names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(drop, n) })
	return s.setLabels(ctx, tx, u, p.Project, i, names)
}

// setPeople replaces the assignees or the reviewers. It returns the new ones.
func (s *API) setPeople(ctx context.Context, tx pgx.Tx, u *core.User, p *core.Project, i *Issuable, table string, ids []int64) (added, removed []int64, err error) {
	have, err := core.Col[int64](ctx, tx, `SELECT user_id FROM `+table+` WHERE `+i.column()+` = $1`, i.ID)
	if err != nil {
		return nil, nil, err
	}
	want := []int64{}
	for _, id := range ids {
		if id > 0 && !slices.Contains(want, id) {
			want = append(want, id)
		}
	}
	if want, err = core.Col[int64](ctx, tx, `SELECT id FROM users WHERE id = ANY($1) ORDER BY id`, want); err != nil {
		return nil, nil, err
	}
	for _, id := range have {
		if !slices.Contains(want, id) {
			removed = append(removed, id)
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+i.column()+` = $1 AND user_id = ANY($2)`, i.ID, removed); err != nil {
		return nil, nil, err
	}
	for _, id := range want {
		if slices.Contains(have, id) {
			continue
		}
		added = append(added, id)
		sql := `INSERT INTO ` + table + ` (` + i.column() + `, user_id, project_id, created_at) VALUES ($1, $2, $3, now())`
		scope := p.ID
		if table == "issue_assignees" {
			sql, scope = `INSERT INTO issue_assignees (issue_id, user_id, namespace_id) VALUES ($1, $2, $3)`, p.ProjectNamespaceID
		}
		if _, err = tx.Exec(ctx, sql, i.ID, id, scope); err != nil {
			return nil, nil, err
		}
	}
	names := func(ids []int64) string {
		l, _ := core.Col[string](ctx, tx, `SELECT '@' || username FROM users WHERE id = ANY($1)`, ids)
		return strings.Join(l, ", ")
	}
	what := [2]string{"assigned to ", "unassigned "}
	if table == "merge_request_reviewers" {
		what = [2]string{"requested review from ", "removed review request for "}
	}
	text := []string{}
	if len(added) > 0 {
		text = append(text, what[0]+names(added))
	}
	if len(removed) > 0 {
		text = append(text, what[1]+names(removed))
	}
	if len(text) > 0 {
		action := "assignee"
		if table == "merge_request_reviewers" {
			action = "reviewer"
		}
		err = s.systemNote(ctx, tx, u, p, i, action, strings.Join(text, " and "))
	}
	return added, removed, err
}

func newDiscussionID() string {
	h := sha1.Sum([]byte(httpx.NewID() + httpx.NewID()))
	return hex.EncodeToString(h[:])
}

func (s *API) systemNote(ctx context.Context, q db.Q, u *core.User, p *core.Project, i *Issuable, action, text string) error {
	_, err := q.Exec(ctx, `WITH n AS (INSERT INTO notes (note, noteable_type, noteable_id, author_id, project_id, namespace_id, system, discussion_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $8::bigint, true, $6, now(), now()) RETURNING id)
		INSERT INTO system_note_metadata (note_id, action, created_at, updated_at, namespace_id) SELECT id, $7, now(), now(), $8::bigint FROM n`, text, i.Kind, i.ID, u.ID, p.ID, newDiscussionID(), action, p.ProjectNamespaceID)
	return err
}

const (
	todoAssigned, todoMentioned, todoBuildFailed, todoReview = 1, 2, 3, 9
)

// todo adds an entry in someone's to-do list, once while it's pending.
func (s *API) todo(ctx context.Context, q db.Q, p *core.Project, i *Issuable, author int64, action int, note *int64, users ...int64) error {
	for _, id := range users {
		if id == author {
			continue
		}
		if _, err := q.Exec(ctx, `INSERT INTO todos (user_id, project_id, target_id, target_type, author_id, action, state, note_id, created_at, updated_at)
			SELECT $1::bigint, $2, $3::bigint, $4::text, $5, $6, 'pending', $7, now(), now() WHERE NOT EXISTS (SELECT 1 FROM todos WHERE user_id = $1 AND target_type = $4::text AND target_id = $3 AND action = $6 AND state = 'pending')`,
			id, p.ID, i.ID, i.Kind, author, action, note); err != nil {
			return err
		}
	}
	return nil
}

var mentionRe = regexp.MustCompile(`(?:^|[^\w@/.])@([A-Za-z0-9_][\w.-]*)`)

// mentions are the usernames of a text.
func mentions(text string) []string {
	names := []string{}
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		names = append(names, strings.ToLower(strings.TrimRight(m[1], ".")))
	}
	return names
}

// mention tells the people named in a text who can see the project.
func (s *API) mention(ctx context.Context, q db.Q, p *core.Project, i *Issuable, author int64, note *int64, text string) error {
	names := mentions(text)
	if len(names) == 0 {
		return nil
	}
	min := core.Guest
	if i.Confidential {
		min = core.Planner
	}
	ids, err := core.Col[int64](ctx, q, `SELECT u.id FROM users u WHERE lower(u.username) = ANY($1) AND u.state = 'active' AND (($3 >= 10 AND NOT $5) OR u.admin OR EXISTS (SELECT 1 FROM gitness_member_projects(u.id) m WHERE m.id = $2 AND m.level >= $4))`, names, p.ID, p.VisibilityLevel, min, i.Confidential)
	if err != nil {
		return err
	}
	return s.todo(ctx, q, p, i, author, todoMentioned, note, ids...)
}

// reference notes on an issue that something else mentions it.
var refRe = regexp.MustCompile(`(?:^|[\s(\[,;:])((?:[A-Za-z0-9_][\w./-]*)?)([#!])(\d+)\b`)

func (s *API) crossReference(ctx context.Context, u *core.User, p *core.Project, from, text string) error {
	seen := map[string]bool{}
	for _, m := range refRe.FindAllStringSubmatch(text, 20) {
		if seen[m[0]] || m[1]+m[2]+m[3] == from {
			continue
		}
		seen[m[0]] = true
		target := p
		if m[1] != "" {
			other, err := s.ProjectByRef(ctx, m[1])
			if err != nil {
				return err
			}
			if other == nil {
				continue
			}
			if level, err := s.ProjectAccess(ctx, u, other); err != nil || level < core.Guest {
				continue
			}
			target = other
		}
		iid, _ := strconv.ParseInt(m[3], 10, 64)
		kind := issueKind
		if m[2] == "!" {
			kind = mrKind
		}
		i, err := s.issuable(ctx, s.Pool, kind, target.ID, iid)
		if err != nil || i == nil {
			continue
		}
		src := from
		if target.ID != p.ID {
			src = p.FullPath + from
		}
		note := "mentioned in " + map[bool]string{true: "merge request ", false: "issue "}[strings.Contains(from, "!")] + src
		if !strings.ContainsAny(from, "#!") {
			note = "mentioned in commit " + src
		}
		if n, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM notes WHERE noteable_type = $1 AND noteable_id = $2 AND system AND note = $3`, i.Kind, i.ID, note); err != nil || n > 0 {
			continue
		}
		if err := s.systemNote(ctx, s.Pool, u, target, i, "cross_reference", note); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) issuable(ctx context.Context, q db.Q, kind string, projectID, iid int64) (*Issuable, error) {
	if kind == mrKind {
		return core.Row[Issuable](ctx, q, `SELECT id, iid, target_project_id project_id, title, description, state_id, author_id, milestone_id, created_at, updated_at, coalesce(time_estimate, 0) time_estimate, discussion_locked, coalesce(lock_version, 0) lock_version, 'MergeRequest' kind, false confidential
			FROM merge_requests WHERE target_project_id = $1 AND iid = $2`, projectID, iid)
	}
	return core.Row[Issuable](ctx, q, `SELECT id, iid, project_id, coalesce(title, '') title, description, state_id, author_id, milestone_id, created_at, updated_at, coalesce(time_estimate, 0) time_estimate, discussion_locked, coalesce(lock_version, 0) lock_version, 'Issue' kind, confidential
		FROM issues WHERE project_id = $1 AND iid = $2`, projectID, iid)
}

// anIssuable gives a handler the issue or the merge request of the path, if the caller may see it.
func (s *API) anIssuable(kind string, h func(c *C, p *Project, i *Issuable) error) httpx.Handler {
	ability, param, name := ReadIssues, "issue_iid", "Issue"
	if kind == mrKind {
		ability, param, name = ReadMRs, "merge_request_iid", "Merge Request"
	}
	return s.project(ability, func(c *C, p *Project) error {
		if kind == mrKind && c.R.Method != "GET" && c.R.Method != "HEAD" && p.User != nil && p.User.ExternalReporter && p.Level < core.Guest {
			return httpx.Forbidden("you can only open issues on this project")
		}
		iid, err := c.ID(param)
		if err != nil {
			return err
		}
		i, err := s.issuable(c.R.Context(), s.Pool, kind, p.ID, iid)
		if err != nil {
			return err
		}
		if i == nil || i.Confidential && !s.seesConfidential(c.R.Context(), p, i) {
			return httpx.NotFound(name)
		}
		return h(c, p, i)
	})
}

func (s *API) seesConfidential(ctx context.Context, p *Project, i *Issuable) bool {
	if p.User == nil {
		return false
	}
	if p.Can(Report) || i.AuthorID != nil && *i.AuthorID == p.User.ID {
		return true
	}
	ok, _ := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM issue_assignees WHERE issue_id = $1 AND user_id = $2)`, i.ID, p.User.ID)
	return ok
}

// mayEdit tells whether the caller may change an issuable.
func (p *Project) mayEdit(i *Issuable) bool {
	if p.User == nil || p.Archived {
		return false
	}
	min := core.Planner
	if i.Kind == mrKind {
		min = core.Developer
	}
	return p.Level >= min || i.AuthorID != nil && *i.AuthorID == p.User.ID
}

func (s *API) stateEvent(ctx context.Context, q db.Q, u *core.User, p *core.Project, i *Issuable, state int, commit string) error {
	_, err := q.Exec(ctx, `INSERT INTO resource_state_events (user_id, `+i.column()+`, created_at, state, source_commit, namespace_id) VALUES ($1, $2, now(), $3, nullif($4, ''), $5)`, u.ID, i.ID, state, commit, p.ProjectNamespaceID)
	return err
}

func (s *API) milestoneEvent(ctx context.Context, q db.Q, u *core.User, p *core.Project, i *Issuable, old, now *int64) error {
	if core.Deref(old) == core.Deref(now) {
		return nil
	}
	action, id := 1, now
	if core.Deref(now) == 0 {
		action, id = 2, old
	}
	_, err := q.Exec(ctx, `INSERT INTO resource_milestone_events (user_id, `+i.column()+`, milestone_id, action, state, created_at, namespace_id) VALUES ($1, $2, $3, $4, $5, now(), $6)`, u.ID, i.ID, id, action, i.StateID, p.ProjectNamespaceID)
	return err
}

// milestoneParam checks that a milestone belongs to the project or to its groups.
func (s *API) milestoneParam(ctx context.Context, p *core.Project, id int64) (*int64, error) {
	if id == 0 {
		return nil, nil
	}
	ok, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM milestones WHERE id = $1 AND (project_id = $2 OR group_id = ANY($3)))`, id, p.ID, p.TraversalIDs)
	if err == nil && !ok {
		err = httpx.Invalid(M{"milestone_id": []string{"is invalid"}})
	}
	return &id, err
}

func (s *API) subscribed(ctx context.Context, u *core.User, i *Issuable) bool {
	if u == nil {
		return false
	}
	v, _ := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT subscribed FROM subscriptions WHERE user_id = $1 AND subscribable_type = $2 AND subscribable_id = $3 LIMIT 1),
		$4 = $1 OR EXISTS (SELECT 1 FROM notes WHERE noteable_type = $2 AND noteable_id = $3 AND author_id = $1 AND NOT system))`, u.ID, i.Kind, i.ID, core.Deref(i.AuthorID))
	return v
}

// issuableRoutes adds the routes which work the same way on issues and merge requests.
func (s *API) issuableRoutes(kind string, view func(c *C, p *Project, iid int64) (M, error)) {
	base, tag, what := "/projects/:id/issues/:issue_iid", "Issues", "an issue"
	if kind == mrKind {
		base, tag, what = "/projects/:id/merge_requests/:merge_request_iid", "Merge requests", "a merge request"
	}
	signed := func(h func(c *C, p *Project, i *Issuable) error) httpx.Handler {
		return s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
			if p.User == nil {
				return httpx.Unauthorized()
			}
			return h(c, p, i)
		})
	}
	for name, on := range map[string]bool{"subscribe": true, "unsubscribe": false} {
		s.Add("POST", base+"/"+name, tag, strings.ToUpper(name[:1])+name[1:]+map[bool]string{true: " to ", false: " from "}[on]+what, "", kind, signed(func(c *C, p *Project, i *Issuable) error {
			ctx := c.R.Context()
			if s.subscribed(ctx, p.User, i) == on {
				c.W.WriteHeader(304)
				return nil
			}
			if err := s.Tx(ctx, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `DELETE FROM subscriptions WHERE user_id = $1 AND subscribable_type = $2 AND subscribable_id = $3`, p.User.ID, kind, i.ID); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, `INSERT INTO subscriptions (user_id, subscribable_type, subscribable_id, subscribed, project_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, now(), now())`, p.User.ID, kind, i.ID, on, p.ID)
				return err
			}); err != nil {
				return err
			}
			m, err := view(c, p, i.IID)
			if err != nil {
				return err
			}
			return c.Created(m)
		}))
	}
	s.Add("POST", base+"/todo", tag, "Add "+what+" to my to-do list", "", "Todo", signed(func(c *C, p *Project, i *Issuable) error {
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO todos (user_id, project_id, target_id, target_type, author_id, action, state, created_at, updated_at) VALUES ($1::bigint, $2, $3, $4, $1::bigint, 4, 'pending', now(), now())`, p.User.ID, p.ID, i.ID, kind); err != nil {
			return err
		}
		list, err := s.todos(c.R.Context(), p.User, "pending", "ORDER BY t.id DESC LIMIT 1")
		if err != nil {
			return err
		}
		return c.Created(list[0])
	}))

	s.Add("GET", base+"/time_stats", tag, "The time spent on "+what, "", "object", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error { return s.showTime(c, i, 200) }))
	estimate := func(v func(c *C) (int, error)) httpx.Handler {
		return s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
			if !p.mayEdit(i) || !p.Can(Report) {
				return httpx.Forbidden("")
			}
			n, err := v(c)
			if err != nil {
				return err
			}
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE `+i.table()+` SET time_estimate = $2, updated_at = now() WHERE id = $1`, i.ID, n); err != nil {
				return err
			}
			i.TimeEstimate = n
			return s.showTime(c, i, 200)
		})
	}
	duration := func(c *C) (int, error) {
		n, ok := parseDuration(c.P.Str("duration"))
		if !ok {
			return 0, httpx.BadRequest("duration is invalid")
		}
		return n, nil
	}
	s.Add("POST", base+"/time_estimate", tag, "Set the estimate of "+what, "duration* string For example 3h30m", "object", estimate(duration))
	s.Add("POST", base+"/reset_time_estimate", tag, "Remove the estimate", "", "object", estimate(func(*C) (int, error) { return 0, nil }))
	s.Add("POST", base+"/add_spent_time", tag, "Add time spent", "duration* string For example 3h30m, or -1h\nsummary string What was done", "object", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		if !p.Can(Report) {
			return httpx.Forbidden("")
		}
		n, err := duration(c)
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO timelogs (time_spent, `+i.column()+`, user_id, created_at, updated_at, spent_at, project_id, summary, namespace_id) VALUES ($1, $2, $3, now(), now(), now(), $4, nullif($5, ''), $6)`, n, i.ID, p.User.ID, p.ID, c.P.Str("summary"), p.ProjectNamespaceID); err != nil {
			return err
		}
		return s.showTime(c, i, 201)
	}))
	s.Add("POST", base+"/reset_spent_time", tag, "Remove the time spent", "", "object", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		if !p.Can(Report) {
			return httpx.Forbidden("")
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM timelogs WHERE `+i.column()+` = $1`, i.ID); err != nil {
			return err
		}
		return s.showTime(c, i, 200)
	}))
	s.Add("GET", base+"/participants", tag, "The people who take part", "", "User[]", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		ids, err := core.Col[int64](c.R.Context(), s.Pool, `SELECT DISTINCT author_id FROM notes WHERE noteable_type = $1 AND noteable_id = $2 AND NOT system AND author_id IS NOT NULL`, kind, i.ID)
		if err != nil {
			return err
		}
		if i.AuthorID != nil && !slices.Contains(ids, *i.AuthorID) {
			ids = append([]int64{*i.AuthorID}, ids...)
		}
		users, err := s.UsersByID(c.R.Context(), ids)
		if err != nil {
			return err
		}
		return httpx.Slice(c, s.people(users, ids))
	}))
	s.emojiRoutes(kind, base, tag, func(_ *C, _ *Project, i *Issuable) (string, int64, error) { return kind, i.ID, nil })
	s.eventRoutes(kind, base, tag)
	s.noteRoutes(kind, base, tag)
}

func (s *API) showTime(c *C, i *Issuable, status int) error {
	spent, err := core.One[int](c.R.Context(), s.Pool, `SELECT coalesce(sum(time_spent), 0)::int FROM timelogs WHERE `+i.column()+` = $1`, i.ID)
	if err != nil {
		return err
	}
	return c.JSON(status, timeStats(i.TimeEstimate, spent))
}

type award struct {
	ID, UserID, AwardableID int64
	Name, AwardableType     string
	CreatedAt, UpdatedAt    *time.Time
}

const awardCols = `id, user_id, awardable_id, awardable_type, name, created_at, updated_at`

// awardsOf are the reactions to some texts of the same kind.
func (s *API) awardsOf(ctx context.Context, kind string, ids []int64) (map[int64][]M, error) {
	list, err := core.Rows[award](ctx, s.Pool, `SELECT `+awardCols+` FROM award_emoji WHERE awardable_type = $1 AND awardable_id = ANY($2) ORDER BY id`, kind, ids)
	if err != nil {
		return nil, err
	}
	users, err := s.UsersByID(ctx, views(list, func(a award) int64 { return a.UserID }))
	if err != nil {
		return nil, err
	}
	out := map[int64][]M{}
	for _, a := range list {
		out[a.AwardableID] = append(out[a.AwardableID], s.awardView(users, a))
	}
	return out, nil
}

func (s *API) awardView(users map[int64]*core.User, a award) M {
	return M{"id": a.ID, "name": a.Name, "user": s.person(users, &a.UserID), "created_at": httpx.Time(a.CreatedAt), "updated_at": httpx.Time(a.UpdatedAt), "awardable_id": a.AwardableID, "awardable_type": a.AwardableType, "url": nil}
}

// emojiRoutes adds the reactions. on gives what a request reacts to: its kind and its id.
func (s *API) emojiRoutes(kind, base, tag string, on func(c *C, p *Project, i *Issuable) (string, int64, error)) {
	s.Add("GET", base+"/award_emoji", tag, "The reactions", "", "AwardEmoji[]", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		what, id, err := on(c, p, i)
		if err != nil {
			return err
		}
		all, err := s.awardsOf(c.R.Context(), what, []int64{id})
		if err != nil {
			return err
		}
		list := all[id]
		if list == nil {
			list = []M{}
		}
		return httpx.Slice(c, list)
	}))
	s.Add("GET", base+"/award_emoji/:award_id", tag, "A reaction", "", "AwardEmoji", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		what, id, err := on(c, p, i)
		if err != nil {
			return err
		}
		award, err := c.ID("award_id")
		if err != nil {
			return err
		}
		all, err := s.awardsOf(c.R.Context(), what, []int64{id})
		if err != nil {
			return err
		}
		for _, m := range all[id] {
			if m["id"] == award {
				return c.OK(m)
			}
		}
		return httpx.NotFound("Award Emoji")
	}))
	s.Add("POST", base+"/award_emoji", tag, "React with an emoji", "name* string Name, without the colons", "AwardEmoji", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		if p.User == nil {
			return httpx.Unauthorized()
		}
		what, id, err := on(c, p, i)
		if err != nil {
			return err
		}
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		a, err := core.Row[award](c.R.Context(), s.Pool, `INSERT INTO award_emoji (name, user_id, awardable_type, awardable_id, created_at, updated_at, namespace_id) SELECT $1::text, $2::bigint, $3::text, $4::bigint, now(), now(), $5
			WHERE NOT EXISTS (SELECT 1 FROM award_emoji WHERE name = $1::text AND user_id = $2 AND awardable_type = $3::text AND awardable_id = $4) RETURNING `+awardCols, strings.Trim(name, ":"), p.User.ID, what, id, p.ProjectNamespaceID)
		if err != nil {
			return err
		}
		if a == nil {
			return httpx.Fail(404, "404 Award Emoji Name has already been taken Not Found")
		}
		return c.Created(s.awardView(map[int64]*core.User{p.User.ID: p.User}, *a))
	}))
	s.Add("DELETE", base+"/award_emoji/:award_id", tag, "Remove a reaction", "", "", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		award, err := c.ID("award_id")
		if err != nil {
			return err
		}
		if p.User == nil {
			return httpx.Unauthorized()
		}
		what, id, err := on(c, p, i)
		if err != nil {
			return err
		}
		return s.deleted(c, "Award Emoji", `DELETE FROM award_emoji WHERE id = $1 AND awardable_type = $2 AND awardable_id = $3 AND (user_id = $4 OR $5)`, award, what, id, p.User.ID, p.User.Admin)
	}))
}

func (s *API) eventRoutes(kind, base, tag string) {
	type event struct {
		ID          int64
		UserID      *int64
		CreatedAt   *time.Time
		Action      int
		State       int
		LabelID     *int64
		MilestoneID *int64
	}
	for what, cols := range map[string]string{"label": "action, 0 state, label_id, NULL::bigint milestone_id", "state": "0 AS action, state, NULL::bigint label_id, NULL::bigint milestone_id", "milestone": "action, state, NULL::bigint label_id, milestone_id"} {
		s.Add("GET", base+"/resource_"+what+"_events", tag, "The history of the "+what, "", "object[]", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
			ctx := c.R.Context()
			list, err := core.Rows[event](ctx, s.Pool, `SELECT id, user_id, created_at, `+cols+` FROM resource_`+what+`_events WHERE `+i.column()+` = $1 ORDER BY id`, i.ID)
			if err != nil {
				return err
			}
			users, err := s.UsersByID(ctx, views(list, func(e event) int64 { return core.Deref(e.UserID) }))
			if err != nil {
				return err
			}
			labels, err := core.Rows[label](ctx, s.Pool, `SELECT id, title, color, description, project_id, group_id, archived, lock_on_merge, NULL::int priority, false subscribed FROM labels WHERE id = ANY($1)`, views(list, func(e event) int64 { return core.Deref(e.LabelID) }))
			if err != nil {
				return err
			}
			w := &core.Where{}
			w.Add("m.id = ANY(?)", views(list, func(e event) int64 { return core.Deref(e.MilestoneID) }))
			miles, err := s.milestones(ctx, w, "")
			if err != nil {
				return err
			}
			return httpx.Slice(c, views(list, func(e event) M {
				m := M{"id": e.ID, "user": s.person(users, e.UserID), "created_at": httpx.Time(e.CreatedAt), "resource_type": kind, "resource_id": i.ID}
				switch what {
				case "state":
					m["state"] = map[int]string{1: "opened", 2: "closed", 3: "merged", 5: "reopened"}[e.State]
				default:
					m["action"] = map[int]string{1: "add", 2: "remove"}[e.Action]
				}
				if what == "label" {
					m["label"] = nil
					for _, l := range labels {
						if l.ID == core.Deref(e.LabelID) {
							m["label"] = l.basic()
						}
					}
				}
				if what == "milestone" {
					m["milestone"] = nil
					for _, x := range miles {
						if x.ID == core.Deref(e.MilestoneID) {
							m["milestone"] = s.milestoneView(x)
						}
					}
				}
				return m
			}))
		}))
	}
}
