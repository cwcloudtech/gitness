package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/notify"
)

const discordType = "Integrations::Discord"

// discordEvents are the columns of GitLab's integrations table which filter the events.
var discordEvents = []string{"push_events", "tag_push_events", "issues_events", "confidential_issues_events", "merge_requests_events", "note_events", "confidential_note_events", "pipeline_events"}

type discordIntegration struct {
	ID                                                        int64
	Active                                                    bool
	EncryptedProperties, EncryptedPropertiesIV                []byte
	PushEvents, TagPushEvents, IssuesEvents, PipelineEvents   *bool
	ConfidentialIssuesEvents, MergeRequestsEvents, NoteEvents *bool
	ConfidentialNoteEvents                                    *bool
	CreatedAt, UpdatedAt                                      *time.Time
}

const discordColumns = `id, active, encrypted_properties, encrypted_properties_iv, push_events, tag_push_events, issues_events, pipeline_events,
	confidential_issues_events, merge_requests_events, note_events, confidential_note_events, created_at, updated_at`

func (d *discordIntegration) events() map[string]bool {
	return map[string]bool{"push_events": core.Deref(d.PushEvents), "tag_push_events": core.Deref(d.TagPushEvents), "issues_events": core.Deref(d.IssuesEvents),
		"confidential_issues_events": core.Deref(d.ConfidentialIssuesEvents), "merge_requests_events": core.Deref(d.MergeRequestsEvents), "note_events": core.Deref(d.NoteEvents),
		"confidential_note_events": core.Deref(d.ConfidentialNoteEvents), "pipeline_events": core.Deref(d.PipelineEvents)}
}

func (d *discordIntegration) view() M {
	m := M{"id": d.ID, "title": "Discord Notifications", "slug": "discord", "active": d.Active, "created_at": httpx.Time(d.CreatedAt), "updated_at": httpx.Time(d.UpdatedAt),
		"properties": M{}} // the address of the webhook is a secret
	for k, v := range d.events() {
		m[k] = v
	}
	return m
}

func (s *API) discordOf(ctx context.Context, projectID int64) (*discordIntegration, map[string]any, error) {
	d, err := core.Row[discordIntegration](ctx, s.Pool, `SELECT `+discordColumns+` FROM integrations WHERE project_id = $1 AND type_new = $2`, projectID, discordType)
	if err != nil || d == nil {
		return nil, nil, err
	}
	properties := map[string]any{}
	if len(d.EncryptedProperties) > 0 {
		raw, err := s.Box.OpenAttr(d.EncryptedProperties, d.EncryptedPropertiesIV)
		if err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal([]byte(raw), &properties); err != nil {
			return nil, nil, err
		}
	}
	return d, properties, nil
}

// DiscordHook tells the Discord webhook of a project about its events, after the next hook.
func (s *API) DiscordHook(d *notify.Discord, next func(context.Context, *core.Project, string, map[string]any)) func(context.Context, *core.Project, string, map[string]any) {
	return func(ctx context.Context, p *core.Project, kind string, payload map[string]any) {
		if next != nil {
			next(ctx, p, kind, payload)
		}
		i, _, err := s.discordOf(ctx, p.ID)
		if err != nil {
			slog.Error("the Discord integration can't be read", "project", p.ID, "error", err)
			return
		}
		if i == nil || !i.Active || !i.events()[kind] {
			return
		}
		if title, text := notify.Project(payload); text != "" {
			d.Send(notify.Message{ProjectID: p.ID, Title: title, Text: text})
		}
	}
}

// DiscordAddress is the webhook of a project, "" when it's off.
func (s *API) DiscordAddress(ctx context.Context, projectID int64) (string, error) {
	i, properties, err := s.discordOf(ctx, projectID)
	if err != nil || i == nil || !i.Active {
		return "", err
	}
	webhook, _ := properties["webhook"].(string)
	return webhook, nil
}

// IntegrationRoutes adds the Discord notifications of the projects, kept like GitLab does.
func (s *API) IntegrationRoutes() {
	const tag = "Integrations"
	doc := "webhook string https://discord.com/api/webhooks/…, required the first time"
	for _, e := range discordEvents {
		doc += "\n" + e + " boolean Tell about these events"
	}
	s.Add("GET", "/projects/:id/integrations/discord", tag, "The Discord notifications of a project, without the address of the webhook", "", "Integration", s.project(Maintain, func(c *C, p *Project) error {
		d, _, err := s.discordOf(c.R.Context(), p.ID)
		if err != nil {
			return err
		}
		if d == nil {
			return httpx.NotFound("Integration")
		}
		return c.OK(d.view())
	}))
	s.Add("PUT", "/projects/:id/integrations/discord", tag, "Turn on the Discord notifications of a project", doc, "Integration", s.project(Maintain, func(c *C, p *Project) error {
		ctx := c.R.Context()
		d, properties, err := s.discordOf(ctx, p.ID)
		if err != nil {
			return err
		}
		if properties == nil {
			properties = map[string]any{}
		}
		if v := c.P.Str("webhook"); v != "" {
			properties["webhook"] = v
		}
		webhook, _ := properties["webhook"].(string)
		if webhook == "" {
			return httpx.Missing("webhook")
		}
		if !notify.Webhook(webhook) {
			return httpx.Invalid("webhook must be the address of a Discord webhook")
		}
		events := map[string]bool{}
		if d != nil {
			events = d.events()
		}
		args := []any{p.ID, discordType}
		raw, _ := json.Marshal(properties)
		value, iv := s.Box.SealAttr(string(raw))
		args = append(args, value, iv)
		for _, e := range discordEvents {
			stored, known := events[e]
			args = append(args, c.P.Bool(e, stored || !known))
		}
		n, err := core.Row[discordIntegration](ctx, s.Pool, `INSERT INTO integrations (project_id, type_new, category, active, encrypted_properties, encrypted_properties_iv,
				push_events, tag_push_events, issues_events, confidential_issues_events, merge_requests_events, note_events, confidential_note_events, pipeline_events, created_at, updated_at)
			VALUES ($1, $2, 'chat', true, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC')
			ON CONFLICT (project_id, type_new) DO UPDATE SET active = true, inherit_from_id = NULL, encrypted_properties = excluded.encrypted_properties, encrypted_properties_iv = excluded.encrypted_properties_iv,
				push_events = excluded.push_events, tag_push_events = excluded.tag_push_events, issues_events = excluded.issues_events, confidential_issues_events = excluded.confidential_issues_events,
				merge_requests_events = excluded.merge_requests_events, note_events = excluded.note_events, confidential_note_events = excluded.confidential_note_events,
				pipeline_events = excluded.pipeline_events, updated_at = excluded.updated_at RETURNING `+discordColumns, args...)
		if err != nil {
			return err
		}
		return c.OK(n.view())
	}))
	s.Add("DELETE", "/projects/:id/integrations/discord", tag, "Turn off the Discord notifications of a project", "", "", s.project(Maintain, func(c *C, p *Project) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM integrations WHERE project_id = $1 AND type_new = $2`, p.ID, discordType); err != nil {
			return err
		}
		return c.NoContent()
	}))
}
