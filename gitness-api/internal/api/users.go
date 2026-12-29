package api

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// Scopes are the scopes of the access tokens.
var Scopes = []string{"api", "read_api", "read_user", "create_runner", "manage_runner", "k8s_proxy", "self_rotate", "read_repository", "write_repository",
	"read_registry", "write_registry", "sudo", "admin_mode", "ai_features", core.ScopeBackup}

func (s *API) fullUser(u *core.User, private bool) M {
	m := merge(s.UserView(u), M{"created_at": httpx.Time(u.CreatedAt), "bio": core.Deref(u.Bio), "location": core.Deref(u.Location), "job_title": core.Deref(u.Job), "website_url": core.Deref(u.WebsiteURL),
		"bot": u.IsBot(), "pronouns": nil, "work_information": nil, "followers": 0, "following": 0, "is_followed": false, "local_time": nil, "linkedin": "", "twitter": "", "discord": "", "github": "", "organization": ""})
	if private {
		merge(m, M{"email": u.Email, "commit_email": u.GitEmail(), "last_sign_in_at": httpx.Time(u.LastSignInAt), "current_sign_in_at": httpx.Time(u.CurrentSignInAt), "confirmed_at": httpx.Time(u.ConfirmedAt),
			"last_activity_on": httpx.Date(u.LastActivityOn), "projects_limit": u.ProjectsLimit, "can_create_group": u.OwnsGroups(), "can_create_project": u.OwnsProjects() && u.ProjectsLimit > 0, "two_factor_enabled": u.OtpRequired,
			"external": u.External, "instance_role": u.Role(), "private_profile": false, "is_admin": u.Admin, "namespace_id": u.NamespaceID, "theme_id": themeOf(u), "color_scheme_id": u.ColorSchemeID, "identities": []any{}, "note": nil,
			"preferred_language": core.Deref(u.PreferredLanguage), "color_mode_id": u.ColorModeID, "dark_color_scheme_id": darkSchemeOf(u)})
	}
	return m
}

func merge(m, more M) M {
	for k, v := range more {
		m[k] = v
	}
	return m
}

func (s *API) setSession(w http.ResponseWriter, token string, ttl time.Duration) {
	// #nosec G124 -- Secure follows the public address: http is possible on a local network.
	http.SetCookie(w, &http.Cookie{Name: core.SessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(s.Cfg.ExternalURL, "https://"), MaxAge: int(ttl.Seconds())})
}

// UserRoutes adds the accounts, the sessions, the keys and the access tokens.
func (s *API) UserRoutes() {
	s.Add("POST", "/v1/session", "Session", "Sign in with a username or an e-mail and a password", "login* string Username or e-mail\npassword* string Password", "SessionState", func(c *C) error {
		login, err := need(c, "login")
		if err != nil {
			return err
		}
		if err := s.passwordAllowed(c, 0); err != nil { // before the check, which would tell a right password
			return err
		}
		u, err := s.CheckLogin(c.R.Context(), login, c.P.Str("password"))
		if err != nil {
			s.Notify(fmt.Sprintf(":no_entry: sign-in refused, ip = %s", c.ClientIP()))
			// The account they tried, and not what they typed: it may be a password.
			if tried, err := s.UserByLogin(c.R.Context(), login); err == nil && tried != nil {
				core.TrailOf(c.R.Context()).Target = "@" + tried.Username
			}
			switch err {
			case core.ErrBlocked:
				return httpx.Fail(403, "This account is blocked or locked")
			case core.ErrUnconfirmed:
				return &httpx.Error{Status: 403, Body: M{"message": err.Error(), "code": "unconfirmed"}}
			}
			if strings.Contains(err.Error(), core.ErrCredentials.Error()) {
				return httpx.Fail(401, "Invalid login or password")
			}
			return err
		}
		if err := s.passwordAllowed(c, u.ID); err != nil {
			return err
		}
		mfa, err := s.HasMFA(c.R.Context(), u)
		if err != nil {
			return err
		}
		return s.openSession(c, u, mfa)
	})
	s.Add("DELETE", "/v1/session", "Session", "Sign out", "", "", func(c *C) error {
		if x := core.AuthOf(c); x.Session != nil {
			if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_sessions WHERE id = $1`, x.Session.ID); err != nil {
				return err
			}
		}
		s.setSession(c.W, "", -time.Hour)
		return c.NoContent()
	})
	s.Add("GET", "/v1/sessions", "Session", "List my open sessions", "", "Session[]", s.signedIn(func(c *C, u *core.User) error {
		list, err := core.Rows[core.Session](c.R.Context(), s.Pool, `SELECT id, user_id, mfa_pending, ip, user_agent, created_at, last_seen_at, expires_at FROM gitness_sessions WHERE user_id = $1 AND expires_at > now() AND NOT mfa_pending ORDER BY last_seen_at DESC`, u.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, x := range list {
			cur := core.AuthOf(c).Session
			out = append(out, M{"id": x.ID, "ip": x.IP, "user_agent": x.UserAgent, "created_at": httpx.Time(&x.CreatedAt), "last_seen_at": httpx.Time(&x.LastSeenAt), "expires_at": httpx.Time(&x.ExpiresAt), "current": cur != nil && cur.ID == x.ID})
		}
		return c.OK(out)
	}))
	s.Add("DELETE", "/v1/sessions/:session_id", "Session", "Close one of my sessions", "", "", s.signedIn(func(c *C, u *core.User) error {
		id, err := c.ID("session_id")
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_sessions WHERE id = $1 AND user_id = $2`, id, u.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", "/v1/signup", "Session", "Create an account, when the sign-up is open", "username* string Username\nemail* string E-mail\nname string Full name\npassword* string At least 8 characters", "User", func(c *C) error {
		u, err := s.SignUp(c.R.Context(), core.NewUser{Username: c.P.Str("username"), Name: c.P.Str("name"), Email: c.P.Str("email"), Password: c.P.Str("password")})
		if err != nil {
			return signupError(err)
		}
		if !u.Active() {
			s.Notify(fmt.Sprintf("[USER] :hourglass: account waiting for an approval, user = %s", u.Username))
			s.accountMail(c.R.Context(), u.ID, mailApproval, "")
			if u.ConfirmedAt == nil {
				s.accountMail(c.R.Context(), u.ID, mailConfirm, "")
			}
			return c.JSON(202, M{"message": "an administrator has to approve this account", "code": "pending_approval"})
		}
		if u.ConfirmedAt == nil {
			s.accountMail(c.R.Context(), u.ID, mailConfirm, "")
			waits, err := s.Unconfirmed(c.R.Context(), u)
			if err != nil {
				return err
			}
			if waits {
				return c.JSON(202, M{"message": "open the link sent to your address to confirm it", "code": "confirmation_sent"})
			}
		}
		return s.openSession(c, u, false)
	})
	s.Add("GET", "/user", "Users", "The caller's account", "", "User", s.signedIn(func(c *C, u *core.User) error { return s.account(c, u) }))
	s.Add("PUT", "/v1/user", "Users", "Change my profile", "name string Full name\nbio string Biography\nlocation string Location\njob_title string Job\nwebsite_url string Website\npublic_email string Public e-mail\npreferred_language en|fr|es|it|de|ar|zh_CN|ru Language of the interface\n"+appearance, "User", s.signedIn(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		if err := s.setAppearance(c, u.ID); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET name = coalesce(nullif($2, ''), name), public_email = coalesce($3, public_email), preferred_language = coalesce($4, preferred_language), updated_at = now() WHERE id = $1`,
			u.ID, c.P.Str("name"), c.P.StrPtr("public_email"), c.P.StrPtr("preferred_language")); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE user_details SET bio = coalesce($2, bio), location = coalesce($3, location), job_title = coalesce($4, job_title), website_url = coalesce($5, website_url) WHERE user_id = $1`,
			u.ID, c.P.StrPtr("bio"), c.P.StrPtr("location"), c.P.StrPtr("job_title"), c.P.StrPtr("website_url")); err != nil {
			return err
		}
		u, err := s.UserByID(ctx, u.ID)
		if err != nil {
			return err
		}
		return s.account(c, u)
	}))
	s.Add("PUT", "/v1/user/password", "Users", "Change my password: the other sessions are closed", "current_password* string Current password\npassword* string New password", "", s.signedIn(func(c *C, u *core.User) error {
		x := core.AuthOf(c)
		if x.Session == nil {
			return httpx.Forbidden("sign in to change the password")
		}
		if !crypt.CheckPassword(u.EncryptedPassword, c.P.Str("current_password")) {
			return httpx.Invalid("The current password is wrong")
		}
		if err := s.setPassword(c.R.Context(), u.ID, c.P.Str("password"), x.Session.ID); err != nil {
			return err
		}
		s.accountMail(c.R.Context(), u.ID, mailPassword, "")
		return c.NoContent()
	}))
	s.Add("GET", "/users", "Users", "List the users", "search string Name, username or e-mail\nusername string Exact username\nactive boolean Only the active ones\nblocked boolean Only the blocked ones\nadmins boolean Only the administrators\nexternal boolean Only the external users and the external reporters", "User[]", func(c *C) error {
		me := core.AuthOf(c).User
		if me == nil && c.P.Str("username") == "" {
			return httpx.Forbidden("")
		}
		w := &core.Where{}
		if v := c.P.Str("username"); v != "" {
			w.Add("lower(u.username) = lower(?)", v)
		}
		if v := c.P.Str("search"); v != "" {
			w.Add("u.name ILIKE ? OR u.username ILIKE ? OR lower(u.email) = lower(?)", core.Like(v), core.Like(v), v)
		}
		if c.P.Bool("active", false) {
			w.Add("u.state = 'active'")
		}
		if c.P.Bool("blocked", false) {
			w.Add("u.state = 'blocked'")
		}
		if me != nil && me.Admin && c.P.Bool("admins", false) {
			w.Add("u.admin")
		}
		if me != nil && me.Admin && c.P.Bool("external", false) {
			w.Add("u.external OR EXISTS (SELECT 1 FROM gitness_user_roles r WHERE r.user_id = u.id)")
		}
		if me == nil || !me.Admin || c.P.Bool("humans", false) {
			w.Add("u.user_type = 0")
		}
		total, err := core.One[int](c.R.Context(), s.Pool, "SELECT count(*) FROM users u WHERE "+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		p := c.Page()
		list, err := s.FindUsers(c.R.Context(), w, fmt.Sprintf("ORDER BY u.id DESC LIMIT %d OFFSET %d", p.PerPage, p.Offset()))
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			if me != nil && me.Admin {
				out = append(out, s.fullUser(&list[i], true))
			} else {
				out = append(out, s.UserView(&list[i]))
			}
		}
		return c.Paginated(p, total, out)
	})
	instanceRole := func(c *C, now bool) (bool, error) {
		switch v := c.P.Str("instance_role"); v {
		case "":
			return now, nil
		case core.RoleExternalReporter, core.RoleDefault:
			return v == core.RoleExternalReporter, nil
		}
		return false, httpx.Invalid("instance_role must be external_reporter or default")
	}
	s.Add("GET", "/users/:id", "Users", "A user", "", "User", func(c *C) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		me := core.AuthOf(c).User
		return c.OK(s.fullUser(u, me != nil && me.Admin))
	})
	s.Add("GET", "/users/:id/memberships", "Users", "The groups and the projects of which a user is a member, with their role (administrators)", "type Project|Namespace Only the projects, or only the groups", "Membership[]", s.admin(func(c *C, _ *core.User) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		type membership struct {
			SourceID                         int64
			SourceName, SourceType, FullPath string
			AccessLevel                      int
			ExpiresAt                        *time.Time
		}
		list, err := core.Rows[membership](c.R.Context(), s.Pool, `SELECT m.source_id, coalesce(p.name, n.name, '') AS source_name, m.source_type, r.path AS full_path, m.access_level, m.expires_at
			FROM members m JOIN routes r ON r.source_type = m.source_type AND r.source_id = m.source_id
			LEFT JOIN projects p ON m.source_type = 'Project' AND p.id = m.source_id LEFT JOIN namespaces n ON m.source_type = 'Namespace' AND n.id = m.source_id
			WHERE m.user_id = $1 AND m.requested_at IS NULL AND ($2 = '' OR m.source_type = $2) ORDER BY lower(r.path)`, u.ID, c.P.Str("type"))
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, func(m membership) M {
			return M{"source_id": m.SourceID, "source_name": m.SourceName, "source_type": m.SourceType, "source_full_path": m.FullPath, "access_level": m.AccessLevel, "expires_at": httpx.Date(m.ExpiresAt)}
		}))
	}))
	s.Add("POST", "/users", "Users", "Create a user (administrators)", "username* string Username\nemail* string E-mail\nname* string Full name\npassword string Password\nreset_password boolean Send the user a link to choose their password\nadmin boolean Administrator\nexternal boolean External user\ninstance_role default|external_reporter An external reporter only opens issues on the public projects, but where it is a member\ncan_create_group boolean May create groups\nskip_confirmation boolean Confirmed at once", "User", s.admin(func(c *C, _ *core.User) error {
		reporter, err := instanceRole(c, false)
		if err != nil {
			return err
		}
		password, invite := c.P.Str("password"), c.P.Bool("reset_password", false)
		if invite {
			ready, err := s.MailReady(c.R.Context())
			if err != nil {
				return err
			}
			if !ready {
				return errNoMail
			}
			if password == "" {
				password = crypt.RandomToken("", 32)
			}
		}
		u, err := s.CreateUser(c.R.Context(), core.NewUser{Username: c.P.Str("username"), Name: c.P.Str("name"), Email: c.P.Str("email"), Password: password, Admin: c.P.Bool("admin", false),
			External: c.P.Bool("external", false), ExternalReporter: reporter, CanCreateGroup: c.P.Bool("can_create_group", true), ProjectsLimit: c.P.Int("projects_limit", 100000), Confirmed: true})
		if err != nil {
			return inputOr(err)
		}
		core.TrailOf(c.R.Context()).Target = "@" + u.Username
		if invite {
			s.accountMail(c.R.Context(), u.ID, mailWelcome, "")
		}
		return c.Created(s.fullUser(u, true))
	}))
	s.Add("PUT", "/users/:id", "Users", "Change a user (administrators)", "name string Full name\nemail string E-mail\npassword string Password\nadmin boolean Administrator\nexternal boolean External user\ninstance_role default|external_reporter An external reporter only opens issues on the public projects, but where it is a member\ncan_create_group boolean May create groups\nprojects_limit integer Projects limit\n"+appearance, "User", s.admin(func(c *C, me *core.User) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		if u.ID == me.ID && c.P.Has("admin") && !c.P.Bool("admin", true) {
			return httpx.Forbidden("you can't remove your own administrator role")
		}
		if err := s.setAppearance(c, u.ID); err != nil {
			return err
		}
		reporter, err := instanceRole(c, u.ExternalReporter)
		if err != nil {
			return err
		}
		u.ChangeRole(reporter)
		if !reporter {
			u.External, u.CanCreateGroup, u.ProjectsLimit = c.P.Bool("external", u.External), c.P.Bool("can_create_group", u.CanCreateGroup), c.P.Int("projects_limit", u.ProjectsLimit)
		}
		ctx := c.R.Context()
		if err := s.Tx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE users SET name = coalesce(nullif($2, ''), name), email = coalesce(nullif(lower($3), ''), email), admin = $4, external = $5, can_create_group = $6, projects_limit = $7, updated_at = now() WHERE id = $1`,
				u.ID, c.P.Str("name"), c.P.Str("email"), c.P.Bool("admin", u.Admin), u.External, u.CanCreateGroup, u.ProjectsLimit)
			if err == nil {
				err = core.SaveRole(ctx, tx, u.ID, reporter)
			}
			return err
		}); err != nil {
			if db.UniqueViolation(err) {
				return httpx.Conflict("Email has already been taken")
			}
			return err
		}
		if v := c.P.Str("password"); v != "" {
			if err := s.setPassword(ctx, u.ID, v, 0); err != nil {
				return err
			}
		}
		if u, err = s.UserByID(ctx, u.ID); err != nil {
			return err
		}
		return c.OK(s.fullUser(u, true))
	}))
	for action, state := range map[string]string{"block": "blocked", "unblock": "active", "approve": "active", "ban": "banned", "unban": "active", "deactivate": "deactivated", "activate": "active"} {
		s.Add("POST", "/users/:id/"+action, "Users", "Change the state of a user to "+state+" (administrators)", "", "boolean", s.admin(func(c *C, me *core.User) error {
			u, err := s.userParam(c)
			if err != nil {
				return err
			}
			if u.ID == me.ID {
				return httpx.Forbidden("you can't do it on your own account")
			}
			if _, err := s.Pool.Exec(c.R.Context(), `UPDATE users SET state = $2, updated_at = now() WHERE id = $1`, u.ID, state); err != nil {
				return err
			}
			if state != "active" {
				if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_sessions WHERE user_id = $1`, u.ID); err != nil {
					return err
				}
				s.Notify(fmt.Sprintf(":lock: account %s, user = %s", state, u.Username))
			}
			if u.State == "blocked_pending_approval" && state == "active" {
				// Nobody chose the password of an account which an import made.
				first, err := core.One[bool](c.R.Context(), s.Pool, `SELECT coalesce(password_automatically_set, false) AND NOT EXISTS (SELECT 1 FROM identities WHERE user_id = $1) FROM users WHERE id = $1`, u.ID)
				if err != nil {
					return err
				}
				kind := mailApproved
				if first {
					kind = mailWelcome
				}
				s.accountMail(c.R.Context(), u.ID, kind, "")
			}
			return c.Created(true)
		}))
	}
	s.keyRoutes()
	s.tokenRoutes()
	s.deleteUserRoutes()
}

func inputOr(err error) error {
	if err == core.ErrTaken {
		return httpx.Conflict("Username or email has already been taken")
	}
	return httpx.Invalid(err.Error())
}

// openSession answers a sign-in: the session is only half open when a second factor is needed.
func (s *API) openSession(c *C, u *core.User, mfa bool) error {
	token, err := s.StartSession(c.R.Context(), u, c.ClientIP(), c.R.UserAgent(), mfa)
	if err != nil {
		return err
	}
	ttl := s.Cfg.SessionTTL
	if mfa {
		ttl = 10 * time.Minute
	}
	s.setSession(c.W, token, ttl)
	if mfa {
		return c.OK(M{"mfa_required": true})
	}
	s.Notify(fmt.Sprintf(":key: signed in, user = %s, ip = %s", u.Username, c.ClientIP()))
	setup, err := s.MFASetupOf(c.R.Context(), u)
	if err != nil {
		return err
	}
	me, err := s.ownView(c.R.Context(), u)
	if err != nil {
		return err
	}
	return c.OK(M{"mfa_required": false, "user": me, "mfa_setup": setupView(setup)})
}

func (s *API) setPassword(ctx context.Context, userID int64, password string, keep int64) error {
	if len(password) < 8 || len(password) > 72 {
		return httpx.Invalid("The password must have between 8 and 72 characters")
	}
	hash, err := crypt.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE users SET encrypted_password = $2, password_automatically_set = false, reset_password_token = NULL, updated_at = now() WHERE id = $1`, userID, hash); err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM gitness_sessions WHERE user_id = $1 AND id <> $2`, userID, keep)
	return err
}

func (s *API) userParam(c *C) (*core.User, error) {
	id, err := c.ID("id")
	if err != nil {
		return nil, err
	}
	u, err := s.UserByID(c.R.Context(), id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, httpx.NotFound("User")
	}
	core.TrailOf(c.R.Context()).Target = "@" + u.Username
	return u, nil
}

type sshKey struct {
	ID         int64
	UserID     *int64
	Title, Key *string
	CreatedAt  *time.Time
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	UsageType  *int16
}

func (k sshKey) view() M {
	usage := "auth_and_signing"
	if u := core.Deref(k.UsageType); u == 1 {
		usage = "auth"
	} else if u == 2 {
		usage = "signing"
	}
	return M{"id": k.ID, "title": core.Deref(k.Title), "key": core.Deref(k.Key), "created_at": httpx.Time(k.CreatedAt), "expires_at": httpx.Time(k.ExpiresAt), "last_used_at": httpx.Time(k.LastUsedAt), "usage_type": usage}
}

const keyColumns = `id, user_id, title, key, created_at, expires_at, last_used_at, usage_type`

// addKey stores a public key: kind is empty for a user's key, DeployKey for a deploy key.
func (s *API) addKey(ctx context.Context, q db.Q, userID int64, kind, title, key string, expires *time.Time) (*sshKey, error) {
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(key)))
	if err != nil {
		return nil, httpx.Invalid(M{"key": []string{"is invalid"}})
	}
	if title == "" {
		title = comment
	}
	if title == "" {
		return nil, httpx.Missing("title")
	}
	raw := pub.Marshal()
	sum := sha256.Sum256(raw)
	old := md5.Sum(raw)
	hex := make([]string, len(old))
	for i, b := range old {
		hex[i] = fmt.Sprintf("%02x", b)
	}
	var typ *string
	if kind != "" {
		typ = &kind
	}
	k, err := core.Row[sshKey](ctx, q, `INSERT INTO keys (user_id, type, title, key, fingerprint, fingerprint_sha256, expires_at, organization_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 1, now(), now()) RETURNING `+keyColumns, userID, typ, title, pub.Type()+" "+base64.StdEncoding.EncodeToString(raw)+" "+title, strings.Join(hex, ":"), sum[:], expires)
	if db.UniqueViolation(err) {
		return nil, httpx.Invalid(M{"fingerprint_sha256": []string{"has already been taken"}})
	}
	return k, err
}

func (s *API) keyRoutes() {
	s.Add("GET", "/user/keys", "Users", "My SSH keys", "", "SSHKey[]", s.signedIn(func(c *C, u *core.User) error {
		list, err := core.Rows[sshKey](c.R.Context(), s.Pool, `SELECT `+keyColumns+` FROM keys WHERE user_id = $1 AND (type IS NULL OR type = 'Key') ORDER BY id`, u.ID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, sshKey.view))
	}))
	s.Add("POST", "/user/keys", "Users", "Add an SSH key", "title* string Title\nkey* string Public key\nexpires_at datetime Expiration", "SSHKey", s.signedIn(func(c *C, u *core.User) error {
		k, err := s.addKey(c.R.Context(), s.Pool, u.ID, "", c.P.Str("title"), c.P.Str("key"), httpx.ParseTime(c.P.Str("expires_at")))
		if err != nil {
			return err
		}
		s.accountMail(c.R.Context(), u.ID, mailKey, core.Deref(k.Title))
		return c.Created(k.view())
	}))
	s.Add("DELETE", "/user/keys/:key_id", "Users", "Delete an SSH key", "", "", s.signedIn(func(c *C, u *core.User) error {
		id, err := c.ID("key_id")
		if err != nil {
			return err
		}
		return s.deleted(c, "Key", `DELETE FROM keys WHERE id = $1 AND user_id = $2 AND (type IS NULL OR type = 'Key')`, id, u.ID)
	}))
}

// deleted runs a deletion and answers 204, or 404 when there was nothing.
func (s *API) deleted(c *C, what, sql string, args ...any) error {
	tag, err := s.Pool.Exec(c.R.Context(), sql, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound(what)
	}
	return c.NoContent()
}

// views converts a list.
func views[T, V any](list []T, f func(T) V) []V {
	out := make([]V, len(list))
	for i, v := range list {
		out[i] = f(v)
	}
	return out
}

func tokenView(t core.Token) M {
	return M{"id": t.ID, "name": t.Name, "description": t.Description, "revoked": t.Revoked, "created_at": httpx.Time(t.CreatedAt), "scopes": t.ScopeList(), "user_id": t.UserID,
		"last_used_at": httpx.Time(t.LastUsedAt), "active": !t.Revoked && (t.ExpiresAt == nil || t.ExpiresAt.After(time.Now())) && (t.EndsAt == nil || t.EndsAt.After(time.Now())),
		"expires_at": httpx.Date(t.ExpiresAt), "ends_at": httpx.Time(t.EndsAt)}
}

// newToken creates a token from the parameters: without expires_at it never expires.
func (s *API) newToken(c *C, caller *core.User, userID int64, groupID *int64) (M, error) {
	name, err := need(c, "name")
	if err != nil {
		return nil, err
	}
	if core.ReservedToken(name) {
		return nil, httpx.Conflict("this name is reserved for gitness")
	}
	scopes := c.P.List("scopes")
	if len(scopes) == 0 {
		return nil, httpx.Missing("scopes")
	}
	x := core.AuthOf(c)
	if x.Token != nil && x.Token.OAuth {
		return nil, httpx.Forbidden("an application can't create an access token") // it would outlive its own
	}
	for _, sc := range scopes {
		if !slices.Contains(Scopes, sc) {
			return nil, httpx.Invalid("scopes does not have a valid value: " + sc)
		}
		if (sc == "sudo" || sc == "admin_mode" || sc == core.ScopeBackup) && !caller.Admin {
			return nil, httpx.Forbidden("the " + sc + " scope is for the administrators")
		}
		if x.Token != nil && (sc == "sudo" || sc == "admin_mode") && !slices.Contains(x.Scopes, sc) {
			return nil, httpx.Forbidden("a token can't give the " + sc + " scope, which it doesn't have")
		}
	}
	var expires *time.Time
	if v := c.P.Str("expires_at"); v != "" {
		if expires = httpx.ParseTime(v); expires == nil {
			return nil, httpx.Invalid("expires_at is invalid")
		}
	}
	t, value, err := s.CreateToken(c.R.Context(), userID, name, c.P.Str("description"), scopes, expires, groupID)
	if err != nil {
		return nil, err
	}
	if groupID == nil {
		s.accountMail(c.R.Context(), userID, mailToken, name)
	}
	m := tokenView(*t)
	m["token"] = value
	return m, nil
}

func (s *API) tokenRoutes() {
	const params = "name* string Name\nscopes* string[] api, read_api, read_user, read_repository, write_repository, create_runner, ai_features, sudo, admin_backup (only the backups)\ndescription string Description\nexpires_at date Without it the token never expires"
	s.Add("GET", "/personal_access_tokens", "Access tokens", "List the access tokens: mine, or everyone's for an administrator", "user_id integer User\nstate active|inactive State\nsearch string Name", "AccessToken[]", s.signedIn(func(c *C, u *core.User) error {
		w := &core.Where{}
		if !u.Admin {
			w.Add("user_id = ?", u.ID)
		} else if id := c.P.IntPtr("user_id"); id != nil {
			w.Add("user_id = ?", *id)
		}
		switch c.P.Str("state") {
		case "active":
			w.Add("NOT coalesce(revoked, false) AND (expires_at IS NULL OR expires_at > current_date)")
		case "inactive":
			w.Add("coalesce(revoked, false) OR expires_at <= current_date")
		}
		if v := c.P.Str("search"); v != "" {
			w.Add("name ILIKE ?", core.Like(v))
		}
		list, err := s.Tokens(c.R.Context(), w)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, tokenView))
	}))
	create := s.signedIn(func(c *C, u *core.User) error {
		if x := core.AuthOf(c); x.Token != nil && !slices.Contains(x.Scopes, "api") {
			return httpx.Forbidden("")
		}
		m, err := s.newToken(c, u, u.ID, nil)
		if err != nil {
			return err
		}
		return c.Created(m)
	})
	s.Add("POST", "/user/personal_access_tokens", "Access tokens", "Create a personal access token: its value is only shown once", params, "AccessToken", create)
	s.Add("POST", "/users/:id/personal_access_tokens", "Access tokens", "Create a token for a user (administrators)", params, "AccessToken", s.admin(func(c *C, me *core.User) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		m, err := s.newToken(c, me, u.ID, nil)
		if err != nil {
			return err
		}
		return c.Created(m)
	}))
	one := func(c *C, u *core.User) (*core.Token, error) {
		if c.Param("token_id") == "self" {
			if t := core.AuthOf(c).Token; t != nil && !t.OAuth {
				return t, nil
			}
			return nil, httpx.Unauthorized()
		}
		id, err := c.ID("token_id")
		if err != nil {
			return nil, err
		}
		w := &core.Where{}
		w.Add("id = ?", id)
		if !u.Admin {
			w.Add("user_id = ?", u.ID)
		}
		list, err := s.Tokens(c.R.Context(), w)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, httpx.NotFound("Token")
		}
		return &list[0], nil
	}
	s.Add("GET", "/personal_access_tokens/:token_id", "Access tokens", "An access token (self: the one of the request)", "", "AccessToken", s.signedIn(func(c *C, u *core.User) error {
		t, err := one(c, u)
		if err != nil {
			return err
		}
		return c.OK(tokenView(*t))
	}))
	s.Add("POST", "/v1/user/terminal-token", "Access tokens", "A token of 2 hours for a terminal of the interface, which revokes it when it closes (signed in with the interface only)", "for string The terminal: web_ide (by default) or web_cli", "TerminalToken", s.webSession(func(c *C, u *core.User) error {
		prefix := core.WebIDETokenPrefix
		if c.P.Str("for") == "web_cli" {
			prefix = core.WebCLITokenPrefix
		}
		t, value, err := s.TerminalToken(c.R.Context(), u.ID, prefix)
		if err != nil {
			return err
		}
		c.W.Header().Set("Cache-Control", "no-store")
		return c.Created(M{"id": t.ID, "name": t.Name, "token": value, "expires_in": int(core.TerminalTokenTTL.Seconds())})
	}))
	s.Add("POST", "/personal_access_tokens/:token_id/rotate", "Access tokens", "Replace a token by a new one with the same scopes", "expires_at date Without it the token never expires", "AccessToken", s.signedIn(func(c *C, u *core.User) error {
		t, err := one(c, u)
		if err != nil {
			return err
		}
		return s.rotate(c, t)
	}))
	s.Add("DELETE", "/personal_access_tokens/:token_id", "Access tokens", "Revoke an access token", "", "", s.signedIn(func(c *C, u *core.User) error {
		t, err := one(c, u)
		if err != nil {
			return err
		}
		return s.deleted(c, "Token", `UPDATE personal_access_tokens SET revoked = true, updated_at = now() WHERE id = $1`, t.ID)
	}))
}

func (s *API) rotate(c *C, t *core.Token) error {
	if t.Revoked {
		return httpx.BadRequest("Token already revoked")
	}
	if core.ReservedToken(t.Name) {
		return httpx.Forbidden("this token can't be rotated")
	}
	if _, err := s.Pool.Exec(c.R.Context(), `UPDATE personal_access_tokens SET revoked = true, updated_at = now() WHERE id = $1`, t.ID); err != nil {
		return err
	}
	n, value, err := s.CreateToken(c.R.Context(), t.UserID, t.Name, core.Deref(t.Description), t.ScopeList(), httpx.ParseTime(c.P.Str("expires_at")), nil)
	if err != nil {
		return err
	}
	m := tokenView(*n)
	m["token"] = value
	return c.OK(m)
}
