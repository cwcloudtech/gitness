package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

type note struct {
	ID           int64
	Note         string
	Type         *string
	AuthorID     *int64
	CreatedAt    *time.Time
	UpdatedAt    *time.Time
	System       bool
	NoteableID   *int64
	NoteableType string
	ProjectID    *int64
	CommitID     *string
	Position     *string
	ResolvedAt   *time.Time
	ResolvedByID *int64
	DiscussionID *string
	Confidential bool
	Action       *string
}

const noteSelect = `SELECT t.id, coalesce(t.note, '') note, t.type, t.author_id, t.created_at, t.updated_at, t.system, t.noteable_id, t.noteable_type, t.project_id, t.commit_id, t.position, t.resolved_at, t.resolved_by_id, t.discussion_id,
	coalesce(t.confidential, t.internal, false) confidential, y.action FROM notes t LEFT JOIN system_note_metadata y ON y.note_id = t.id `

// resolvable tells whether a note belongs to a thread which can be resolved.
func (n *note) resolvable() bool {
	t := core.Deref(n.Type)
	return !n.System && n.NoteableType == mrKind && (t == "DiscussionNote" || t == "DiffNote" || t == "LegacyDiffNote")
}

type position struct {
	BaseSHA      string `yaml:":base_sha" json:"base_sha"`
	StartSHA     string `yaml:":start_sha" json:"start_sha"`
	HeadSHA      string `yaml:":head_sha" json:"head_sha"`
	OldPath      string `yaml:":old_path" json:"old_path"`
	NewPath      string `yaml:":new_path" json:"new_path"`
	PositionType string `yaml:":position_type" json:"position_type"`
	OldLine      *int   `yaml:":old_line" json:"old_line"`
	NewLine      *int   `yaml:":new_line" json:"new_line"`
	LineRange    any    `yaml:":line_range" json:"line_range"`
}

const positionTag = "--- !ruby/object:Gitlab::Diff::Position\n"

// readPosition reads a position the way Rails wrote it.
func readPosition(text string) *position {
	var v struct{ Attributes position }
	if yaml.Unmarshal([]byte(strings.Replace(text, positionTag, "", 1)), &v) != nil || v.Attributes.HeadSHA == "" {
		return nil
	}
	v.Attributes.LineRange = plain(v.Attributes.LineRange)
	return &v.Attributes
}

// plain makes the YAML values of Ruby fit for JSON.
func plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := M{}
		for k, x := range v {
			out[strings.TrimPrefix(k, ":")] = plain(x)
		}
		return out
	case map[any]any:
		out := M{}
		for k, x := range v {
			out[strings.TrimPrefix(fmt.Sprint(k), ":")] = plain(x)
		}
		return out
	}
	return v
}

func (p *position) yaml() string {
	b, _ := yaml.Marshal(map[string]any{"attributes": p})
	return positionTag + string(b)
}

func (p *position) lineCode() string {
	name := p.NewPath
	if name == "" {
		name = p.OldPath
	}
	h := sha1.Sum([]byte(name))
	return fmt.Sprintf("%s_%d_%d", hex.EncodeToString(h[:]), core.Deref(p.OldLine), core.Deref(p.NewLine))
}

func (s *API) noteViews(ctx context.Context, list []note, iid int64) ([]M, error) {
	ids := []int64{}
	for _, n := range list {
		ids = append(ids, core.Deref(n.AuthorID), core.Deref(n.ResolvedByID))
	}
	users, err := s.UsersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	var all, diffs []int64
	for _, n := range list {
		all = append(all, n.ID)
		if core.Deref(n.Type) == "DiffNote" {
			diffs = append(diffs, n.ID)
		}
	}
	awards, err := s.awardsOf(ctx, "Note", all)
	if err != nil {
		return nil, err
	}
	suggested, err := core.Rows[suggestion](ctx, s.Pool, suggestionSelect+`WHERE note_id = ANY($1) ORDER BY note_id, relative_order`, diffs)
	if err != nil {
		return nil, err
	}
	return views(list, func(n note) M {
		m := M{"id": n.ID, "type": n.Type, "body": n.Note, "attachment": nil, "author": s.person(users, n.AuthorID), "created_at": httpx.Time(n.CreatedAt), "updated_at": httpx.Time(n.UpdatedAt), "system": n.System, "noteable_id": n.NoteableID,
			"noteable_type": n.NoteableType, "project_id": n.ProjectID, "resolvable": n.resolvable(), "confidential": n.Confidential, "internal": n.Confidential, "imported": false, "imported_from": "none", "noteable_iid": iid, "commands_changes": M{}}
		if n.System {
			m["system_note_icon"] = n.Action
		}
		if n.resolvable() {
			m["resolved"], m["resolved_by"], m["resolved_at"] = n.ResolvedAt != nil, s.person(users, n.ResolvedByID), httpx.Time(n.ResolvedAt)
		}
		if core.Deref(n.Type) == "DiffNote" {
			m["commit_id"], m["position"], m["suggestions"] = n.CommitID, readPosition(core.Deref(n.Position)), []M{}
			for i := range suggested {
				if suggested[i].NoteID == n.ID {
					m["suggestions"] = append(m["suggestions"].([]M), suggested[i].view(readPosition(core.Deref(n.Position))))
				}
			}
		}
		if m["award_emoji"] = awards[n.ID]; awards[n.ID] == nil {
			m["award_emoji"] = []M{}
		}
		return m
	}), nil
}

func (s *API) discussionViews(ctx context.Context, list []note, iid int64) ([]M, error) {
	all, err := s.noteViews(ctx, list, iid)
	if err != nil {
		return nil, err
	}
	out, at := []M{}, map[string]int{}
	for i, n := range list {
		id := core.Deref(n.DiscussionID)
		if id == "" {
			id = "note-" + strconv.FormatInt(n.ID, 10)
		}
		k, ok := at[id]
		if !ok {
			k = len(out)
			at[id] = k
			out = append(out, M{"id": id, "individual_note": n.Type == nil, "resolvable": false, "notes": []M{}})
		}
		d := out[k]
		d["notes"] = append(d["notes"].([]M), all[i])
		if n.resolvable() {
			done, had := d["resolved"].(bool)
			d["resolvable"], d["resolved"] = true, (done || !had) && n.ResolvedAt != nil
		}
	}
	return out, nil
}

// newNote is a comment to write.
type newNote struct {
	Text, Type, DiscussionID string
	Position                 *position
	Internal                 bool
	CreatedAt                time.Time
}

func (s *API) createNote(ctx context.Context, p *core.Project, u *core.User, i *Issuable, n newNote) (*note, error) {
	if n.CreatedAt.IsZero() {
		n.CreatedAt = core.Now()
	}
	if n.DiscussionID == "" {
		n.DiscussionID = newDiscussionID()
	}
	var pos, code, commit *string
	if n.Position != nil {
		pos, code = core.Ptr(n.Position.yaml()), core.Ptr(n.Position.lineCode())
	}
	var id int64
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO notes (note, noteable_type, noteable_id, author_id, project_id, type, discussion_id, position, original_position, line_code, commit_id, confidential, internal, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, nullif($6, ''), $7, $8, $8, $9, $10, nullif($11, false), $11, $12, $12) RETURNING id`, n.Text, i.Kind, i.ID, u.ID, p.ID, n.Type, n.DiscussionID, pos, code, commit, n.Internal, n.CreatedAt).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+i.table()+` SET updated_at = now() WHERE id = $1`, i.ID); err != nil {
			return err
		}
		if err := s.mention(ctx, tx, p, i, u.ID, &id, n.Text); err != nil {
			return err
		}
		return s.Event(ctx, tx, core.Event{Project: &p.ID, Author: u.ID, Action: core.ActionCommented, TargetType: map[bool]string{true: "DiffNote", false: map[bool]string{true: "DiscussionNote", false: "Note"}[n.Type != ""]}[n.Position != nil], TargetID: id})
	})
	if err != nil {
		return nil, err
	}
	if n.Position != nil {
		s.Warn("suggestions", s.saveSuggestions(ctx, p, p, id, n.Text, n.Position))
	}
	s.Later(ctx, "note", core.Task{User: u.ID, Project: p.ID, ID: id, Action: "create", Text: n.Text}.With(i))
	return core.Row[note](ctx, s.Pool, noteSelect+`WHERE t.id = $1`, id)
}

func (s *API) noteHook(ctx context.Context, u *core.User, p *core.Project, i *Issuable, id int64, action string) {
	n, err := core.Row[note](ctx, s.Pool, noteSelect+`WHERE t.id = $1`, id)
	if err != nil || n == nil {
		s.Warn("note webhook", err)
		return
	}
	var pos any
	if n.Position != nil {
		pos = readPosition(*n.Position)
	}
	kind, event := "note_events", "note"
	if n.Confidential || i.Confidential {
		kind, event = "confidential_note_events", "confidential_note"
	}
	data := M{"object_kind": "note", "event_type": event, "user": s.HookUser(u), "project_id": p.ID, "project": s.HookProject(ctx, p), "repository": s.HookRepository(p),
		"object_attributes": M{"id": n.ID, "note": n.Note, "description": n.Note, "noteable_type": i.Kind, "noteable_id": i.ID, "author_id": n.AuthorID, "created_at": hookTime(n.CreatedAt), "updated_at": hookTime(n.UpdatedAt), "project_id": p.ID, "attachment": nil, "line_code": nil,
			"commit_id": "", "system": n.System, "st_diff": nil, "type": n.Type, "position": pos, "original_position": pos, "change_position": nil, "discussion_id": n.DiscussionID, "resolved_at": hookTime(n.ResolvedAt), "resolved_by_id": n.ResolvedByID, "resolved_by_push": nil,
			"updated_by_id": nil, "action": action, "internal": n.Confidential, "url": s.WebURL("%s/-/%s/%d#note_%d", p.FullPath, i.path(), i.IID, n.ID)}}
	if i.Kind == mrKind {
		if m, err := s.mergeByID(ctx, i.ID); err == nil && m != nil {
			if attrs, _, err := s.mergeHookData(ctx, p, m); err == nil {
				data["merge_request"] = attrs
			}
		}
	} else if full, err := s.issueByID(ctx, s.Pool, i.ID); err == nil && full != nil {
		if attrs, _, err := s.issueHookData(ctx, p, full); err == nil {
			data["issue"] = attrs
		}
	}
	s.Hook(ctx, p, kind, data)
}

func (s *API) positionParam(ctx context.Context, p *core.Project, i *Issuable, v httpx.Params) (*position, error) {
	pos := &position{BaseSHA: v.Str("base_sha"), StartSHA: v.Str("start_sha"), HeadSHA: v.Str("head_sha"), OldPath: v.Str("old_path"), NewPath: v.Str("new_path"), PositionType: "text"}
	for name, dst := range map[string]**int{"old_line": &pos.OldLine, "new_line": &pos.NewLine} {
		if n := v.Int(name, 0); n > 0 {
			*dst = &n
		}
	}
	if pos.OldPath == "" {
		pos.OldPath = pos.NewPath
	}
	if pos.NewPath == "" {
		pos.NewPath = pos.OldPath
	}
	if pos.NewPath == "" || pos.OldLine == nil && pos.NewLine == nil {
		return nil, httpx.Invalid("400 Bad request - Note {:line_code=>[\"can't be blank\", \"must be a valid line code\"]}")
	}
	if pos.HeadSHA == "" || pos.BaseSHA == "" {
		d, err := s.lastDiff(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, httpx.Invalid("the merge request has no changes")
		}
		pos.BaseSHA, pos.StartSHA, pos.HeadSHA = d.Base, d.Start, d.Head
	}
	if pos.StartSHA == "" {
		pos.StartSHA = pos.BaseSHA
	}
	if _, err := s.Repo(p).Resolve(ctx, pos.HeadSHA); err != nil {
		return nil, httpx.Invalid("head_sha is invalid")
	}
	return pos, nil
}

func (s *API) noteRoutes(kind, base, tag string) {
	notes := func(ctx context.Context, p *Project, i *Issuable, cond string, args ...any) ([]note, error) {
		if !p.Can(Report) {
			cond = "AND NOT coalesce(t.confidential, t.internal, false) " + cond
		}
		return core.Rows[note](ctx, s.Pool, noteSelect+`WHERE t.noteable_type = $1 AND t.noteable_id = $2 `+cond, append([]any{kind, i.ID}, args...)...)
	}
	find := func(c *C, p *Project, i *Issuable) (*note, error) {
		id, err := c.ID("note_id")
		if err != nil {
			return nil, err
		}
		l, err := notes(c.R.Context(), p, i, "AND t.id = $3", id)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, httpx.NotFound("Note")
		}
		return &l[0], nil
	}
	s.emojiRoutes(kind, base+"/notes/:note_id", tag, func(c *C, p *Project, i *Issuable) (string, int64, error) {
		n, err := find(c, p, i)
		if err != nil {
			return "", 0, err
		}
		return "Note", n.ID, nil
	})
	one := func(c *C, status int, n *note, i *Issuable) error {
		v, err := s.noteViews(c.R.Context(), []note{*n}, i.IID)
		if err != nil {
			return err
		}
		return c.JSON(status, v[0])
	}
	mayComment := func(p *Project, i *Issuable) error {
		switch {
		case p.User == nil:
			return httpx.Unauthorized()
		case p.Archived, core.Deref(i.DiscussionLocked) && p.Level < core.Guest:
			return httpx.Forbidden("")
		}
		return nil
	}
	write := func(c *C, p *Project, i *Issuable, n newNote) (*note, error) {
		if err := mayComment(p, i); err != nil {
			return nil, err
		}
		body, err := need(c, "body")
		if err != nil {
			return nil, err
		}
		n.Internal = p.Can(Report) && (c.P.Bool("internal", false) || c.P.Bool("confidential", false))
		if t := httpx.ParseTime(c.P.Str("created_at")); t != nil && p.Can(Own) {
			n.CreatedAt = *t
		}
		text, changes, err := s.quickActions(c, p, i, body)
		if err != nil {
			return nil, err
		}
		if text == "" { // only commands: nothing to keep
			c.W.Header().Set("Content-Type", "application/json")
			return nil, &httpx.Error{Status: 202, Body: M{"commands_changes": changes, "summary": []string{"Applied the commands."}}}
		}
		n.Text = text
		made, err := s.createNote(c.R.Context(), p.Project, p.User, i, n)
		if err == nil {
			s.callAI(c, p, i, made.ID, made.AuthorID, "", made.Note)
		}
		return made, err
	}
	edit := func(c *C, p *Project, i *Issuable, n *note) (*note, error) {
		ctx := c.R.Context()
		if p.User == nil {
			return nil, httpx.Unauthorized()
		}
		mine := n.AuthorID != nil && *n.AuthorID == p.User.ID
		if c.P.Has("body") {
			if !mine && !p.Can(Maintain) || n.System {
				return nil, httpx.Forbidden("")
			}
			body, err := need(c, "body")
			if err != nil {
				return nil, err
			}
			if _, err := s.Pool.Exec(ctx, `UPDATE notes SET note = $2, note_html = NULL, updated_at = now(), last_edited_at = now(), updated_by_id = $3 WHERE id = $1`, n.ID, body, p.User.ID); err != nil {
				return nil, err
			}
			if n.Position != nil {
				s.Warn("suggestions", s.saveSuggestions(ctx, p.Project, p.Project, n.ID, body, readPosition(*n.Position)))
			}
			s.Later(ctx, "note", core.Task{User: p.User.ID, Project: p.ID, ID: n.ID, Action: "update"}.With(i))
			s.callAI(c, p, i, n.ID, n.AuthorID, n.Note, body)
		}
		if c.P.Has("resolved") && n.resolvable() {
			if err := s.resolve(ctx, p, i, core.Deref(n.DiscussionID), c.P.Bool("resolved", false)); err != nil {
				return nil, err
			}
		}
		return core.Row[note](ctx, s.Pool, noteSelect+`WHERE t.id = $1`, n.ID)
	}
	remove := func(c *C, p *Project, i *Issuable) error {
		n, err := find(c, p, i)
		if err != nil {
			return err
		}
		if p.User == nil || n.System || core.Deref(n.AuthorID) != p.User.ID && !p.Can(Maintain) {
			return httpx.Forbidden("")
		}
		return s.deleted(c, "Note", `DELETE FROM notes WHERE id = $1`, n.ID)
	}

	s.Add("GET", base+"/notes", tag, "List the comments", "sort asc|desc Direction (default: desc)\norder_by created_at|updated_at Order\nactivity_filter all_notes|only_comments|only_activity What to list", "Note[]", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		dir, col := "DESC", "created_at"
		if c.P.Str("sort") == "asc" {
			dir = "ASC"
		}
		if c.P.Str("order_by") == "updated_at" {
			col = "updated_at"
		}
		cond := map[string]string{"only_comments": "AND NOT t.system ", "only_activity": "AND t.system "}[c.P.Str("activity_filter")]
		list, err := notes(c.R.Context(), p, i, cond+"ORDER BY t."+col+" "+dir+", t.id "+dir)
		if err != nil {
			return err
		}
		out, err := s.noteViews(c.R.Context(), list, i.IID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, out)
	}))
	s.Add("GET", base+"/notes/:note_id", tag, "A comment", "", "Note", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		n, err := find(c, p, i)
		if err != nil {
			return err
		}
		return one(c, 200, n, i)
	}))
	s.Add("POST", base+"/notes", tag, "Comment. The quick actions of GitLab work: /close, /reopen, /label, /unlabel, /assign, /unassign, /milestone, /due, /estimate, /spend, /title, /draft, /ready. A line which begins with !ai-ask, !ai-code or !ai-spec calls the assistant for a developer of the project, and it answers in the thread. It also works in a changed comment, or a changed description, when the command is new. Without a prompt after it, the description is the prompt, or the first comment of the thread in a merge request. On a merge request, !ai-code commits on its branch", "body* string Markdown\ninternal boolean Only for the members", "Note", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		n, err := write(c, p, i, newNote{})
		if err != nil {
			return err
		}
		return one(c, 201, n, i)
	}))
	s.Add("PUT", base+"/notes/:note_id", tag, "Change a comment", "body* string Markdown", "Note", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		n, err := find(c, p, i)
		if err != nil {
			return err
		}
		if n, err = edit(c, p, i, n); err != nil {
			return err
		}
		return one(c, 200, n, i)
	}))
	s.Add("DELETE", base+"/notes/:note_id", tag, "Delete a comment", "", "", s.anIssuable(kind, remove))

	discussion := func(c *C, p *Project, i *Issuable) ([]note, error) {
		id := c.Param("discussion_id")
		num, _ := strconv.ParseInt(strings.TrimPrefix(id, "note-"), 10, 64)
		list, err := notes(c.R.Context(), p, i, "AND (t.discussion_id = $3 OR (t.discussion_id IS NULL AND t.id = $4)) ORDER BY t.id", id, num)
		if err == nil && len(list) == 0 {
			err = httpx.NotFound("Discussion")
		}
		return list, err
	}
	show := func(c *C, status int, p *Project, i *Issuable, list []note) error {
		out, err := s.discussionViews(c.R.Context(), list, i.IID)
		if err != nil {
			return err
		}
		return c.JSON(status, out[0])
	}
	s.Add("GET", base+"/discussions", tag, "List the threads", "", "Discussion[]", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		list, err := notes(c.R.Context(), p, i, "ORDER BY t.id")
		if err != nil {
			return err
		}
		out, err := s.discussionViews(c.R.Context(), list, i.IID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, out)
	}))
	s.Add("GET", base+"/discussions/:discussion_id", tag, "A thread", "", "Discussion", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		list, err := discussion(c, p, i)
		if err != nil {
			return err
		}
		return show(c, 200, p, i, list)
	}))
	params := "body* string Markdown"
	if kind == mrKind {
		params += "\nposition object Line of the diff: base_sha, start_sha, head_sha, old_path, new_path, old_line, new_line"
	}
	s.Add("POST", base+"/discussions", tag, "Start a thread", params, "Discussion", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		n := newNote{Type: "DiscussionNote"}
		if v := c.P.Map("position"); kind == mrKind && len(v) > 0 {
			pos, err := s.positionParam(c.R.Context(), p.Project, i, v)
			if err != nil {
				return err
			}
			n.Position, n.Type = pos, "DiffNote"
		}
		made, err := write(c, p, i, n)
		if err != nil {
			return err
		}
		return show(c, 201, p, i, []note{*made})
	}))
	s.Add("POST", base+"/discussions/:discussion_id/notes", tag, "Answer in a thread", "body* string Markdown", "Note", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		list, err := discussion(c, p, i)
		if err != nil {
			return err
		}
		n := newNote{Type: core.Deref(list[0].Type), DiscussionID: c.Param("discussion_id")}
		if n.Type == "" { // a comment becomes a thread at the first answer
			n.Type = "DiscussionNote"
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE notes SET type = 'DiscussionNote', discussion_id = $2 WHERE id = $1`, list[0].ID, n.DiscussionID); err != nil {
				return err
			}
		}
		if n.Type == "DiffNote" {
			n.Position = readPosition(core.Deref(list[0].Position))
		}
		made, err := write(c, p, i, n)
		if err != nil {
			return err
		}
		return one(c, 201, made, i)
	}))
	s.Add("PUT", base+"/discussions/:discussion_id/notes/:note_id", tag, "Change a comment of a thread", "body string Markdown\nresolved boolean Resolve the thread", "Note", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
		n, err := find(c, p, i)
		if err != nil {
			return err
		}
		if n, err = edit(c, p, i, n); err != nil {
			return err
		}
		return one(c, 200, n, i)
	}))
	s.Add("DELETE", base+"/discussions/:discussion_id/notes/:note_id", tag, "Delete a comment of a thread", "", "", s.anIssuable(kind, remove))
	if kind == mrKind {
		s.Add("PUT", base+"/discussions/:discussion_id", tag, "Resolve or reopen a thread", "resolved* boolean Resolved", "Discussion", s.anIssuable(kind, func(c *C, p *Project, i *Issuable) error {
			list, err := discussion(c, p, i)
			if err != nil {
				return err
			}
			if err := s.resolve(c.R.Context(), p, i, c.Param("discussion_id"), c.P.Bool("resolved", false)); err != nil {
				return err
			}
			if list, err = discussion(c, p, i); err != nil {
				return err
			}
			return show(c, 200, p, i, list)
		}))
	}
}

func (s *API) resolve(ctx context.Context, p *Project, i *Issuable, id string, on bool) error {
	if p.User == nil || !p.Can(Develop) && core.Deref(i.AuthorID) != p.User.ID {
		return httpx.Forbidden("")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE notes SET resolved_at = CASE WHEN $3 THEN now() END, resolved_by_id = CASE WHEN $3 THEN $4::bigint END WHERE discussion_id = $1 AND noteable_id = $2 AND noteable_type = 'MergeRequest' AND NOT system AND (resolved_at IS NULL) = $3`, id, i.ID, on, p.User.ID)
	return err
}

var (
	actionRe = regexp.MustCompile(`^/([a-z_]+)(?:\s+(.*))?$`)
	quotedRe = regexp.MustCompile(`[~%]"([^"]+)"|[~%]([^\s,]+)`)
)

// quickActions runs the /commands of a comment and returns the text without them.
func (s *API) quickActions(c *C, p *Project, i *Issuable, body string) (string, M, error) {
	rest, changes, fenced := []string{}, M{}, false
	params := httpx.Params{}
	ctx := c.R.Context()
	names := func(arg string) []string {
		out := []string{}
		for _, m := range quotedRe.FindAllStringSubmatch(arg, -1) {
			out = append(out, m[1]+m[2])
		}
		return out
	}
	users := func(arg string) ([]int64, error) {
		list := []string{}
		for _, n := range strings.FieldsFunc(arg, func(r rune) bool { return r == ' ' || r == ',' }) {
			n = strings.ToLower(strings.TrimPrefix(n, "@"))
			if n == "me" {
				n = strings.ToLower(p.User.Username)
			}
			list = append(list, n)
		}
		return core.Col[int64](ctx, s.Pool, `SELECT id FROM users WHERE lower(username) = ANY($1)`, list)
	}
	assignees := func() ([]int64, error) {
		table := "issue_assignees"
		if i.Kind == mrKind {
			table = "merge_request_assignees"
		}
		return core.Col[int64](ctx, s.Pool, `SELECT user_id FROM `+table+` WHERE `+i.column()+` = $1`, i.ID)
	}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		m := actionRe.FindStringSubmatch(strings.TrimRight(line, " "))
		if fenced || m == nil || !p.mayEdit(i) || strings.Contains(m[1], "label") && !p.Can(Develop) {
			rest = append(rest, line)
			continue
		}
		arg := strings.TrimSpace(m[2])
		done := true
		switch m[1] {
		case "close", "reopen":
			params["state_event"] = m[1]
		case "label", "labels":
			params["add_labels"] = names(arg)
		case "relabel":
			params["labels"] = names(arg)
		case "unlabel", "remove_label":
			if params["remove_labels"] = names(arg); arg == "" {
				delete(params, "remove_labels")
				params["labels"] = []string{}
			}
		case "assign", "unassign":
			who, err := users(arg)
			if err != nil {
				return "", nil, err
			}
			now, err := assignees()
			if err != nil {
				return "", nil, err
			}
			if m[1] == "assign" {
				now = append(now, who...)
			} else {
				now = slices.DeleteFunc(now, func(id int64) bool { return arg == "" || slices.Contains(who, id) })
			}
			ids := views(now, func(id int64) string { return strconv.FormatInt(id, 10) })
			if len(ids) == 0 {
				ids = []string{"0"}
			}
			params["assignee_ids"] = ids
		case "milestone":
			title := strings.Join(names(arg), "")
			id, err := core.Row[pair](ctx, s.Pool, `SELECT id, 0::bigint value FROM milestones WHERE title = $1 AND (project_id = $2 OR group_id = ANY($3)) LIMIT 1`, title, p.ID, p.TraversalIDs)
			if err != nil {
				return "", nil, err
			}
			if done = id != nil; done {
				params["milestone_id"] = strconv.FormatInt(id.ID, 10)
			}
		case "remove_milestone":
			params["milestone_id"] = "0"
		case "due":
			if done = httpx.ParseTime(arg) != nil; done {
				params["due_date"] = arg
			}
		case "remove_due_date":
			params["due_date"] = ""
		case "title":
			params["title"] = arg
		case "draft":
			if i.Kind == mrKind && !isDraft(i.Title) {
				params["title"] = "Draft: " + i.Title
			}
		case "ready":
			if i.Kind == mrKind {
				params["title"] = undraft(i.Title)
			}
		case "estimate", "spend", "spent":
			n, ok := parseDuration(arg)
			if done = ok; !ok {
				break
			}
			sql := `UPDATE ` + i.table() + ` SET time_estimate = $2 WHERE id = $1 AND $3::bigint > 0 AND $4::bigint > 0 AND $5::bigint > 0`
			if m[1] != "estimate" {
				sql = `INSERT INTO timelogs (` + i.column() + `, time_spent, user_id, project_id, namespace_id, created_at, updated_at, spent_at) VALUES ($1, $2, $3, $4, $5, now(), now(), now())`
			}
			if _, err := s.Pool.Exec(ctx, sql, i.ID, n, p.User.ID, p.ID, p.ProjectNamespaceID); err != nil {
				return "", nil, err
			}
			changes[m[1]] = arg
		default:
			done = false
		}
		if !done {
			rest = append(rest, line)
			continue
		}
		changes[m[1]] = arg
	}
	if len(params) > 0 {
		// The update writes its own answer: only its effects matter here.
		sub := &C{W: discard{}, R: c.R, P: params, CID: c.CID, Auth: c.Auth}
		var err error
		if i.Kind == mrKind {
			err = s.updateMerge(sub, p, i)
		} else {
			err = s.updateIssue(sub, p, i)
		}
		if err != nil {
			return "", nil, err
		}
	}
	return strings.TrimSpace(strings.Join(rest, "\n")), changes, nil
}
