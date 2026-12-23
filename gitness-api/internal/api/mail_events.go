package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/mail"
)

// Who is told by e-mail about what, with GitLab's levels: its table notification_settings is used
// as it is, so that a migrated instance keeps everyone's choices.

const (
	levelDisabled, levelParticipating, levelWatch, levelGlobal, levelMention, levelCustom = 0, 1, 2, 3, 4, 5
)

var notificationLevels = []string{"disabled", "participating", "watch", "global", "mention", "custom"}

// notificationEvents are the columns of notification_settings, for the custom level.
var notificationEvents = []string{"new_release", "new_note", "new_issue", "reopen_issue", "close_issue", "reassign_issue", "issue_due", "new_merge_request", "push_to_merge_request", "reopen_merge_request",
	"close_merge_request", "reassign_merge_request", "change_reviewer_merge_request", "merge_merge_request", "failed_pipeline", "fixed_pipeline", "success_pipeline", "moved_project", "merge_when_pipeline_succeeds"}

// Why someone is told. The first ones are stronger: they count as a mention.
const (
	becauseAssigned    = "assigned"
	becauseReviewer    = "reviewer"
	becauseMentioned   = "mentioned"
	becauseRemoved     = "removed"
	becauseAuthor      = "author"
	becauseParticipant = "participant"
	becauseSubscribed  = "subscribed"
	becauseWatching    = "watching"
)

func countsAsMention(reason string) bool {
	return reason == becauseAssigned || reason == becauseReviewer || reason == becauseMentioned || reason == becauseRemoved
}

// notificationSetting is a row of notification_settings. SourceID is nil for the global one.
type notificationSetting struct {
	UserID            int64
	SourceID          *int64
	SourceType        *string
	Level             int
	NotificationEmail *string
	Events            map[string]any
}

const notificationSelect = `SELECT user_id, source_id, source_type, level, notification_email, to_jsonb(n) AS events FROM notification_settings n `

// on reports an event of the custom level: a failed or a fixed pipeline is on until it's turned off.
func (n notificationSetting) on(event string) bool {
	v, set := n.Events[event].(bool)
	return v || !set && (event == "failed_pipeline" || event == "fixed_pipeline")
}

// settingFor is the one which counts: the project's, else the nearest group's, else the global one.
func settingFor(rows []notificationSetting, project int64, groups []int64) notificationSetting {
	find := func(kind string, id int64) *notificationSetting {
		for i, r := range rows {
			if core.Deref(r.SourceType) == kind && core.Deref(r.SourceID) == id && (kind == "") == (r.SourceID == nil) {
				return &rows[i]
			}
		}
		return nil
	}
	if r := find("Project", project); r != nil && r.Level != levelGlobal {
		return *r
	}
	for _, g := range slices.Backward(groups) {
		if r := find("Namespace", g); r != nil && r.Level != levelGlobal {
			return *r
		}
	}
	if r := find("", 0); r != nil && r.Level != levelGlobal {
		return *r
	}
	return notificationSetting{Level: levelParticipating}
}

// wants applies a level to an event, like GitLab's NotificationRecipient.
func wants(n notificationSetting, event, reason string, unsubscribed bool) bool {
	if reason == becauseSubscribed {
		return !unsubscribed
	}
	mention := countsAsMention(reason)
	if unsubscribed && !mention {
		return false
	}
	concerned := mention || reason == becauseAuthor || reason == becauseParticipant
	switch n.Level {
	case levelMention:
		return mention
	case levelParticipating:
		return concerned || event == "failed_pipeline" || event == "fixed_pipeline"
	case levelWatch:
		return concerned || event != "push_to_merge_request" && event != "issue_due" && event != "success_pipeline"
	case levelCustom:
		return concerned || n.on(event) || event == "fixed_pipeline" && n.on("success_pipeline")
	}
	return false
}

// mailEvent is what happened. It's kept in the job.
type mailEvent struct {
	Kind    string  `json:"kind"`
	Note    int64   `json:"note,omitempty"`
	Added   []int64 `json:"added,omitempty"`
	Removed []int64 `json:"removed,omitempty"`
	Text    string  `json:"text,omitempty"`
}

const (
	pipelineKind = "Pipeline"
	releaseKind  = "Release"
)

// tell prepares the e-mails about an event. userID is who did it.
func (s *API) tell(ctx context.Context, p *core.Project, userID, id int64, event string, e mailEvent) {
	ready, err := s.MailReady(ctx)
	if err == nil && ready {
		err = s.Enqueue(context.WithoutCancel(ctx), s.Pool, "event_mail", core.Task{User: userID, Project: p.ID, ID: id, Action: event}.With(e), core.Options{})
	}
	s.Warn("e-mails of "+event, err)
}

// tellChanges tells about an update: the people it adds, the ones it removes, and the new mentions.
func (s *API) tellChanges(ctx context.Context, p *core.Project, userID, id int64, kind string, changes map[string]any) {
	raw, _ := json.Marshal(changes)
	var x struct {
		Assignees, Reviewers struct{ Previous, Current []int64 }
		Description          struct{ Previous, Current *string }
	}
	if err := json.Unmarshal(raw, &x); err != nil {
		s.Warn("changes", err)
		return
	}
	suffix := map[string]string{issueKind: "issue", mrKind: "merge_request"}[kind]
	if a := x.Assignees; len(a.Previous)+len(a.Current) > 0 {
		s.tell(ctx, p, userID, id, "reassign_"+suffix, mailEvent{Kind: kind, Added: a.Current, Removed: a.Previous})
	}
	if r := x.Reviewers; len(r.Previous)+len(r.Current) > 0 {
		s.tell(ctx, p, userID, id, "change_reviewer_merge_request", mailEvent{Kind: kind, Added: r.Current, Removed: r.Previous})
	}
	old := mentions(core.Deref(x.Description.Previous))
	if fresh := slices.DeleteFunc(mentions(core.Deref(x.Description.Current)), func(n string) bool { return slices.Contains(old, n) }); len(fresh) > 0 {
		s.tell(ctx, p, userID, id, "mention", mailEvent{Kind: kind, Text: "@" + strings.Join(fresh, " @")})
	}
}

// audience is who may be told, before their own choices.
type audience struct {
	reasons map[int64]string
	// unsubscribed are the ones who left the discussion.
	unsubscribed map[int64]bool
}

func (a *audience) add(reason string, ids ...int64) {
	for _, id := range ids {
		if old, ok := a.reasons[id]; !ok || countsAsMention(reason) && !countsAsMention(old) {
			a.reasons[id] = reason
		}
	}
}

// eventMails finds who wants to know, and keeps one message for each of them.
func (s *API) eventMails(ctx context.Context, t core.Task, p *core.Project, actor *core.User) error {
	var e mailEvent
	if err := json.Unmarshal(t.Data, &e); err != nil {
		return err
	}
	if off, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM project_settings WHERE project_id = $1 AND NOT emails_enabled) OR EXISTS (SELECT 1 FROM namespace_settings WHERE namespace_id = ANY($2) AND NOT emails_enabled)`, p.ID, p.TraversalIDs); err != nil || off {
		return err
	}
	a := &audience{reasons: map[int64]string{}, unsubscribed: map[int64]bool{}}
	about, err := s.subject(ctx, t, p, e, a)
	if err != nil || about == nil {
		return err
	}
	if t.Action != "mention" && !about.personal {
		watchers, err := core.Col[int64](ctx, s.Pool, `SELECT DISTINCT user_id FROM notification_settings WHERE level IN (2, 5) AND user_id IS NOT NULL AND (source_id IS NULL OR source_type = 'Project' AND source_id = $1 OR source_type = 'Namespace' AND source_id = ANY($2))`, p.ID, p.TraversalIDs)
		if err != nil {
			return err
		}
		a.add(becauseWatching, watchers...)
	}
	ids := make([]int64, 0, len(a.reasons))
	for id := range a.reasons {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	people, err := s.UsersByID(ctx, ids)
	if err != nil {
		return err
	}
	rows, err := core.Rows[notificationSetting](ctx, s.Pool, notificationSelect+`WHERE user_id = ANY($1) AND (source_id IS NULL OR source_type = 'Project' AND source_id = $2 OR source_type = 'Namespace' AND source_id = ANY($3)) ORDER BY id`, ids, p.ID, p.TraversalIDs)
	if err != nil {
		return err
	}
	settings := map[int64][]notificationSetting{}
	for _, r := range rows {
		settings[r.UserID] = append(settings[r.UserID], r)
	}
	type choice struct {
		ID    int64
		Own   bool
		Email string
		Known []string
	}
	list, err := core.Rows[choice](ctx, s.Pool, `SELECT id, coalesce(notified_of_own_activity, false) AS own, coalesce(notification_email, '') AS email, ARRAY(SELECT lower(email) FROM emails e WHERE e.user_id = u.id AND confirmed_at IS NOT NULL)::text[] AS known FROM users u WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	out := []mail.Message{}
	for _, x := range list {
		u, reason := people[x.ID], a.reasons[x.ID]
		if u == nil || !u.Active() || u.IsBot() || u.ConfirmedAt == nil || !about.personal && actor != nil && u.ID == actor.ID && !x.Own {
			continue
		}
		if !wants(settingFor(settings[u.ID], p.ID, p.TraversalIDs), t.Action, reason, a.unsubscribed[u.ID]) {
			continue
		}
		pr := &Project{Project: p, User: u}
		if pr.Level, err = s.ProjectAccess(ctx, u, p); err != nil {
			return err
		}
		if !pr.Can(ReadProject) || !about.visible(pr) {
			continue
		}
		m, err := s.eventMail(about, u, reason, addressFor(u.Email, x.Email, x.Known, settings[u.ID], p.TraversalIDs), p)
		if err != nil {
			return err
		}
		out = append(out, m)
	}
	return s.queueMails(ctx, out)
}

// addressFor is where someone wants the e-mails of a project: an address of theirs which is proved.
func addressFor(main, chosen string, known []string, rows []notificationSetting, groups []int64) string {
	for _, g := range slices.Backward(groups) {
		for _, r := range rows {
			if v := core.Deref(r.NotificationEmail); v != "" && core.Deref(r.SourceType) == "Namespace" && core.Deref(r.SourceID) == g && slices.Contains(known, strings.ToLower(v)) {
				return v
			}
		}
	}
	if slices.Contains(known, strings.ToLower(chosen)) {
		return chosen
	}
	return main
}

// about is what the e-mails of an event say.
type about struct {
	// thread groups the messages, and subject is their title: neither depends on the reader.
	thread, subject, link, button, author, quote string
	// personal: only for the people it's about, even when they did it.
	personal bool
	visible  func(p *Project) bool
	title    func(tr translator) string
	facts    func(tr translator) [][2]string
}

type translator func(text string, values ...string) string

func (s *API) eventMail(a *about, u *core.User, reason, to string, p *core.Project) (mail.Message, error) {
	lang := mail.Language(core.Deref(u.PreferredLanguage))
	tr := func(text string, values ...string) string { return mail.T(lang, text, values...) }
	page := mail.Page{Lang: lang, Title: a.title(tr), Quote: a.quote, Button: tr(a.button), Link: a.link, Settings: tr("Choose which e-mails you receive"), SettingsLink: s.WebURL("-/profile/notifications")}
	page.Facts = [][2]string{{tr("Project"), p.FullPath}}
	if a.facts != nil {
		page.Facts = append(page.Facts, a.facts(tr)...)
	}
	why := map[string]string{
		becauseAssigned: tr("You receive this e-mail because you are assigned to it."), becauseReviewer: tr("You receive this e-mail because your review was asked for."),
		becauseMentioned: tr("You receive this e-mail because you were mentioned."), becauseAuthor: tr("You receive this e-mail because you started it."),
		becauseParticipant: tr("You receive this e-mail because you take part in it."), becauseSubscribed: tr("You receive this e-mail because you follow it."),
	}[reason]
	page.Notes = []string{first(why, tr("You receive this e-mail because of your notification settings."))}
	m, err := s.message(to, a.author, a.subject, page)
	thread := "<" + a.thread + "@" + s.mailHost() + ">"
	m.Headers = map[string]string{"References": thread, "In-Reply-To": thread, "List-Id": fmt.Sprintf("<%d.project.%s>", p.ID, s.mailHost()), "X-Gitness-Project": p.FullPath, "X-Gitness-Reason": reason}
	return m, err
}

// subject reads what the event is about, and who takes part. nil: there's nothing to tell anymore.
func (s *API) subject(ctx context.Context, t core.Task, p *core.Project, e mailEvent, a *audience) (*about, error) {
	switch e.Kind {
	case pipelineKind:
		return s.aboutPipeline(ctx, t, p, a)
	case releaseKind:
		return s.aboutRelease(ctx, t, p, e)
	}
	return s.aboutIssuable(ctx, t, p, e, a)
}

func (s *API) aboutIssuable(ctx context.Context, t core.Task, p *core.Project, e mailEvent, a *audience) (*about, error) {
	var i Issuable
	facts, sign, page := [][2]string{}, "#", "issues"
	people := `SELECT user_id FROM issue_assignees WHERE issue_id = $1`
	if e.Kind == mrKind {
		m, err := s.mergeByID(ctx, t.ID)
		if err != nil || m == nil {
			return nil, err
		}
		i, sign, page = m.Issuable, "!", "merge_requests"
		people = `SELECT user_id FROM merge_request_assignees WHERE merge_request_id = $1`
		facts = append(facts, [2]string{"Branches", m.SourceBranch + " → " + m.TargetBranch})
	} else {
		x, err := s.issueByID(ctx, s.Pool, t.ID)
		if err != nil || x == nil {
			return nil, err
		}
		i = x.Issuable
	}
	author, err := s.UserByID(ctx, t.User)
	if err != nil {
		return nil, err
	}
	name := "gitness"
	if author != nil {
		name = author.Name
	}

	// Who takes part.
	assignees, err := core.Col[int64](ctx, s.Pool, people, i.ID)
	if err != nil {
		return nil, err
	}
	internal, quote := false, ""
	link := s.WebURL("%s/-/%s/%d", p.FullPath, page, i.IID)
	if e.Note != 0 {
		type written struct {
			Note     string
			Internal bool
		}
		n, err := core.Row[written](ctx, s.Pool, `SELECT note, coalesce(internal, confidential, false) AS internal FROM notes WHERE id = $1`, e.Note)
		if err != nil || n == nil {
			return nil, err
		}
		internal, quote = n.Internal, n.Note
		link += "#note_" + strconv.FormatInt(e.Note, 10)
	}
	if t.Action == "new_issue" || t.Action == "new_merge_request" {
		quote = core.Deref(i.Description)
	}
	named, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM users WHERE lower(username) = ANY($1) AND state = 'active'`, mentions(quote+" "+e.Text))
	if err != nil {
		return nil, err
	}
	a.add(becauseMentioned, named...)
	if t.Action != "mention" {
		reason := becauseAssigned
		if t.Action == "change_reviewer_merge_request" {
			reason = becauseReviewer
		}
		a.add(reason, e.Added...)
		a.add(becauseRemoved, e.Removed...)
		if i.AuthorID != nil {
			a.add(becauseAuthor, *i.AuthorID)
		}
		// An assignee of before is only someone who takes part, for the level "on mention".
		if t.Action == "new_issue" || t.Action == "new_merge_request" {
			a.add(becauseAssigned, assignees...)
		} else {
			a.add(becauseParticipant, assignees...)
		}
		others, err := core.Col[int64](ctx, s.Pool, `SELECT author_id FROM notes WHERE noteable_type = $1 AND noteable_id = $2 AND NOT system AND author_id IS NOT NULL
			UNION SELECT user_id FROM merge_request_reviewers WHERE $1 = 'MergeRequest' AND merge_request_id = $2`, i.Kind, i.ID)
		if err != nil {
			return nil, err
		}
		if t.Action == "new_merge_request" {
			a.add(becauseReviewer, others...)
		}
		a.add(becauseParticipant, others...)
		if t.Action == "new_issue" || t.Action == "new_merge_request" {
			followers, err := core.Col[int64](ctx, s.Pool, `SELECT x.user_id FROM subscriptions x JOIN label_links l ON l.label_id = x.subscribable_id WHERE x.subscribable_type = 'Label' AND x.subscribed AND x.user_id IS NOT NULL AND l.target_type = $1 AND l.target_id = $2`, i.Kind, i.ID)
			if err != nil {
				return nil, err
			}
			a.add(becauseSubscribed, followers...)
		}
	}
	type follow struct {
		UserID     int64
		Subscribed bool
	}
	follows, err := core.Rows[follow](ctx, s.Pool, `SELECT user_id, coalesce(subscribed, false) AS subscribed FROM subscriptions WHERE subscribable_type = $1 AND subscribable_id = $2 AND user_id IS NOT NULL`, i.Kind, i.ID)
	if err != nil {
		return nil, err
	}
	for _, f := range follows {
		if !f.Subscribed {
			a.unsubscribed[f.UserID] = true
		} else if t.Action != "mention" {
			// Someone who follows it is told whatever their level: the reason is only kept if it says more.
			if r, ok := a.reasons[f.UserID]; !ok || !countsAsMention(r) {
				a.reasons[f.UserID] = becauseSubscribed
			}
		}
	}

	names, err := s.UsersByID(ctx, slices.Concat(e.Added, e.Removed))
	if err != nil {
		return nil, err
	}
	list := func(ids []int64) string {
		out := []string{}
		for _, id := range ids {
			if u := names[id]; u != nil {
				out = append(out, u.Name)
			}
		}
		return strings.Join(out, ", ")
	}
	text := map[string]string{"new_issue": "{author} opened {ref}", "new_merge_request": "{author} opened {ref}", "close_issue": "{author} closed {ref}", "close_merge_request": "{author} closed {ref}",
		"reopen_issue": "{author} reopened {ref}", "reopen_merge_request": "{author} reopened {ref}", "reassign_issue": "{author} changed who is assigned to {ref}", "reassign_merge_request": "{author} changed who is assigned to {ref}",
		"change_reviewer_merge_request": "{author} changed who reviews {ref}", "new_note": "{author} commented on {ref}", "merge_merge_request": "{author} merged {ref}", "push_to_merge_request": "{author} pushed commits to {ref}",
		"merge_when_pipeline_succeeds": "{author} asked to merge {ref} once its checks pass", "approved": "{author} approved {ref}", "unapproved": "{author} withdrew their approval of {ref}",
		"mention": "{author} mentioned you in {ref}", "issue_due": "{ref} is due tomorrow"}[t.Action]
	if text == "" {
		return nil, core.Final{Err: fmt.Errorf("unknown event %s", t.Action)}
	}
	ref := sign + strconv.FormatInt(i.IID, 10)
	return &about{
		thread: strings.ToLower(i.Kind) + "_" + strconv.FormatInt(i.ID, 10), subject: fmt.Sprintf("%s%s | %s (%s)", map[bool]string{true: "", false: "Re: "}[strings.HasPrefix(t.Action, "new_") && e.Note == 0], p.Name, i.Title, ref),
		link: link, button: map[string]string{"#": "See the issue", "!": "See the merge request"}[sign], author: name, quote: quote,
		visible: func(x *Project) bool {
			need := ReadIssues
			if i.Kind == mrKind {
				need = ReadMRs
			}
			return x.Can(need) && (!internal || x.Can(Report)) && (!i.Confidential || s.seesConfidential(ctx, x, &i))
		},
		title: func(tr translator) string { return tr(text, "author", name, "ref", ref+" "+i.Title) },
		facts: func(tr translator) [][2]string {
			out := [][2]string{}
			for _, f := range facts {
				out = append(out, [2]string{tr(f[0]), f[1]})
			}
			if v := list(e.Added); v != "" {
				out = append(out, [2]string{tr("Added"), v})
			}
			if v := list(e.Removed); v != "" {
				out = append(out, [2]string{tr("Removed"), v})
			}
			return out
		},
	}, nil
}

// aboutPipeline is for who started it, even if nobody else is concerned.
func (s *API) aboutPipeline(ctx context.Context, t core.Task, p *core.Project, a *audience) (*about, error) {
	x, err := pipelineByID(ctx, s.Pool, t.ID)
	if err != nil || x == nil || x.UserID == nil {
		return nil, err
	}
	a.add(becauseWatching, *x.UserID)
	failed := []string{}
	if t.Action == "failed_pipeline" {
		if failed, err = core.Col[string](ctx, s.Pool, `SELECT name FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND status = 'failed' AND NOT coalesce(allow_failure, false) AND NOT coalesce(retried, false) ORDER BY id LIMIT 20`, x.ID, x.PartitionID); err != nil {
			return nil, err
		}
	}
	id := "#" + strconv.FormatInt(x.ID, 10)
	word := map[string]string{"failed_pipeline": "Failed pipeline", "fixed_pipeline": "Fixed pipeline", "success_pipeline": "Successful pipeline"}[t.Action]
	text := map[string]string{"failed_pipeline": "The pipeline {ref} failed", "fixed_pipeline": "The pipeline {ref} is fixed", "success_pipeline": "The pipeline {ref} passed"}[t.Action]
	return &about{thread: "pipeline_" + id[1:], subject: fmt.Sprintf("%s | %s | %s | %.8s", p.Name, word, x.Ref, x.SHA), link: s.WebURL("%s/-/pipelines/%d", p.FullPath, x.ID), button: "See the pipeline", personal: true,
		visible: func(q *Project) bool { return q.Can(ReadBuilds) },
		title:   func(tr translator) string { return tr(text, "ref", id) },
		facts: func(tr translator) [][2]string {
			out := [][2]string{{tr("Branch or tag"), x.Ref}, {tr("Commit"), fmt.Sprintf("%.8s", x.SHA)}}
			if len(failed) > 0 {
				out = append(out, [2]string{tr("Failed jobs"), strings.Join(failed, ", ")})
			}
			return out
		}}, nil
}

func (s *API) aboutRelease(ctx context.Context, t core.Task, p *core.Project, e mailEvent) (*about, error) {
	r, err := core.Row[release](ctx, s.Pool, `SELECT id, tag, name, description, sha, author_id, created_at, released_at FROM releases WHERE id = $1`, t.ID)
	if err != nil || r == nil {
		return nil, err
	}
	author, err := s.UserByID(ctx, t.User)
	if err != nil {
		return nil, err
	}
	who, name := "gitness", first(core.Deref(r.Name), r.Tag)
	if author != nil {
		who = author.Name
	}
	return &about{thread: "release_" + strconv.FormatInt(r.ID, 10), subject: p.Name + " | " + name, link: s.WebURL("%s/-/releases/%s", p.FullPath, e.Text), button: "See the release", author: who, quote: core.Deref(r.Description),
		visible: func(q *Project) bool { return q.Can(ReadReleases) },
		title:   func(tr translator) string { return tr("{author} published {ref}", "author", who, "ref", name) }}, nil
}

// tellPipeline tells the end of a pipeline to who started it.
func (s *API) tellPipeline(ctx context.Context, p *core.Project, x *pipeline, status string) error {
	event := map[string]string{"success": "success_pipeline", "failed": "failed_pipeline"}[status]
	if event == "" || x.UserID == nil || x.Status != status {
		return nil
	}
	if x.CiRefID != nil && status == "success" {
		fixed, err := core.One[bool](ctx, s.Pool, `SELECT status = 3 FROM ci_refs WHERE id = $1`, *x.CiRefID)
		if err != nil {
			return err
		}
		if fixed {
			event = "fixed_pipeline"
		}
	}
	s.tell(ctx, p, *x.UserID, x.ID, event, mailEvent{Kind: pipelineKind})
	return nil
}

// issuesDue tells about the issues due tomorrow, once a day.
func (s *API) issuesDue(ctx context.Context) error {
	if ready, err := s.MailReady(ctx); err != nil || !ready {
		return err
	}
	type due struct {
		ID, ProjectID int64
	}
	list, err := core.Rows[due](ctx, s.Pool, `SELECT i.id, i.project_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.state_id = 1 AND i.due_date = $1::date AND NOT coalesce(p.archived, false)`, time.Now().UTC().AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	for _, x := range list {
		if err := s.Enqueue(ctx, s.Pool, "event_mail", core.Task{Project: x.ProjectID, ID: x.ID, Action: "issue_due"}.With(mailEvent{Kind: issueKind}), core.Options{}); err != nil {
			return err
		}
	}
	return nil
}
