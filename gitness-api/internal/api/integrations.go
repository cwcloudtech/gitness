package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/notify"
)

// chatEvents filter what a chat is told: the columns of GitLab's integrations table, then the ones of gitness_integration_events.
var chatEvents = []string{"push_events", "tag_push_events", "issues_events", "confidential_issues_events", "merge_requests_events", "note_events", "confidential_note_events", "pipeline_events", "bump_events", "mirror_events"}

// integration is a chat set for a project, a group or the whole instance.
type integration struct {
	ID                                                        int64
	TypeNew                                                   string
	Active                                                    bool
	Own                                                       bool // not inherited
	EncryptedProperties, EncryptedPropertiesIV                []byte
	PushEvents, TagPushEvents, IssuesEvents, PipelineEvents   *bool
	ConfidentialIssuesEvents, MergeRequestsEvents, NoteEvents *bool
	ConfidentialNoteEvents                                    *bool
	BumpEvents, MirrorEvents                                  bool
	CreatedAt, UpdatedAt                                      *time.Time

	wider bool // a group or the instance has one too
}

func (d *integration) events() map[string]bool {
	return map[string]bool{"push_events": core.Deref(d.PushEvents), "tag_push_events": core.Deref(d.TagPushEvents), "issues_events": core.Deref(d.IssuesEvents),
		"confidential_issues_events": core.Deref(d.ConfidentialIssuesEvents), "merge_requests_events": core.Deref(d.MergeRequestsEvents), "note_events": core.Deref(d.NoteEvents),
		"confidential_note_events": core.Deref(d.ConfidentialNoteEvents), "pipeline_events": core.Deref(d.PipelineEvents), "bump_events": d.BumpEvents, "mirror_events": d.MirrorEvents}
}

// integrationView never has the address of the webhook, a secret.
func integrationView(c *notify.Chat, d *integration) M {
	v := M{"id": nil, "title": c.Title, "slug": c.Slug, "active": false, "inherited": false, "default_exists": false, "created_at": nil, "updated_at": nil, "properties": M{}}
	if d == nil {
		for _, e := range chatEvents {
			v[e] = true
		}
		return v
	}
	v["id"], v["active"], v["inherited"], v["default_exists"] = d.ID, d.Active, !d.Own, d.wider || !d.Own
	v["created_at"], v["updated_at"] = httpx.Time(d.CreatedAt), httpx.Time(d.UpdatedAt)
	for k, x := range d.events() {
		v[k] = x
	}
	return v
}

// integrations finds the chats of a project, or of the instance for 0, by type. As in GitLab,
// a project without its own settings has the ones of the closest group, or of the instance. The
// rows which GitLab copied from them are skipped: they would be late.
func (s *API) integrations(ctx context.Context, projectID int64) (map[string]*integration, error) {
	types := []string{}
	for _, c := range notify.Chats {
		types = append(types, c.Type)
	}
	list, err := core.Rows[integration](ctx, s.Pool, `WITH up AS (SELECT n.traversal_ids::bigint[] ids FROM projects p JOIN namespaces n ON n.id = p.namespace_id WHERE p.id = $1)
		SELECT i.id, i.type_new, i.active, (i.project_id IS NOT NULL OR $1::bigint = 0) own, i.encrypted_properties, i.encrypted_properties_iv, i.push_events, i.tag_push_events, i.issues_events, i.pipeline_events,
			i.confidential_issues_events, i.merge_requests_events, i.note_events, i.confidential_note_events, coalesce(e.bump_events, true) bump_events, coalesce(e.mirror_events, true) mirror_events, i.created_at, i.updated_at
		FROM integrations i LEFT JOIN gitness_integration_events e ON e.integration_id = i.id WHERE i.type_new = ANY($2) AND i.inherit_from_id IS NULL AND (i.project_id = $1 OR i.instance OR i.group_id = ANY((SELECT ids FROM up)::bigint[]))
		ORDER BY i.project_id IS NULL, array_position((SELECT ids FROM up), i.group_id::bigint) DESC NULLS LAST, i.id`, projectID, types)
	if err != nil {
		return nil, err
	}
	found := map[string]*integration{}
	for i := range list {
		if d := found[list[i].TypeNew]; d == nil {
			found[list[i].TypeNew] = &list[i]
		} else {
			d.wider = true
		}
	}
	return found, nil
}

func (s *API) integrationProperties(d *integration) (map[string]any, error) {
	properties := map[string]any{}
	if d == nil || len(d.EncryptedProperties) == 0 {
		return properties, nil
	}
	raw, err := s.Box.OpenAttr(d.EncryptedProperties, d.EncryptedPropertiesIV)
	if err != nil {
		return nil, err
	}
	return properties, json.Unmarshal([]byte(raw), &properties)
}

// chatAddresses are the webhooks of the active chats of a project, or of the instance for 0.
func (s *API) chatAddresses(ctx context.Context, projectID int64) (map[string]string, error) {
	found, err := s.integrations(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range notify.Chats {
		d := found[c.Type]
		if d == nil || !d.Active {
			continue
		}
		properties, err := s.integrationProperties(d)
		if err != nil { // the other chats still work
			slog.Error("an integration can't be read", "chat", c.Slug, "project", projectID, "error", err)
			continue
		}
		if webhook, _ := properties["webhook"].(string); webhook != "" {
			out[c.Slug] = webhook
		}
	}
	// The settings of the administration win, even turned off. The projects never use the token.
	if projectID == 0 && found[notify.ChatOf("discord").Type] == nil {
		if webhook := notify.DiscordWebhook(s.Cfg.DiscordToken); webhook != "" {
			out["discord"] = webhook
		}
	}
	return out, nil
}

// ChatHook tells the chats of a project about its events, after the next hook.
func (s *API) ChatHook(n *notify.Notifier, next func(context.Context, *core.Project, string, map[string]any)) func(context.Context, *core.Project, string, map[string]any) {
	return func(ctx context.Context, p *core.Project, kind string, payload map[string]any) {
		if next != nil {
			next(ctx, p, kind, payload)
		}
		if !slices.Contains(chatEvents, kind) {
			return
		}
		found, err := s.integrations(ctx, p.ID)
		if err != nil {
			slog.Error("the integrations can't be read", "project", p.ID, "error", err)
			return
		}
		title, text := "", ""
		for _, c := range notify.Chats {
			if d := found[c.Type]; d == nil || !d.Active || !d.events()[kind] {
				continue
			}
			if text == "" {
				if title, text = notify.Project(payload); text == "" {
					return
				}
			}
			n.Send(notify.Message{Chat: c.Slug, ProjectID: p.ID, Title: title, Text: text})
		}
	}
}

// tellRule tells the start or the end of a bump or of a mirror to the chats of the project which want it.
// Discord has the one of DISCORD_TOKEN when nobody set it, as for the notices of the instance.
func (s *API) tellRule(ctx context.Context, p *core.Project, kind, text string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	found, err := s.integrations(ctx, p.ID)
	if err != nil {
		slog.Error("the integrations can't be read", "project", p.ID, "error", err)
		return
	}
	title, body := notify.Split(text)
	for _, m := range ruleMessages(found, p.ID, kind) {
		m.Title, m.Text = title, body
		s.say(m)
	}
}

func ruleMessages(found map[string]*integration, projectID int64, kind string) []notify.Message {
	out := []notify.Message{}
	for _, c := range notify.Chats {
		switch d := found[c.Type]; {
		case d == nil && c.Slug == "discord":
			out = append(out, notify.Message{Chat: c.Slug}) // of the instance
		case d != nil && d.Active && d.events()[kind]:
			out = append(out, notify.Message{Chat: c.Slug, ProjectID: projectID})
		}
	}
	return out
}

// saveIntegration sets a chat for a project, or for the instance when it's 0.
func (s *API) saveIntegration(ctx context.Context, projectID int64, c *notify.Chat, active bool, properties map[string]any, events map[string]bool) error {
	raw, err := json.Marshal(properties)
	if err != nil {
		return err
	}
	value, iv := s.Box.SealAttr(string(raw))
	args := []any{projectID, c.Type, active, value, iv}
	for _, e := range chatEvents {
		args = append(args, events[e])
	}
	target := `(project_id, type_new)`
	if projectID == 0 {
		target = `(type_new, organization_id) WHERE instance = true`
	}
	_, err = s.Pool.Exec(ctx, `WITH saved AS (INSERT INTO integrations (project_id, instance, organization_id, type_new, category, active, encrypted_properties, encrypted_properties_iv,
			push_events, tag_push_events, issues_events, confidential_issues_events, merge_requests_events, note_events, confidential_note_events, pipeline_events, created_at, updated_at)
		VALUES (nullif($1::bigint, 0), $1::bigint = 0, CASE WHEN $1::bigint = 0 THEN coalesce((SELECT organization_id FROM integrations WHERE instance AND type_new = $2 ORDER BY id LIMIT 1), (SELECT min(id) FROM organizations)) END,
			$2, 'chat', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC')
		ON CONFLICT `+target+` DO UPDATE SET active = excluded.active, inherit_from_id = NULL, encrypted_properties = excluded.encrypted_properties, encrypted_properties_iv = excluded.encrypted_properties_iv,
			push_events = excluded.push_events, tag_push_events = excluded.tag_push_events, issues_events = excluded.issues_events, confidential_issues_events = excluded.confidential_issues_events,
			merge_requests_events = excluded.merge_requests_events, note_events = excluded.note_events, confidential_note_events = excluded.confidential_note_events,
			pipeline_events = excluded.pipeline_events, updated_at = excluded.updated_at RETURNING id)
		INSERT INTO gitness_integration_events (integration_id, bump_events, mirror_events) SELECT id, $14, $15 FROM saved
		ON CONFLICT (integration_id) DO UPDATE SET bump_events = excluded.bump_events, mirror_events = excluded.mirror_events`, args...)
	return err
}

func (s *API) forgetIntegration(ctx context.Context, projectID int64, c *notify.Chat) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM integrations WHERE type_new = $2 AND CASE WHEN $1::bigint = 0 THEN instance ELSE project_id = $1 END`, projectID, c.Type)
	return err
}

// IntegrationRoutes adds the notifications in the chats, kept like GitLab does: the ones of the
// projects, and the ones of the instance which also get its notices.
func (s *API) IntegrationRoutes(n *notify.Notifier) {
	const tag = "Integrations"
	n.Addresses = s.chatAddresses
	s.say = n.Send
	n.Client = func(ctx context.Context) *http.Client { return s.outbound(ctx, true) }
	doc := "webhook string Address of the webhook, required the first time"
	for _, e := range chatEvents {
		doc += "\n" + e + " boolean Tell about these events"
	}
	const slugs = "slug* string discord, slack, mattermost, microsoft-teams, hangouts-chat (Google Chat), webex-teams or pumble"

	chat := func(c *C) (*notify.Chat, error) {
		if x := notify.ChatOf(c.Param("slug")); x != nil {
			return x, nil
		}
		return nil, httpx.NotFound("Integration")
	}
	all := func(c *C, projectID int64) error {
		found, err := s.integrations(c.R.Context(), projectID)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range notify.Chats {
			out = append(out, integrationView(&notify.Chats[i], found[notify.Chats[i].Type]))
		}
		return c.OK(out)
	}
	show := func(c *C, projectID int64) error {
		x, err := chat(c)
		if err != nil {
			return err
		}
		found, err := s.integrations(c.R.Context(), projectID)
		if err != nil {
			return err
		}
		if found[x.Type] == nil {
			return httpx.NotFound("Integration")
		}
		return c.OK(integrationView(x, found[x.Type]))
	}
	save := func(c *C, projectID int64) error {
		ctx := c.R.Context()
		x, err := chat(c)
		if err != nil {
			return err
		}
		found, err := s.integrations(ctx, projectID)
		if err != nil {
			return err
		}
		d := found[x.Type]
		if projectID != 0 && c.P.Bool("use_inherited_settings", false) {
			if d == nil || d.Own && !d.wider {
				return httpx.Invalid("neither the groups nor the instance have these notifications")
			}
			if err := s.forgetIntegration(ctx, projectID, x); err != nil {
				return err
			}
			return show(c, projectID)
		}
		own := d
		if own != nil && !own.Own { // the address of the others is their secret
			own = nil
		}
		properties, err := s.integrationProperties(own)
		if err != nil {
			return err
		}
		if v := c.P.Str("webhook"); v != "" {
			properties["webhook"] = v
		}
		webhook, _ := properties["webhook"].(string)
		if webhook == "" {
			return httpx.Missing("webhook")
		}
		if !x.Valid(webhook) {
			return httpx.Invalid("webhook must be the address of a " + x.Title + " webhook")
		}
		events := map[string]bool{}
		for _, e := range chatEvents {
			events[e] = c.P.Bool(e, own == nil || own.events()[e])
		}
		if err := s.saveIntegration(ctx, projectID, x, true, properties, events); err != nil {
			return err
		}
		return show(c, projectID)
	}
	remove := func(c *C, projectID int64) error {
		ctx := c.R.Context()
		x, err := chat(c)
		if err != nil {
			return err
		}
		found, err := s.integrations(ctx, projectID)
		if err != nil {
			return err
		}
		// Without a row of its own, the project would follow its groups or the instance again, and the
		// instance would follow DISCORD_TOKEN.
		if d := found[x.Type]; d != nil && (d.wider || !d.Own || projectID == 0 && x.Slug == "discord" && s.Cfg.DiscordToken != "") {
			err = s.saveIntegration(ctx, projectID, x, false, map[string]any{}, d.events())
		} else {
			err = s.forgetIntegration(ctx, projectID, x)
		}
		if err != nil {
			return err
		}
		return c.NoContent()
	}
	try := func(c *C, projectID int64, title string) error {
		x, err := chat(c)
		if err != nil {
			return err
		}
		if err := n.Try(c.R.Context(), notify.Message{Chat: x.Slug, ProjectID: projectID, Title: title, Text: ":white_check_mark: These notifications work."}); err != nil {
			return httpx.Invalid(err.Error())
		}
		return c.NoContent()
	}

	s.Add("GET", "/projects/:id/integrations", tag, "The active integrations of a project", "", "Integration[]", s.project(Maintain, func(c *C, p *Project) error {
		found, err := s.integrations(c.R.Context(), p.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range notify.Chats {
			if d := found[notify.Chats[i].Type]; d != nil && d.Active {
				out = append(out, integrationView(&notify.Chats[i], d))
			}
		}
		return c.OK(out)
	}))
	s.Add("GET", "/projects/:id/integrations/:slug", tag, "The notifications of a project in a chat, without the address of the webhook", slugs, "Integration", s.project(Maintain, func(c *C, p *Project) error { return show(c, p.ID) }))
	s.Add("PUT", "/projects/:id/integrations/:slug", tag, "Turn on the notifications of a project in a chat", slugs+"\n"+doc+"\nuse_inherited_settings boolean Follow the groups or the instance again", "Integration",
		s.project(Maintain, func(c *C, p *Project) error { return save(c, p.ID) }))
	s.Add("DELETE", "/projects/:id/integrations/:slug", tag, "Turn off the notifications of a project in a chat, even if the instance has some", slugs, "", s.project(Maintain, func(c *C, p *Project) error { return remove(c, p.ID) }))
	s.Add("GET", "/v1/projects/:id/integrations", tag, "All the chats, with the settings of a project", "", "Integration[]", s.project(Maintain, func(c *C, p *Project) error { return all(c, p.ID) }))
	s.Add("POST", "/v1/projects/:id/integrations/:slug/test", tag, "Send a test message", slugs, "", s.project(Maintain, func(c *C, p *Project) error { return try(c, p.ID, p.FullPath) }))

	s.Add("GET", "/v1/admin/integrations", tag, "All the chats, with the settings of the instance", "", "Integration[]", s.admin(func(c *C, _ *core.User) error { return all(c, 0) }))
	s.Add("GET", "/v1/admin/integrations/:slug", tag, "The notifications of the instance in a chat, without the address of the webhook", slugs, "Integration", s.admin(func(c *C, _ *core.User) error { return show(c, 0) }))
	s.Add("PUT", "/v1/admin/integrations/:slug", tag, "Turn on the notifications of the instance in a chat. The projects without their own settings use it too", slugs+"\n"+doc, "Integration", s.admin(func(c *C, u *core.User) error {
		if err := save(c, 0); err != nil {
			return err
		}
		s.Notify("[SECURITY] :gear: notifications of the instance changed, chat = " + c.Param("slug") + ", user = " + u.Username)
		return nil
	}))
	s.Add("DELETE", "/v1/admin/integrations/:slug", tag, "Turn off the notifications of the instance in a chat", slugs, "", s.admin(func(c *C, _ *core.User) error { return remove(c, 0) }))
	s.Add("POST", "/v1/admin/integrations/:slug/test", tag, "Send a test message", slugs, "", s.admin(func(c *C, _ *core.User) error { return try(c, 0, "gitness") }))
}
