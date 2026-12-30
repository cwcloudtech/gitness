package core

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/httpx"
)

// SessionCookie is the cookie of the interface.
const SessionCookie = "gitness_session"

// CSRFHeader is asked for the changes made with the cookie: another site can't send it.
const CSRFHeader = "X-Gitness-Csrf"

// JobAuth is a CI/CD job which calls back with its token.
type JobAuth struct {
	ID, ProjectID, PipelineID, PartitionID int64
	UserID                                 *int64
	Ref                                    string
	Tag                                    bool
}

// DeployToken is a deploy token.
type DeployToken struct {
	ID                 int64
	Name, Username     string
	ReadRepository     bool
	ProjectID, GroupID *int64

	ReadRegistry, WriteRegistry, ReadPackageRegistry, WritePackageRegistry bool
}

// Reaches tells whether a project is the one of the token, or in its group.
func (d *DeployToken) Reaches(p *Project) bool {
	return d.ProjectID != nil && *d.ProjectID == p.ID || d.GroupID != nil && slices.Contains(p.TraversalIDs, *d.GroupID)
}

// Auth is who makes a request.
type Auth struct {
	User    *User
	Token   *Token
	Scopes  []string
	Job     *JobAuth
	Deploy  *DeployToken
	Session *Session
	// Admin is the administrator who acts as User (sudo).
	Admin *User
	// Setup is the second factor this web session still has to add.
	Setup *MFASetup
}

// ScopeBackup only gives the backups, to the token of an administrator.
const ScopeBackup = "admin_backup"

// Can reports a scope: the sessions and the passwords have all of them.
func (x *Auth) Can(scopes ...string) bool {
	if x == nil || x.Token == nil {
		return true
	}
	for _, s := range scopes {
		if slices.Contains(x.Scopes, s) {
			return true
		}
	}
	return false
}

// AuthOf is the authentication of a request, never nil.
func AuthOf(c *httpx.C) *Auth {
	if x, ok := c.Auth.(*Auth); ok && x != nil {
		return x
	}
	return &Auth{}
}

// Authenticate reads the credentials of an API request. A wrong one is refused, none
// gives an anonymous visitor.
func (a *App) Authenticate(c *httpx.C) error {
	ctx, r := c.R.Context(), c.R
	x := &Auth{}
	c.Auth = x
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	first := func(list ...string) string {
		for _, v := range list {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
		return ""
	}
	if runnerRoute.MatchString(r.URL.Path) && (r.Method != http.MethodGet || r.Header.Get("Job-Token") != "" || strings.HasSuffix(r.URL.Path, "/discovery")) {
		return nil // the runners' routes check the token of the job themselves, and refuse it their own way
	}
	if ownSignIn(r.URL.Path) {
		return nil
	}
	job := first(r.Header.Get("Job-Token"), c.P.Str("job_token"))
	token := first(r.Header.Get("Private-Token"), c.P.Str("private_token"), r.Header.Get("X-Api-Key"), bearer, c.P.Str("access_token"))
	if job == "" && strings.HasPrefix(token, "glcbt-") {
		job = token
	}
	switch {
	case job != "":
		j, err := a.JobByToken(ctx, job)
		if err != nil {
			return err
		}
		if j == nil {
			return httpx.Unauthorized()
		}
		x.Job = j
		if j.UserID != nil {
			if x.User, err = a.UserByID(ctx, *j.UserID); err != nil {
				return err
			}
		}
	case token != "":
		t, err := a.TokenByValue(ctx, token)
		if err != nil {
			return err
		}
		if t == nil {
			// The runner's and the trigger's tokens are checked by their own endpoints.
			if bearer != "" && token == bearer && !strings.HasPrefix(token, "glpat-") {
				return nil
			}
			return httpx.Unauthorized()
		}
		if !tokenMayCall(t, r.URL.EscapedPath()) {
			return httpx.Forbidden("this token can't be used here")
		}
		x.Token, x.Scopes = t, t.ScopeList()
		if x.User, err = a.UserByID(ctx, t.UserID); err != nil {
			return err
		}
		if !x.scopeAllows(r) {
			return &httpx.Error{Status: 403, Body: httpx.M{"error": "insufficient_scope", "error_description": "The request requires higher privileges than provided by the access token.", "scope": "api"}}
		}
	default:
		cookie, err := r.Cookie(SessionCookie)
		if err != nil {
			return nil
		}
		s, err := a.SessionByToken(ctx, cookie.Value)
		if err != nil || s == nil || s.MfaPending {
			return err
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(CSRFHeader) == "" {
			return httpx.Forbidden("the " + CSRFHeader + " header is missing")
		}
		x.Session = s
		if x.User, err = a.UserByID(ctx, s.UserID); err != nil {
			return err
		}
	}
	if x.User != nil && !x.User.Active() {
		return httpx.Forbidden("Your account has been blocked.")
	}
	if x.Session != nil {
		var err error
		if x.Setup, err = a.MFASetupOf(ctx, x.User); err != nil {
			return err
		}
		if x.Setup != nil && x.Setup.Enforced && !setupMayCall(r.URL.Path) {
			return &httpx.Error{Status: 403, Body: httpx.M{"message": "add a second factor to your account first", "code": "mfa_setup_required"}}
		}
	}
	if sudo := first(r.Header.Get("Sudo"), c.P.Str("sudo")); sudo != "" && x.User != nil {
		if !x.User.Admin || !x.Can("sudo") {
			return httpx.Forbidden("Must be admin to use sudo")
		}
		target, err := a.UserByUsername(ctx, sudo)
		if id, ok := numeric(sudo); ok && err == nil {
			target, err = a.UserByID(ctx, id)
		}
		if err != nil {
			return err
		}
		if target == nil {
			return httpx.NotFound("User with ID or username '" + sudo + "'")
		}
		x.Admin, x.User = x.User, target
	}
	return nil
}

// ownSignIn are the routes which the applications and the sign-in providers call: they check who calls
// themselves. A browser sent there by a site of the same domain has its cookie, without the header.
func ownSignIn(path string) bool {
	return strings.HasPrefix(path, "/oauth/") || strings.HasPrefix(path, "/users/auth/") || path == "/v1/saml/idp/sso"
}

var runnerRoute = regexp.MustCompile(`^/api/v4/(jobs/(\d+(/trace|/artifacts(/authorize)?)?|request)|runners(/verify|/managers|/reset_authentication_token|/router/discovery)?)$`)

func (x *Auth) scopeAllows(r *http.Request) bool {
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	p := r.URL.Path
	switch {
	case x.Can("api"):
		return true
	case strings.HasSuffix(p, "/personal_access_tokens/self") || strings.HasSuffix(p, "/personal_access_tokens/self/rotate"):
		return true
	case strings.HasPrefix(p, "/v1/ai"):
		return x.Can("ai_features", "read_api")
	case read && x.Can("read_api"):
		return true
	case read && x.Can("read_user") && (strings.HasPrefix(p, "/api/v4/user") || strings.HasPrefix(p, "/v1/user")):
		return true
	case read && x.Can("read_repository") && (strings.Contains(p, "/repository/") || strings.Contains(p, "/raw/")):
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/api/v4/projects/") && strings.HasSuffix(p, "/scion/token"):
		return x.Can("read_repository", "write_repository") // the session has the scopes of the token
	case read && x.Can("read_registry", "write_registry") && strings.Contains(p, "/registry/repositories"):
		return true
	case x.Can("create_runner") && p == "/api/v4/user/runners":
		return true
	case x.Can(ScopeBackup) && (p == "/v1/backup" || strings.HasPrefix(p, "/v1/backup/")):
		return true
	}
	return false
}

// JobByToken finds the running job of a token.
func (a *App) JobByToken(ctx context.Context, token string) (*JobAuth, error) {
	return Row[JobAuth](ctx, a.Pool, `SELECT id, project_id, commit_id pipeline_id, partition_id, user_id, coalesce(ref, '') AS ref, coalesce(tag, false) tag
		FROM p_ci_builds WHERE token_encrypted IN ($1, $2) AND status IN ('running', 'canceling') AND partition_id = ANY (SELECT id FROM ci_partitions)`,
		a.Box.EncryptToken(token), a.Box.EncryptTokenLegacy(token))
}

// JobMayRead reports that the token of a job gives access to another project.
func (a *App) JobMayRead(ctx context.Context, j *JobAuth, p *Project) (bool, error) {
	if j.ProjectID == p.ID || p.VisibilityLevel == Public {
		return true, nil
	}
	return One[bool](ctx, a.Pool, `SELECT NOT coalesce((SELECT inbound_job_token_scope_enabled FROM project_ci_cd_settings WHERE project_id = $1), true)
		OR EXISTS (SELECT 1 FROM ci_job_token_project_scope_links WHERE source_project_id = $1 AND target_project_id = $2 AND direction = 1)
		OR EXISTS (SELECT 1 FROM ci_job_token_group_scope_links l JOIN projects q ON q.id = $2 JOIN namespaces n ON n.id = q.namespace_id
			WHERE l.source_project_id = $1 AND l.target_group_id = ANY (n.traversal_ids))`, p.ID, j.ProjectID)
}

// GitLogin reads the credentials of git over HTTP: an access token, a job token, a deploy
// token, or the password of an account without a second factor.
func (a *App) GitLogin(ctx context.Context, user, password string) (*Auth, error) {
	if user == "gitlab-ci-token" || strings.HasPrefix(password, "glcbt-") {
		j, err := a.JobByToken(ctx, password)
		if err != nil || j == nil {
			return nil, err
		}
		x := &Auth{Job: j}
		if j.UserID != nil {
			x.User, err = a.UserByID(ctx, *j.UserID)
		}
		return x, err
	}
	for _, v := range []string{password, user} { // https://<token>@host works too
		if v == "" {
			continue
		}
		t, err := a.TokenByValue(ctx, v)
		if err != nil {
			return nil, err
		}
		if t != nil && (!ReservedToken(t.Name) || strings.HasPrefix(t.Name, CodeTokenPrefix)) {
			u, err := a.UserByID(ctx, t.UserID)
			if err != nil || u == nil || !u.Active() {
				return nil, err
			}
			return &Auth{User: u, Token: t, Scopes: t.ScopeList()}, nil
		}
	}
	d, err := a.DeployTokenByValue(ctx, password)
	if err != nil {
		return nil, err
	}
	if d != nil && d.Username == user {
		return &Auth{Deploy: d}, nil
	}
	u, err := a.CheckLogin(ctx, user, password)
	if err != nil {
		if err == ErrBlocked || err == ErrUnconfirmed || strings.Contains(err.Error(), ErrCredentials.Error()) {
			return nil, nil
		}
		return nil, err
	}
	if mfa, err := a.HasMFA(ctx, u); err != nil || mfa {
		return nil, err // an access token is needed
	}
	if setup, err := a.MFASetupOf(ctx, u); err != nil || setup != nil && setup.Enforced {
		return nil, err
	}
	if allowed, err := a.PasswordAllowed(ctx, u.ID, true); err != nil || !allowed {
		return nil, err
	}
	return &Auth{User: u}, nil
}

// DeployTokenByValue finds a deploy token which is still valid.
func (a *App) DeployTokenByValue(ctx context.Context, value string) (*DeployToken, error) {
	return Row[DeployToken](ctx, a.Pool, `SELECT id, name, coalesce(username, 'gitlab+deploy-token-' || id) username, read_repository, project_id, group_id, read_registry, write_registry, read_package_registry, write_package_registry
		FROM deploy_tokens WHERE token_encrypted IN ($1, $2) AND NOT coalesce(revoked, false) AND expires_at > now()`, a.Box.EncryptToken(value), a.Box.EncryptTokenLegacy(value))
}

// HasMFA reports an account protected by a second factor, set in gitness or in GitLab.
func (a *App) HasMFA(_ context.Context, u *User) (bool, error) { return u.OtpRequired, nil }

// CleanSessions deletes the expired sessions.
func (a *App) CleanSessions(ctx context.Context) error {
	_, err := a.Pool.Exec(ctx, `DELETE FROM gitness_sessions WHERE expires_at < $1`, time.Now())
	return err
}
