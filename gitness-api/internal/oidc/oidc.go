// Package oidc signs in with Google, Keycloak (OpenID Connect) and GitHub (OAuth2).
package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gitness-api/internal/config"
)

// The refusals which concern the user.
var (
	ErrEmail = errors.New("the provider gives no verified e-mail address")
	ErrGroup = errors.New("this account isn't in an allowed group")
)

// Identity is who signed in. The address is a verified one.
type Identity struct {
	Subject, Email, Username, Name string
}

// Flow is what a sign-in keeps between the two requests.
type Flow struct {
	Provider string    `json:"p"`
	State    string    `json:"s"`
	Nonce    string    `json:"n"`
	Verifier string    `json:"v"`
	Back     string    `json:"b"`
	Expires  time.Time `json:"e"`
}

// FlowTTL is the time to sign in on the provider's page.
const FlowTTL = 10 * time.Minute

// NewFlow starts a sign-in.
func NewFlow(provider, back string) Flow {
	return Flow{Provider: provider, State: random(), Nonce: random(), Verifier: random(), Back: back, Expires: time.Now().Add(FlowTTL)}
}

func random() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Challenge is the S256 code challenge of a verifier (RFC 7636).
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

var client = &http.Client{Timeout: 15 * time.Second}

type endpoints struct {
	Issuer   string `json:"issuer"`
	Auth     string `json:"authorization_endpoint"`
	Token    string `json:"token_endpoint"`
	Keys     string `json:"jwks_uri"`
	UserInfo string `json:"userinfo_endpoint"`
}

func github(p config.OIDCProvider) bool { return p.ID == "github" }

func discover(ctx context.Context, p config.OIDCProvider) (e endpoints, err error) {
	if github(p) {
		return endpoints{Auth: p.Issuer + "/login/oauth/authorize", Token: p.Issuer + "/login/oauth/access_token"}, nil
	}
	if err = get(ctx, p.Issuer+"/.well-known/openid-configuration", "", &e); err != nil {
		return e, err
	}
	if strings.TrimRight(e.Issuer, "/") != p.Issuer {
		return e, fmt.Errorf("oidc: the issuer is %q, not %q", e.Issuer, p.Issuer)
	}
	return e, nil
}

// LoginURL is the provider's page.
func LoginURL(ctx context.Context, p config.OIDCProvider, f Flow, callback string) (string, error) {
	e, err := discover(ctx, p)
	if err != nil {
		return "", err
	}
	q := url.Values{"response_type": {"code"}, "client_id": {p.ClientID}, "redirect_uri": {callback}, "state": {f.State},
		"code_challenge": {Challenge(f.Verifier)}, "code_challenge_method": {"S256"}}
	if github(p) {
		q.Set("scope", "read:user user:email")
	} else {
		q.Set("scope", "openid email profile")
		q.Set("nonce", f.Nonce)
	}
	sep := "?"
	if strings.Contains(e.Auth, "?") {
		sep = "&"
	}
	return e.Auth + sep + q.Encode(), nil
}

// Exchange turns the code of the callback into an identity.
func Exchange(ctx context.Context, p config.OIDCProvider, f Flow, code, callback string) (*Identity, error) {
	e, err := discover(ctx, p)
	if err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback}, "client_id": {p.ClientID},
		"client_secret": {p.ClientSecret}, "code_verifier": {f.Verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		Access string `json:"access_token"`
		ID     string `json:"id_token"`
		Error  string `json:"error"`
	}
	if err := do(req, &token); err != nil {
		return nil, err
	}
	if token.Error != "" {
		return nil, fmt.Errorf("oidc: the code is refused: %s", token.Error)
	}
	if github(p) {
		return githubIdentity(ctx, p, token.Access)
	}
	claims, err := verify(ctx, p, e, token.ID, f.Nonce)
	if err != nil {
		return nil, err
	}
	if len(p.Groups) > 0 && !slices.ContainsFunc(claims.Groups, func(g string) bool { return slices.Contains(p.Groups, strings.TrimPrefix(g, "/")) }) {
		return nil, ErrGroup
	}
	if !claims.verified() {
		claims.Email = ""
	}
	subject := claims.Subject
	if p.UIDField != "sub" {
		if subject, err = uid(ctx, p, e, claims, token.ID, token.Access); err != nil {
			return nil, err
		}
	}
	return &Identity{Subject: subject, Email: claims.Email, Username: claims.Username, Name: claims.Name}, nil
}

// uid reads the claim which GitLab was told to use as the identifier, in the ID token or else
// at the userinfo endpoint. Without it, the subject identifies the user, as in GitLab.
func uid(ctx context.Context, p config.OIDCProvider, e endpoints, c *claims, idToken, access string) (string, error) {
	if p.UIDField == "email" {
		if c.Email == "" {
			return "", ErrEmail // anybody may write an address
		}
		return c.Email, nil
	}
	all := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(idToken, all); err != nil { // verified before
		return "", err
	}
	if _, ok := all[p.UIDField]; !ok && e.UserInfo != "" {
		all = jwt.MapClaims{}
		if err := get(ctx, e.UserInfo, access, &all); err != nil {
			return "", err
		}
		if all["sub"] != c.Subject {
			return "", errors.New("oidc: the userinfo is about someone else")
		}
	}
	if v, ok := all[p.UIDField].(string); ok && v != "" {
		return v, nil
	}
	return c.Subject, nil
}

type claims struct {
	jwt.RegisteredClaims
	Nonce    string   `json:"nonce"`
	Party    string   `json:"azp"`
	Email    string   `json:"email"`
	Verified any      `json:"email_verified"` // some providers write "true"
	Name     string   `json:"name"`
	Username string   `json:"preferred_username"`
	Groups   []string `json:"groups"`
}

func (c *claims) verified() bool { return c.Verified == true || c.Verified == "true" }

// verify checks an ID token: signature, issuer, audience, dates and nonce.
func verify(ctx context.Context, p config.OIDCProvider, e endpoints, token, nonce string) (*claims, error) {
	c := &claims{}
	_, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return key(ctx, e.Keys, kid, t.Method.Alg())
	}, jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "PS256", "ES256", "ES384"}), jwt.WithIssuer(e.Issuer), jwt.WithAudience(p.ClientID),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(time.Minute))
	switch {
	case err != nil:
		return nil, fmt.Errorf("oidc: invalid ID token: %w", err)
	case nonce == "" || c.Nonce != nonce:
		return nil, errors.New("oidc: the nonce of the ID token doesn't match")
	case len(c.Audience) > 1 && c.Party != p.ClientID:
		return nil, errors.New("oidc: the ID token is for another client")
	case c.Subject == "":
		return nil, errors.New("oidc: the ID token has no subject")
	}
	return c, nil
}

type jwk struct {
	Kty, Kid, Use, Crv string
	N, E, X, Y         string
}

func key(ctx context.Context, address, kid, alg string) (any, error) {
	var set struct{ Keys []jwk }
	if err := get(ctx, address, "", &set); err != nil {
		return nil, err
	}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" || kid != "" && k.Kid != kid {
			continue
		}
		if public := k.public(); public != nil && (k.Kty == "EC") == strings.HasPrefix(alg, "ES") {
			return public, nil
		}
	}
	return nil, errors.New("unknown signing key")
}

func (k jwk) public() any {
	number := func(s string) *big.Int {
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
		if err != nil || len(raw) == 0 {
			return nil
		}
		return new(big.Int).SetBytes(raw)
	}
	switch k.Kty {
	case "RSA":
		n, e := number(k.N), number(k.E)
		if n == nil || e == nil || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || n.BitLen() < 2048 {
			return nil
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}
	case "EC":
		curve := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384()}[k.Crv]
		x, y := number(k.X), number(k.Y)
		if curve == nil || x == nil || y == nil {
			return nil
		}
		public := &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		if _, err := public.ECDH(); err != nil { // off the curve
			return nil
		}
		return public
	}
	return nil
}

// githubIdentity uses the primary verified address: the public one may be anything.
func githubIdentity(ctx context.Context, p config.OIDCProvider, token string) (*Identity, error) {
	var u struct {
		ID          int64
		Login, Name string
	}
	if err := get(ctx, p.APIURL+"/user", token, &u); err != nil {
		return nil, err
	}
	var emails []struct {
		Email             string
		Primary, Verified bool
	}
	if err := get(ctx, p.APIURL+"/user/emails", token, &emails); err != nil {
		return nil, err
	}
	if u.ID == 0 {
		return nil, errors.New("oidc: GitHub gave no user")
	}
	id := &Identity{Subject: strconv.FormatInt(u.ID, 10), Username: u.Login, Name: u.Name}
	for _, e := range emails {
		if e.Primary && e.Verified {
			id.Email = e.Email
		}
	}
	return id, nil
}

func get(ctx context.Context, address, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return do(req, out)
}

func do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		// The body isn't written in the logs: it may repeat the request.
		return fmt.Errorf("oidc: %s%s answered %d", req.URL.Host, req.URL.Path, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}
