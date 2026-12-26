package core

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SignInSettings are the rules of the sign-in and of the sign-up, kept where GitLab has them.
// A database without them (GitLab writes the row when it starts) has GitLab's defaults, with
// the sign-up closed.
type SignInSettings struct {
	SignupEnabled                                               bool
	RequireAdminApprovalAfterUserSignup                         bool
	PasswordAuthenticationEnabledForWeb                         bool
	PasswordAuthenticationEnabledForGit                         bool
	DisablePasswordAuthenticationForUsersWithSsoIdentities      bool
	EmailConfirmationSetting                                    int
	RequireTwoFactorAuthentication                              bool
	RequireAdminTwoFactorAuthentication                         bool
	TwoFactorGracePeriod                                        int
	DisabledOauthSignInSources, DomainAllowlist, DomainDenylist []string `db:"-"`
	DomainDenylistEnabled, EmailRestrictionsEnabled             bool
	EmailRestrictions, UserDefaultInternalRegex                 string
	UserDefaultExternal                                         bool
	// SignupRole is the role of the new accounts in gitness: it comes before UserDefaultExternal.
	SignupRole                                                              string `db:"-"`
	DisabledOauthSignInSourcesYAML, DomainAllowlistYAML, DomainDenylistYAML string
}

// SignInSettings reads the rules.
func (a *App) SignInSettings(ctx context.Context) (*SignInSettings, error) {
	s, err := Row[SignInSettings](ctx, a.Pool, `SELECT coalesce(signup_enabled, false) AS signup_enabled, require_admin_approval_after_user_signup,
		coalesce(password_authentication_enabled_for_web, true) AS password_authentication_enabled_for_web, password_authentication_enabled_for_git,
		coalesce((sign_in_restrictions ->> 'disable_password_authentication_for_users_with_sso_identities')::boolean, false) AS disable_password_authentication_for_users_with_sso_identities,
		coalesce(email_confirmation_setting, 0)::int AS email_confirmation_setting,
		coalesce(require_two_factor_authentication, false) AS require_two_factor_authentication, require_admin_two_factor_authentication, coalesce(two_factor_grace_period, 48) AS two_factor_grace_period,
		coalesce(domain_denylist_enabled, false) AS domain_denylist_enabled, email_restrictions_enabled, coalesce(email_restrictions, '') AS email_restrictions,
		user_default_external, coalesce(user_default_internal_regex, '') AS user_default_internal_regex,
		coalesce(disabled_oauth_sign_in_sources, '') AS disabled_oauth_sign_in_sources_yaml, coalesce(domain_allowlist, '') AS domain_allowlist_yaml, coalesce(domain_denylist, '') AS domain_denylist_yaml
		FROM application_settings ORDER BY id DESC LIMIT 1`)
	if err != nil {
		return nil, err
	}
	if s == nil {
		s = &SignInSettings{PasswordAuthenticationEnabledForWeb: true, PasswordAuthenticationEnabledForGit: true, TwoFactorGracePeriod: 48}
	}
	if s.SignupRole, err = One[string](ctx, a.Pool, `SELECT coalesce((SELECT role FROM gitness_sign_up), '`+RoleDefault+`')`); err != nil {
		return nil, err
	}
	if s.SignupRole == RoleExternalReporter {
		s.EmailConfirmationSetting = ConfirmHard // anyone can register: the address is always proved
	}
	if a.Cfg.Signup != nil {
		s.SignupEnabled = *a.Cfg.Signup
	}
	// Rails writes the lists in YAML. One which can't be read closes the door rather than open it.
	for value, list := range map[*string]*[]string{&s.DisabledOauthSignInSourcesYAML: &s.DisabledOauthSignInSources, &s.DomainAllowlistYAML: &s.DomainAllowlist, &s.DomainDenylistYAML: &s.DomainDenylist} {
		if err := yaml.Unmarshal([]byte(*value), list); err != nil {
			return nil, fmt.Errorf("a list of application_settings can't be read: %w", err)
		}
	}
	return s, nil
}

// SignupOpen reports that a visitor can register. The external reporters have to confirm their
// address: without an e-mail provider, they can't.
func (s *SignInSettings) SignupOpen(mail bool) bool {
	return s.SignupEnabled && s.PasswordAuthenticationEnabledForWeb && (mail || s.SignupRole != RoleExternalReporter)
}

// EmailAllowed applies the domains and the pattern to the address of a new account.
func (s *SignInSettings) EmailAllowed(email string) (bool, error) {
	_, domain, _ := strings.Cut(email, "@")
	matches := func(list []string) bool {
		return slices.ContainsFunc(list, func(d string) bool {
			ok, _ := regexp.MatchString("(?i)^"+strings.ReplaceAll(regexp.QuoteMeta(strings.TrimSpace(d)), `\*`, ".*")+"$", domain)
			return ok
		})
	}
	if len(s.DomainAllowlist) > 0 {
		return matches(s.DomainAllowlist), nil
	}
	if s.DomainDenylistEnabled && matches(s.DomainDenylist) {
		return false, nil
	}
	if s.EmailRestrictionsEnabled && s.EmailRestrictions != "" {
		denied, err := regexp.MatchString(s.EmailRestrictions, email)
		return !denied && err == nil, err
	}
	return true, nil
}

// External reports that a new account is an external user, or an external reporter.
func (s *SignInSettings) External(email string) (bool, error) {
	limited := s.UserDefaultExternal || s.SignupRole == RoleExternalReporter
	if !limited || s.UserDefaultInternalRegex == "" {
		return limited, nil
	}
	internal, err := regexp.MatchString("(?i)"+s.UserDefaultInternalRegex, email)
	return !internal, err
}

// The refusals of a sign-up or of a sign-in.
var (
	ErrSignupClosed = errors.New("the sign-up is closed")
	ErrEmailRefused = errors.New("this e-mail address isn't allowed: ask an administrator")
	ErrSettings     = errors.New("the settings of the sign-in can't be read")
	ErrNoPassword   = errors.New("the sign-in with a password is turned off")
)

// NewAccount creates the account of someone who isn't invited by an administrator, under the
// rules of the instance.
func (a *App) NewAccount(ctx context.Context, s *SignInSettings, n NewUser) (*User, error) {
	allowed, err := s.EmailAllowed(n.Email)
	if err != nil {
		return nil, errors.Join(ErrSettings, err)
	}
	if !allowed {
		return nil, ErrEmailRefused
	}
	if n.External, err = s.External(n.Email); err != nil {
		return nil, errors.Join(ErrSettings, err)
	}
	n.ExternalReporter = n.External && s.SignupRole == RoleExternalReporter
	n.CanCreateGroup, n.ProjectsLimit = true, defaultProjectsLimit
	return a.CreateUser(ctx, n)
}

// How a visitor proves their address: not at all, within three days, or before the first sign-in.
const (
	ConfirmOff, ConfirmSoft, ConfirmHard = 0, 1, 2

	confirmGrace = 3 * 24 * time.Hour
)

// MailReady reports an instance which can send e-mails.
func (a *App) MailReady(ctx context.Context) (bool, error) {
	return One[bool](ctx, a.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_mail_providers)`)
}

// Unconfirmed reports an account which must first prove its address.
func (a *App) Unconfirmed(ctx context.Context, u *User) (bool, error) {
	if u.ConfirmedAt != nil {
		return false, nil
	}
	s, err := a.SignInSettings(ctx)
	if err != nil {
		return true, err
	}
	return u.ExternalReporter || s.EmailConfirmationSetting != ConfirmSoft || u.CreatedAt == nil || time.Since(*u.CreatedAt) > confirmGrace, nil
}

// SignUp creates the account of a visitor. Until they open the link sent to it, nothing proves
// the address: a sign-in provider is never linked to it.
func (a *App) SignUp(ctx context.Context, n NewUser) (*User, error) {
	s, err := a.SignInSettings(ctx)
	if err != nil {
		return nil, errors.Join(ErrSettings, err)
	}
	mail, err := a.MailReady(ctx)
	if err != nil {
		return nil, errors.Join(ErrSettings, err)
	}
	if !s.SignupOpen(mail) {
		return nil, ErrSignupClosed
	}
	if s.RequireAdminApprovalAfterUserSignup {
		n.State = "blocked_pending_approval"
	}
	n.Confirmed = !mail || s.EmailConfirmationSetting == ConfirmOff
	u, err := a.NewAccount(ctx, s, n)
	if err != nil {
		return nil, err
	}
	_, err = a.Pool.Exec(ctx, `INSERT INTO gitness_unverified_emails (user_id) VALUES ($1)`, u.ID)
	return u, err
}

// PasswordAllowed tells whether an account may use its password, in the interface or for git.
func (a *App) PasswordAllowed(ctx context.Context, userID int64, git bool) (bool, error) {
	s, err := a.SignInSettings(ctx)
	if err != nil {
		return false, err
	}
	if git && !s.PasswordAuthenticationEnabledForGit || !git && !s.PasswordAuthenticationEnabledForWeb {
		return false, nil
	}
	if !s.DisablePasswordAuthenticationForUsersWithSsoIdentities {
		return true, nil
	}
	return One[bool](ctx, a.Pool, `SELECT NOT EXISTS (SELECT 1 FROM identities WHERE user_id = $1)`, userID)
}

// MFASetup is the obligation of a user to add a second factor.
type MFASetup struct {
	Reason   string // global, admin or group, as in GitLab
	Groups   []string
	Deadline time.Time
	// Enforced means that the time is over: nothing else is possible.
	Enforced bool
}

// MFASetupOf reports who must add a second factor, nil for the others. The delay starts the
// first time it's asked, as in GitLab. The groups are read again each time: GitLab's column
// require_two_factor_authentication_from_group is a copy which only GitLab keeps up to date.
func (a *App) MFASetupOf(ctx context.Context, u *User) (*MFASetup, error) {
	if u == nil || u.OtpRequired || u.IsBot() {
		return nil, nil
	}
	type row struct {
		Everyone, Admins bool
		Grace            int
		Groups           []string
		Started          *time.Time
	}
	r, err := Row[row](ctx, a.Pool, `SELECT coalesce(s.everyone, false) AS everyone, coalesce(s.admins, false) AS admins,
			least(coalesce(s.grace, 48), g.grace) AS grace, coalesce(g.names, '{}') AS groups, u.otp_grace_period_started_at AS started
		FROM users u LEFT JOIN (SELECT require_two_factor_authentication AS everyone, require_admin_two_factor_authentication AS admins, two_factor_grace_period AS grace
			FROM application_settings ORDER BY id DESC LIMIT 1) s ON true
		CROSS JOIN LATERAL (SELECT array_agg(n.name::text ORDER BY n.name) AS names, min(n.two_factor_grace_period) AS grace FROM namespaces n
			WHERE n.type = 'Group' AND n.require_two_factor_authentication AND EXISTS (SELECT 1 FROM members m JOIN namespaces own ON own.id = m.source_id AND own.type = 'Group'
				WHERE m.type = 'GroupMember' AND m.user_id = u.id AND m.requested_at IS NULL AND m.access_level >= 10 AND (m.expires_at IS NULL OR m.expires_at > current_date)
					AND (n.id = ANY (own.traversal_ids) OR own.id = ANY (n.traversal_ids)))) g
		WHERE u.id = $1`, u.ID)
	if err != nil || r == nil {
		return nil, err
	}
	m := &MFASetup{Groups: r.Groups}
	switch {
	case r.Everyone:
		m.Reason = "global"
	case r.Admins && u.Admin:
		m.Reason = "admin"
	case len(r.Groups) > 0:
		m.Reason = "group"
	default:
		return nil, nil
	}
	if r.Started == nil {
		started, err := One[time.Time](ctx, a.Pool, `UPDATE users SET otp_grace_period_started_at = coalesce(otp_grace_period_started_at, now() AT TIME ZONE 'UTC') WHERE id = $1 RETURNING otp_grace_period_started_at`, u.ID)
		if err != nil {
			return nil, err
		}
		r.Started = &started
	}
	m.Deadline = r.Started.Add(time.Duration(r.Grace) * time.Hour)
	m.Enforced = !time.Now().Before(m.Deadline)
	return m, nil
}

// setupMayCall are the paths left to a session which has to add a second factor.
func setupMayCall(path string) bool {
	return path == "/" || path == "/v1/session" || path == "/v1/config" || path == "/v1/confirmation" || path == "/v1/health" || path == "/v1/saml/idp/continue" || path == "/v1/manifest" || path == "/openapi.json" ||
		path == "/v1/mfa" || strings.HasPrefix(path, "/v1/mfa/") || strings.HasPrefix(path, "/v1/oidc/") || strings.HasPrefix(path, "/-/")
}
