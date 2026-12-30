package core

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The names of the tokens made by gitness itself: AgentTokenPrefix starts the one of an answer
// of the assistant, CodeTokenPrefix the one given to a code harness, which clones and pushes too.
// FixerTokenPrefix is the latter, when it corrects a failed pipeline.
// PromptToken is the one written in the prompt for the other chats.
// WebIDETokenPrefix and WebCLITokenPrefix start the ones of the terminals of the interface: the user types there, not an assistant.
const (
	AgentTokenPrefix = "ai-agent-"
	CodeTokenPrefix  = AgentTokenPrefix + "code-"
	FixerTokenPrefix = CodeTokenPrefix + "ci-"
	PromptToken      = "gitness-mcp-prompt" // #nosec G101 -- the name of a token
	mcpPath          = "/v1/ai/mcp"

	WebIDETokenPrefix = "web-ide-"
	WebCLITokenPrefix = "web-cli-"
	TerminalTokenTTL  = 2 * time.Hour
)

// ReservedToken reports a name the users can't give to their own tokens.
func ReservedToken(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return AssistantToken(n) || strings.HasPrefix(n, WebIDETokenPrefix) || strings.HasPrefix(n, WebCLITokenPrefix)
}

// AssistantToken reports the name of a token which an assistant uses.
func AssistantToken(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(name, AgentTokenPrefix) || name == PromptToken
}

func tokenMayCall(t *Token, escapedPath string) bool {
	switch {
	case t.Name == PromptToken:
		return escapedPath == mcpPath
	case strings.HasPrefix(t.Name, CodeTokenPrefix) && escapedPath == "/api/v4/personal_access_tokens/self":
		return true // the agent ends it when its work is done
	case strings.HasPrefix(t.Name, AgentTokenPrefix):
		return AgentMayCall(escapedPath)
	}
	return true
}

var (
	// What a language model never reaches: itself, the sessions and the second factors...
	agentHidden = []string{"ai", "mfa", "session", "sessions", "signup", "oidc", "mail", "confirmation", "oauth", "saml"}
	// ... and the credentials: reading or making one would hand it to the provider. The address of a webhook is often one.
	agentSecrets = []string{"mfa", "password", "email", "keys", "gpg_keys", "personal_access_tokens", "impersonation_tokens", "access_tokens",
		"deploy_tokens", "deploy_keys", "application", "triggers", "variables", "secure_files", "applications", "feed_token", "hooks", "integrations", "remotes", "vault", "infrastructure", "authorized_applications",
		// Their address gets the value of a variable.
		"bump-rules", "bump-rules-export", "bump-rules-import", "bump-rules-branches",
		"mirror-rules", "mirror-rules-export", "mirror-rules-import"}
	agentReset = regexp.MustCompile(`^reset_.*token$`)
)

// AgentMayCall reports a path the assistant may use, whatever its permissions. Each segment is
// decoded on its own, as the router does: an encoded slash belongs to a name.
func AgentMayCall(escapedPath string) bool {
	parts := strings.Split(strings.Trim(escapedPath, "/"), "/")
	for i, p := range parts {
		v, err := url.PathUnescape(p)
		if err != nil || v == "" || v == "." || v == ".." {
			return false
		}
		parts[i] = strings.ToLower(v)
	}
	switch {
	case len(parts) > 1 && parts[0] == "v1":
		if slices.Contains(agentHidden, parts[1]) {
			return false
		}
		parts = parts[1:]
		if len(parts) > 2 && parts[2] == "artifacts" {
			return false // the registry and the bucket of the packages, with their keys
		}
	case len(parts) > 2 && parts[0] == "api" && parts[1] == "v4":
		parts = parts[2:]
	default:
		return false
	}
	if len(parts) > 2 && parts[0] == "projects" && parts[2] == "repository" {
		return true // the names of the files and of the branches are free
	}
	for i, p := range parts {
		named := i == 1 && (parts[0] == "projects" || parts[0] == "groups" || parts[0] == "users" || parts[0] == "namespaces") && len(parts) > 1
		if !named && (slices.Contains(agentSecrets, p) || agentReset.MatchString(p)) {
			return false
		}
	}
	return !(len(parts) == 2 && parts[0] == "user" && parts[1] == "runners") // answers the runner's token
}

// TemporaryToken creates a token which ends after ttl, to the second.
func (a *App) TemporaryToken(ctx context.Context, userID int64, name, about string, scopes []string, ttl time.Duration) (*Token, string, error) {
	end := time.Now().Add(ttl)
	day := end.UTC().AddDate(0, 0, 1) // the column is a day, the first one without access
	t, value, err := a.CreateToken(ctx, userID, name, about, scopes, &day, nil)
	if err != nil {
		return nil, "", err
	}
	if _, err := a.Pool.Exec(ctx, `INSERT INTO gitness_token_expirations (token_id, expires_at) VALUES ($1, $2)`, t.ID, end); err != nil {
		return nil, "", err
	}
	return t, value, nil
}

// AgentScopes are the scopes of the assistant's token: never more than the caller's.
func AgentScopes(x *Auth) []string {
	switch {
	case x.Job != nil:
		return nil
	case x.Can("api"):
		return []string{"api"}
	case x.Can("read_api"):
		return []string{"read_api"}
	}
	return nil
}

// WithAgentToken gives f a temporary token of the user, revoked when f is done, even after a
// panic. Without one f gets "": the credential of the caller never replaces it.
func (a *App) WithAgentToken(ctx context.Context, x *Auth, f func(token string)) {
	t, value := a.agentToken(ctx, x, AgentTokenPrefix, "", AgentScopes(x), a.Cfg.AITokenTTL)
	if t != nil {
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := a.Pool.Exec(ctx, `UPDATE personal_access_tokens SET revoked = true, updated_at = now() WHERE id = $1`, t.ID); err != nil {
				slog.Warn("the assistant's token isn't revoked, it will expire", "error", err)
			}
		}()
	}
	f(value)
}

// CodeToken is a temporary token for a code harness, whose work may go on after its answer: the
// agent revokes it at the end, else it expires. about is its description, issue the one it works on.
func (a *App) CodeToken(ctx context.Context, x *Auth, prefix, about string, issue *int64) string {
	scopes := AgentScopes(x)
	if slices.Contains(scopes, "read_api") && x.Can("read_repository") {
		scopes = append(scopes, "read_repository") // to clone
	}
	t, value := a.agentToken(ctx, x, prefix, about, scopes, a.Cfg.AICodeTokenTTL)
	if t != nil && issue != nil {
		_, err := a.Pool.Exec(ctx, `INSERT INTO gitness_ai_issue_tokens (token_id, issue_id) VALUES ($1, $2)`, t.ID, *issue)
		a.Warn("issue of the assistant's token", err)
	}
	return value
}

func (a *App) agentToken(ctx context.Context, x *Auth, prefix, about string, scopes []string, ttl time.Duration) (*Token, string) {
	if len(scopes) == 0 || x.User == nil {
		return nil, ""
	}
	if _, err := a.Pool.Exec(ctx, `DELETE FROM personal_access_tokens p USING gitness_token_expirations e
		WHERE e.token_id = p.id AND p.user_id = $1 AND p.name LIKE $2 AND e.expires_at < now()`, x.User.ID, AgentTokenPrefix+"%"); err != nil {
		slog.Warn("the assistant's old tokens aren't deleted", "error", err)
	}
	t, value, err := a.TemporaryToken(ctx, x.User.ID, prefix+agentSuffix(), about, scopes, ttl)
	if err != nil {
		slog.Error("no token for the assistant", "error", err)
		return nil, ""
	}
	return t, value
}

func agentSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567" // 32 letters: no bias
	raw := make([]byte, 6)
	_, _ = rand.Read(raw)
	for i, b := range raw {
		raw[i] = alphabet[b%32]
	}
	return string(raw)
}

// TerminalToken is the token of a terminal of the interface, which revokes it when it closes.
func (a *App) TerminalToken(ctx context.Context, userID int64, prefix string) (*Token, string, error) {
	return a.TemporaryToken(ctx, userID, prefix+agentSuffix(), "", []string{"api"}, TerminalTokenTTL)
}

// RenewPromptToken replaces the token of the prompt for the other chats.
func (a *App) RenewPromptToken(ctx context.Context, userID int64, ttl time.Duration) (t *Token, value string, err error) {
	if t, value, err = a.TemporaryToken(ctx, userID, PromptToken, "", []string{"api"}, ttl); err != nil {
		return nil, "", err
	}
	// Only the older ones: when two instances renew it at once, the last one stays.
	_, err = a.Pool.Exec(ctx, `UPDATE personal_access_tokens SET revoked = true, updated_at = now() WHERE user_id = $1 AND name = $2 AND id < $3 AND NOT coalesce(revoked, false)`, userID, PromptToken, t.ID)
	return t, value, err
}

// PurgeTemporary deletes what has ended: sign-ins, counters of wrong codes, changes nobody
// agreed with, and the tokens made by gitness.
func (a *App) PurgeTemporary(ctx context.Context) error {
	var errs []error
	for _, sql := range []string{
		`DELETE FROM gitness_oidc_flows WHERE expires_at < now()`,
		`DELETE FROM gitness_mfa_failures WHERE since < now() - interval '15 minutes'`,
		`DELETE FROM gitness_ai_confirmations WHERE expires_at < now()`,
		`DELETE FROM gitness_mail_tokens WHERE expires_at < now()`,
		// As long as GitLab keeps them.
		`DELETE FROM oauth_access_grants WHERE created_at < now() AT TIME ZONE 'UTC' - interval '1 month'`,
		`DELETE FROM oauth_access_tokens WHERE revoked_at < now() AT TIME ZONE 'UTC' - interval '1 month'`,
		`DELETE FROM personal_access_tokens p USING gitness_token_expirations e WHERE e.token_id = p.id AND e.expires_at < now()`,
	} {
		if _, err := a.Pool.Exec(ctx, sql); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
