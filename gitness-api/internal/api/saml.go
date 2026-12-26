package api

import (
	"context"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
	"gitness-api/internal/oidc"
	"gitness-api/internal/saml"
)

// The sign-in to gitness with a SAML 2.0 provider. The addresses are GitLab's.

const samlCookie = "gitness_saml"

// samlFlow is a sign-in with the provider. The answer is posted by the page of the provider, and a browser
// doesn't send our cookies with it: the flow is then kept again, until a request which has them.
type samlFlow struct {
	Browser   string         `json:"w"` // what the cookie must have
	RequestID string         `json:"q"`
	Back      string         `json:"b"`
	LinkTo    int64          `json:"l"` // the account which asked to be linked, 0 for a sign-in
	Identity  *saml.Identity `json:"i"` // once the provider answered
}

// UseSAML turns the sign-in with the provider of the configuration on.
func (s *API) UseSAML() (err error) {
	if s.Cfg.SAML != nil {
		s.saml, err = saml.NewProvider(*s.Cfg.SAML, s.Cfg.ExternalURL)
	}
	return err
}

// samlOpen reports that people can sign in with SAML: it's configured, and not turned off in GitLab's settings.
func (s *API) samlOpen(set *core.SignInSettings) bool {
	return s.saml != nil && !slices.Contains(set.DisabledOauthSignInSources, s.Cfg.SAML.Identity)
}

func (s *API) samlView(set *core.SignInSettings) any {
	if !s.samlOpen(set) {
		return nil
	}
	return M{"name": s.Cfg.SAML.Name}
}

func (s *API) samlReady(ctx context.Context) error {
	if s.saml == nil {
		return errNoProvider
	}
	set, err := s.SignInSettings(ctx)
	if err == nil && !s.samlOpen(set) {
		err = errOIDCDisabled
	}
	return err
}

// samlKeys reads the key of gitness, and makes it the first time.
func (s *API) samlKeys(ctx context.Context) (*saml.Keys, error) {
	type row struct{ PrivateKey, PrivateKeyIV, Certificate string }
	read := func() (*row, error) {
		return core.Row[row](ctx, s.Pool, `SELECT private_key, private_key_iv, certificate FROM gitness_saml_keys`)
	}
	r, err := read()
	if err != nil {
		return nil, err
	}
	if r == nil {
		u, err := url.Parse(s.Cfg.ExternalURL)
		if err != nil {
			return nil, err
		}
		key, cert, err := saml.NewKeys(u.Hostname())
		if err != nil {
			return nil, err
		}
		value, iv := s.Box.SealGCM(key)
		if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_saml_keys (private_key, private_key_iv, certificate) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`, value, iv, cert); err != nil {
			return nil, err
		}
		if r, err = read(); err != nil { // another instance may have been faster
			return nil, err
		}
		if r == nil {
			return nil, errors.New("the SAML key wasn't kept")
		}
	}
	key, err := s.Box.OpenGCM(r.PrivateKey, r.PrivateKeyIV)
	if err != nil {
		return nil, err
	}
	return saml.ReadKeys(key, r.Certificate)
}

func (s *API) samlSetCookie(c *C, value string, age int) {
	// #nosec G124 -- Secure follows the public address: http is possible on a local network.
	http.SetCookie(c.W, &http.Cookie{Name: samlCookie, Value: value, Path: "/v1/saml", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(s.Cfg.ExternalURL, "https://"), MaxAge: age})
}

// samlStart keeps a sign-in, and gives the page of the provider.
func (s *API) samlStart(c *C, f samlFlow) (string, error) {
	ctx := c.R.Context()
	k, err := s.samlKeys(ctx)
	if err != nil {
		return "", err
	}
	// The id of the request is only known with its address, which has the token of the flow.
	f.Browser = crypt.RandomToken("", 32)
	relay := crypt.RandomToken("", 32)
	address, id, err := s.saml.LoginURL(ctx, k, relay)
	if err != nil {
		return "", err
	}
	f.RequestID = id
	if err := s.keepFlowAs(ctx, relay, f, time.Now().Add(oidc.FlowTTL)); err != nil {
		return "", err
	}
	s.samlSetCookie(c, f.Browser, int(oidc.FlowTTL.Seconds()))
	c.W.Header().Set("Cache-Control", "no-store")
	return address, nil
}

func (s *API) writeXML(c *C, v any) error {
	raw, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, err = c.W.Write(append([]byte(xml.Header), raw...))
	return err
}

// SAMLRoutes adds the sign-in with a SAML provider.
func (s *API) SAMLRoutes() {
	const tag = "Session"
	s.Add("GET", "/v1/saml/login", tag, "Go to the page of the SAML provider (a browser follows it)", "back string Page to open afterwards", "Redirect", func(c *C) error {
		if err := s.samlReady(c.R.Context()); err != nil {
			if errors.Is(err, errNoProvider) || errors.Is(err, errOIDCDisabled) {
				return s.redirect(c, "/login", url.Values{"error": {err.Error()}})
			}
			return err
		}
		address, err := s.samlStart(c, samlFlow{Back: localPath(c.P.Str("back"))})
		if err != nil {
			slog.Error("SAML provider unreachable", "cid", c.CID, "error", err)
			return s.redirect(c, "/login", url.Values{"error": {"oidc_failed"}, "cid": {c.CID}})
		}
		http.Redirect(c.W, c.R, address, http.StatusFound)
		return nil
	})
	s.Add("GET", "/v1/user/identities", tag, "The sign-in providers of the instance, and whether my account is linked to them", "", "Identity[]", s.signedIn(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		set, err := s.SignInSettings(ctx)
		if err != nil {
			return err
		}
		linked, err := core.Col[string](ctx, s.Pool, `SELECT DISTINCT provider FROM identities WHERE user_id = $1`, u.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, p := range s.oidcProviders(set) {
			out = append(out, M{"id": p.ID, "name": p.Name, "linked": slices.Contains(linked, p.Identity)})
		}
		if s.samlOpen(set) {
			out = append(out, M{"id": "saml", "name": s.Cfg.SAML.Name, "linked": slices.Contains(linked, s.Cfg.SAML.Identity)})
		}
		return c.OK(out)
	}))
	s.Add("POST", "/v1/user/identities/saml", tag, "Link my account to the SAML provider: the browser goes to its page", "", "Redirection", s.webSession(func(c *C, u *core.User) error {
		if err := s.samlReady(c.R.Context()); err != nil {
			if errors.Is(err, errNoProvider) || errors.Is(err, errOIDCDisabled) {
				return httpx.NotFound("Provider")
			}
			return err
		}
		address, err := s.samlStart(c, samlFlow{Back: "/-/profile/account", LinkTo: u.ID})
		if err != nil {
			return err
		}
		return c.OK(M{"redirect_to": address})
	}))
	s.Add("GET", "/users/auth/saml/metadata", tag, "Describe gitness to the SAML provider", "", "", func(c *C) error {
		if s.saml == nil {
			return httpx.NotFound("Provider")
		}
		k, err := s.samlKeys(c.R.Context())
		if err != nil {
			return err
		}
		return s.writeXML(c, s.saml.Describe(k))
	})
	s.Add("POST", "/users/auth/saml/callback", tag, "Answer of the SAML provider, posted by the browser", "SAMLResponse* string Answer\nRelayState string Sign-in", "Redirect", func(c *C) error {
		ctx := c.R.Context()
		if err := s.samlReady(ctx); err != nil {
			return s.providerRefusal(c, "saml", err)
		}
		var f samlFlow
		err := s.takeFlow(ctx, c.P.Str("RelayState"), &f)
		if errors.Is(err, errFlow) || err == nil && (f.RequestID == "" || f.Identity != nil) {
			// Opened from the page of the provider, or too long ago: the sign-in begins again from here,
			// so that nobody is signed in with an answer they didn't ask for.
			return s.redirect(c, "/v1/saml/login", nil)
		}
		if err != nil {
			return err
		}
		k, err := s.samlKeys(ctx)
		if err != nil {
			return err
		}
		if f.Identity, err = s.saml.Check(ctx, k, c.R, f.RequestID); err != nil {
			return s.providerRefusal(c, "saml", err)
		}
		token, err := s.keepFlow(ctx, f, time.Now().Add(time.Minute))
		if err != nil {
			return err
		}
		c.W.Header().Set("Cache-Control", "no-store")
		http.Redirect(c.W, c.R, s.Cfg.ExternalURL+"/v1/saml/finish?"+url.Values{"flow": {token}}.Encode(), http.StatusSeeOther)
		return nil
	})
	s.Add("GET", "/v1/saml/finish", tag, "End of a sign-in with SAML, in the browser which started it", "flow* string Sign-in", "Redirect", func(c *C) error {
		u, back, err := s.samlSignIn(c)
		s.samlSetCookie(c, "", -1)
		if err != nil {
			return s.providerRefusal(c, "saml", err)
		}
		if u == nil { // an account was linked: its session is already open
			return s.redirect(c, back, nil)
		}
		return s.providerSession(c, u, "saml", back)
	})
}

func (s *API) samlSignIn(c *C) (*core.User, string, error) {
	ctx := c.R.Context()
	if err := s.samlReady(ctx); err != nil {
		return nil, "", err
	}
	var f samlFlow
	if err := s.takeFlow(ctx, c.P.Str("flow"), &f); err != nil {
		return nil, "", err
	}
	cookie, err := c.R.Cookie(samlCookie)
	if err != nil || f.Identity == nil || f.Browser == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(f.Browser)) != 1 {
		return nil, "", errors.New("the sign-in was started in another browser, or too long ago")
	}
	conf, id := s.Cfg.SAML, f.Identity
	if f.LinkTo != 0 {
		x := core.AuthOf(c)
		if x.Session == nil || x.User == nil || x.User.ID != f.LinkTo {
			return nil, "", errors.New("the account to link isn't signed in any more")
		}
		taken, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM identities WHERE provider = $1 AND extern_uid = $2 AND user_id <> $3)`, conf.Identity, id.Subject, f.LinkTo)
		if err != nil {
			return nil, "", err
		}
		if taken {
			return nil, "", errOIDCOther
		}
		tr := core.TrailOf(ctx)
		tr.Action, tr.Via = "POST /v1/user/identities/saml", "saml"
		return nil, f.Back, s.link(ctx, conf.Identity, id.Subject, f.LinkTo)
	}
	u, err := s.providerUser(ctx, newcomer{provider: conf.Identity, via: "saml", subject: id.Subject, email: id.Email, username: id.Username, name: id.Name, create: conf.AutoCreate, link: conf.AutoLink})
	if err != nil {
		return nil, "", err
	}
	if !u.Active() || u.IsBot() {
		return nil, "", errOIDCBlocked
	}
	return u, f.Back, nil
}
