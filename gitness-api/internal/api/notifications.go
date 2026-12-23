package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// notificationRoutes adds GitLab's notification settings: for everything, for a group or for a project.
func (s *API) notificationRoutes() {
	const tag = "Notifications"
	read := func(ctx context.Context, userID int64, kind string, id int64) (notificationSetting, error) {
		cond, args := `source_id IS NULL`, []any{userID}
		if kind != "" {
			cond, args = `source_type = $2 AND source_id = $3`, append(args, kind, id)
		}
		r, err := core.Row[notificationSetting](ctx, s.Pool, notificationSelect+`WHERE user_id = $1 AND `+cond+` ORDER BY id LIMIT 1`, args...)
		if err != nil || r != nil {
			return core.Deref(r), err
		}
		if kind == "" {
			return notificationSetting{Level: levelParticipating}, nil
		}
		return notificationSetting{Level: levelGlobal}, nil
	}
	view := func(ctx context.Context, u *core.User, kind string, id int64) (M, error) {
		n, err := read(ctx, u.ID, kind, id)
		if err != nil {
			return nil, err
		}
		m := M{"level": notificationLevels[min(max(n.Level, 0), levelCustom)]}
		if n.Level == levelCustom {
			events := M{}
			for _, e := range notificationEvents {
				events[e] = n.on(e)
			}
			m["events"] = events
		}
		if kind != "" {
			return m, nil
		}
		type mine struct {
			Email string
			Own   bool
			Known []string
		}
		x, err := core.Row[mine](ctx, s.Pool, `SELECT coalesce(nullif(notification_email, ''), email) AS email, coalesce(notified_of_own_activity, false) AS own, ARRAY(SELECT email FROM emails e WHERE e.user_id = u.id AND confirmed_at IS NOT NULL ORDER BY id)::text[] AS known FROM users u WHERE id = $1`, u.ID)
		if err != nil || x == nil {
			return nil, err
		}
		emails := []string{u.Email}
		for _, e := range x.Known {
			if !strings.EqualFold(e, u.Email) {
				emails = append(emails, e)
			}
		}
		return merge(m, M{"notification_email": x.Email, "emails": emails, "notified_of_own_activity": x.Own}), nil
	}
	write := func(c *C, u *core.User, kind string, id int64) error {
		ctx := c.R.Context()
		n, err := read(ctx, u.ID, kind, id)
		if err != nil {
			return err
		}
		if c.P.Has("level") {
			n.Level = slices.Index(notificationLevels, c.P.Str("level"))
			if n.Level < 0 || kind == "" && n.Level == levelGlobal {
				return httpx.BadRequest("'" + c.P.Str("level") + "' is not a valid level")
			}
		}
		if kind == "" && c.P.Has("notification_email") {
			email := c.P.Str("notification_email")
			ok, err := core.One[bool](ctx, s.Pool, `SELECT $2 = '' OR lower($2) = lower(email) OR EXISTS (SELECT 1 FROM emails e WHERE e.user_id = u.id AND confirmed_at IS NOT NULL AND lower(e.email) = lower($2)) FROM users u WHERE id = $1`, u.ID, email)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.Invalid(M{"notification_email": []string{"must be an email you have verified"}})
			}
			if strings.EqualFold(email, u.Email) {
				email = "" // follows the address of the account
			}
			if _, err := s.Pool.Exec(ctx, `UPDATE users SET notification_email = $2, updated_at = now() WHERE id = $1`, u.ID, email); err != nil {
				return err
			}
		}
		if kind == "" && c.P.Has("notified_of_own_activity") {
			if _, err := s.Pool.Exec(ctx, `UPDATE users SET notified_of_own_activity = $2, updated_at = now() WHERE id = $1`, u.ID, c.P.Bool("notified_of_own_activity", false)); err != nil {
				return err
			}
		}
		cols, args := []string{"level = $4"}, []any{u.ID, kind, id, n.Level}
		for _, e := range notificationEvents {
			if c.P.Has(e) {
				args = append(args, c.P.Bool(e, false))
				cols = append(cols, fmt.Sprintf("%s = $%d", e, len(args)))
			}
		}
		// The table has no unique index for the global row: the lock of the user keeps it alone.
		if err := s.WithLock(ctx, fmt.Sprintf("notifications:%d", u.ID), 5*time.Second, func(ctx context.Context) error {
			if _, err := s.Pool.Exec(ctx, `INSERT INTO notification_settings (user_id, source_type, source_id, level, created_at, updated_at) SELECT $1::bigint, nullif($2::text, ''), nullif($3::bigint, 0), $4, now(), now()
				WHERE NOT EXISTS (SELECT 1 FROM notification_settings WHERE user_id = $1 AND source_type IS NOT DISTINCT FROM nullif($2::text, '') AND source_id IS NOT DISTINCT FROM nullif($3::bigint, 0))`, args[:4]...); err != nil {
				return err
			}
			_, err := s.Pool.Exec(ctx, `UPDATE notification_settings SET updated_at = now(), `+strings.Join(cols, ", ")+` WHERE user_id = $1 AND source_type IS NOT DISTINCT FROM nullif($2::text, '') AND source_id IS NOT DISTINCT FROM nullif($3::bigint, 0)`, args...)
			return err
		}); err != nil {
			return err
		}
		v, err := view(ctx, u, kind, id)
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	show := func(c *C, u *core.User, kind string, id int64) error {
		v, err := view(c.R.Context(), u, kind, id)
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	events := ""
	for _, e := range notificationEvents {
		events += "\n" + e + " boolean For the level custom: " + strings.ReplaceAll(e, "_", " ")
	}
	s.Add("GET", "/notification_settings", tag, "Which e-mails I receive", "", "NotificationSettings", s.signedIn(func(c *C, u *core.User) error { return show(c, u, "", 0) }))
	s.Add("PUT", "/notification_settings", tag, "Choose which e-mails I receive", "level disabled|participating|watch|mention|custom Level\nnotification_email string One of my confirmed addresses\nnotified_of_own_activity boolean Also about what I do myself"+events, "NotificationSettings", s.signedIn(func(c *C, u *core.User) error { return write(c, u, "", 0) }))
	const levels = "level disabled|participating|watch|global|mention|custom Level, global to follow my general choice"
	for what, h := range map[string]func(func(c *C, u *core.User, kind string, id int64) error) httpx.Handler{
		"group": func(f func(c *C, u *core.User, kind string, id int64) error) httpx.Handler {
			return s.group(0, func(c *C, g *Group) error {
				if g.User == nil {
					return httpx.Unauthorized()
				}
				return f(c, g.User, "Namespace", g.ID)
			})
		},
		"project": func(f func(c *C, u *core.User, kind string, id int64) error) httpx.Handler {
			return s.project(ReadProject, func(c *C, p *Project) error {
				if p.User == nil {
					return httpx.Unauthorized()
				}
				return f(c, p.User, "Project", p.ID)
			})
		},
	} {
		s.Add("GET", "/"+what+"s/:id/notification_settings", tag, "Which e-mails I receive about a "+what, "", "NotificationSettings", h(show))
		s.Add("PUT", "/"+what+"s/:id/notification_settings", tag, "Choose which e-mails I receive about a "+what, levels+events, "NotificationSettings", h(write))
	}
	s.Add("GET", "/v1/notification_settings", tag, "The groups and the projects which don't follow my general choice", "", "NotificationException[]", s.signedIn(func(c *C, u *core.User) error {
		type row struct {
			Kind, Name, Path string
			ID               int64
			Level            int
		}
		list, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT CASE n.source_type WHEN 'Project' THEN 'project' ELSE 'group' END AS kind, n.source_id AS id, coalesce(r.name, r.path) AS name, r.path, n.level FROM notification_settings n
			JOIN routes r ON r.source_type = n.source_type AND r.source_id = n.source_id WHERE n.user_id = $1 AND n.level <> 3 AND (n.source_type = 'Project' AND n.source_id IN (SELECT id FROM gitness_member_projects($1) UNION SELECT id FROM projects WHERE visibility_level = 20)
			OR n.source_type = 'Namespace' AND (gitness_in_group($1, n.source_id) OR EXISTS (SELECT 1 FROM namespaces g WHERE g.id = n.source_id AND g.visibility_level = 20))) ORDER BY kind, r.path LIMIT 500`, u.ID)
		if err != nil {
			return err
		}
		return c.OK(views(list, func(r row) M {
			return M{"kind": r.Kind, "id": r.ID, "name": r.Name, "path": r.Path, "level": notificationLevels[min(max(r.Level, 0), levelCustom)]}
		}))
	}))
}
