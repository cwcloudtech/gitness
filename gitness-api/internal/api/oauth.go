package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
)

// gitness as an OAuth2 and OpenID Connect server: other applications sign their users in with it.
// The addresses, the tables and the claims are GitLab's.

const (
	codeTTL    = 10 * time.Minute
	idTokenTTL = 2 * time.Minute // GitLab's default

	// outOfBand asks to show the code instead of sending it.
	outOfBand = "urn:ietf:wg:oauth:2.0:oob"
)

// OAuthScopes are what an application may ask: the ones of the access tokens, and the identity.
var OAuthScopes = append(slices.DeleteFunc(slices.Clone(Scopes), func(s string) bool { return s == core.ScopeBackup }), "openid", "profile", "email")

// oauthPublic are the addresses which the browser of any site may call: they need a code, a token or nothing.
var oauthPublic = []string{"/oauth/token", "/oauth/revoke", "/oauth/userinfo", "/oauth/discovery/keys", "/.well-known/openid-configuration", "/.well-known/oauth-authorization-server"}

func oauthError(status int, code, text string) error {
	return &httpx.Error{Status: status, Body: M{"error": code, "error_description": text}}
}

// forbiddenURI reports the addresses which would run a script in the page of gitness.
func forbiddenURI(u *url.URL) bool {
	return slices.Contains([]string{"javascript", "data", "vbscript"}, strings.ToLower(u.Scheme))
}

// redirectURIs checks the return addresses of an application, one per line.
func redirectURIs(text string) (string, error) {
	list := strings.Fields(text)
	if len(list) == 0 {
		return "", httpx.Missing("redirect_uri")
	}
	for _, v := range list {
		u, err := url.Parse(v)
		if v != outOfBand && (err != nil || u.Scheme == "" || u.Host == "" && u.Opaque == "" && u.Path == "" || (u.Scheme == "http" || u.Scheme == "https") && u.Host == "" || u.Fragment != "" || u.User != nil || forbiddenURI(u)) {
			return "", httpx.Invalid(M{"redirect_uri": []string{"must be absolute addresses, without a fragment: " + v}})
		}
	}
	return strings.Join(list, "\n"), nil
}

// redirectAllowed compares a return address with the ones of the application. As in GitLab, a query may be
// added to one which has none, and a program of the computer may listen on any port (RFC 8252).
func redirectAllowed(asked, registered string) bool {
	u, err := url.Parse(asked)
	if err != nil || u.Fragment != "" || u.User != nil || forbiddenURI(u) {
		return false
	}
	loopback := func(u *url.URL) bool { return u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" }
	return slices.ContainsFunc(strings.Fields(registered), func(v string) bool {
		if v == asked {
			return true
		}
		r, err := url.Parse(v)
		if err != nil || r.Opaque != "" || u.Opaque != "" || u.Scheme != r.Scheme || u.EscapedPath() != r.EscapedPath() || r.RawQuery != "" && r.RawQuery != u.RawQuery {
			return false
		}
		return u.Host == r.Host || loopback(u) && loopback(r) && u.Hostname() == r.Hostname()
	})
}

// withQuery adds parameters to a return address.
func withQuery(address string, q url.Values) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	all := u.Query()
	for k, v := range q {
		all[k] = v
	}
	u.RawQuery = all.Encode()
	return u.String()
}

var pkceValue = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// pkceMatches checks the proof of a client which sent a challenge (RFC 7636).
func pkceMatches(challenge, method, verifier string) bool {
	if challenge == "" {
		return verifier == "" // a proof without a challenge: the code was asked by someone else
	}
	if !pkceValue.MatchString(verifier) {
		return false
	}
	if method == "S256" {
		sum := sha256.Sum256([]byte(verifier))
		verifier = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	return subtle.ConstantTimeCompare([]byte(challenge), []byte(verifier)) == 1
}

// oauthAsk is a sign-in asked by an application.
type oauthAsk struct {
	app                         *core.OAuthApp
	redirect, scopes            string
	state, nonce                string
	challenge, method           string
	none, login, choose, sent   bool // the prompt parameter, and whether the browser may be sent back
	maxAge                      int  // seconds, -1 for none
	problem, problemDescription string
}

// back is the address which gets an answer. The state says which sign-in it's for.
func (a *oauthAsk) back(q url.Values) string {
	if a.state != "" {
		q.Set("state", a.state)
	}
	return withQuery(a.redirect, q)
}

func (a *oauthAsk) refuse(code, text string) M {
	return M{"redirect_to": a.back(url.Values{"error": {code}, "error_description": {text}})}
}

// readAsk checks the parameters. An unknown application or return address is only shown to the person:
// anything else is told to the application.
func (s *API) readAsk(c *C) (*oauthAsk, error) {
	p := c.P
	a := &oauthAsk{redirect: p.Str("redirect_uri"), state: p.Str("state"), nonce: p.Str("nonce"), challenge: p.Str("code_challenge"), method: p.Str("code_challenge_method"), maxAge: p.Int("max_age", -1)}
	var err error
	if a.app, err = s.OAuthAppByUID(c.R.Context(), p.Str("client_id")); err != nil {
		return nil, err
	}
	if a.app == nil {
		return nil, oauthError(400, "invalid_client", "This application is unknown: its client_id is wrong, or it was removed.")
	}
	if !redirectAllowed(a.redirect, a.app.RedirectURI) {
		return nil, oauthError(400, "invalid_redirect_uri", "The return address isn't one of the application.")
	}
	prompt := strings.Fields(p.Str("prompt"))
	a.none, a.login, a.choose = slices.Contains(prompt, "none"), slices.Contains(prompt, "login"), slices.Contains(prompt, "consent") || slices.Contains(prompt, "select_account")
	wrong := func(code, text string) {
		if a.problem == "" {
			a.problem, a.problemDescription = code, text
		}
	}
	if p.Str("response_type") != "code" {
		wrong("unsupported_response_type", "The response_type must be code.")
	}
	if m := p.Str("response_mode"); m != "" && m != "query" {
		wrong("unsupported_response_mode", "The response_mode must be query.")
	}
	if a.none && len(prompt) > 1 {
		wrong("invalid_request", "The prompt none goes alone.")
	}
	switch a.method {
	case "":
		a.method = "plain"
	case "plain", "S256":
	default:
		wrong("invalid_code_challenge_method", "The code_challenge_method must be S256 or plain.")
	}
	if a.challenge != "" && !pkceValue.MatchString(a.challenge) {
		wrong("invalid_request", "The code_challenge must have 43 to 128 characters.")
	}
	a.scopes = strings.Join(slices.Compact(strings.Fields(p.Str("scope"))), " ")
	if a.scopes == "" && core.ScopesWithin("api", a.app.Scopes) {
		a.scopes = "api" // GitLab's default scope
	}
	if a.scopes == "" || !core.ScopesWithin(a.scopes, a.app.Scopes) {
		wrong("invalid_scope", "The requested scope is invalid, unknown, or malformed.")
	}
	return a, nil
}

// agreed reports that the user already accepted the same thing. An application without a secret can be
// imitated: it always asks again.
func (s *API) agreed(ctx context.Context, a *oauthAsk, u *core.User) (bool, error) {
	if a.app.Trusted {
		return true, nil
	}
	if !a.app.Confidential {
		return false, nil
	}
	given, err := core.Col[string](ctx, s.Pool, `SELECT DISTINCT coalesce(scopes, '') FROM oauth_access_tokens WHERE application_id = $1 AND resource_owner_id = $2 AND revoked_at IS NULL`, a.app.ID, u.ID)
	return slices.ContainsFunc(given, func(g string) bool { return core.ScopesWithin(a.scopes, g) }), err
}

func (s *API) grant(ctx context.Context, a *oauthAsk, u *core.User) (string, error) {
	code := crypt.RandomToken("", 64)
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var challenge, method *string
		if a.challenge != "" {
			challenge, method = &a.challenge, &a.method
		}
		id, err := core.One[int64](ctx, tx, `INSERT INTO oauth_access_grants (resource_owner_id, application_id, token, expires_in, redirect_uri, scopes, code_challenge, code_challenge_method, created_at, organization_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now() AT TIME ZONE 'UTC', $9) RETURNING id`,
			u.ID, a.app.ID, core.OAuthDigest(code), int(codeTTL.Seconds()), a.redirect, a.scopes, challenge, method, u.OrganizationID)
		if err != nil || a.nonce == "" {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO oauth_openid_requests (access_grant_id, nonce, organization_id, resource_owner_id) VALUES ($1, $2, $3, $4)`, id, a.nonce, u.OrganizationID, u.ID)
		return err
	})
	return code, err
}

// authorize answers the page /oauth/authorize of the interface: where to send the browser, or what to ask.
func (s *API) authorize(c *C) error {
	ctx, x := c.R.Context(), core.AuthOf(c)
	if x.User != nil && x.Session == nil {
		return httpx.Forbidden("sign in with the interface to do this")
	}
	c.W.Header().Set("Cache-Control", "no-store")
	a, err := s.readAsk(c)
	if err != nil {
		return err
	}
	core.TrailOf(ctx).Target = a.app.Name
	if a.problem != "" {
		return c.OK(a.refuse(a.problem, a.problemDescription))
	}
	u := x.User
	old := u != nil && a.maxAge >= 0 && time.Since(x.Session.CreatedAt) > time.Duration(a.maxAge)*time.Second
	if u == nil || a.login || old {
		if a.none {
			return c.OK(a.refuse("login_required", "The user isn't signed in."))
		}
		return c.OK(M{"sign_in": true})
	}
	if u.ConfirmedAt == nil {
		return httpx.Forbidden("confirm your e-mail address first")
	}
	known, err := s.agreed(ctx, a, u)
	if err != nil {
		return err
	}
	switch decision := c.P.Str("decision"); {
	case decision == "deny":
		return c.OK(a.refuse("access_denied", "The resource owner or authorization server denied the request."))
	case decision == "allow" || known && !a.choose:
	case a.none:
		return c.OK(a.refuse("consent_required", "The user has to accept first."))
	default:
		owner, err := s.appOwner(ctx, a.app)
		if err != nil {
			return err
		}
		host := ""
		if back, err := url.Parse(a.redirect); err == nil {
			host = back.Scheme + "://" + back.Host
		}
		return c.OK(M{"application": M{"name": a.app.Name, "owner": owner, "created_at": httpx.Time(a.app.CreatedAt)}, "scopes": strings.Fields(a.scopes), "returns_to": host})
	}
	core.TrailOf(ctx).Action = actionAuthorize
	code, err := s.grant(ctx, a, u)
	if err != nil {
		return err
	}
	if a.redirect == outOfBand {
		return c.OK(M{"code": code})
	}
	return c.OK(M{"redirect_to": a.back(url.Values{"code": {code}})})
}

// oauthClient checks the application which calls, with its secret in the Authorization header or in the body.
// One which can't keep a secret only gives its client_id.
func (s *API) oauthClient(c *C) (*core.OAuthApp, error) {
	id, secret := c.P.Str("client_id"), c.P.Str("client_secret")
	if user, password, ok := c.R.BasicAuth(); ok {
		id, secret = user, password
		if v, err := url.QueryUnescape(user); err == nil { // RFC 6749, 2.3.1
			id = v
		}
		if v, err := url.QueryUnescape(password); err == nil {
			secret = v
		}
	}
	a, err := s.OAuthAppByUID(c.R.Context(), id)
	if err != nil {
		return nil, err
	}
	if a == nil || (secret != "" || a.Confidential) && subtle.ConstantTimeCompare([]byte(core.OAuthDigest(secret)), []byte(a.Secret)) != 1 {
		c.W.Header().Set("WWW-Authenticate", `Basic realm="gitness"`)
		return nil, oauthError(401, "invalid_client", "Client authentication failed due to unknown client, no client authentication included, or unsupported authentication method.")
	}
	core.TrailOf(c.R.Context()).Target = a.Name
	return a, nil
}

var errGrant = oauthError(400, "invalid_grant", "The provided authorization grant is invalid, expired, revoked, does not match the redirection URI used in the authorization request, or was issued to another client.")

// oauthToken exchanges a code, or the token which renews another.
func (s *API) oauthToken(c *C) error {
	ctx := c.R.Context()
	c.W.Header().Set("Cache-Control", "no-store")
	kind := c.P.Str("grant_type")
	if kind == "" {
		return oauthError(400, "invalid_request", "Missing required parameter: grant_type.")
	}
	a, err := s.oauthClient(c)
	if err != nil {
		return err
	}
	var userID, grantID int64
	var scopes string
	var consume string
	switch kind {
	case "authorization_code":
		type row struct {
			ID, ResourceOwnerID       int64
			RedirectURI, Scopes       string
			CodeChallenge, CodeMethod string
		}
		g, err := core.Row[row](ctx, s.Pool, `SELECT id, resource_owner_id, redirect_uri, coalesce(scopes, '') AS scopes, coalesce(code_challenge, '') AS code_challenge, coalesce(code_challenge_method, 'plain') AS code_method
			FROM oauth_access_grants WHERE token = $1 AND application_id = $2 AND revoked_at IS NULL AND created_at + make_interval(secs => expires_in) > now() AT TIME ZONE 'UTC'`, core.OAuthDigest(c.P.Str("code")), a.ID)
		if err != nil {
			return err
		}
		if g == nil || g.RedirectURI != c.P.Str("redirect_uri") || !pkceMatches(g.CodeChallenge, g.CodeMethod, c.P.Str("code_verifier")) {
			return errGrant
		}
		userID, grantID, scopes = g.ResourceOwnerID, g.ID, g.Scopes
		consume = `UPDATE oauth_access_grants SET revoked_at = now() AT TIME ZONE 'UTC' WHERE id = $1 AND revoked_at IS NULL`
	case "refresh_token":
		t, err := core.Row[struct {
			ID, ResourceOwnerID int64
			Scopes              string
		}](ctx, s.Pool, `SELECT id, resource_owner_id, coalesce(scopes, '') AS scopes FROM oauth_access_tokens WHERE refresh_token = $1 AND application_id = $2 AND resource_owner_id IS NOT NULL AND revoked_at IS NULL`, core.OAuthDigest(c.P.Str("refresh_token")), a.ID)
		if err != nil {
			return err
		}
		if t == nil {
			return errGrant
		}
		userID, grantID, scopes = t.ResourceOwnerID, t.ID, t.Scopes
		if less := c.P.Str("scope"); less != "" {
			if !core.ScopesWithin(less, scopes) {
				return oauthError(400, "invalid_scope", "The requested scope is invalid, unknown, or malformed.")
			}
			scopes = strings.Join(strings.Fields(less), " ")
		}
		consume = `UPDATE oauth_access_tokens SET revoked_at = now() AT TIME ZONE 'UTC' WHERE id = $1 AND revoked_at IS NULL`
	default:
		return oauthError(400, "unsupported_grant_type", "The authorization grant type is not supported by the authorization server.")
	}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u == nil || !u.Active() {
		return errGrant
	}
	core.TrailOf(ctx).User = u
	out := M{"token_type": "Bearer", "expires_in": int(core.OAuthTokenTTL.Seconds()), "scope": scopes}
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, consume, grantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // used twice at once
			return errGrant
		}
		t, access, refresh, err := core.NewOAuthToken(ctx, tx, a.ID, u.ID, scopes)
		if err != nil {
			return err
		}
		out["access_token"], out["refresh_token"], out["created_at"] = access, refresh, t.CreatedAt.Unix()
		return nil
	})
	if err != nil {
		return err
	}
	if slices.Contains(strings.Fields(scopes), "openid") {
		nonce, authTime := "", (*time.Time)(nil)
		if kind == "authorization_code" {
			if nonce, err = core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT nonce FROM oauth_openid_requests WHERE access_grant_id = $1 LIMIT 1), '')`, grantID); err != nil {
				return err
			}
			authTime = u.CurrentSignInAt
		}
		if out["id_token"], err = s.identityToken(ctx, a, u, scopes, nonce, authTime); err != nil {
			return err
		}
	}
	return c.OK(out)
}

// identity are the claims about a user, the same as GitLab's.
func (s *API) identity(ctx context.Context, u *core.User, scopes string) (M, *core.GroupsOf, error) {
	m := M{"sub": strconv.FormatInt(u.ID, 10), "name": u.Name, "nickname": u.Username, "preferred_username": u.Username, "profile": s.WebURL("%s", u.Username), "picture": s.AvatarURL(u)}
	if first, last, ok := strings.Cut(strings.TrimSpace(u.Name), " "); ok {
		m["given_name"], m["family_name"] = first, strings.TrimSpace(last)
	} else if first != "" {
		m["given_name"] = first
	}
	if v := core.Deref(u.WebsiteURL); v != "" {
		m["website"] = v
	}
	if slices.Contains(strings.Fields(scopes), "email") {
		proved, err := s.EmailProved(ctx, u)
		if err != nil {
			return nil, nil, err
		}
		m["email"], m["email_verified"] = u.Email, proved
	} else if u.PublicEmail != "" {
		verified, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM emails WHERE user_id = $1 AND lower(email) = lower($2) AND confirmed_at IS NOT NULL)`, u.ID, u.PublicEmail)
		if err == nil && !verified && strings.EqualFold(u.Email, u.PublicEmail) {
			verified, err = s.EmailProved(ctx, u)
		}
		if err != nil {
			return nil, nil, err
		}
		m["email"], m["email_verified"] = u.PublicEmail, verified
	}
	g, err := s.UserGroups(ctx, u.ID)
	return m, g, err
}

func (s *API) identityToken(ctx context.Context, a *core.OAuthApp, u *core.User, scopes, nonce string, authTime *time.Time) (string, error) {
	m, groups, err := s.identity(ctx, u, scopes)
	if err != nil {
		return "", err
	}
	now := time.Now()
	merge(m, M{"iss": s.Cfg.ExternalURL, "aud": a.UID, "iat": now.Unix(), "exp": now.Add(idTokenTTL).Unix(), "groups_direct": groups.Direct})
	if nonce != "" {
		m["nonce"] = nonce
	}
	if authTime != nil {
		m["auth_time"] = authTime.Unix()
	}
	key, err := s.jobKey(ctx)
	if err != nil {
		return "", err
	}
	return signJWT(key, m)
}

func (s *API) userinfo(c *C) error {
	ctx := c.R.Context()
	value := c.P.Str("access_token")
	if v, ok := strings.CutPrefix(c.R.Header.Get("Authorization"), "Bearer "); ok {
		value = strings.TrimSpace(v)
	}
	refuse := func(status int, code, text string) error {
		c.W.Header().Set("WWW-Authenticate", `Bearer realm="gitness", error="`+code+`", error_description="`+text+`"`)
		return oauthError(status, code, text)
	}
	t, err := s.OAuthTokenByValue(ctx, value)
	if err != nil {
		return err
	}
	if t == nil || t.ResourceOwnerID == nil {
		return refuse(401, "invalid_token", "The access token is invalid, revoked or expired")
	}
	if !core.ScopesWithin("openid", t.Scopes) {
		return refuse(403, "insufficient_scope", "The access token needs the scope openid")
	}
	u, err := s.UserByID(ctx, *t.ResourceOwnerID)
	if err != nil {
		return err
	}
	if u == nil || !u.Active() {
		return refuse(401, "invalid_token", "The access token is invalid, revoked or expired")
	}
	m, g, err := s.identity(ctx, u, t.Scopes)
	if err != nil {
		return err
	}
	m["groups"] = g.All
	for role, l := range map[string][]string{"owner": g.Owner, "maintainer": g.Maintainer, "developer": g.Developer} {
		if len(l) > 0 {
			m["https://gitlab.org/claims/groups/"+role] = l
		}
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.OK(m)
}

// OAuthRoutes adds the protocol: what the applications call, and what the page of the interface asks.
func (s *API) OAuthRoutes() {
	const tag = "Identity provider"
	const ask = "client_id* string Application\nredirect_uri* string Return address\nresponse_type* code What the application gets\nscope string Scopes, separated by spaces\nstate string Given back as it is\nnonce string Put in the id_token\ncode_challenge string PKCE\ncode_challenge_method S256|plain How it was made\nprompt string none, login, consent or select_account\nmax_age integer Seconds since the sign-in, at most\ndecision allow|deny The answer of the user"
	s.Add("POST", "/v1/oauth/authorize", tag, "What the page /oauth/authorize shows: the application to accept, or the address where the browser goes", ask, "OAuthDecision", s.authorize)
	const client = "client_id string Application, or in the Authorization header (Basic)\nclient_secret string Its secret"
	s.Add("POST", "/oauth/token", tag, "Exchange a code for an access token, or renew one", client+"\ngrant_type* authorization_code|refresh_token What is exchanged\ncode string Code\nredirect_uri string The one of the code\ncode_verifier string PKCE\nrefresh_token string Token which renews the access\nscope string Fewer scopes than before", "OAuthToken", s.oauthToken)
	s.Add("POST", "/oauth/revoke", tag, "Revoke a token of an application", client+"\ntoken* string Access token, or the one which renews it", "object", func(c *C) error {
		a, err := s.oauthClient(c)
		if err != nil {
			return err
		}
		_, err = s.Pool.Exec(c.R.Context(), `UPDATE oauth_access_tokens SET revoked_at = now() AT TIME ZONE 'UTC' WHERE application_id = $1 AND (token = $2 OR refresh_token = $2) AND revoked_at IS NULL`, a.ID, core.OAuthDigest(c.P.Str("token")))
		if err != nil {
			return err
		}
		return c.OK(M{}) // an unknown token isn't an error (RFC 7009)
	})
	s.Add("POST", "/oauth/introspect", tag, "Whether a token of the application is valid", client+"\ntoken* string Access token", "object", func(c *C) error {
		a, err := s.oauthClient(c)
		if err != nil {
			return err
		}
		if !a.Confidential {
			return oauthError(401, "invalid_client", "Only an application with a secret can do this.")
		}
		t, err := s.OAuthTokenByValue(c.R.Context(), c.P.Str("token"))
		if err != nil {
			return err
		}
		if t == nil || core.Deref(t.ApplicationID) != a.ID {
			return c.OK(M{"active": false})
		}
		return c.OK(M{"active": true, "scope": t.Scopes, "client_id": a.UID, "token_type": "Bearer", "iat": t.CreatedAt.Unix(), "exp": t.End().Unix()})
	})
	s.Add("GET", "/oauth/token/info", tag, "The user, the application and the scopes of an access token", "access_token string Token, or in the Authorization header (Bearer)", "object", func(c *C) error {
		value := c.P.Str("access_token")
		if v, ok := strings.CutPrefix(c.R.Header.Get("Authorization"), "Bearer "); ok {
			value = strings.TrimSpace(v)
		}
		t, err := s.OAuthTokenByValue(c.R.Context(), value)
		if err != nil {
			return err
		}
		if t == nil {
			return oauthError(401, "invalid_token", "The access token is invalid, revoked or expired")
		}
		uid, err := core.One[string](c.R.Context(), s.Pool, `SELECT coalesce((SELECT uid FROM oauth_applications WHERE id = $1), '')`, t.ApplicationID)
		if err != nil {
			return err
		}
		left := int(time.Until(t.End()).Seconds())
		return c.OK(M{"resource_owner_id": t.ResourceOwnerID, "scope": strings.Fields(t.Scopes), "scopes": strings.Fields(t.Scopes), "expires_in": left, "expires_in_seconds": left, "application": M{"uid": uid}, "created_at": t.CreatedAt.Unix()})
	})
	s.Add("GET", "/oauth/userinfo", tag, "Who an access token is for (OpenID Connect)", "access_token string Token, or in the Authorization header (Bearer)", "OAuthUser", s.userinfo)
	s.Add("POST", "/oauth/userinfo", tag, "Who an access token is for (OpenID Connect)", "access_token string Token, or in the Authorization header (Bearer)", "OAuthUser", s.userinfo)
	s.discoveryRoutes(tag)
}

// discoveryRoutes describe the server to the applications, and give the public key of the id_tokens: the
// ones of the users and the ones of the CI/CD jobs.
func (s *API) discoveryRoutes(tag string) {
	describe := func(c *C) error {
		at := s.Cfg.ExternalURL
		return c.OK(M{"issuer": at, "authorization_endpoint": at + "/oauth/authorize", "token_endpoint": at + "/oauth/token", "revocation_endpoint": at + "/oauth/revoke",
			"introspection_endpoint": at + "/oauth/introspect", "userinfo_endpoint": at + "/oauth/userinfo", "jwks_uri": at + "/oauth/discovery/keys",
			"scopes_supported": OAuthScopes, "response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"}, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
			"claim_types_supported": []string{"normal"}, "code_challenge_methods_supported": []string{"S256", "plain"}, "prompt_values_supported": []string{"none", "login", "consent", "select_account"},
			"claims_supported": []string{"iss", "sub", "aud", "exp", "iat", "auth_time", "nonce", "name", "nickname", "preferred_username", "given_name", "family_name", "email", "email_verified", "website", "profile", "picture", "groups", "groups_direct",
				"https://gitlab.org/claims/groups/owner", "https://gitlab.org/claims/groups/maintainer", "https://gitlab.org/claims/groups/developer",
				"jti", "project_path", "ci_config_ref_uri", "ref_path", "sha", "environment"}})
	}
	s.Add("GET", "/.well-known/openid-configuration", tag, "Describe the OpenID Connect server, which also issues the id_tokens of the jobs", "", "", describe)
	s.Add("GET", "/.well-known/oauth-authorization-server", tag, "Describe the OAuth2 server", "", "", describe)
	keys := func(c *C) error {
		k, err := s.jobKey(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"keys": []M{jwk(&k.PublicKey)}})
	}
	s.Add("GET", "/oauth/discovery/keys", tag, "List the public keys of the id_tokens", "", "", keys)
	s.Add("GET", "/-/jwks", tag, "List the public keys of the id_tokens", "", "", keys)
}

// openCORS lets the applications which run in a browser reach the protocol, without any cookie.
func openCORS(h http.Header, r *http.Request) bool {
	if !slices.Contains(oauthPublic, r.URL.Path) {
		return false
	}
	h.Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodOptions {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "7200")
	return true
}
