package api

import (
	"context"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/saml"
)

// gitness as a SAML 2.0 identity provider: other applications sign their users in with it. GitLab hasn't this.

// samlRequestTTL is the time to sign in to gitness, with a second factor or another provider.
const samlRequestTTL = 30 * time.Minute

type samlApplication struct {
	ID                             int64
	Name, EntityID, ACSURL, NameID string
	Certificate                    *string
	CreatedAt, UpdatedAt           time.Time
}

const samlApplicationColumns = `id, name, entity_id, acs_url, name_id, certificate, created_at, updated_at`

func (a *samlApplication) app() *saml.Application {
	return &saml.Application{Name: a.Name, EntityID: a.EntityID, ACSURL: a.ACSURL, NameID: a.NameID, Certificate: core.Deref(a.Certificate)}
}

func samlApplicationView(a samlApplication) M {
	return M{"id": a.ID, "name": a.Name, "entity_id": a.EntityID, "acs_url": a.ACSURL, "name_id": a.NameID, "certificate": a.Certificate, "created_at": httpx.Time(&a.CreatedAt), "updated_at": httpx.Time(&a.UpdatedAt)}
}

func (s *API) identityProvider(ctx context.Context) (*saml.IdentityProvider, error) {
	k, err := s.samlKeys(ctx)
	if err != nil {
		return nil, err
	}
	return saml.NewIdentityProvider(s.Cfg.ExternalURL, k, func(entityID string) (*saml.Application, error) {
		a, err := core.Row[samlApplication](ctx, s.Pool, `SELECT `+samlApplicationColumns+` FROM gitness_saml_applications WHERE entity_id = $1`, entityID)
		if err != nil || a == nil {
			return nil, err
		}
		return a.app(), nil
	}), nil
}

// samlProblem is a page: these addresses are opened by a browser, sent by an application.
func (s *API) samlProblem(c *C, status int, text string) error {
	h := c.W.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	c.W.WriteHeader(status)
	_, err := fmt.Fprintf(c.W, `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Sign-in refused</title><style>:root{color-scheme:light dark}body{font:16px system-ui,sans-serif;max-width:36rem;margin:15vh auto;padding:0 1rem}small{opacity:.7}</style></head><body><h1>Sign-in refused</h1><p>%s</p><p><small>%s</small></p></body></html>`,
		html.EscapeString(text), html.EscapeString(c.CID))
	return err
}

func (s *API) samlRefused(c *C, err error) error {
	slog.Warn("SAML request refused", "cid", c.CID, "error", err)
	switch {
	case errors.Is(err, saml.ErrUnknown):
		return s.samlProblem(c, 403, "This application isn't registered: an administrator adds it in the admin area.")
	case errors.Is(err, errFlow):
		return s.samlProblem(c, 400, "This sign-in is too old, or already used: start again from the application.")
	}
	return s.samlProblem(c, 400, "The request of the application isn't valid: start again from the application, or tell its administrator.")
}

// samlContinue sends the user back to the application, once they're signed in to gitness.
func (s *API) samlContinue(c *C) error {
	ctx, x, token := c.R.Context(), core.AuthOf(c), c.P.Str("request")
	var q saml.Request
	if err := s.seeFlow(ctx, token, &q); err != nil || q.EntityID == "" {
		if err != nil && !errors.Is(err, errFlow) {
			return err
		}
		return s.samlRefused(c, errFlow)
	}
	idp, err := s.identityProvider(ctx)
	if err != nil {
		return err
	}
	h := c.W.Header()
	h.Set("Cache-Control", "no-store")
	page := func() {
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", saml.FormPolicy)
	}
	u := x.User
	if u != nil && x.Session == nil { // an access token isn't someone in front of a browser
		return httpx.Forbidden("sign in with the interface to do this")
	}
	setup := u != nil && x.Setup != nil && x.Setup.Enforced
	if again := u != nil && q.Force && x.Session.CreatedAt.Before(q.At); u == nil || again || setup {
		if q.Passive {
			page()
			if err := idp.Refuse(c.W, c.R, &q); err != nil {
				h.Del("Content-Security-Policy")
				return s.samlRefused(c, err)
			}
			return nil
		}
		if setup { // the interface asks for the second factor
			return s.redirect(c, "/", nil)
		}
		to := url.Values{"back": {"/v1/saml/idp/continue?request=" + url.QueryEscape(token)}}
		if again {
			to.Set("again", "true")
		}
		return s.redirect(c, "/login", to)
	}
	if u.ConfirmedAt == nil {
		return s.samlProblem(c, 403, "Confirm your e-mail address first.")
	}
	if err := s.takeFlow(ctx, token, &q); err != nil { // once
		if errors.Is(err, errFlow) {
			return s.samlRefused(c, err)
		}
		return err
	}
	groups, err := s.UserGroups(ctx, u.ID)
	if err != nil {
		return err
	}
	tr := core.TrailOf(ctx)
	tr.Action, tr.Target = actionAssertion, q.EntityID
	page()
	if err := idp.Answer(c.W, c.R, &q, saml.Person{ID: strconv.FormatInt(u.ID, 10), Username: u.Username, Name: u.Name, Email: u.Email, Groups: groups.All, Since: x.Session.CreatedAt}); err != nil {
		h.Del("Content-Security-Policy")
		return s.samlRefused(c, err)
	}
	return nil
}

// samlForm reads the parameters of an application into it. Its metadata gives everything but the name.
func samlForm(c *C, a *samlApplication) error {
	if text := c.P.Str("metadata"); text != "" {
		m, err := saml.ReadApplication(text)
		if err != nil {
			return httpx.Invalid(M{"metadata": []string{err.Error()}})
		}
		a.EntityID, a.ACSURL, a.NameID, a.Certificate = m.EntityID, m.ACSURL, m.NameID, nil
		if m.Certificate != "" {
			a.Certificate = &m.Certificate
		}
	}
	for k, p := range map[string]*string{"name": &a.Name, "entity_id": &a.EntityID, "acs_url": &a.ACSURL, "name_id": &a.NameID} {
		if v := strings.TrimSpace(c.P.Str(k)); v != "" {
			*p = v
		}
	}
	if c.P.Has("certificate") {
		a.Certificate = nil
		if v := strings.TrimSpace(c.P.Str("certificate")); v != "" {
			a.Certificate = &v
		}
	}
	for _, x := range []struct{ name, value string }{{"name", a.Name}, {"entity_id", a.EntityID}, {"acs_url", a.ACSURL}} {
		if x.value == "" {
			return httpx.Missing(x.name)
		}
	}
	if len([]rune(a.Name)) > 255 {
		return httpx.Invalid(M{"name": []string{"is too long (maximum is 255 characters)"}})
	}
	if err := a.app().Check(); err != nil {
		return httpx.Invalid(err.Error())
	}
	if a.Certificate != nil { // always kept in PEM
		cert, err := saml.ReadCertificate(*a.Certificate)
		if err != nil {
			return err
		}
		a.Certificate = core.Ptr(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})))
	}
	return nil
}

func entityTaken(err error) error {
	if db.UniqueViolation(err) {
		return httpx.Invalid(M{"entity_id": []string{"has already been taken"}})
	}
	return err
}

// SAMLServerRoutes adds the identity provider, and the applications which use it.
func (s *API) SAMLServerRoutes() {
	const tag = "Identity provider"
	s.Add("GET", saml.IdentityMetadataPath, tag, "Describe gitness to the SAML applications", "", "", func(c *C) error {
		idp, err := s.identityProvider(c.R.Context())
		if err != nil {
			return err
		}
		return s.writeXML(c, idp.Describe())
	})
	sso := func(c *C) error {
		ctx := c.R.Context()
		idp, err := s.identityProvider(ctx)
		if err != nil {
			return err
		}
		q, err := idp.Read(c.R)
		if err != nil {
			return s.samlRefused(c, err)
		}
		token, err := s.keepFlow(ctx, q, time.Now().Add(samlRequestTTL))
		if err != nil {
			return err
		}
		c.W.Header().Set("Cache-Control", "no-store")
		c.W.Header().Set("Location", s.Cfg.ExternalURL+"/v1/saml/idp/continue?"+url.Values{"request": {token}}.Encode())
		c.W.WriteHeader(303) // a GET, which has the cookie of the session
		return nil
	}
	s.Add("GET", saml.IdentityLoginPath, tag, "Sign-in asked by a SAML application (HTTP-Redirect)", "SAMLRequest* string Request\nRelayState string Given back as it is", "Redirect", sso)
	s.Add("POST", saml.IdentityLoginPath, tag, "Sign-in asked by a SAML application (HTTP-POST)", "SAMLRequest* string Request\nRelayState string Given back as it is", "Redirect", sso)
	s.Add("GET", "/v1/saml/idp/continue", tag, "Send the user back to the SAML application", "request* string Sign-in", "", s.samlContinue)

	const admin = "Applications"
	s.Add("GET", "/v1/admin/saml", admin, "What the SAML applications need to know about gitness (administrators)", "", "SAMLServer", s.admin(func(c *C, _ *core.User) error {
		k, err := s.samlKeys(c.R.Context())
		if err != nil {
			return err
		}
		at := s.Cfg.ExternalURL
		return c.OK(M{"entity_id": at + saml.IdentityMetadataPath, "metadata_url": at + saml.IdentityMetadataPath, "sso_url": at + saml.IdentityLoginPath, "certificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: k.Cert.Raw})),
			"fingerprint": fmt.Sprintf("% X", sha256.Sum256(k.Cert.Raw)), "expires_at": httpx.Time(&k.Cert.NotAfter)})
	}))
	const base = "/v1/admin/saml/applications"
	const fields = "metadata string Metadata of the application, in XML: it gives the next ones\nentity_id string Entity ID of the application\nacs_url string Where the answers are posted (assertion consumer service)\nname_id persistent|email|username What identifies a user\ncertificate string Certificate of the application, in PEM: the assertions are encrypted for it"
	one := func(h func(c *C, a *samlApplication) error) httpx.Handler {
		return s.admin(func(c *C, _ *core.User) error {
			id, err := c.ID("application_id")
			if err != nil {
				return err
			}
			a, err := core.Row[samlApplication](c.R.Context(), s.Pool, `SELECT `+samlApplicationColumns+` FROM gitness_saml_applications WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if a == nil {
				return httpx.NotFound("Application")
			}
			core.TrailOf(c.R.Context()).Target = a.Name
			return h(c, a)
		})
	}
	s.Add("GET", base, admin, "The applications which sign in with gitness over SAML (administrators)", "", "SAMLApplication[]", s.admin(func(c *C, _ *core.User) error {
		list, err := core.Rows[samlApplication](c.R.Context(), s.Pool, `SELECT `+samlApplicationColumns+` FROM gitness_saml_applications ORDER BY lower(name), id`)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, samlApplicationView))
	}))
	s.Add("POST", base, admin, "Add a SAML application (administrators)", "name* string Name\n"+fields, "SAMLApplication", s.admin(func(c *C, _ *core.User) error {
		a := &samlApplication{NameID: "persistent"}
		if err := samlForm(c, a); err != nil {
			return err
		}
		out, err := core.Row[samlApplication](c.R.Context(), s.Pool, `INSERT INTO gitness_saml_applications (name, entity_id, acs_url, name_id, certificate) VALUES ($1, $2, $3, $4, $5) RETURNING `+samlApplicationColumns, a.Name, a.EntityID, a.ACSURL, a.NameID, a.Certificate)
		if err != nil {
			return entityTaken(err)
		}
		core.TrailOf(c.R.Context()).Target = a.Name
		return c.Created(samlApplicationView(*out))
	}))
	s.Add("GET", base+"/:application_id", admin, "A SAML application (administrators)", "", "SAMLApplication", one(func(c *C, a *samlApplication) error { return c.OK(samlApplicationView(*a)) }))
	s.Add("PUT", base+"/:application_id", admin, "Change a SAML application (administrators)", "name string Name\n"+fields, "SAMLApplication", one(func(c *C, a *samlApplication) error {
		if err := samlForm(c, a); err != nil {
			return err
		}
		out, err := core.Row[samlApplication](c.R.Context(), s.Pool, `UPDATE gitness_saml_applications SET name = $2, entity_id = $3, acs_url = $4, name_id = $5, certificate = $6, updated_at = now() WHERE id = $1 RETURNING `+samlApplicationColumns, a.ID, a.Name, a.EntityID, a.ACSURL, a.NameID, a.Certificate)
		if err != nil {
			return entityTaken(err)
		}
		if out == nil {
			return httpx.NotFound("Application")
		}
		return c.OK(samlApplicationView(*out))
	}))
	s.Add("DELETE", base+"/:application_id", admin, "Remove a SAML application: nobody signs in to it with gitness any more (administrators)", "", "", one(func(c *C, a *samlApplication) error {
		return s.deleted(c, "Application", `DELETE FROM gitness_saml_applications WHERE id = $1`, a.ID)
	}))
}
