package core

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
)

// Access levels.
const (
	Guest, Planner, Reporter, Developer, Maintainer, Owner = 10, 15, 20, 30, 40, 50
)

// User is a row of users.
type User struct {
	ID              int64
	Username, Name  string
	Email           string
	State           string
	Admin, External bool
	// ExternalReporter only opens issues on the public projects, but where it is a member.
	ExternalReporter   bool
	Avatar             *string
	UserType           int16
	CanCreateGroup     bool
	ProjectsLimit      int
	OrganizationID     int64
	PublicEmail        string
	CommitEmail        *string
	PreferredLanguage  *string
	EncryptedPassword  string
	FailedAttempts     *int
	LockedAt           *time.Time
	CreatedAt          *time.Time
	LastSignInAt       *time.Time
	CurrentSignInAt    *time.Time
	ConfirmedAt        *time.Time
	LastActivityOn     *time.Time
	OtpRequired        bool
	Bio, Location, Job *string
	WebsiteURL         *string
	ThemeID            *int64
	ColorSchemeID      int64
	ColorModeID        int64
	DarkColorSchemeID  *int64
	ChosenLook         []string
	NamespaceID        *int64
}

const userColumns = `u.id, u.username, u.name, u.email, u.state, u.admin, (u.external OR r.role IS NOT NULL) AS external, (r.role IS NOT NULL) AS external_reporter, u.avatar, u.user_type, u.can_create_group,
	u.projects_limit, u.organization_id, coalesce(u.public_email, '') public_email, u.commit_email, u.preferred_language,
	coalesce(u.encrypted_password, '') encrypted_password, u.failed_attempts, u.locked_at, u.created_at, u.last_sign_in_at,
	u.current_sign_in_at, u.confirmed_at, u.last_activity_on, (coalesce(u.otp_required_for_login, false)
		OR EXISTS (SELECT 1 FROM webauthn_registrations k WHERE k.user_id = u.id AND k.authentication_mode = 2)
		OR EXISTS (SELECT 1 FROM gitness_mfa f WHERE f.user_id = u.id AND f.confirmed_at IS NOT NULL)) otp_required,
	u.theme_id, u.color_scheme_id, u.color_mode_id, (SELECT dark_color_scheme_id FROM user_preferences p WHERE p.user_id = u.id) dark_color_scheme_id,
	(SELECT chosen FROM gitness_user_appearance l WHERE l.user_id = u.id) chosen_look,
	d.bio, d.location, d.job_title job, d.website_url,
	(SELECT id FROM namespaces n WHERE n.owner_id = u.id AND n.type = 'User' LIMIT 1) namespace_id`

const userFrom = ` FROM users u LEFT JOIN user_details d ON d.user_id = u.id LEFT JOIN gitness_user_roles r ON r.user_id = u.id `

// IsBot reports the users behind the project, group and service tokens.
func (u *User) IsBot() bool { return u.UserType != 0 }

// Active reports an account which may be used.
func (u *User) Active() bool { return u.State == "active" }

// The roles of an account. GitLab's columns (admin, external) tell the ones of RoleDefault.
const (
	RoleDefault          = "default"
	RoleExternalReporter = "external_reporter"
)

// Role is the role of the account in the instance.
func (u *User) Role() string {
	if u.ExternalReporter {
		return RoleExternalReporter
	}
	return RoleDefault
}

// OwnsProjects reports who may have projects in their own namespace: an external reporter can't.
func (u *User) OwnsProjects() bool { return u.Admin || !u.ExternalReporter }

// OwnsGroups reports who may create a group which isn't in another one.
func (u *User) OwnsGroups() bool { return u.Admin || !u.ExternalReporter && u.CanCreateGroup }

// defaultProjectsLimit is GitLab's: in fact, no limit.
const defaultProjectsLimit = 100000

// ChangeRole makes an external reporter, or gives the rights of the others back. GitLab's columns
// follow: with them, GitLab has the same account as an external user who creates nothing.
func (u *User) ChangeRole(reporter bool) {
	if reporter != u.ExternalReporter {
		u.External, u.CanCreateGroup, u.ProjectsLimit = reporter, !reporter, defaultProjectsLimit
		if reporter {
			u.ProjectsLimit = 0
		}
	}
	u.ExternalReporter = reporter
}

// SaveRole writes the role of an account in the table of gitness.
func SaveRole(ctx context.Context, q db.Q, id int64, reporter bool) error {
	sql, args := `DELETE FROM gitness_user_roles WHERE user_id = $1`, []any{id}
	if reporter {
		sql, args = `INSERT INTO gitness_user_roles (user_id, role) VALUES ($1, $2) ON CONFLICT (user_id) DO UPDATE SET role = excluded.role`, append(args, RoleExternalReporter)
	}
	_, err := q.Exec(ctx, sql, args...)
	return err
}

// GitEmail is the address written in the commits made from the interface.
func (u *User) GitEmail() string {
	if e := Deref(u.CommitEmail); e != "" && e != "_private" {
		return e
	}
	return u.Email
}

// FindUsers lists the users of a condition.
func (a *App) FindUsers(ctx context.Context, w *Where, tail string) ([]User, error) {
	return Rows[User](ctx, a.Pool, "SELECT "+userColumns+userFrom+"WHERE "+w.SQL()+" "+tail, w.Args...)
}

func (a *App) oneUser(ctx context.Context, cond string, arg any) (*User, error) {
	return Row[User](ctx, a.Pool, "SELECT "+userColumns+userFrom+"WHERE "+cond+" LIMIT 1", arg)
}

func (a *App) UserByID(ctx context.Context, id int64) (*User, error) {
	return a.oneUser(ctx, "u.id = $1", id)
}
func (a *App) UserByUsername(ctx context.Context, name string) (*User, error) {
	return a.oneUser(ctx, "lower(u.username) = lower($1)", name)
}

// UserByLogin finds an account by username, address or confirmed secondary address.
func (a *App) UserByLogin(ctx context.Context, login string) (*User, error) {
	return a.oneUser(ctx, `lower(u.username) = lower($1) OR lower(u.email) = lower($1)
		OR u.id = (SELECT user_id FROM emails WHERE lower(email) = lower($1) AND confirmed_at IS NOT NULL LIMIT 1)`, login)
}

// UsersByID indexes users, for the lists.
func (a *App) UsersByID(ctx context.Context, ids []int64) (map[int64]*User, error) {
	list, err := Rows[User](ctx, a.Pool, "SELECT "+userColumns+userFrom+"WHERE u.id = ANY($1)", ids)
	m := make(map[int64]*User, len(list))
	for i := range list {
		m[list[i].ID] = &list[i]
	}
	return m, err
}

// AvatarURL is the uploaded picture, or Gravatar's.
func (a *App) AvatarURL(u *User) string {
	if f := Deref(u.Avatar); f != "" {
		return a.WebURL("uploads/-/system/user/avatar/%d/%s", u.ID, f)
	}
	email := u.PublicEmail
	if email == "" {
		email = u.Email
	}
	sum := md5.Sum([]byte(strings.ToLower(strings.TrimSpace(email))))
	return "https://www.gravatar.com/avatar/" + hex.EncodeToString(sum[:]) + "?s=80&d=identicon"
}

// UserView is the short form of a user in the API.
func (a *App) UserView(u *User) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{"id": u.ID, "username": u.Username, "public_email": u.PublicEmail, "name": u.Name, "state": u.State,
		"locked": u.LockedAt != nil && time.Since(*u.LockedAt) < lockTime, "avatar_url": a.AvatarURL(u), "web_url": a.WebURL("%s", u.Username)}
}

// NewUser is what an account is created with.
type NewUser struct {
	Username, Name, Email, Password string
	Admin, External                 bool
	ExternalReporter                bool
	CanCreateGroup                  bool
	ProjectsLimit                   int
	Type                            int16
	Confirmed                       bool
	State                           string
	// Configured is the administrator of the environment, who can be called admin.
	Configured bool
}

// ErrTaken is a username, a path or an address already in use.
var ErrTaken = errors.New("has already been taken")

var emailRe = regexp.MustCompile(`^[^@\s<>]+@[^@\s<>]+$`)

// CreateUser creates the account with its personal namespace, like GitLab.
func (a *App) CreateUser(ctx context.Context, n NewUser) (*User, error) {
	// The interface keeps /admin, the profile of this account is only shown to the others.
	if !ValidPath(n.Username, !(n.Configured && strings.EqualFold(n.Username, "admin"))) {
		return nil, fmt.Errorf("username can contain only letters, digits, '_', '-' and '.'")
	}
	if !emailRe.MatchString(n.Email) {
		return nil, fmt.Errorf("email is invalid")
	}
	if n.Password == "" {
		n.Password = crypt.RandomToken("", 40)
	} else if len(n.Password) < 8 || len(n.Password) > 72 {
		return nil, fmt.Errorf("password must have between 8 and 72 characters")
	}
	hash, err := crypt.HashPassword(n.Password)
	if err != nil {
		return nil, err
	}
	if n.Name == "" {
		n.Name = n.Username
	}
	if n.State == "" {
		n.State = "active"
	}
	if n.ExternalReporter {
		n.External, n.CanCreateGroup, n.ProjectsLimit = true, false, 0
	}
	var id int64
	err = a.Tx(ctx, func(tx pgx.Tx) error {
		if taken, err := One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM routes WHERE lower(path) = lower($1))
			OR EXISTS (SELECT 1 FROM users WHERE lower(email) = lower($2) OR lower(username) = lower($1))
			OR EXISTS (SELECT 1 FROM emails WHERE lower(email) = lower($2))`, n.Username, n.Email); err != nil || taken {
			return errors.Join(err, pick(taken, ErrTaken))
		}
		now := Now()
		var confirmed *time.Time
		if n.Confirmed {
			confirmed = &now
		}
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, name, email, encrypted_password, admin, external, can_create_group, projects_limit,
			user_type, state, confirmed_at, created_at, updated_at, organization_id, notification_email, feed_token, color_scheme_id, color_mode_id, layout, dashboard, project_view)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12, 1, '', $13, 1, 3, 0, 0, 2) RETURNING id`,
			n.Username, n.Name, strings.ToLower(n.Email), hash, n.Admin, n.External, n.CanCreateGroup, n.ProjectsLimit, n.Type, n.State, confirmed, now,
			crypt.RandomToken("glft-", 20)).Scan(&id); err != nil {
			return err
		}
		if n.ExternalReporter {
			if err := SaveRole(ctx, tx, id, true); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_details (user_id, bio, location) VALUES ($1, '', '') ON CONFLICT DO NOTHING`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_preferences (user_id, created_at, updated_at) VALUES ($1, $2, $2) ON CONFLICT DO NOTHING`, id, now); err != nil {
			return err
		}
		level := 10
		if n.Admin {
			level = 50
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_users (organization_id, user_id, access_level, created_at, updated_at)
			VALUES (1, $1, $2, $3, $3) ON CONFLICT DO NOTHING`, id, level, now); err != nil {
			return err
		}
		if n.Type != 0 {
			return nil // the bots have no namespace
		}
		_, err := insertNamespace(ctx, tx, nsRow{Name: n.Name, Path: n.Username, Type: "User", OwnerID: &id, Visibility: 0, FullPath: n.Username, FullName: n.Name})
		return err
	})
	if err != nil {
		if db.UniqueViolation(err) {
			return nil, ErrTaken
		}
		return nil, err
	}
	return a.UserByID(ctx, id)
}

func pick(cond bool, err error) error {
	if cond {
		return err
	}
	return nil
}

const (
	maxAttempts = 10
	lockTime    = 10 * time.Minute
)

// ErrCredentials is a wrong login or password; ErrBlocked an account which can't be used.
var (
	ErrCredentials = errors.New("invalid login or password")
	ErrBlocked     = errors.New("this account is blocked or locked")
	// ErrUnconfirmed is only given with the right password.
	ErrUnconfirmed = errors.New("this account isn't confirmed: open the link sent to its address")
)

// dummyHash makes an unknown login as slow as a wrong password.
// Computed when it's first needed: this same binary starts twice for each push, for the hooks of git.
var dummyHash = sync.OnceValue(func() string {
	h, _ := crypt.HashPassword("gitness-unknown-account")
	return h
})

// CheckLogin verifies a password, with GitLab's lock after ten failures.
func (a *App) CheckLogin(ctx context.Context, login, password string) (*User, error) {
	u, err := a.UserByLogin(ctx, login)
	if err != nil {
		return nil, err
	}
	if u == nil || u.IsBot() {
		crypt.CheckPassword(dummyHash(), password)
		return nil, ErrCredentials
	}
	if u.LockedAt != nil {
		if time.Since(*u.LockedAt) < lockTime {
			return nil, ErrBlocked
		}
		_, _ = a.Pool.Exec(ctx, `UPDATE users SET locked_at = NULL, failed_attempts = 0 WHERE id = $1`, u.ID)
	}
	if !crypt.CheckPassword(u.EncryptedPassword, password) {
		_, err := a.Pool.Exec(ctx, `UPDATE users SET failed_attempts = coalesce(failed_attempts, 0) + 1,
			locked_at = CASE WHEN coalesce(failed_attempts, 0) + 1 >= $2 THEN now() AT TIME ZONE 'UTC' END WHERE id = $1`, u.ID, maxAttempts)
		return nil, errors.Join(ErrCredentials, err)
	}
	if !u.Active() {
		return nil, ErrBlocked
	}
	if waits, err := a.Unconfirmed(ctx, u); err != nil || waits {
		if err == nil {
			err = ErrUnconfirmed
		}
		return nil, err
	}
	_, err = a.Pool.Exec(ctx, `UPDATE users SET failed_attempts = 0 WHERE id = $1 AND failed_attempts <> 0`, u.ID)
	return u, err
}

// Session is a row of gitness_sessions.
type Session struct {
	ID         int64
	UserID     int64
	MfaPending bool
	IP         *string
	UserAgent  *string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

// StartSession opens a web session and returns its token.
func (a *App) StartSession(ctx context.Context, u *User, ip, agent string, mfaPending bool) (string, error) {
	token := crypt.RandomToken("gnses-", 48)
	// A password without its second factor doesn't prove who is there.
	t := TrailOf(ctx)
	t.User, t.Known = u, !mfaPending
	if t.Action == "" && t.Via == "" {
		t.Via = "password"
	}
	ttl := a.Cfg.SessionTTL
	if mfaPending {
		ttl = 10 * time.Minute
	}
	if len(agent) > 300 {
		agent = agent[:300]
	}
	_, err := a.Pool.Exec(ctx, `INSERT INTO gitness_sessions (user_id, token_hash, mfa_pending, ip, user_agent, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, crypt.SHA256Hex(token), mfaPending, ip, agent, time.Now().Add(ttl))
	if err == nil && !mfaPending {
		_, err = a.Pool.Exec(ctx, `UPDATE users SET sign_in_count = coalesce(sign_in_count, 0) + 1, last_sign_in_at = current_sign_in_at, last_sign_in_ip = current_sign_in_ip,
			current_sign_in_at = now(), current_sign_in_ip = $2, last_activity_on = current_date WHERE id = $1`, u.ID, ip)
	}
	return token, err
}

// SessionByToken finds a session which is still valid.
func (a *App) SessionByToken(ctx context.Context, token string) (*Session, error) {
	return Row[Session](ctx, a.Pool, `UPDATE gitness_sessions SET last_seen_at = now() WHERE token_hash = $1 AND expires_at > now()
		RETURNING id, user_id, mfa_pending, ip, user_agent, created_at, last_seen_at, expires_at`, crypt.SHA256Hex(token))
}

// Token is a personal, project or group access token.
type Token struct {
	ID          int64
	UserID      int64
	Name        string
	Description *string
	Scopes      string
	Revoked     bool
	ExpiresAt   *time.Time
	LastUsedAt  *time.Time
	CreatedAt   *time.Time
	EndsAt      *time.Time // of a temporary token, to the second
	// OAuth is the token of an application: it isn't a row of personal_access_tokens.
	OAuth bool `db:"-"`
}

const tokenColumns = `id, user_id, name, description, coalesce(scopes, '') scopes, coalesce(revoked, false) revoked, expires_at, last_used_at, created_at,
	(SELECT e.expires_at FROM gitness_token_expirations e WHERE e.token_id = personal_access_tokens.id) ends_at` // #nosec G101 -- names of columns

// ScopeList reads the YAML array of the scopes.
func (t *Token) ScopeList() []string { return yamlList(t.Scopes) }

func yamlList(s string) []string {
	out := []string{}
	for _, line := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok {
			out = append(out, strings.Trim(strings.TrimPrefix(v, ":"), `"'`))
		}
	}
	return out
}

// TokenByValue finds a valid access token, or the one of an application.
func (a *App) TokenByValue(ctx context.Context, value string) (*Token, error) {
	t, err := Row[Token](ctx, a.Pool, `UPDATE personal_access_tokens SET last_used_at = now()
		WHERE token_digest = $1 AND NOT coalesce(revoked, false) AND (expires_at IS NULL OR expires_at > current_date)
		AND NOT EXISTS (SELECT 1 FROM gitness_token_expirations e WHERE e.token_id = personal_access_tokens.id AND e.expires_at <= now()) RETURNING `+tokenColumns, a.Box.Digest(value))
	if err != nil || t != nil {
		return t, err
	}
	x, err := a.OAuthTokenByValue(ctx, value)
	if err != nil || x == nil || x.ResourceOwnerID == nil {
		return nil, err
	}
	return x.asToken(), nil
}

// Tokens lists the tokens of a user.
func (a *App) Tokens(ctx context.Context, w *Where) ([]Token, error) {
	return Rows[Token](ctx, a.Pool, "SELECT "+tokenColumns+" FROM personal_access_tokens WHERE "+w.SQL()+" ORDER BY id DESC", w.Args...)
}

// CreateToken creates an access token. Without a date it never expires: it's the
// difference with GitLab, which stops them after a year.
func (a *App) CreateToken(ctx context.Context, userID int64, name, description string, scopes []string, expires *time.Time, groupID *int64) (*Token, string, error) {
	value := crypt.RandomToken("glpat-", 20)
	yaml := "---\n"
	for _, s := range scopes {
		yaml += "- " + s + "\n"
	}
	var desc *string
	if description != "" {
		desc = &description
	}
	t, err := Row[Token](ctx, a.Pool, `INSERT INTO personal_access_tokens (user_id, name, description, scopes, expires_at, token_digest, organization_id, group_id, user_type, created_at, updated_at)
		SELECT $1::bigint, $2, $3, $4, $5, $6, organization_id, $7, user_type, now(), now() FROM users WHERE id = $1 RETURNING `+tokenColumns, userID, name, desc, yaml, expires, a.Box.Digest(value), groupID)
	return t, value, err
}

// EnsureSettings writes the settings of a new instance: GitLab does it when it starts.
// Its sign-up stays closed.
func (a *App) EnsureSettings(ctx context.Context) error {
	_, err := a.Pool.Exec(ctx, `INSERT INTO application_settings (signup_enabled, password_authentication_enabled_for_web, created_at, updated_at) SELECT false, true, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC' WHERE NOT EXISTS (SELECT 1 FROM application_settings)`)
	return err
}

// examplePassword is the one of .env.example, which everyone knows.
const examplePassword = "changeit"

// EnsureAdmin creates the administrator of the configuration, unless their username or their
// address already is the one of an account: an existing account never changes.
func (a *App) EnsureAdmin(ctx context.Context) error {
	name, email, password := a.Cfg.AdminUsername, a.Cfg.AdminEmail, a.Cfg.AdminPassword
	if name == "" || email == "" || password == "" {
		if name+email+password != "" {
			slog.Warn("no administrator created: GITNESS_ADMIN_USERNAME, GITNESS_ADMIN_EMAIL and GITNESS_ADMIN_PASSWORD go together")
		}
		return nil
	}
	taken, err := One[bool](ctx, a.Pool, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1) OR lower(email) = lower($2)) OR EXISTS (SELECT 1 FROM emails WHERE lower(email) = lower($2))
		OR EXISTS (SELECT 1 FROM routes WHERE lower(path) = lower($1))`, name, email)
	if err != nil || taken {
		return err
	}
	if _, err = a.CreateUser(ctx, NewUser{Username: name, Name: "Administrator", Email: email, Password: password,
		Admin: true, CanCreateGroup: true, ProjectsLimit: defaultProjectsLimit, Confirmed: true, Configured: true}); err != nil {
		return err
	}
	slog.Info("administrator created", "username", name)
	if password == examplePassword {
		slog.Warn("this administrator has the password of the example, which everyone knows: change it", "username", name)
	}
	return nil
}

// EnsureRoot creates the first administrator of an instance which has none.
func (a *App) EnsureRoot(ctx context.Context) error {
	if exists, err := One[bool](ctx, a.Pool, `SELECT EXISTS (SELECT 1 FROM users WHERE admin)`); err != nil || exists {
		return err
	}
	password := a.Cfg.RootPassword
	if password == "" {
		password = crypt.RandomToken("", 20)
		slog.Warn("first administrator created: change this password", "username", a.Cfg.RootUsername, "password", password)
	}
	_, err := a.CreateUser(ctx, NewUser{Username: a.Cfg.RootUsername, Name: "Administrator", Email: a.Cfg.RootEmail, Password: password,
		Admin: true, CanCreateGroup: true, ProjectsLimit: defaultProjectsLimit, Confirmed: true})
	return err
}
