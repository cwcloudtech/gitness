package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/ai"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// assistantAPI holds the handlers of the AI subscriptions and of the assistant.
type assistantAPI struct {
	*API
	client *ai.Client
	tokens func(ctx context.Context, provider string, input, output, cached int64)
	remote remoteSkills
}

// aiConnection is a row of gitness_ai_connections, with its owner.
type aiConnection struct {
	ID, UserID           int64
	Name, Provider       string
	BaseURL, Model       string
	MaxTokens            int
	Settings             aiSettings
	Secrets, SecretsIV   string
	Position             int
	CreatedAt, UpdatedAt time.Time
	OwnerUsername, Owner string
	Shared               bool
}

type aiSettings struct {
	OIDC    *ai.AIConnectionOIDC    `json:"oidc,omitempty"`
	LiteLLM *ai.AIConnectionLiteLLM `json:"litellm,omitempty"`
	// CodeHarness: a coding agent is behind it, for the pages of the projects.
	CodeHarness bool `json:"code_harness,omitempty"`
}

type aiSecrets struct {
	Token       string        `json:"token,omitempty"`
	Credentials string        `json:"credentials,omitempty"`
	P12Password string        `json:"p12_password,omitempty"`
	Headers     []ai.AIHeader `json:"headers,omitempty"`
}

// aiInput is what a client sends. A missing secret keeps the stored one.
type aiInput struct {
	Name        *string `json:"name"`
	Provider    *string `json:"provider"`
	BaseURL     *string `json:"base_url"`
	Model       *string `json:"model"`
	MaxTokens   *int    `json:"max_tokens"`
	Token       *string `json:"token"`
	ClearToken  bool    `json:"clear_token"`
	Credentials *string `json:"credentials"`
	P12Password *string `json:"p12_password"`
	Headers     *[]struct {
		Name  string  `json:"name"`
		Value *string `json:"value"`
	} `json:"headers"`
	OIDC        *ai.AIConnectionOIDC    `json:"oidc"`
	LiteLLM     *ai.AIConnectionLiteLLM `json:"litellm"`
	CodeHarness *bool                   `json:"code_harness"`
}

// aiUser asks for an account, not a CI/CD job. write asks for the api scope too.
func (s *API) aiUser(write bool, h func(c *C, u *core.User) error) httpx.Handler {
	return s.signedIn(func(c *C, u *core.User) error {
		if x := core.AuthOf(c); x.Job != nil || write && !x.Can("api") {
			return httpx.Forbidden("")
		}
		return h(c, u)
	})
}

// decode reads the parameters in a structure.
func decode(c *C, out any) error {
	raw, err := json.Marshal(c.P)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		var e *json.UnmarshalTypeError
		if errors.As(err, &e) && e.Field != "" {
			return httpx.Invalid(e.Field + " is invalid")
		}
		return httpx.Invalid("a parameter has an invalid type")
	}
	return nil
}

// connections are the subscriptions a user may spend: their own first, then the ones shared
// with them or with one of their groups.
func (s *assistantAPI) connections(ctx context.Context, userID int64) ([]aiConnection, error) {
	return core.Rows[aiConnection](ctx, s.Pool, `SELECT c.*, u.username AS owner_username, u.name AS owner, c.user_id <> $1 AS shared
		FROM gitness_ai_connections c JOIN users u ON u.id = c.user_id
		WHERE c.user_id = $1 OR u.state = 'active' AND EXISTS (SELECT 1 FROM gitness_ai_shares s WHERE s.connection_id = c.id
			AND (s.user_id = $1 OR s.group_id IS NOT NULL AND gitness_in_group($1, s.group_id)))
		ORDER BY shared, c.position, c.id`, userID)
}

// own is one of the caller's subscriptions: only the owner sees its settings.
func (s *assistantAPI) own(c *C, u *core.User) (*aiConnection, error) {
	id, err := c.ID("connection_id")
	if err != nil {
		return nil, err
	}
	a, err := s.ownByID(c.R.Context(), u.ID, id)
	if err == nil && a == nil {
		err = httpx.NotFound("AI connection")
	}
	return a, err
}

func (s *assistantAPI) ownByID(ctx context.Context, userID, id int64) (*aiConnection, error) {
	return core.Row[aiConnection](ctx, s.Pool, `SELECT * FROM gitness_ai_connections WHERE id = $1 AND user_id = $2`, id, userID)
}

func (s *assistantAPI) open(a *aiConnection) (x aiSecrets, err error) {
	raw, err := s.Box.OpenGCM(a.Secrets, a.SecretsIV)
	if err != nil {
		return x, err
	}
	return x, json.Unmarshal([]byte(raw), &x)
}

func (s *assistantAPI) seal(a *aiConnection, x aiSecrets) {
	raw, _ := json.Marshal(x)
	a.Secrets, a.SecretsIV = s.Box.SealGCM(string(raw))
}

// client form of a subscription, with its secrets.
func (a *aiConnection) model(x aiSecrets) ai.AIConnection {
	m := ai.AIConnection{Name: a.Name, Provider: a.Provider, BaseURL: a.BaseURL, Model: a.Model, MaxTokens: a.MaxTokens, OIDC: a.Settings.OIDC, LiteLLM: a.Settings.LiteLLM,
		Token: x.Token, Credentials: x.Credentials, P12Password: x.P12Password, Headers: x.Headers}
	if p := ai.FindProvider(a.Provider); p != nil {
		m.Format = p.Format
	}
	return m
}

func (s *assistantAPI) view(a *aiConnection) (M, error) {
	m := M{"id": a.ID, "name": a.Name, "provider": a.Provider, "model": a.Model, "shared": a.Shared, "code_harness": a.Settings.CodeHarness}
	if a.Shared {
		m["owner"] = M{"id": a.UserID, "username": a.OwnerUsername, "name": a.Owner}
		return m, nil
	}
	x, err := s.open(a)
	if err != nil {
		return nil, err
	}
	headers := []M{}
	for _, h := range x.Headers {
		headers = append(headers, M{"name": h.Name, "has_value": h.Value != ""})
	}
	return merge(m, M{"base_url": a.BaseURL, "max_tokens": a.MaxTokens, "position": a.Position, "oidc": a.Settings.OIDC, "litellm": a.Settings.LiteLLM,
		"has_token": x.Token != "", "has_credentials": x.Credentials != "", "has_p12_password": x.P12Password != "", "headers": headers,
		"created_at": httpx.Time(&a.CreatedAt), "updated_at": httpx.Time(&a.UpdatedAt)}), nil
}

func webAddress(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// apply merges what was sent into a subscription and refuses what can't work.
func (in *aiInput) apply(a *aiConnection, x *aiSecrets) error {
	set := func(to *string, v *string) {
		if v != nil {
			*to = strings.TrimSpace(*v)
		}
	}
	keep := func(to *string, v *string) {
		if v != nil && strings.TrimSpace(*v) != "" {
			*to = strings.TrimSpace(*v)
		}
	}
	set(&a.Name, in.Name)
	set(&a.Provider, in.Provider)
	set(&a.BaseURL, in.BaseURL)
	set(&a.Model, in.Model)
	keep(&x.Token, in.Token)
	keep(&x.Credentials, in.Credentials)
	if in.P12Password != nil && *in.P12Password != "" {
		x.P12Password = *in.P12Password
	}
	if in.ClearToken {
		x.Token = ""
	}
	p := ai.FindProvider(a.Provider)
	if p == nil {
		return httpx.Invalid("provider is unknown")
	}
	a.Provider = p.Name
	if a.BaseURL == "" {
		a.BaseURL = p.BaseURL
	}
	if a.Model == "" {
		a.Model = p.DefaultModel
	}
	if a.Name == "" {
		a.Name = p.Label
	}
	a.BaseURL = strings.TrimRight(a.BaseURL, "/")
	if in.MaxTokens != nil {
		a.MaxTokens = *in.MaxTokens
	}
	if in.CodeHarness != nil {
		a.Settings.CodeHarness = *in.CodeHarness
	}
	if a.MaxTokens == 0 {
		a.MaxTokens = ai.DefaultMaxTokens
	}
	switch {
	case len(a.Name) > 100:
		return httpx.Invalid("name is too long (100 characters at most)")
	case !webAddress(a.BaseURL):
		return httpx.Invalid("base_url must be an http or https address")
	case a.Model == "":
		return httpx.Missing("model")
	case a.MaxTokens < 1 || a.MaxTokens > ai.MaxMaxTokens:
		return httpx.Invalid("max_tokens must be between 1 and 32000")
	}
	if in.Headers != nil {
		stored := map[string]string{}
		for _, h := range x.Headers {
			stored[strings.ToLower(h.Name)] = h.Value
		}
		x.Headers = nil
		for _, h := range *in.Headers {
			name := strings.TrimSpace(h.Name)
			value := stored[strings.ToLower(name)]
			if h.Value != nil {
				value = *h.Value
			}
			x.Headers = append(x.Headers, ai.AIHeader{Name: name, Value: value})
		}
		if err := ai.ValidateHeaders(x.Headers); err != nil {
			return httpx.Invalid(err.Error())
		}
	}
	standard := func(v *string) error {
		if *v == "" {
			*v = ai.AIStandardOpenAI
		}
		if *v != ai.AIStandardOpenAI && *v != ai.AIStandardAnthropic {
			return httpx.Invalid("standard must be openai or anthropic")
		}
		return nil
	}
	switch p.Format {
	case ai.AIFormatLiteLLM:
		if in.LiteLLM != nil || a.Settings.LiteLLM == nil {
			a.Settings.LiteLLM = core.Ptr(core.Deref(in.LiteLLM))
		}
		a.Settings.OIDC, x.Credentials, x.P12Password = nil, "", ""
		return standard(&a.Settings.LiteLLM.Standard)
	case ai.AIFormatLiteLLMOIDC:
		if in.OIDC != nil || a.Settings.OIDC == nil {
			a.Settings.OIDC = core.Ptr(core.Deref(in.OIDC))
		}
		a.Settings.LiteLLM, x.Token = nil, ""
		o := a.Settings.OIDC
		if err := standard(&o.Standard); err != nil {
			return err
		}
		if o.TokenURL = strings.TrimSpace(o.TokenURL); o.TokenURL != "" && !webAddress(o.TokenURL) {
			return httpx.Invalid("token_url must be an http or https address")
		}
		if x.Credentials == "" {
			return httpx.Missing("credentials")
		}
		kind, err := ai.ValidateOIDC(ai.OIDCSettingsOf(a.model(*x)))
		if err != nil {
			return httpx.Invalid(err.Error())
		}
		o.CredentialsKind = kind
		return nil
	}
	a.Settings, x.Credentials, x.P12Password = aiSettings{CodeHarness: a.Settings.CodeHarness}, "", ""
	if x.Token == "" {
		return httpx.Missing("token")
	}
	return nil
}

const aiInputDoc = `provider* string Provider, one of /v1/ai/providers
name string Name shown to the users
base_url string Address of the API, the provider's own by default
model string Model
max_tokens integer Longest answer (4096 by default)
code_harness boolean A coding agent is behind it: in the pages of the projects, it gets the skills and a temporary token with the rights of the user, and works on the repository
token string Key of the provider: kept when it isn't sent
clear_token boolean Forget the key (LiteLLM without authentication)
headers object[] Extra HTTP headers {name, value}: a value which isn't sent is kept
litellm object LiteLLM: {standard: openai or anthropic}
oidc object LiteLLM + OIDC: {standard, token_url, client_id, key_id, scopes}
credentials string LiteLLM + OIDC: private key (JSON, PEM or PKCS#12 in Base64)
p12_password string Password of the PKCS#12 bundle`

// AIRoutes adds the AI subscriptions and the assistant. tokens is told what each answer consumed.
func (s *API) AIRoutes(client *ai.Client, tokens func(ctx context.Context, provider string, input, output, cached int64)) {
	a := &assistantAPI{API: s, client: client, tokens: tokens}
	s.HandleMany(ticketKind, ticketWorkers, a.ticketJob)
	s.HandleMany(fixKind, fixWorkers, a.fixJob)
	s.HandleMany(devKind, devWorkers, a.devJob)
	s.Every("ai_auto_dev", devEvery, a.dueIssues)
	a.connectionRoutes()
	a.chatRoutes()
	a.mcpRoutes()
	a.adapterRoutes()
	a.switchRoutes(pipelineFix)
	a.fixRoutes()
	a.switchRoutes(autoDev)
}

func (s *assistantAPI) connectionRoutes() {
	const tag = "AI subscriptions"
	s.Add("GET", "/v1/ai/providers", tag, "List the providers", "", "AIProvider[]", s.aiUser(false, func(c *C, _ *core.User) error { return c.OK(ai.Providers) }))
	s.Add("GET", "/v1/ai/connections", tag, "List the subscriptions I may use, mine and the shared ones", "", "AIConnection[]", s.aiUser(false, func(c *C, u *core.User) error {
		list, err := s.connections(c.R.Context(), u.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			m, err := s.view(&list[i])
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return c.OK(out)
	}))
	s.Add("POST", "/v1/ai/connections", tag, "Add a subscription", aiInputDoc, "AIConnection", s.aiUser(true, func(c *C, u *core.User) error {
		a, x, err := s.input(c, &aiConnection{UserID: u.ID}, aiSecrets{})
		if err != nil {
			return err
		}
		s.seal(a, x)
		n, err := core.Row[aiConnection](c.R.Context(), s.Pool, `INSERT INTO gitness_ai_connections (user_id, name, provider, base_url, model, max_tokens, settings, secrets, secrets_iv, position)
			VALUES ($1::bigint, $2, $3, $4, $5, $6, $7, $8, $9, (SELECT coalesce(max(position), 0) + 1 FROM gitness_ai_connections WHERE user_id = $1)) RETURNING *`,
			u.ID, a.Name, a.Provider, a.BaseURL, a.Model, a.MaxTokens, a.Settings, a.Secrets, a.SecretsIV)
		if err != nil {
			return err
		}
		m, err := s.view(n)
		if err != nil {
			return err
		}
		return c.Created(m)
	}))
	s.Add("PUT", "/v1/ai/connections/order", tag, "Order my subscriptions: the first one answers by default", "ids* integer[] Identifiers, in order", "", s.aiUser(true, func(c *C, u *core.User) error {
		_, err := s.Pool.Exec(c.R.Context(), `UPDATE gitness_ai_connections SET position = array_position($2, id) WHERE user_id = $1 AND id = ANY ($2)`, u.ID, c.P.Ints("ids"))
		if err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("POST", "/v1/ai/connections/test", tag, "Test settings with one question, saved or not", "connection_id integer Subscription whose missing settings and secrets are used\n"+aiInputDoc, "AITest", s.aiUser(true, func(c *C, u *core.User) error {
		base, x := &aiConnection{UserID: u.ID}, aiSecrets{}
		if id := c.P.Int64("connection_id", 0); id != 0 {
			stored, err := s.ownByID(c.R.Context(), u.ID, id)
			if err != nil {
				return err
			}
			if stored == nil {
				return httpx.NotFound("AI connection")
			}
			if x, err = s.open(stored); err != nil {
				return err
			}
			base = stored
		}
		a, x, err := s.input(c, base, x)
		if err != nil {
			return err
		}
		result := s.client.Probe(c.R.Context(), a.model(x))
		result.Cid = c.CID
		c.W.Header().Set("Cache-Control", "no-store")
		return c.OK(result)
	}))
	s.Add("GET", "/v1/ai/connections/:connection_id", tag, "One of my subscriptions, without its secrets", "", "AIConnection", s.aiUser(true, func(c *C, u *core.User) error {
		a, err := s.own(c, u)
		if err != nil {
			return err
		}
		m, err := s.view(a)
		if err != nil {
			return err
		}
		if m["shares"], err = s.shares(c.R.Context(), a.ID); err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("PUT", "/v1/ai/connections/:connection_id", tag, "Change one of my subscriptions", strings.Replace(aiInputDoc, "provider*", "provider", 1), "AIConnection", s.aiUser(true, func(c *C, u *core.User) error {
		stored, err := s.own(c, u)
		if err != nil {
			return err
		}
		x, err := s.open(stored)
		if err != nil {
			return err
		}
		a, x, err := s.input(c, stored, x)
		if err != nil {
			return err
		}
		s.seal(a, x)
		n, err := core.Row[aiConnection](c.R.Context(), s.Pool, `UPDATE gitness_ai_connections SET name = $2, provider = $3, base_url = $4, model = $5, max_tokens = $6, settings = $7, secrets = $8, secrets_iv = $9, updated_at = now()
			WHERE id = $1 RETURNING *`, a.ID, a.Name, a.Provider, a.BaseURL, a.Model, a.MaxTokens, a.Settings, a.Secrets, a.SecretsIV)
		if err != nil {
			return err
		}
		if n == nil {
			return httpx.NotFound("AI connection")
		}
		m, err := s.view(n)
		if err != nil {
			return err
		}
		return c.OK(m)
	}))
	s.Add("DELETE", "/v1/ai/connections/:connection_id", tag, "Delete one of my subscriptions", "", "", s.aiUser(true, func(c *C, u *core.User) error {
		a, err := s.own(c, u)
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_ai_connections WHERE id = $1`, a.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/v1/ai/connections/:connection_id/shares", tag, "Who may use one of my subscriptions", "", "AIShare[]", s.aiUser(true, func(c *C, u *core.User) error {
		a, err := s.own(c, u)
		if err != nil {
			return err
		}
		list, err := s.shares(c.R.Context(), a.ID)
		if err != nil {
			return err
		}
		return c.OK(list)
	}))
	s.Add("POST", "/v1/ai/connections/:connection_id/shares", tag, "Share a subscription with a user or a whole group, its sub-groups included", "username string User\ngroup_id string Group (id or path) I belong to", "AIShare[]", s.aiUser(true, func(c *C, u *core.User) error {
		ctx := c.R.Context()
		a, err := s.own(c, u)
		if err != nil {
			return err
		}
		username, group := strings.TrimSpace(c.P.Str("username")), strings.TrimSpace(c.P.Str("group_id"))
		switch {
		case (username == "") == (group == ""):
			return httpx.Invalid("give either username or group_id")
		case username != "":
			target, err := s.UserByUsername(ctx, username)
			if err != nil {
				return err
			}
			if target == nil || target.IsBot() {
				return httpx.NotFound("User")
			}
			if target.ID == u.ID {
				return httpx.Invalid("this subscription is already yours")
			}
			if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_ai_shares (connection_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, a.ID, target.ID); err != nil {
				return err
			}
		default:
			g, err := s.loadGroup(c, group)
			if err != nil {
				return err
			}
			if g.Level < core.Guest && !u.Admin {
				return httpx.Forbidden("you aren't a member of this group")
			}
			if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_ai_shares (connection_id, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, a.ID, g.ID); err != nil {
				return err
			}
		}
		list, err := s.shares(ctx, a.ID)
		if err != nil {
			return err
		}
		return c.Created(list)
	}))
	s.Add("DELETE", "/v1/ai/connections/:connection_id/shares/:share_id", tag, "Stop sharing a subscription", "", "", s.aiUser(true, func(c *C, u *core.User) error {
		a, err := s.own(c, u)
		if err != nil {
			return err
		}
		id, err := c.ID("share_id")
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_ai_shares WHERE id = $1 AND connection_id = $2`, id, a.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
}

func (s *assistantAPI) input(c *C, a *aiConnection, x aiSecrets) (*aiConnection, aiSecrets, error) {
	var in aiInput
	if err := decode(c, &in); err != nil {
		return nil, x, err
	}
	x.Headers = slices.Clone(x.Headers)
	return a, x, in.apply(a, &x)
}

func (s *assistantAPI) shares(ctx context.Context, id int64) ([]M, error) {
	type row struct {
		ID, Target           int64
		Kind, Name, FullPath string
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT s.id, 'user' kind, u.id target, u.name, u.username full_path FROM gitness_ai_shares s JOIN users u ON u.id = s.user_id WHERE s.connection_id = $1
		UNION ALL SELECT s.id, 'group', n.id, n.name, coalesce(r.path, n.path) FROM gitness_ai_shares s JOIN namespaces n ON n.id = s.group_id
			LEFT JOIN routes r ON r.source_id = n.id AND r.source_type = 'Namespace' WHERE s.connection_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, r := range list {
		m := M{"id": r.ID, "user": nil, "group": nil}
		if r.Kind == "user" {
			m["user"] = M{"id": r.Target, "username": r.FullPath, "name": r.Name}
		} else {
			m["group"] = M{"id": r.Target, "full_path": r.FullPath, "name": r.Name}
		}
		out = append(out, m)
	}
	return out, nil
}
