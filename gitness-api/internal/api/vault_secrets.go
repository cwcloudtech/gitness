package api

import (
	"errors"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/vault"
)

const (
	minWrap = time.Minute
	maxWrap = 30 * 24 * time.Hour
)

// withVault opens the Vault of the instance for an administrator, and tells what it refuses.
func (s *API) withVault(h func(c *C, v *vault.Client) error) httpx.Handler {
	return s.admin(func(c *C, _ *core.User) error {
		c.W.Header().Set("Cache-Control", "no-store")
		set, err := s.theVault(c.R.Context())
		if err != nil {
			return err
		}
		if set == nil {
			return httpx.NotFound("Vault")
		}
		client, err := s.vaultClient(set)
		if err != nil {
			return err
		}
		err = h(c, client)
		var why *vault.Error
		var told *httpx.Error
		switch {
		case err == nil || errors.As(err, &told):
			return err
		case errors.As(err, &why) && why.Status == 404:
			return httpx.NotFound("Secret")
		case errors.Is(err, vault.ErrExists), errors.Is(err, vault.ErrChanged):
			return httpx.Conflict(sentence(err))
		}
		return httpx.Invalid(sentence(err))
	})
}

// sentence is an error as the interface shows it.
func sentence(err error) string {
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:]
}

// secretPath is the path a request is about, which the audit trail keeps.
func secretPath(c *C, needed bool) (string, error) {
	path, err := vault.Place(c.P.Str("path"))
	if err != nil {
		return "", httpx.Invalid("path: " + err.Error())
	}
	if path == "" && needed {
		return "", httpx.Missing("path")
	}
	core.TrailOf(c.R.Context()).Target = "/" + path
	return path, nil
}

func entryViews(list []vault.Entry) []M {
	out := []M{}
	for _, e := range list {
		out = append(out, M{"key": e.Key, "value": e.Value, "json": e.JSON})
	}
	return out
}

func secretView(x *vault.Secret) M {
	out := M{"path": x.Path, "entries": entryViews(x.Entries), "versioned": x.Versioned, "version": nil, "deleted": x.Deleted, "updated_at": nil}
	if x.Versioned {
		out["version"], out["updated_at"] = x.Version, x.UpdatedAt
	}
	return out
}

func readEntries(c *C) ([]vault.Entry, error) {
	var out []vault.Entry
	for _, p := range c.P.Maps("entries") {
		key := strings.TrimSpace(p.Str("key"))
		if key == "" || len(key) > 255 {
			return nil, httpx.Invalid("entries: each one needs a key (255 characters at most)")
		}
		if slices.ContainsFunc(out, func(e vault.Entry) bool { return e.Key == key }) {
			return nil, httpx.Invalid("entries: " + key + " is there twice")
		}
		out = append(out, vault.Entry{Key: key, Value: p.Str("value"), JSON: p.Bool("json", false)})
	}
	return out, nil
}

// VaultSecretRoutes lets the administrators browse and change the secrets, and share one once.
func (s *API) VaultSecretRoutes() {
	const (
		tag   = "Vault"
		entry = "entries object[] Entries, such as [{\"key\": \"access_key\", \"value\": \"...\"}]. With \"json\": true, the value is JSON rather than a text"
	)
	s.Add("GET", "/v1/admin/vault/tree", tag, "List a folder of the Vault, or its KV engines (administrators)", "path string Folder, such as /secrets/team/: the engines without it", "VaultItem[]", s.withVault(func(c *C, v *vault.Client) error {
		path, err := secretPath(c, false)
		if err != nil {
			return err
		}
		list, err := v.Browse(c.R.Context(), path)
		if err != nil {
			return err
		}
		out := []M{}
		for _, x := range list {
			out = append(out, M{"name": x.Name, "path": x.Path, "folder": x.Folder, "description": x.Description})
		}
		return c.OK(out)
	}))
	s.Add("GET", actionSecret[len("GET "):], tag, "Read a secret of the Vault: the audit trail tells it (administrators)", "path* string Secret, such as /secrets/team/shop", "VaultSecret", s.withVault(func(c *C, v *vault.Client) error {
		core.TrailOf(c.R.Context()).Action = actionSecret
		path, err := secretPath(c, true)
		if err != nil {
			return err
		}
		x, err := v.Open(c.R.Context(), path)
		if err != nil {
			return err
		}
		return c.OK(secretView(x))
	}))
	s.Add("PUT", "/v1/admin/vault/secret", tag, "Add, change or remove entries of a secret, without touching the others (administrators)", "path* string Secret, such as /secrets/team/shop\n"+entry+"\nremove string[] Keys of the entries to remove\ncreate boolean Make a new secret: refused if there is already one", "VaultSecret", s.withVault(func(c *C, v *vault.Client) error {
		path, err := secretPath(c, true)
		if err != nil {
			return err
		}
		set, err := readEntries(c)
		if err != nil {
			return err
		}
		x, err := v.Save(c.R.Context(), path, set, c.P.List("remove"), c.P.Bool("create", false))
		if err != nil {
			return err
		}
		return c.OK(secretView(x))
	}))
	s.Add("DELETE", "/v1/admin/vault/secret", tag, "Delete a secret of the Vault with all its versions: it can't be undone (administrators)", "path* string Secret, such as /secrets/team/shop", "", s.withVault(func(c *C, v *vault.Client) error {
		path, err := secretPath(c, true)
		if err != nil {
			return err
		}
		if err := v.Remove(c.R.Context(), path); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", "/v1/admin/vault/wrap", tag, "Make a one-time secret: a token which reads it once, before it expires (administrators)", "path string Secret to share. Without it, the entries below are shared\nkeys string[] Only these entries of the secret\n"+entry+"\nttl* integer Lifetime in seconds, from 60 to 2592000 (30 days)", "VaultWrap", s.withVault(func(c *C, v *vault.Client) error {
		ctx := c.R.Context()
		ttl := time.Duration(min(c.P.Int64("ttl", 0), 1<<30)) * time.Second
		if ttl < minWrap || ttl > maxWrap {
			return httpx.Invalid("ttl: must be from 60 seconds to 30 days")
		}
		list, err := readEntries(c)
		if err != nil {
			return err
		}
		if c.P.Str("path") != "" {
			path, err := secretPath(c, true)
			if err != nil {
				return err
			}
			x, err := v.Open(ctx, path)
			if err != nil {
				return err
			}
			list = x.Entries
			if keys := c.P.List("keys"); c.P.Has("keys") {
				list = slices.DeleteFunc(list, func(e vault.Entry) bool { return !slices.Contains(keys, e.Key) })
			}
		}
		end := time.Now().Add(ttl)
		token, err := v.Wrap(ctx, list, ttl)
		if err != nil {
			return err
		}
		return c.Created(M{"token": token, "expires_at": httpx.Time(&end)})
	}))
	s.Add("POST", "/v1/admin/vault/unwrap", tag, "Read a one-time secret. Nobody can read it again (administrators)", "token* string Token of the one-time secret", "VaultEntry[]", s.withVault(func(c *C, v *vault.Client) error {
		list, err := v.Unwrap(c.R.Context(), strings.TrimSpace(c.P.Str("token")))
		if err != nil {
			return err
		}
		return c.OK(entryViews(list))
	}))
}
