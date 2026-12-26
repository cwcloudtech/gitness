package api

import (
	"context"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/vault"
)

// SettingRoutes adds the CI variables, the webhooks, the deploy keys and the deploy tokens.
func (s *API) SettingRoutes() {
	s.variableRoutes()
	s.hookRoutes()
	s.deployKeyRoutes()
	s.deployTokenRoutes()
}

type variable struct {
	ID               int64
	Key              string
	Encrypted        *string
	EncryptedSalt    *string
	EncryptedIV      *string `db:"encrypted_iv"`
	VariableType     int
	Protected        bool
	Masked, Raw      bool
	Hidden           bool
	EnvironmentScope string
	Description      *string
	Vault            bool   // the value is a path in Vault
	Value            string `db:"-"`
}

const variableCols = `id, key, encrypted_value AS encrypted, encrypted_value_salt AS encrypted_salt, encrypted_value_iv AS encrypted_iv, variable_type, protected, masked, raw, hidden, environment_scope, description`

// vaultColumn is the column of gitness_vault_variables for a table.
var vaultColumn = map[string]string{"ci_variables": "project_variable_id", "ci_group_variables": "group_variable_id", "ci_instance_variables": "instance_variable_id"}

// Variables are the CI variables of a project or of a group, decrypted.
func (s *API) Variables(ctx context.Context, col string, id int64) ([]variable, error) {
	table := "ci_variables"
	if col == "group_id" {
		table = "ci_group_variables"
	}
	list, err := core.Rows[variable](ctx, s.Pool, `SELECT `+variableCols+`, id IN (SELECT `+vaultColumn[table]+` FROM gitness_vault_variables WHERE `+vaultColumn[table]+` IS NOT NULL) AS vault FROM `+table+` WHERE `+col+` = $1 ORDER BY key, id`, id)
	for i := range list {
		if v := &list[i]; v.Encrypted != nil {
			if v.Value, err = s.Box.OpenSalted(*v.Encrypted, core.Deref(v.EncryptedIV), core.Deref(v.EncryptedSalt)); err != nil {
				return nil, err
			}
		}
	}
	return list, err
}

// InstanceVariables are the CI variables of the whole instance.
func (s *API) InstanceVariables(ctx context.Context) ([]variable, error) {
	list, err := core.Rows[variable](ctx, s.Pool, `SELECT id, key, encrypted_value AS encrypted, NULL::text encrypted_salt, encrypted_value_iv AS encrypted_iv, variable_type, protected, masked, raw, coalesce((to_jsonb(v)->>'hidden')::boolean, false) AS hidden, '*' environment_scope, description, EXISTS (SELECT 1 FROM gitness_vault_variables x WHERE x.instance_variable_id = v.id) AS vault FROM ci_instance_variables v ORDER BY key`)
	for i := range list {
		if v := &list[i]; v.Encrypted != nil {
			if v.Value, err = s.Box.OpenGCM(*v.Encrypted, core.Deref(v.EncryptedIV)); err != nil {
				return nil, err
			}
		}
	}
	return list, err
}

func (v variable) view() M {
	var value any = v.Value
	if v.Hidden && !v.Vault { // a path isn't a secret
		value = nil
	}
	return M{"variable_type": map[int]string{1: "env_var", 2: "file"}[v.VariableType], "key": v.Key, "value": value, "hidden": v.Hidden, "protected": v.Protected, "masked": v.Masked, "raw": v.Raw, "environment_scope": v.EnvironmentScope, "description": v.Description, "vault": v.Vault}
}

var (
	keyRe    = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	maskable = regexp.MustCompile(`^\S{8,}$`)
)

// readVariable reads the parameters of a variable over the ones it has.
func readVariable(c *C, v variable) (variable, error) {
	if c.P.Has("key") && v.Key == "" {
		v.Key = c.P.Str("key")
	}
	if name := c.P.Str("new_key"); name != "" && v.ID != 0 {
		v.Key = name
	}
	if !keyRe.MatchString(v.Key) || len(v.Key) > 255 {
		return v, httpx.Invalid(M{"key": []string{"can contain only letters, digits and '_'."}})
	}
	if c.P.Has("value") {
		v.Value = c.P.Str("value")
	}
	if t := c.P.Str("variable_type"); t != "" {
		v.VariableType = map[string]int{"env_var": 1, "file": 2}[t]
	}
	if v.VariableType == 0 {
		v.VariableType = 1
	}
	v.Protected, v.Masked, v.Raw = c.P.Bool("protected", v.Protected), c.P.Bool("masked", v.Masked), c.P.Bool("raw", v.Raw)
	if c.P.Bool("masked_and_hidden", false) {
		v.Masked, v.Hidden = true, true
	}
	if e := c.P.Str("environment_scope"); e != "" {
		v.EnvironmentScope = e
	}
	if v.EnvironmentScope == "" {
		v.EnvironmentScope = "*"
	}
	if c.P.Has("description") {
		v.Description = c.P.StrPtr("description")
	}
	was := v.Vault
	v.Vault = c.P.Bool("vault", was)
	if was != v.Vault && !c.P.Has("value") {
		return v, httpx.Missing("value")
	}
	if was && !v.Vault { // another value: it's hidden only if asked, or if nothing is said
		v.Hidden = c.P.Bool("masked_and_hidden", !c.P.Has("masked"))
	}
	if v.Vault {
		if c.P.Has("protected") && !v.Protected {
			return v, httpx.Invalid(M{"protected": []string{"must be true: only the protected branches and tags read Vault"}})
		}
		if _, err := vault.ParsePath(v.Value); err != nil {
			return v, httpx.Invalid(M{"value": []string{err.Error()}})
		}
		if c.P.Has("masked") && !v.Masked {
			return v, httpx.Invalid(M{"masked": []string{"must be true: a secret of Vault is always masked and hidden"}})
		}
		v.Masked, v.Hidden = true, true
		v.Protected, v.Raw = true, true // a secret may have a $
		return v, nil
	}
	if v.Masked && !maskable.MatchString(v.Value) {
		return v, httpx.Invalid(M{"value": []string{"is invalid"}})
	}
	return v, nil
}

const variableFields = "variable_type env_var|file Type\nprotected boolean Only for the protected branches and tags\nmasked boolean Hidden in the job logs\nmasked_and_hidden boolean Hidden in the job logs and in the settings\nraw boolean Without the expansion of the $variables\nenvironment_scope string Environment (default: *)\ndescription string Description\nvault boolean The value is a path in the Vault of the instance and its entry, such as /secrets/team/shop:access_key. It is always protected, masked and hidden: only its path is shown"

// saveVariable runs the query which writes a variable, and keeps whether its value is a path in Vault.
func (s *API) saveVariable(ctx context.Context, table string, v variable, sql string, args ...any) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			return err
		}
		return markVault(ctx, tx, vaultColumn[table], id, v.Vault)
	})
}

func (s *API) variableRoutes() {
	table := func(o *owner) string {
		if o.group != nil {
			return "ci_group_variables"
		}
		return "ci_variables"
	}
	find := func(c *C, o *owner) (*variable, error) {
		list, err := s.Variables(c.R.Context(), o.col(), o.id())
		if err != nil {
			return nil, err
		}
		scope, found := c.P.Map("filter").Str("environment_scope"), []variable{}
		for _, v := range list {
			if v.Key == c.Param("key") && (scope == "" || v.EnvironmentScope == scope) {
				found = append(found, v)
			}
		}
		switch len(found) {
		case 0:
			return nil, httpx.NotFound("Variable")
		case 1:
			return &found[0], nil
		}
		return nil, httpx.Conflict("There are multiple variables with provided parameters. Please use 'filter[environment_scope]'")
	}
	s.owned("GET", "/variables", "CI variables", "List the CI variables", "", "Variable[]", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		list, err := s.Variables(c.R.Context(), o.col(), o.id())
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, variable.view))
	})
	s.owned("GET", "/variables/:key", "CI variables", "A CI variable", "filter[environment_scope] string Environment, when the name is used several times", "Variable", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		v, err := find(c, o)
		if err != nil {
			return err
		}
		return c.OK(v.view())
	})
	s.owned("POST", "/variables", "CI variables", "Create a CI variable", "key* string Name\nvalue* string Value\n"+variableFields, "Variable", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		v, err := readVariable(c, variable{})
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		if err := s.allowVault(ctx, o.user(), variable{}, v); err != nil {
			return err
		}
		enc, iv, salt := s.Box.SealSalted(v.Value)
		if err := s.saveVariable(ctx, table(o), v, `INSERT INTO `+table(o)+` (key, encrypted_value, encrypted_value_salt, encrypted_value_iv, `+o.col()+`, variable_type, protected, masked, raw, hidden, environment_scope, description`+createdCols(o)+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12`+createdVals(o)+`) RETURNING id`,
			v.Key, enc, salt, iv, o.id(), v.VariableType, v.Protected, v.Masked, v.Raw, v.Hidden, v.EnvironmentScope, v.Description); err != nil {
			if db.UniqueViolation(err) {
				return httpx.Invalid(M{"key": []string{"(" + v.Key + ") has already been taken"}})
			}
			return err
		}
		return c.Created(v.view())
	})
	s.owned("PUT", "/variables/:key", "CI variables", "Change a CI variable", "new_key string New name\nvalue string Value\nfilter[environment_scope] string Environment, when the name is used several times\n"+variableFields, "Variable", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		old, err := find(c, o)
		if err != nil {
			return err
		}
		v, err := readVariable(c, *old)
		if err != nil {
			return err
		}
		ctx := c.R.Context()
		if err := s.allowVault(ctx, o.user(), *old, v); err != nil {
			return err
		}
		enc, iv, salt := s.Box.SealSalted(v.Value)
		if err := s.saveVariable(ctx, table(o), v, `UPDATE `+table(o)+` SET key = $11, encrypted_value = $2, encrypted_value_salt = $3, encrypted_value_iv = $4, variable_type = $5, protected = $6, masked = $7, raw = $8, environment_scope = $9, description = $10, hidden = $12 WHERE id = $1 RETURNING id`,
			v.ID, enc, salt, iv, v.VariableType, v.Protected, v.Masked, v.Raw, v.EnvironmentScope, v.Description, v.Key, v.Hidden); err != nil {
			if db.UniqueViolation(err) {
				return httpx.Invalid(M{"key": []string{"(" + v.Key + ") has already been taken"}})
			}
			return err
		}
		return c.OK(v.view())
	})
	s.owned("DELETE", "/variables/:key", "CI variables", "Delete a CI variable", "filter[environment_scope] string Environment, when the name is used several times", "", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		v, err := find(c, o)
		if err != nil {
			return err
		}
		return s.deleted(c, "Variable", `DELETE FROM `+table(o)+` WHERE id = $1`, v.ID)
	})

	instance := func(c *C) (*variable, error) {
		list, err := s.InstanceVariables(c.R.Context())
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].Key == c.Param("key") {
				return &list[i], nil
			}
		}
		return nil, httpx.NotFound("Instance Variable")
	}
	view := func(v variable) M {
		m := v.view()
		delete(m, "environment_scope")
		return m
	}
	s.Add("GET", "/admin/ci/variables", "Administration", "List the CI variables of the instance", "", "Variable[]", s.admin(func(c *C, u *core.User) error {
		list, err := s.InstanceVariables(c.R.Context())
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(list, view))
	}))
	s.Add("GET", "/admin/ci/variables/:key", "Administration", "A CI variable of the instance", "", "Variable", s.admin(func(c *C, u *core.User) error {
		v, err := instance(c)
		if err != nil {
			return err
		}
		return c.OK(view(*v))
	}))
	save := func(create bool) httpx.Handler {
		return s.admin(func(c *C, u *core.User) error {
			old := &variable{}
			if !create {
				var err error
				if old, err = instance(c); err != nil {
					return err
				}
			}
			v, err := readVariable(c, *old)
			if err != nil {
				return err
			}
			if err := s.allowVault(c.R.Context(), u, *old, v); err != nil {
				return err
			}
			enc, iv := s.Box.SealGCM(v.Value)
			sql, status, args := `UPDATE ci_instance_variables SET key = $1, encrypted_value = $2, encrypted_value_iv = $3, variable_type = $4, protected = $5, masked = $6, raw = $7, hidden = $8, description = $9 WHERE id = $10`, 200, []any{v.Key, enc, iv, v.VariableType, v.Protected, v.Masked, v.Raw, v.Hidden, v.Description, v.ID}
			if create {
				sql, status, args = `INSERT INTO ci_instance_variables (key, encrypted_value, encrypted_value_iv, variable_type, protected, masked, raw, hidden, description) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, 201, args[:9]
			}
			// GitLab 19.0 can't hide them
			if ok, err := db.HasColumn(c.R.Context(), s.Pool, "ci_instance_variables", "hidden"); err != nil {
				return err
			} else if !ok {
				if v.Hidden && !v.Vault {
					return httpx.Invalid(M{"hidden": []string{"needs the database of GitLab 19.1 or later"}})
				}
				sql, args = `UPDATE ci_instance_variables SET key = $1, encrypted_value = $2, encrypted_value_iv = $3, variable_type = $4, protected = $5, masked = $6, raw = $7, description = $8 WHERE id = $9`, []any{v.Key, enc, iv, v.VariableType, v.Protected, v.Masked, v.Raw, v.Description, v.ID}
				if create {
					sql, args = `INSERT INTO ci_instance_variables (key, encrypted_value, encrypted_value_iv, variable_type, protected, masked, raw, description) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, args[:8]
				}
			}
			if err := s.saveVariable(c.R.Context(), "ci_instance_variables", v, sql+` RETURNING id`, args...); err != nil {
				if db.UniqueViolation(err) {
					return httpx.Invalid(M{"key": []string{"(" + v.Key + ") has already been taken"}})
				}
				return err
			}
			return c.JSON(status, view(v))
		})
	}
	s.Add("POST", "/admin/ci/variables", "Administration", "Create a CI variable of the instance", "key* string Name\nvalue* string Value\n"+variableFields, "Variable", save(true))
	s.Add("PUT", "/admin/ci/variables/:key", "Administration", "Change a CI variable of the instance", "new_key string New name\nvalue string Value\n"+variableFields, "Variable", save(false))
	s.Add("DELETE", "/admin/ci/variables/:key", "Administration", "Delete a CI variable of the instance", "", "", s.admin(func(c *C, u *core.User) error {
		return s.deleted(c, "Instance Variable", `DELETE FROM ci_instance_variables WHERE key = $1`, c.Param("key"))
	}))
}

// Only the groups' variables have dates.
func createdCols(o *owner) string {
	if o.group != nil {
		return ", created_at, updated_at"
	}
	return ""
}

func createdVals(o *owner) string {
	if o.group != nil {
		return ", now(), now()"
	}
	return ""
}

func (s *API) deployKeyRoutes() {
	type key struct {
		sshKey
		CanPush bool
	}
	load := func(ctx context.Context, p *Project, id int64) ([]key, error) {
		return core.Rows[key](ctx, s.Pool, `SELECT k.id, k.title, k.key, k.created_at, k.expires_at, k.last_used_at, k.usage_type, k.user_id, d.can_push FROM keys k JOIN deploy_keys_projects d ON d.deploy_key_id = k.id WHERE d.project_id = $1 AND ($2 = 0 OR k.id = $2) ORDER BY k.id`, p.ID, id)
	}
	view := func(k key) M {
		v := merge(k.view(), M{"can_push": k.CanPush, "fingerprint": nil, "fingerprint_sha256": nil})
		if pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(core.Deref(k.Key))); err == nil {
			v["fingerprint"], v["fingerprint_sha256"] = ssh.FingerprintLegacyMD5(pub), ssh.FingerprintSHA256(pub)
		}
		return v
	}
	const base = "/projects/:id/deploy_keys"
	one := func(h func(c *C, p *Project, k key) error) httpx.Handler {
		return s.project(Maintain, func(c *C, p *Project) error {
			id, err := c.ID("key_id")
			if err != nil {
				return err
			}
			l, err := load(c.R.Context(), p, id)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return httpx.NotFound("Deploy Key")
			}
			return h(c, p, l[0])
		})
	}
	s.Add("GET", base, "Deploy keys", "List the deploy keys", "", "DeployKey[]", s.project(Maintain, func(c *C, p *Project) error {
		l, err := load(c.R.Context(), p, 0)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(l, view))
	}))
	s.Add("GET", base+"/:key_id", "Deploy keys", "A deploy key", "", "DeployKey", one(func(c *C, p *Project, k key) error { return c.OK(view(k)) }))
	s.Add("POST", base, "Deploy keys", "Add a deploy key", "title* string Name\nkey* string Public SSH key\ncan_push boolean May push\nexpires_at datetime End", "DeployKey", s.project(Maintain, func(c *C, p *Project) error {
		title, err := need(c, "title")
		if err != nil {
			return err
		}
		k, err := s.addKey(c.R.Context(), s.Pool, p.User.ID, "DeployKey", title, c.P.Str("key"), httpx.ParseTime(c.P.Str("expires_at")))
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `INSERT INTO deploy_keys_projects (deploy_key_id, project_id, can_push, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, k.ID, p.ID, c.P.Bool("can_push", false)); err != nil {
			return err
		}
		return c.Created(view(key{sshKey: *k, CanPush: c.P.Bool("can_push", false)}))
	}))
	s.Add("PUT", base+"/:key_id", "Deploy keys", "Change a deploy key", "title string Name\ncan_push boolean May push", "DeployKey", one(func(c *C, p *Project, k key) error {
		k.CanPush, k.Title = c.P.Bool("can_push", k.CanPush), core.Ptr(first(c.P.Str("title"), core.Deref(k.Title)))
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE deploy_keys_projects SET can_push = $3, updated_at = now() WHERE deploy_key_id = $1 AND project_id = $2`, k.ID, p.ID, k.CanPush); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE keys SET title = $2, updated_at = now() WHERE id = $1`, k.ID, k.Title); err != nil {
			return err
		}
		return c.OK(view(k))
	}))
	s.Add("DELETE", base+"/:key_id", "Deploy keys", "Remove a deploy key", "", "", one(func(c *C, p *Project, k key) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM deploy_keys_projects WHERE deploy_key_id = $1 AND project_id = $2`, k.ID, p.ID); err != nil {
			return err
		}
		_, err := s.Pool.Exec(c.R.Context(), `DELETE FROM keys k WHERE id = $1 AND NOT coalesce(k.public, false) AND NOT EXISTS (SELECT 1 FROM deploy_keys_projects WHERE deploy_key_id = k.id)`, k.ID)
		if err != nil {
			return err
		}
		return c.NoContent()
	}))
}

func (s *API) deployTokenRoutes() {
	scopes := map[string]string{"read_repository": "read_repository", "read_registry": "read_registry", "write_registry": "write_registry", "read_package_registry": "read_package_registry", "write_package_registry": "write_package_registry"}
	list := func(c *C, o *owner, id int64) ([]M, error) {
		link := "project_deploy_tokens"
		if o.group != nil {
			link = "group_deploy_tokens"
		}
		type row struct{ Data M }
		rows, err := core.Rows[row](c.R.Context(), s.Pool, `SELECT to_jsonb(t) AS data FROM deploy_tokens t JOIN `+link+` l ON l.deploy_token_id = t.id WHERE l.`+o.col()+` = $1 AND ($2 = 0 OR t.id = $2) AND (NOT coalesce(t.revoked, false) OR $2 > 0) ORDER BY t.id`, o.id(), id)
		if err != nil {
			return nil, err
		}
		return views(rows, func(r row) M {
			d, on := r.Data, []string{}
			for col, name := range scopes {
				if d[col] == true {
					on = append(on, name)
				}
			}
			var user any = d["username"]
			if user == nil {
				user = "gitlab+deploy-token-" + trimFloat(d["id"])
			}
			exp := httpx.ParseTime(asText(d["expires_at"]))
			return M{"id": d["id"], "name": d["name"], "username": user, "expires_at": httpx.Time(exp), "scopes": on, "revoked": d["revoked"], "expired": exp != nil && exp.Before(core.Now())}
		}), nil
	}
	s.owned("GET", "/deploy_tokens", "Deploy tokens", "List the deploy tokens", "", "DeployToken[]", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		l, err := list(c, o, 0)
		if err != nil {
			return err
		}
		return httpx.Slice(c, l)
	})
	s.owned("POST", "/deploy_tokens", "Deploy tokens", "Create a deploy token", "name* string Name\nscopes* string[] read_repository, read_registry, write_registry, read_package_registry, write_package_registry\nusername string Username\nexpires_at datetime End", "DeployToken", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		name, err := need(c, "name")
		if err != nil {
			return err
		}
		cols, asked := "", c.P.List("scopes")
		for _, n := range asked {
			if scopes[n] == "" {
				return httpx.BadRequest("scopes does not have a valid value")
			}
			cols += ", " + scopes[n]
		}
		if cols == "" {
			return httpx.Missing("scopes")
		}
		token := crypt.RandomToken("gldt-", 20)
		enc := s.Box.EncryptToken(token)
		link, kind := "project_deploy_tokens", 2
		if o.group != nil {
			link, kind = "group_deploy_tokens", 1
		}
		ctx := c.R.Context()
		id, err := core.One[int64](ctx, s.Pool, `INSERT INTO deploy_tokens (name, username, token_encrypted, expires_at, deploy_token_type, creator_id, created_at, `+o.col()+cols+`) VALUES ($1, nullif($2, ''), $3, coalesce($4, '3000-01-01'::timestamptz), $5, $6, now(), $7`+strings.Repeat(", true", len(asked))+`) RETURNING id`,
			name, c.P.Str("username"), enc, httpx.ParseTime(c.P.Str("expires_at")), kind, o.user().ID, o.id())
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO `+link+` (`+o.col()+`, deploy_token_id, created_at) VALUES ($1, $2, now())`, o.id(), id); err != nil {
			return err
		}
		l, err := list(c, o, id)
		if err != nil || len(l) == 0 {
			return err
		}
		l[0]["token"] = token
		return c.Created(l[0])
	})
	s.owned("DELETE", "/deploy_tokens/:token_id", "Deploy tokens", "Revoke a deploy token", "", "", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		id, err := c.ID("token_id")
		if err != nil {
			return err
		}
		l, err := list(c, o, id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return httpx.NotFound("Deploy Token")
		}
		return s.deleted(c, "Deploy Token", `UPDATE deploy_tokens SET revoked = true WHERE id = $1`, id)
	})
}
