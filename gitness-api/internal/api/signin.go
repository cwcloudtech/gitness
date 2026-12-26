package api

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

var errPasswordOff = &httpx.Error{Status: 403, Body: M{"message": core.ErrNoPassword.Error(), "code": "password_disabled"}}

// passwordAllowed refuses the passwords when they are off, for everyone or for this account.
func (s *API) passwordAllowed(c *C, userID int64) error {
	allowed, err := s.PasswordAllowed(c.R.Context(), userID, false)
	if err == nil && !allowed {
		return errPasswordOff
	}
	return err
}

func signupError(err error) error {
	switch {
	case errors.Is(err, core.ErrSettings):
		return err // the visitor only gets a 500
	case errors.Is(err, core.ErrSignupClosed):
		return httpx.Forbidden(err.Error())
	case errors.Is(err, core.ErrEmailRefused):
		return &httpx.Error{Status: 422, Body: M{"message": err.Error(), "code": "email_not_allowed"}}
	}
	return inputOr(err)
}

// setupView tells the interface that a second factor is needed, and until when it can wait.
func setupView(m *core.MFASetup) any {
	if m == nil {
		return nil
	}
	return M{"code": "mfa_setup_required", "enforced": m.Enforced, "reason": m.Reason, "groups": m.Groups, "deadline": httpx.Time(&m.Deadline)}
}

// oidcProviders are the ones which aren't turned off in GitLab's settings.
func (s *API) oidcProviders(set *core.SignInSettings) []config.OIDCProvider {
	return slices.DeleteFunc(slices.Clone(s.Cfg.OIDC), func(p config.OIDCProvider) bool { return slices.Contains(set.DisabledOauthSignInSources, p.Identity) })
}

// The settings of the sign-in, by the type of their column.
var (
	settingBooleans = []string{"signup_enabled", "require_admin_approval_after_user_signup", "password_authentication_enabled_for_web", "password_authentication_enabled_for_git",
		"require_two_factor_authentication", "require_admin_two_factor_authentication", "domain_denylist_enabled", "email_restrictions_enabled", "user_default_external"}
	settingLists    = []string{"disabled_oauth_sign_in_sources", "domain_allowlist", "domain_denylist"}
	settingPatterns = []string{"email_restrictions", "user_default_internal_regex"}
)

// confirmations are GitLab's names of core.ConfirmOff and the next ones.
var confirmations = []string{"off", "soft", "hard"}

const settingSSO = "disable_password_authentication_for_users_with_sso_identities"

func (s *API) settingsView(set *core.SignInSettings) M {
	list := func(l []string) []string { return append([]string{}, l...) }
	return M{"signup_enabled": set.SignupEnabled, "signup_set_by_environment": s.Cfg.Signup != nil, "signup_role": set.SignupRole, "require_admin_approval_after_user_signup": set.RequireAdminApprovalAfterUserSignup, "password_authentication_enabled_for_web": set.PasswordAuthenticationEnabledForWeb,
		"password_authentication_enabled_for_git": set.PasswordAuthenticationEnabledForGit, settingSSO: set.DisablePasswordAuthenticationForUsersWithSsoIdentities,
		"email_confirmation_setting": confirmations[set.EmailConfirmationSetting], "require_two_factor_authentication": set.RequireTwoFactorAuthentication, "require_admin_two_factor_authentication": set.RequireAdminTwoFactorAuthentication, "two_factor_grace_period": set.TwoFactorGracePeriod,
		"disabled_oauth_sign_in_sources": list(set.DisabledOauthSignInSources), "domain_allowlist": list(set.DomainAllowlist), "domain_denylist": list(set.DomainDenylist), "domain_denylist_enabled": set.DomainDenylistEnabled,
		"email_restrictions_enabled": set.EmailRestrictionsEnabled, "email_restrictions": set.EmailRestrictions, "user_default_external": set.UserDefaultExternal, "user_default_internal_regex": set.UserDefaultInternalRegex}
}

// SignInRoutes adds the settings of the sign-in, with the names of GitLab's API.
func (s *API) SignInRoutes() {
	const tag = "Settings"
	s.Add("GET", "/application/settings", tag, "The rules of the sign-in and of the sign-up (administrators)", "", "ApplicationSettings", s.admin(func(c *C, _ *core.User) error {
		set, err := s.SignInSettings(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(s.settingsView(set))
	}))
	doc := "signup_role default|external_reporter What a new account may do: external_reporter only opens issues on the public projects, and comes before user_default_external\nemail_confirmation_setting off|soft|hard The address of a new account: never confirmed, within three days, or before the first sign-in\ntwo_factor_grace_period integer Hours left to add a second factor once it's required\n" + settingSSO + " boolean No password for the accounts linked to a sign-in provider"
	for _, k := range settingBooleans {
		doc += "\n" + k + " boolean " + strings.ReplaceAll(k, "_", " ")
	}
	for _, k := range settingLists {
		doc += "\n" + k + " string[] " + strings.ReplaceAll(k, "_", " ")
	}
	for _, k := range settingPatterns {
		doc += "\n" + k + " string Regular expression: " + strings.ReplaceAll(k, "_", " ")
	}
	s.Add("PUT", "/application/settings", tag, "Change the rules of the sign-in and of the sign-up (administrators)", doc, "ApplicationSettings", s.admin(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		set, err := s.SignInSettings(ctx)
		if err != nil {
			return err
		}
		columns, args := []string{}, []any{}
		add := func(k string, v any) { columns, args = append(columns, k), append(args, v) }
		for _, k := range settingBooleans {
			if c.P.Has(k) {
				add(k, c.P.Bool(k, false))
			}
		}
		if c.P.Has("email_confirmation_setting") {
			n := slices.Index(confirmations, c.P.Str("email_confirmation_setting"))
			if n < 0 {
				return httpx.Invalid("email_confirmation_setting must be off, soft or hard")
			}
			reporters := set.SignupRole == core.RoleExternalReporter
			if v := c.P.Str("signup_role"); v != "" {
				reporters = v == core.RoleExternalReporter
			}
			if reporters && n != core.ConfirmHard {
				return httpx.Invalid("email_confirmation_setting must be hard: the external reporters always confirm their address")
			}
			add("email_confirmation_setting", n)
		}
		role := c.P.Str("signup_role")
		if role != "" && role != core.RoleDefault && role != core.RoleExternalReporter {
			return httpx.Invalid("signup_role must be default or external_reporter")
		}
		if c.P.Has("two_factor_grace_period") {
			hours := c.P.Int("two_factor_grace_period", -1)
			if hours < 0 || hours > 24*365 {
				return httpx.Invalid("two_factor_grace_period must be a number of hours")
			}
			add("two_factor_grace_period", hours)
		}
		for _, k := range settingLists {
			if c.P.Has(k) {
				raw, err := yaml.Marshal(append([]string{}, c.P.List(k)...))
				if err != nil {
					return err
				}
				add(k, "---\n"+string(raw)) // as Rails writes it
			}
		}
		for _, k := range settingPatterns {
			if c.P.Has(k) {
				if _, err := regexp.Compile(c.P.Str(k)); err != nil {
					return httpx.Invalid(k + " isn't a regular expression")
				}
				add(k, c.P.Str(k))
			}
		}
		if c.P.Has("disabled_oauth_sign_in_sources") {
			set.DisabledOauthSignInSources = c.P.List("disabled_oauth_sign_in_sources")
		}
		if !c.P.Bool("password_authentication_enabled_for_web", set.PasswordAuthenticationEnabledForWeb) && len(s.oidcProviders(set)) == 0 && !s.samlOpen(set) {
			return httpx.Invalid("without a sign-in provider, nobody could sign in any more")
		}
		err = s.Tx(ctx, func(tx pgx.Tx) error {
			// GitLab writes this row when it starts: the sign-up stays closed on a new database.
			if _, err := tx.Exec(ctx, `LOCK TABLE application_settings IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO application_settings (signup_enabled, password_authentication_enabled_for_web, created_at, updated_at)
				SELECT false, true, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC' WHERE NOT EXISTS (SELECT 1 FROM application_settings)`); err != nil {
				return err
			}
			id, err := core.One[int64](ctx, tx, `SELECT max(id) FROM application_settings`)
			if err != nil {
				return err
			}
			up := setter{table: "application_settings", key: "id", id: id}
			for i, k := range columns {
				up.add(k, args[i])
			}
			up.add("updated_at", core.Now())
			if err := up.run(ctx, tx); err != nil {
				return err
			}
			if role != "" {
				if _, err := tx.Exec(ctx, `INSERT INTO gitness_sign_up (role) VALUES (nullif($1, $2)) ON CONFLICT (id) DO UPDATE SET role = excluded.role, updated_at = now()`, role, core.RoleDefault); err != nil {
					return err
				}
			}
			if c.P.Has(settingSSO) {
				_, err = tx.Exec(ctx, `UPDATE application_settings SET sign_in_restrictions = sign_in_restrictions || jsonb_build_object($2::text, $3::boolean) WHERE id = $1`, id, settingSSO, c.P.Bool(settingSSO, false))
			}
			return err
		})
		if err != nil {
			return err
		}
		if set, err = s.SignInSettings(ctx); err != nil {
			return err
		}
		s.Notify("[SECURITY] :gear: sign-in settings changed, user = " + u.Username)
		return c.OK(s.settingsView(set))
	}))
}
