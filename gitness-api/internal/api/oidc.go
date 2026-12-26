package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/oidc"
	"gitness-api/internal/saml"
)

const oidcCookie = "gitness_oidc"

// The refusals given back to the sign-in page, in its error parameter.
var (
	errOIDCUnknown     = errors.New("oidc_no_account")
	errOIDCUnconfirmed = errors.New("oidc_unconfirmed_account")
	errOIDCOther       = errors.New("oidc_other_identity")
	errOIDCBlocked     = errors.New("oidc_blocked")
	errOIDCDisabled    = errors.New("oidc_disabled")
	errOIDCEmail       = errors.New("oidc_email_not_allowed")
	errNotLinked       = errors.New("saml_not_linked")
)

func (s *API) oidcProvider(c *C) (config.OIDCProvider, error) {
	for _, p := range s.Cfg.OIDC {
		if p.ID != c.Param("provider") {
			continue
		}
		set, err := s.SignInSettings(c.R.Context())
		if err == nil && slices.Contains(set.DisabledOauthSignInSources, p.Identity) {
			err = errOIDCDisabled
		}
		return p, err
	}
	return config.OIDCProvider{}, errNoProvider
}

var errNoProvider = errors.New("oidc_unknown_provider")

func (s *API) oidcCallback(p config.OIDCProvider) string {
	return s.Cfg.ExternalURL + "/v1/oidc/" + p.ID + "/callback"
}

func (s *API) setFlow(c *C, value string, age int) {
	// #nosec G124 -- Secure follows the public address: http is possible on a local network.
	http.SetCookie(c.W, &http.Cookie{Name: oidcCookie, Value: value, Path: "/v1/oidc", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(s.Cfg.ExternalURL, "https://"), MaxAge: age})
}

// localPath keeps the redirections on this site.
func localPath(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t") {
		return "/"
	}
	return p
}

func (s *API) redirect(c *C, path string, q url.Values) error {
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	c.W.Header().Set("Cache-Control", "no-store")
	http.Redirect(c.W, c.R, s.Cfg.ExternalURL+path, http.StatusFound) // #nosec G710 -- a path of this site: see localPath
	return nil
}

// OIDCRoutes adds the sign-in with Google, GitHub and Keycloak.
func (s *API) OIDCRoutes() {
	s.Add("GET", "/v1/oidc/:provider/login", "Session", "Go to the page of a sign-in provider (a browser follows it)", "back string Page to open afterwards", "Redirect", func(c *C) error {
		p, err := s.oidcProvider(c)
		if errors.Is(err, errNoProvider) || errors.Is(err, errOIDCDisabled) {
			return s.redirect(c, "/login", url.Values{"error": {err.Error()}})
		}
		if err != nil {
			return err
		}
		f := oidc.NewFlow(p.ID, localPath(c.P.Str("back")))
		address, err := oidc.LoginURL(c.R.Context(), p, f, s.oidcCallback(p))
		if err != nil {
			slog.Error("sign-in provider unreachable", "cid", c.CID, "provider", p.ID, "error", err)
			return s.redirect(c, "/login", url.Values{"error": {"oidc_failed"}, "cid": {c.CID}})
		}
		token, err := s.keepFlow(c.R.Context(), f, f.Expires)
		if err != nil {
			return err
		}
		s.setFlow(c, token, int(oidc.FlowTTL.Seconds()))
		c.W.Header().Set("Cache-Control", "no-store")
		http.Redirect(c.W, c.R, address, http.StatusFound)
		return nil
	})
	s.Add("GET", "/v1/oidc/:provider/callback", "Session", "End of a sign-in, called by the provider", "code string Code\nstate string State\nerror string Refusal of the provider", "Redirect", func(c *C) error {
		u, back, err := s.oidcSignIn(c)
		s.setFlow(c, "", -1)
		if err != nil {
			return s.providerRefusal(c, c.Param("provider"), err)
		}
		return s.providerSession(c, u, c.Param("provider"), back)
	})
}

// providerRefusal goes back to the sign-in page, which tells why. What it doesn't know is only in the logs.
func (s *API) providerRefusal(c *C, via string, err error) error {
	code := "oidc_failed"
	switch {
	case errors.Is(err, oidc.ErrEmail):
		code = "oidc_unverified_email"
	case errors.Is(err, oidc.ErrGroup), errors.Is(err, saml.ErrGroup):
		code = "oidc_wrong_group"
	default:
		for _, known := range []error{errNoProvider, errOIDCUnknown, errOIDCUnconfirmed, errOIDCOther, errOIDCBlocked, errOIDCDisabled, errOIDCEmail, errNotLinked} {
			if errors.Is(err, known) {
				code = known.Error()
			}
		}
	}
	tr := core.TrailOf(c.R.Context())
	tr.Action, tr.Via, tr.Status, tr.Details = actionProvider, via, 401, M{"error": code}
	slog.Warn("sign-in with a provider refused", "cid", c.CID, "provider", via, "error", err)
	s.Notify(fmt.Sprintf("[SECURITY] :no_entry: sign-in with a provider refused (%s), ip = %s, cid = %s", code, c.ClientIP(), c.CID))
	return s.redirect(c, "/login", url.Values{"error": {code}, "cid": {c.CID}})
}

// providerSession opens the session of someone a provider signed in.
func (s *API) providerSession(c *C, u *core.User, via, back string) error {
	mfa, err := s.HasMFA(c.R.Context(), u)
	if err != nil {
		return err
	}
	tr := core.TrailOf(c.R.Context())
	tr.Action, tr.Via = actionProvider, via
	token, err := s.StartSession(c.R.Context(), u, c.ClientIP(), c.R.UserAgent(), mfa)
	if err != nil {
		return err
	}
	if mfa {
		s.setSession(c.W, token, 10*time.Minute)
		return s.redirect(c, "/login", url.Values{"mfa_required": {"true"}, "back": {back}})
	}
	s.setSession(c.W, token, s.Cfg.SessionTTL)
	s.Notify(fmt.Sprintf("[SECURITY] :key: signed in with %s, user = %s, ip = %s", via, u.Username, c.ClientIP()))
	return s.redirect(c, back, nil)
}

// keepFlow stores a sign-in for the instance which gets the callback. The browser only has the
// token of the row.
func (s *API) keepFlow(ctx context.Context, f any, expires time.Time) (string, error) {
	token := crypt.RandomToken("", 32)
	return token, s.keepFlowAs(ctx, token, f, expires)
}

func (s *API) keepFlowAs(ctx context.Context, token string, f any, expires time.Time) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	value, iv := s.Box.SealGCM(string(raw))
	_, err = s.Pool.Exec(ctx, `INSERT INTO gitness_oidc_flows (token_hash, flow, flow_iv, expires_at) VALUES ($1, $2, $3, $4)`, crypt.SHA256Hex(token), value, iv, expires)
	return err
}

var errFlow = errors.New("the sign-in is unknown, already used or too old")

// takeFlow gives a sign-in back, once.
func (s *API) takeFlow(ctx context.Context, token string, f any) error {
	return s.openFlow(ctx, `DELETE FROM gitness_oidc_flows WHERE token_hash = $1 AND expires_at > now() RETURNING flow, flow_iv`, token, f)
}

// seeFlow reads a sign-in and leaves it.
func (s *API) seeFlow(ctx context.Context, token string, f any) error {
	return s.openFlow(ctx, `SELECT flow, flow_iv FROM gitness_oidc_flows WHERE token_hash = $1 AND expires_at > now()`, token, f)
}

func (s *API) openFlow(ctx context.Context, sql, token string, f any) error {
	r, err := core.Row[struct{ Flow, FlowIV string }](ctx, s.Pool, sql, crypt.SHA256Hex(token))
	if err != nil {
		return err
	}
	if r == nil {
		return errFlow
	}
	raw, err := s.Box.OpenGCM(r.Flow, r.FlowIV)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), f)
}

func (s *API) oidcSignIn(c *C) (*core.User, string, error) {
	p, err := s.oidcProvider(c)
	if err != nil {
		return nil, "", err
	}
	cookie, err := c.R.Cookie(oidcCookie)
	if err != nil {
		return nil, "", errors.New("the sign-in was started in another browser, or too long ago")
	}
	var f oidc.Flow
	if err := s.takeFlow(c.R.Context(), cookie.Value, &f); err != nil {
		return nil, "", err
	}
	if f.Provider != p.ID || f.State == "" || subtle.ConstantTimeCompare([]byte(f.State), []byte(c.P.Str("state"))) != 1 {
		return nil, "", errors.New("the state doesn't match")
	}
	if c.P.Str("code") == "" {
		return nil, "", errors.New("the provider refused the sign-in")
	}
	id, err := oidc.Exchange(c.R.Context(), p, f, c.P.Str("code"), s.oidcCallback(p))
	if err != nil {
		return nil, "", err
	}
	u, err := s.providerUser(c.R.Context(), newcomer{provider: p.Identity, via: p.ID, subject: id.Subject, email: id.Email, username: id.Username, name: id.Name, create: s.Cfg.OIDCAutoCreate, link: true})
	if err != nil {
		return nil, "", err
	}
	if !u.Active() || u.IsBot() {
		return nil, "", errOIDCBlocked
	}
	return u, f.Back, nil
}

// newcomer is who a provider signed in, and what may be done for them.
type newcomer struct {
	provider, via                  string // the name in the identities table, and the one of the configuration
	subject, email, username, name string
	create, link                   bool // a new account, and the existing one with the same address
}

// providerUser finds the account of an identity: the one already linked, else the one with the
// same confirmed address, else a new one when it's allowed.
func (s *API) providerUser(ctx context.Context, id newcomer) (*core.User, error) {
	linked, err := core.Row[struct{ UserID int64 }](ctx, s.Pool, `SELECT user_id FROM identities WHERE provider = $1 AND lower(extern_uid) = lower($2) AND extern_uid = $2 ORDER BY id LIMIT 1`, id.provider, id.subject)
	if err != nil {
		return nil, err
	}
	if linked != nil {
		u, err := s.UserByID(ctx, linked.UserID)
		if err == nil && u == nil {
			err = errOIDCUnknown
		}
		return u, err
	}
	if id.email == "" {
		return nil, oidc.ErrEmail
	}
	u, err := core.Row[struct {
		ID        int64
		Confirmed bool
		Other     bool
	}](ctx, s.Pool, `SELECT u.id, u.confirmed_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM gitness_unverified_emails v WHERE v.user_id = u.id) AS confirmed,
			EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = $2) AS other
		FROM users u WHERE lower(u.email) = lower($1) OR u.id = (SELECT user_id FROM emails WHERE lower(email) = lower($1) AND confirmed_at IS NOT NULL LIMIT 1) LIMIT 1`, id.email, id.provider)
	if err != nil {
		return nil, err
	}
	var userID int64
	switch {
	case u != nil && !u.Confirmed: // anybody may have opened it with this address
		return nil, errOIDCUnconfirmed
	case u != nil && u.Other: // the address was given to someone else
		return nil, errOIDCOther
	case u != nil && !id.link:
		return nil, errNotLinked
	case u != nil:
		userID = u.ID
	case !id.create:
		return nil, errOIDCUnknown
	default:
		created, err := s.oidcCreate(ctx, id)
		if err != nil {
			return nil, err
		}
		userID = created.ID
		s.Notify(fmt.Sprintf("[USER] :bust_in_silhouette: account created with %s, user = %s", id.via, created.Username))
	}
	if err := s.link(ctx, id.provider, id.subject, userID); err != nil {
		return nil, err
	}
	return s.UserByID(ctx, userID)
}

// link stores the identity of an account. GitLab's table has no unique index: the row of the
// user is locked, so that two sign-ins at once don't link two identities.
func (s *API) link(ctx context.Context, provider, subject string, userID int64) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
			return err
		}
		linked, err := core.Col[string](ctx, tx, `SELECT extern_uid FROM identities WHERE user_id = $1 AND provider = $2`, userID, provider)
		if err != nil {
			return err
		}
		if len(linked) > 0 {
			if slices.Contains(linked, subject) {
				return nil
			}
			return errOIDCOther
		}
		_, err = tx.Exec(ctx, `INSERT INTO identities (extern_uid, provider, user_id, created_at, updated_at)
			VALUES ($1, $2, $3, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC')`, subject, provider, userID)
		return err
	})
}

var notUsername = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (s *API) oidcCreate(ctx context.Context, id newcomer) (*core.User, error) {
	base, _, _ := strings.Cut(id.username, "@")
	if base == "" {
		base, _, _ = strings.Cut(id.email, "@")
	}
	if base = strings.Trim(notUsername.ReplaceAllString(base, "-"), "-"); base == "" {
		base = "user"
	}
	set, err := s.SignInSettings(ctx)
	if err != nil {
		return nil, err
	}
	name := base
	for try := 2; ; try++ {
		u, err := s.NewAccount(ctx, set, core.NewUser{Username: name, Name: id.name, Email: id.email, Confirmed: true})
		if err == nil {
			_, err = s.Pool.Exec(ctx, `UPDATE users SET password_automatically_set = true WHERE id = $1`, u.ID)
			return u, err
		}
		if errors.Is(err, core.ErrEmailRefused) {
			return nil, errOIDCEmail
		}
		if try > 9 {
			return nil, err
		}
		if name = fmt.Sprintf("%s%d", base, try); try > 5 {
			name = base + "-" + strings.ToLower(crypt.RandomToken("", 6))
		}
	}
}
