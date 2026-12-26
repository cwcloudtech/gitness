package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/vault"
)

// vaultSettings is the HashiCorp Vault or the OpenBao of the instance.
type vaultSettings struct {
	URL                   string
	Token, TokenIV        string
	Insecure, Maintainers bool
	CreatedAt, UpdatedAt  time.Time
}

// theVault is nil when there's none.
func (s *API) theVault(ctx context.Context) (*vaultSettings, error) {
	return core.Row[vaultSettings](ctx, s.Pool, `SELECT url, token, token_iv, insecure, maintainers, created_at, updated_at FROM gitness_vault`)
}

func (s *API) vaultClient(v *vaultSettings) (*vault.Client, error) {
	token, err := s.Box.OpenGCM(v.Token, v.TokenIV)
	return vault.New(v.URL, token, v.Insecure), err
}

func (s *API) vaultView(ctx context.Context) (M, error) {
	v, err := s.theVault(ctx)
	if err != nil {
		return nil, err
	}
	type counts struct{ Projects, Groups, Instance int }
	n, err := core.Row[counts](ctx, s.Pool, `SELECT count(project_variable_id)::int projects, count(group_variable_id)::int AS groups, count(instance_variable_id)::int instance FROM gitness_vault_variables`)
	if err != nil {
		return nil, err
	}
	out := M{"configured": v != nil, "url": nil, "insecure": false, "maintainers": false, "created_at": nil, "updated_at": nil,
		"project_variables": n.Projects, "group_variables": n.Groups, "instance_variables": n.Instance}
	if v != nil {
		merge(out, M{"url": v.URL, "insecure": v.Insecure, "maintainers": v.Maintainers, "created_at": httpx.Time(&v.CreatedAt), "updated_at": httpx.Time(&v.UpdatedAt)})
	}
	return out, nil
}

// mayUseVault reports someone who can make a variable read Vault. The token of the instance reads
// everything in Vault: whoever writes a path can read what is there.
func mayUseVault(v *vaultSettings, u *core.User) bool {
	return v != nil && u != nil && (u.Admin || v.Maintainers)
}

// allowVault checks a variable before it's written. An administrator chooses which ones read Vault, then
// whoever manages the variable can change its path.
func (s *API) allowVault(ctx context.Context, u *core.User, old, v variable) error {
	if !v.Vault || old.Vault {
		return nil
	}
	set, err := s.theVault(ctx)
	switch {
	case err != nil:
		return err
	case set == nil:
		return httpx.Invalid(M{"vault": []string{"no Vault is set in the administration"}})
	case !mayUseVault(set, u):
		return httpx.Forbidden("403 Forbidden - only an administrator can make a variable read Vault")
	}
	return nil
}

// markVault keeps or forgets that the value of a variable is a path. column is the one of its kind.
func markVault(ctx context.Context, q db.Q, column string, id int64, on bool) error {
	sql := `DELETE FROM gitness_vault_variables WHERE ` + column + ` = $1`
	if on {
		sql = `INSERT INTO gitness_vault_variables (` + column + `) VALUES ($1) ON CONFLICT (` + column + `) DO NOTHING`
	}
	_, err := q.Exec(ctx, sql, id)
	return err
}

// fromVault replaces the paths by the secrets, just before a job gets its variables. The ones that
// another variable hides aren't read.
func (s *API) fromVault(ctx context.Context, l varList) error {
	last := map[string]int{}
	for i, v := range l {
		last[v.Key] = i
	}
	var client *vault.Client
	read := map[string]map[string]any{}
	for i := range l {
		v := &l[i]
		if !v.vault || last[v.Key] != i {
			continue
		}
		problem := func(err error) error {
			return core.InputError("The CI/CD variable " + v.Key + " can't be read in Vault, at " + v.Value + ": " + err.Error())
		}
		path, err := vault.ParsePath(v.Value)
		if err != nil {
			return problem(err)
		}
		if client == nil {
			set, err := s.theVault(ctx)
			if err != nil {
				return err
			}
			if set == nil {
				return problem(errors.New("no Vault is set"))
			}
			if client, err = s.vaultClient(set); err != nil {
				return err
			}
		}
		data, known := read[path.Secret]
		if !known {
			if data, err = client.Read(ctx, path.Secret); err != nil {
				return problem(err)
			}
			read[path.Secret] = data
		}
		value, err := vault.Text(data, path.Entry)
		if err != nil {
			return problem(err)
		}
		v.Value = value
	}
	return nil
}

// secretError is why a job can't get its secrets.
type secretError struct{ error }

// noSecret ends such a job. The reason is in its log when whoever wrote the path can do something about it.
func (s *API) noSecret(ctx context.Context, b *build, err secretError) error {
	slog.Warn("a job has no secret", "job", b.ID, "error", err.error)
	said := "Vault can't be read: the logs of the server tell more"
	if why := core.InputError(""); errors.As(err.error, &why) {
		said = string(why)
	}
	if _, err := s.appendTrace(ctx, b, 0, []byte("\x1b[31;1mERROR: "+said+"\x1b[0;m\n")); err != nil {
		return err
	}
	return s.dropJob(ctx, b, "secrets_provider_not_found")
}

// VaultRoutes adds the Vault of the instance.
func (s *API) VaultRoutes() {
	const tag = "Vault"
	show := func(c *C) error {
		v, err := s.vaultView(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	s.Add("GET", "/v1/vault", tag, "Whether the caller can make a CI/CD variable read Vault", "", "VaultAccess", s.signedIn(func(c *C, u *core.User) error {
		v, err := s.theVault(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"configured": v != nil, "allowed": mayUseVault(v, u)})
	}))
	s.Add("GET", "/v1/admin/vault", tag, "The HashiCorp Vault or the OpenBao of the instance, without its token (administrators)", "", "Vault", s.admin(func(c *C, _ *core.User) error { return show(c) }))
	s.Add("PUT", "/v1/admin/vault", tag, "Set the Vault whose secrets the CI/CD variables can read. The token is tried first (administrators)", "url string Address, required the first time\ntoken string Token, such as a root one: the stored one is kept without it\ninsecure boolean Accept a certificate which can't be checked\nmaintainers boolean Let the maintainers make their own variables read Vault: they can then read everything the token can", "Vault", s.admin(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		old, err := s.theVault(ctx)
		if err != nil {
			return err
		}
		x, token := core.Deref(old), strings.TrimSpace(c.P.Str("token"))
		if c.P.Has("url") {
			if x.URL, err = vault.Address(c.P.Str("url")); err != nil {
				return httpx.Invalid("url: " + err.Error())
			}
		}
		if x.URL == "" {
			return httpx.Missing("url")
		}
		x.Insecure, x.Maintainers = c.P.Bool("insecure", x.Insecure), c.P.Bool("maintainers", x.Maintainers)
		switch {
		case token != "":
			x.Token, x.TokenIV = s.Box.SealGCM(token)
		case old == nil:
			return httpx.Missing("token")
		case x.URL != old.URL:
			return httpx.Invalid("the address has changed: type the token again")
		}
		if token != "" || x.Insecure != old.Insecure {
			client, err := s.vaultClient(&x)
			if err != nil {
				return err
			}
			if err := client.Check(ctx); err != nil {
				return httpx.Invalid(err.Error())
			}
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_vault (url, token, token_iv, insecure, maintainers) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (id) DO UPDATE SET url = $1, token = $2, token_iv = $3, insecure = $4, maintainers = $5, updated_at = now()`, x.URL, x.Token, x.TokenIV, x.Insecure, x.Maintainers); err != nil {
			return err
		}
		s.Notify("[SECURITY] :closed_lock_with_key: Vault set, user = " + u.Username)
		return show(c)
	}))
	s.Add("POST", "/v1/admin/vault/test", tag, "Try the address and the token (administrators)", "", "", s.admin(func(c *C, _ *core.User) error {
		v, err := s.theVault(c.R.Context())
		if err != nil {
			return err
		}
		if v == nil {
			return httpx.NotFound("Vault")
		}
		client, err := s.vaultClient(v)
		if err != nil {
			return err
		}
		if err := client.Check(c.R.Context()); err != nil {
			return httpx.Invalid(err.Error())
		}
		return c.NoContent()
	}))
	s.Add("DELETE", "/v1/admin/vault", tag, "Forget the Vault and its token, and delete all the CI/CD variables which read it (administrators)", "", "", s.admin(func(c *C, u *core.User) error {
		ctx, deleted := c.R.Context(), int64(0)
		err := s.Tx(ctx, func(tx pgx.Tx) error {
			// No variable is added in the meantime: each one refers to this row.
			gone, err := core.One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM gitness_vault FOR UPDATE)`)
			if err != nil {
				return err
			}
			if !gone {
				return httpx.NotFound("Vault")
			}
			for table, column := range map[string]string{"ci_variables": "project_variable_id", "ci_group_variables": "group_variable_id", "ci_instance_variables": "instance_variable_id"} {
				t, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE id IN (SELECT `+column+` FROM gitness_vault_variables WHERE `+column+` IS NOT NULL)`)
				if err != nil {
					return err
				}
				deleted += t.RowsAffected()
			}
			_, err = tx.Exec(ctx, `DELETE FROM gitness_vault`)
			return err
		})
		if err != nil {
			return err
		}
		s.Notify(fmt.Sprintf("[SECURITY] :wastebasket: Vault removed, variables deleted = %d, user = %s", deleted, u.Username))
		return c.NoContent()
	}))
}
