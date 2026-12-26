package api

import (
	"context"
	"slices"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/httpx"
)

// appOwner tells who made an application, for the ones who are asked to accept it.
func (s *API) appOwner(ctx context.Context, a *core.OAuthApp) (any, error) {
	if a.OwnerID == nil {
		return nil, nil
	}
	if core.Deref(a.OwnerType) == "User" {
		u, err := s.UserByID(ctx, *a.OwnerID)
		if err != nil || u == nil {
			return nil, err
		}
		return M{"kind": "user", "name": u.Name, "path": u.Username, "web_url": s.WebURL("%s", u.Username)}, nil
	}
	path, err := core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT path FROM routes WHERE source_type = 'Namespace' AND source_id = $1), '')`, *a.OwnerID)
	if err != nil || path == "" {
		return nil, err
	}
	return M{"kind": "group", "name": path, "path": path, "web_url": s.WebURL("groups/%s", path)}, nil
}

// applicationView has the names of GitLab's API.
func applicationView(a core.OAuthApp) M {
	return M{"id": a.ID, "application_id": a.UID, "application_name": a.Name, "callback_url": a.RedirectURI, "confidential": a.Confidential, "trusted": a.Trusted, "scopes": strings.Fields(a.Scopes),
		"owner_type": map[string]any{"User": "user", "Namespace": "group"}[core.Deref(a.OwnerType)], "owner_id": a.OwnerID, "created_at": httpx.Time(a.CreatedAt)}
}

func newSecret() string { return crypt.RandomToken("gloas-", 64) }

// applicationForm reads the parameters of an application into it.
func applicationForm(c *C, a *core.OAuthApp, instance bool) error {
	if c.P.Has("name") || a.ID == 0 {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		if len([]rune(name)) > 255 {
			return httpx.Invalid(M{"name": []string{"is too long (maximum is 255 characters)"}})
		}
		a.Name = name
	}
	if c.P.Has("redirect_uri") || a.ID == 0 {
		uris, err := redirectURIs(c.P.Str("redirect_uri"))
		if err != nil {
			return err
		}
		a.RedirectURI = uris
	}
	if c.P.Has("scopes") || a.ID == 0 {
		scopes := []string{}
		for _, v := range c.P.List("scopes") { // a list, or GitLab's text with spaces
			for _, x := range strings.Fields(v) {
				if !slices.Contains(OAuthScopes, x) {
					return httpx.Invalid(M{"scopes": []string{"doesn't match configured on the server: " + x}})
				}
				if !slices.Contains(scopes, x) {
					scopes = append(scopes, x)
				}
			}
		}
		if len(scopes) == 0 {
			return httpx.Missing("scopes")
		}
		a.Scopes = strings.Join(scopes, " ")
	}
	a.Confidential = c.P.Bool("confidential", a.Confidential)
	if instance {
		a.Trusted = c.P.Bool("trusted", a.Trusted)
	}
	return nil
}

// appScope is whose applications a route manages.
type appScope struct {
	owner     *int64
	ownerType *string
	org       int64
	// all: the administrators see and change every application.
	all bool
}

func (x appScope) where() *core.Where {
	w := &core.Where{}
	switch {
	case x.all:
		w.Add("true")
	case x.owner == nil:
		w.Add("owner_id IS NULL")
	default:
		w.Add("owner_id = ? AND owner_type = ?", *x.owner, *x.ownerType)
	}
	return w
}

// applicationRoutes adds the same routes for each kind of owner.
func (s *API) applicationRoutes(base, whose string, with func(h func(c *C, x appScope) error) httpx.Handler) {
	const tag = "Applications"
	instance := base == "/applications"
	fields := "\nconfidential boolean The application can keep its secret: false for the one of a phone or of a web page"
	if instance {
		fields += "\ntrusted boolean The users aren't asked to accept it"
	}
	one := func(h func(c *C, x appScope, a *core.OAuthApp) error) httpx.Handler {
		return with(func(c *C, x appScope) error {
			id, err := c.ID("application_id")
			if err != nil {
				return err
			}
			w := x.where()
			w.Add("id = ?", id)
			list, err := s.OAuthApps(c.R.Context(), w)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				return httpx.NotFound("Application")
			}
			core.TrailOf(c.R.Context()).Target = list[0].Name
			return h(c, x, &list[0])
		})
	}
	s.Add("GET", base, tag, "The applications "+whose+" which sign in with gitness (OAuth2, OpenID Connect)", "", "Application[]", with(func(c *C, x appScope) error {
		w := x.where()
		if instance && c.P.Bool("instance_only", false) {
			w.Add("owner_id IS NULL")
		}
		list, err := s.OAuthApps(c.R.Context(), w)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, applicationView))
	}))
	s.Add("POST", base, tag, "Add an application "+whose+": its secret is only shown once", "name* string Name, shown to the users\nredirect_uri* string Return addresses, one per line\nscopes* string What it may ask, separated by spaces: openid, profile, email, read_user, api…"+fields, "Application", with(func(c *C, x appScope) error {
		a := &core.OAuthApp{Confidential: true}
		if err := applicationForm(c, a, instance); err != nil {
			return err
		}
		secret := newSecret()
		id, err := core.One[int64](c.R.Context(), s.Pool, `INSERT INTO oauth_applications (name, uid, secret, redirect_uri, scopes, owner_id, owner_type, trusted, confidential, expire_access_tokens, organization_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, true, $10, now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC') RETURNING id`,
			a.Name, crypt.SHA256Hex(crypt.RandomToken("", 64)), core.OAuthDigest(secret), a.RedirectURI, a.Scopes, x.owner, x.ownerType, a.Trusted, a.Confidential, x.org)
		if err != nil {
			return err
		}
		w := &core.Where{}
		w.Add("id = ?", id)
		list, err := s.OAuthApps(c.R.Context(), w)
		if err != nil {
			return err
		}
		core.TrailOf(c.R.Context()).Target = a.Name
		return c.Created(merge(applicationView(list[0]), M{"secret": secret}))
	}))
	s.Add("GET", base+"/:application_id", tag, "An application "+whose, "", "Application", one(func(c *C, _ appScope, a *core.OAuthApp) error { return c.OK(applicationView(*a)) }))
	s.Add("PUT", base+"/:application_id", tag, "Change an application "+whose, "name string Name\nredirect_uri string Return addresses, one per line\nscopes string What it may ask, separated by spaces"+fields, "Application", one(func(c *C, _ appScope, a *core.OAuthApp) error {
		if err := applicationForm(c, a, instance); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE oauth_applications SET name = $2, redirect_uri = $3, scopes = $4, confidential = $5, trusted = $6, updated_at = now() AT TIME ZONE 'UTC' WHERE id = $1`,
			a.ID, a.Name, a.RedirectURI, a.Scopes, a.Confidential, a.Trusted); err != nil {
			return err
		}
		return c.OK(applicationView(*a))
	}))
	s.Add("POST", base+"/:application_id/renew-secret", tag, "Give an application "+whose+" a new secret: the old one stops working at once", "", "Application", one(func(c *C, _ appScope, a *core.OAuthApp) error {
		secret := newSecret()
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE oauth_applications SET secret = $2, updated_at = now() AT TIME ZONE 'UTC' WHERE id = $1`, a.ID, core.OAuthDigest(secret)); err != nil {
			return err
		}
		return c.OK(merge(applicationView(*a), M{"secret": secret}))
	}))
	s.Add("DELETE", base+"/:application_id", tag, "Remove an application "+whose+": its tokens stop working", "", "", one(func(c *C, _ appScope, a *core.OAuthApp) error {
		return s.deleted(c, "Application", `DELETE FROM oauth_applications WHERE id = $1`, a.ID)
	}))
}

// ApplicationRoutes adds the applications of the instance, of the groups and of the users, and what a user accepted.
func (s *API) ApplicationRoutes() {
	const tag = "Applications"
	s.applicationRoutes("/applications", "of the instance (administrators)", func(h func(c *C, x appScope) error) httpx.Handler {
		return s.admin(func(c *C, u *core.User) error { return h(c, appScope{all: true, org: u.OrganizationID}) })
	})
	s.applicationRoutes("/v1/groups/:id/applications", "of a group", func(h func(c *C, x appScope) error) httpx.Handler {
		return s.group(core.Owner, func(c *C, g *Group) error {
			return h(c, appScope{owner: &g.ID, ownerType: core.Ptr("Namespace"), org: g.User.OrganizationID})
		})
	})
	s.applicationRoutes("/v1/user/applications", "of mine", func(h func(c *C, x appScope) error) httpx.Handler {
		return s.signedIn(func(c *C, u *core.User) error {
			if c.R.Method == "POST" && !u.Admin {
				open, err := core.One[bool](c.R.Context(), s.Pool, `SELECT coalesce((SELECT user_oauth_applications FROM application_settings ORDER BY id DESC LIMIT 1), true)`)
				if err != nil {
					return err
				}
				if !open {
					return httpx.Forbidden("the users can't register applications on this instance")
				}
			}
			return h(c, appScope{owner: &u.ID, ownerType: core.Ptr("User"), org: u.OrganizationID})
		})
	})
	s.Add("GET", "/v1/user/authorized_applications", tag, "The applications I accepted", "", "AuthorizedApplication[]", s.signedIn(func(c *C, u *core.User) error {
		type row struct {
			ID        int64
			Name      string
			Scopes    []string
			Since     string
			Tokens    int
			OwnerID   *int64
			OwnerType *string
		}
		list, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT a.id, a.name, array_agg(DISTINCT coalesce(t.scopes, '')) AS scopes, to_char(min(t.created_at), 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS since, count(*)::int AS tokens, a.owner_id, a.owner_type
			FROM oauth_access_tokens t JOIN oauth_applications a ON a.id = t.application_id WHERE t.resource_owner_id = $1 AND t.revoked_at IS NULL GROUP BY a.id ORDER BY a.name, a.id`, u.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, x := range list {
			scopes := []string{}
			for _, v := range x.Scopes {
				for _, y := range strings.Fields(v) {
					if !slices.Contains(scopes, y) {
						scopes = append(scopes, y)
					}
				}
			}
			owner, err := s.appOwner(c.R.Context(), &core.OAuthApp{OwnerID: x.OwnerID, OwnerType: x.OwnerType})
			if err != nil {
				return err
			}
			out = append(out, M{"id": x.ID, "name": x.Name, "scopes": scopes, "authorized_at": x.Since, "owner": owner})
		}
		return httpx.Slice(c, out)
	}))
	s.Add("DELETE", "/v1/user/authorized_applications/:application_id", tag, "Take back what an application got from me", "", "", s.signedIn(func(c *C, u *core.User) error {
		id, err := c.ID("application_id")
		if err != nil {
			return err
		}
		n, err := s.RevokeOAuth(c.R.Context(), id, u.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return httpx.NotFound("Application")
		}
		return c.NoContent()
	}))
}
