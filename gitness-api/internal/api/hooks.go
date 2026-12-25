package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

// hookEvents are the events a webhook chooses, with their names in X-Gitlab-Event.
var hookEvents = map[string]string{"push_events": "Push Hook", "tag_push_events": "Tag Push Hook", "issues_events": "Issue Hook", "confidential_issues_events": "Confidential Issue Hook", "note_events": "Note Hook", "confidential_note_events": "Confidential Note Hook",
	"merge_requests_events": "Merge Request Hook", "wiki_page_events": "Wiki Page Hook", "pipeline_events": "Pipeline Hook", "job_events": "Job Hook", "deployment_events": "Deployment Hook", "releases_events": "Release Hook", "milestone_events": "Milestone Hook",
	"emoji_events": "Emoji Hook", "feature_flag_events": "Feature Flag Hook", "resource_access_token_events": "Resource Access Token Hook"}

type webhook struct {
	ID                 int64
	ProjectID, GroupID *int64
	Type               string
	Events             map[string]any
	EnableSSL          bool `db:"enable_ssl"`
	Name, Description  *string
	BranchFilter       *string
	BranchStrategy     int
	EncryptedURL       *string `db:"encrypted_url"`
	EncryptedURLIV     *string `db:"encrypted_url_iv"`
	EncryptedToken     *string
	EncryptedTokenIV   *string `db:"encrypted_token_iv"`
	CustomHeaders      []byte
	CustomHeadersIV    []byte `db:"custom_headers_iv"`
	URLVariables       []byte `db:"url_variables"`
	URLVariablesIV     []byte `db:"url_variables_iv"`
	CustomTemplate     *string
	SigningToken       map[string]any
	RecentFailures     int
	DisabledUntil      *time.Time
	CreatedAt          *time.Time
}

const webhookSelect = `SELECT w.id, w.project_id, w.group_id, w.type, to_jsonb(w) - 'encrypted_url' events, coalesce(w.enable_ssl_verification, true) enable_ssl, w.name, w.description, w.push_events_branch_filter branch_filter, w.branch_filter_strategy branch_strategy,
	w.encrypted_url, w.encrypted_url_iv, w.encrypted_token, w.encrypted_token_iv, w.encrypted_custom_headers custom_headers, w.encrypted_custom_headers_iv custom_headers_iv, w.encrypted_url_variables url_variables, w.encrypted_url_variables_iv url_variables_iv,
	w.custom_webhook_template custom_template, w.signing_token, coalesce(w.recent_failures, 0)::int recent_failures, w.disabled_until, w.created_at FROM web_hooks w `

func (s *API) hookURL(h *webhook) (string, error) {
	return s.Box.OpenGCM(core.Deref(h.EncryptedURL), core.Deref(h.EncryptedURLIV))
}

func (s *API) hookMap(value, iv []byte) map[string]string {
	out := map[string]string{}
	if len(value) > 0 {
		if text, err := s.Box.OpenAttr(value, iv); err == nil {
			_ = json.Unmarshal([]byte(text), &out)
		}
	}
	return out
}

func (h *webhook) status() string {
	switch {
	case h.RecentFailures > 39:
		return "disabled"
	case h.DisabledUntil != nil && h.DisabledUntil.After(time.Now()) && h.RecentFailures > 3:
		return "temporarily_disabled"
	}
	return "executable"
}

func (s *API) hookView(h webhook) (M, error) {
	u, err := s.hookURL(&h)
	if err != nil {
		return nil, err
	}
	keys := func(m map[string]string) []M {
		out := []M{}
		for k := range m {
			out = append(out, M{"key": k})
		}
		slices.SortFunc(out, func(a, b M) int { return strings.Compare(a["key"].(string), b["key"].(string)) })
		return out
	}
	m := M{"id": h.ID, "url": u, "name": h.Name, "description": h.Description, "created_at": httpx.Time(h.CreatedAt), "enable_ssl_verification": h.EnableSSL, "alert_status": h.status(), "disabled_until": httpx.Time(h.DisabledUntil), "repository_update_events": h.Events["repository_update_events"] == true,
		"url_variables": keys(s.hookMap(h.URLVariables, h.URLVariablesIV)), "custom_headers": keys(s.hookMap(h.CustomHeaders, h.CustomHeadersIV)), "push_events_branch_filter": h.BranchFilter, "branch_filter_strategy": map[int]string{0: "wildcard", 1: "regex", 2: "all_branches"}[h.BranchStrategy],
		"custom_webhook_template": h.CustomTemplate, "token_present": core.Deref(h.EncryptedToken) != "", "signing_token_present": len(h.SigningToken) > 0}
	for e := range hookEvents {
		m[e] = h.Events[e] == true
	}
	if h.GroupID != nil {
		m["group_id"] = h.GroupID
	} else {
		m["project_id"] = h.ProjectID
	}
	return m, nil
}

// SendHooks sends an event to the webhooks which listen to it. The requests are made by the jobs.
func (s *API) SendHooks(ctx context.Context, p *core.Project, kind string, payload map[string]any) {
	if hookEvents[kind] == "" {
		return
	}
	list, err := core.Rows[webhook](ctx, s.Pool, webhookSelect+`WHERE w.`+kind+` AND ((w.type = 'ProjectHook' AND w.project_id = $1) OR w.type = 'SystemHook' OR (w.type = 'GroupHook' AND w.group_id = ANY($2)))`, p.ID, p.TraversalIDs)
	if err != nil {
		s.Warn("webhooks", err)
		return
	}
	for i := range list {
		h := &list[i]
		if kind == "push_events" && !h.matches(strings.TrimPrefix(fmt.Sprint(payload["ref"]), "refs/heads/")) || h.status() != "executable" {
			continue
		}
		// Not tried again when the receiver fails, like GitLab: its answer is in the log.
		s.Warn("webhook", s.Enqueue(ctx, s.Pool, "webhook", core.Task{ID: h.ID, Action: kind}.With(payload), core.Options{Attempts: 2}))
	}
}

func (h *webhook) matches(branch string) bool {
	f := core.Deref(h.BranchFilter)
	switch {
	case f == "" || h.BranchStrategy == 2:
		return true
	case h.BranchStrategy == 1:
		re, err := regexp.Compile(f)
		return err == nil && re.MatchString(branch)
	}
	return core.WildcardMatch(f, branch)
}

var errLocal = errors.New("requests to the local network are not allowed")

// outbound is a client for the addresses given by users: no local network, unless the
// administrator allows it.
func (s *API) outbound(ctx context.Context, verify bool) *http.Client {
	// #nosec G402 -- the "SSL verification" option of each webhook.
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: s.dialer(ctx).DialContext, TLSClientConfig: &tls.Config{InsecureSkipVerify: !verify}, TLSHandshakeTimeout: 10 * time.Second, DisableKeepAlives: true}, //nolint:gosec // the user's choice, like in GitLab
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// dialer refuses the local network, unless the administrator allows it.
func (s *API) dialer(ctx context.Context) *net.Dialer {
	type settings struct {
		Allowed bool
		List    []string
	}
	set, err := core.Row[settings](ctx, s.Pool, `SELECT allow_local_requests_from_web_hooks_and_services allowed, coalesce(outbound_local_requests_whitelist, '{}')::text[] list FROM application_settings ORDER BY id DESC LIMIT 1`)
	s.Warn("outbound settings", err)
	allowed := s.Cfg.AllowLocalHooks || set != nil && set.Allowed
	return &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if allowed || ip == nil {
			return nil
		}
		if set != nil && slices.Contains(set.List, host) {
			return nil
		}
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
			return errLocal
		}
		return nil
	}}
}

var templateRe = regexp.MustCompile(`\{\{\s*([\w.]+)\s*\}\}`)

func lookup(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			n, err := strconv.Atoi(k)
			if err != nil || n < 0 || n >= len(x) {
				return nil
			}
			v = x[n]
		default:
			return nil
		}
	}
	return v
}

// deliver makes the request of a webhook and records it.
func (s *API) deliver(ctx context.Context, h *webhook, kind string, payload any) (status int, answer string, err error) {
	target, err := s.hookURL(h)
	if err != nil {
		return 0, "", err
	}
	shown := target
	for k, v := range s.hookMap(h.URLVariables, h.URLVariablesIV) {
		target = strings.ReplaceAll(target, "{"+k+"}", v)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, "", err
	}
	if tpl := core.Deref(h.CustomTemplate); tpl != "" {
		var data any
		_ = json.Unmarshal(body, &data)
		body = []byte(templateRe.ReplaceAllStringFunc(tpl, func(m string) string {
			v := lookup(data, templateRe.FindStringSubmatch(m)[1])
			b, _ := json.Marshal(v)
			if _, ok := v.(string); ok { // the quotes are already in the template
				return strings.Trim(string(b), `"`)
			}
			return string(b)
		}))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return 0, "", errors.New("the address of the webhook is invalid")
	}
	id, now := httpx.NewID()+httpx.NewID(), strconv.FormatInt(time.Now().Unix(), 10)
	for k, v := range s.hookMap(h.CustomHeaders, h.CustomHeadersIV) {
		req.Header.Set(k, v)
	}
	event := hookEvents[kind]
	if h.Type == "SystemHook" {
		event = "System Hook"
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "User-Agent": "GitLab/" + core.GitLabVersion, "X-Gitlab-Event": event, "X-Gitlab-Instance": s.Cfg.ExternalURL, "Idempotency-Key": id, "X-Gitlab-Webhook-UUID": id, "X-Gitlab-Event-UUID": id, "webhook-id": id, "webhook-timestamp": now} {
		req.Header.Set(k, v)
	}
	logged := map[string]string{}
	for k := range req.Header {
		logged[k] = req.Header.Get(k)
	}
	for k := range s.hookMap(h.CustomHeaders, h.CustomHeadersIV) {
		logged[http.CanonicalHeaderKey(k)] = "[REDACTED]"
	}
	if core.Deref(h.EncryptedToken) != "" {
		token, err := s.Box.OpenGCM(*h.EncryptedToken, core.Deref(h.EncryptedTokenIV))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("X-Gitlab-Token", strings.NewReplacer("\r", "", "\n", "").Replace(token))
		logged["X-Gitlab-Token"] = "[REDACTED]"
	}
	if key := s.signingKey(h); key != nil {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(id + "." + now + "."))
		mac.Write(body)
		req.Header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	start := time.Now()
	res, err := s.outbound(ctx, h.EnableSSL).Do(req)
	took, headers, why := time.Since(start), "", ""
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // without the address, which may have secrets
			err = ue.Err
		}
		why, answer = err.Error(), ""
	} else {
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
		status, answer = res.StatusCode, strings.ToValidUTF8(strings.ReplaceAll(string(b), "\x00", ""), "?")
		h := map[string]string{}
		for k := range res.Header {
			h[k] = res.Header.Get(k)
		}
		y, _ := yaml.Marshal(h)
		headers = "---\n" + string(y)
	}
	reqHeaders, _ := yaml.Marshal(logged)
	var sent any
	_ = json.Unmarshal(body, &sent)
	data, _ := yaml.Marshal(sent)
	code := strconv.Itoa(status)
	if err != nil {
		code = "internal error"
	}
	_, logErr := s.Pool.Exec(ctx, `INSERT INTO web_hook_logs_daily (web_hook_id, trigger, url, request_headers, request_data, response_headers, response_body, response_status, execution_duration, internal_error_message, created_at, updated_at, project_id, group_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10, ''), now(), now(), $11, $12)`, h.ID, kind, shown, "---\n"+string(reqHeaders), "---\n"+string(data), headers, answer, code, took.Seconds(), why, h.ProjectID, h.GroupID)
	s.Warn("webhook log", logErr)
	// A failing webhook is paused, longer each time.
	if err == nil && status < 400 {
		if h.RecentFailures > 0 {
			_, logErr = s.Pool.Exec(ctx, `UPDATE web_hooks SET recent_failures = 0, disabled_until = NULL WHERE id = $1`, h.ID)
		}
	} else {
		_, logErr = s.Pool.Exec(ctx, `UPDATE web_hooks SET recent_failures = least(coalesce(recent_failures, 0) + 1, 100), disabled_until = CASE WHEN coalesce(recent_failures, 0) >= 3 THEN now() + least(interval '1 day', interval '1 minute' * power(2, least(recent_failures - 3, 12))) END WHERE id = $1`, h.ID)
	}
	s.Warn("webhook state", logErr)
	return status, answer, err
}

// signingKey reads the token of the signed webhooks (whsec_<Base64>), encrypted by Rails.
func (s *API) signingKey(h *webhook) []byte {
	enc, _ := h.SigningToken["encrypted"].(string)
	if enc == "" {
		return nil
	}
	t, err := s.Box.DecryptToken(enc)
	if err != nil {
		return nil
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(t, "whsec_"))
	if err != nil {
		return nil
	}
	return key
}

func (s *API) hookRoutes() {
	kinds := map[string]string{"project_id": "ProjectHook", "group_id": "GroupHook"}
	load := func(ctx context.Context, col string, owner, id int64) ([]webhook, error) {
		if col == "" {
			return core.Rows[webhook](ctx, s.Pool, webhookSelect+`WHERE w.type = 'SystemHook' AND ($1 = 0 OR w.id = $1) ORDER BY w.id`, id)
		}
		return core.Rows[webhook](ctx, s.Pool, webhookSelect+`WHERE w.type = $1 AND w.`+col+` = $2 AND ($3 = 0 OR w.id = $3) ORDER BY w.id`, kinds[col], owner, id)
	}
	list := func(c *C, col string, owner int64) error {
		l, err := load(c.R.Context(), col, owner, 0)
		if err != nil {
			return err
		}
		out := []M{}
		for _, h := range l {
			v, err := s.hookView(h)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return httpx.Slice(c, out)
	}
	find := func(c *C, col string, owner int64) (*webhook, error) {
		id, err := c.ID("hook_id")
		if err != nil {
			return nil, err
		}
		l, err := load(c.R.Context(), col, owner, id)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, httpx.NotFound("")
		}
		return &l[0], nil
	}
	save := func(c *C, col string, owner int64, old *webhook) error {
		ctx, set := c.R.Context(), map[string]any{}
		if v := c.P.Str("url"); v != "" || old == nil {
			u, err := url.Parse(v)
			if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
				return httpx.Unprocessable("Invalid url given")
			}
			set["encrypted_url"], set["encrypted_url_iv"] = s.Box.SealGCM(v)
		}
		if c.P.Has("token") {
			set["encrypted_token"], set["encrypted_token_iv"] = any(nil), any(nil)
			if v := c.P.Str("token"); v != "" {
				set["encrypted_token"], set["encrypted_token_iv"] = s.Box.SealGCM(v)
			}
		}
		for name, column := range map[string]string{"custom_headers": "encrypted_custom_headers", "url_variables": "encrypted_url_variables"} {
			if c.P.Has(name) {
				m := map[string]string{}
				for _, x := range c.P.Maps(name) {
					m[x.Str("key")] = x.Str("value")
				}
				b, _ := json.Marshal(m)
				set[column], set[column+"_iv"] = s.Box.SealAttr(string(b))
			}
		}
		for e := range hookEvents {
			if c.P.Has(e) {
				set[e] = c.P.Bool(e, false)
			}
		}
		for _, k := range []string{"repository_update_events", "enable_ssl_verification"} {
			if c.P.Has(k) {
				set[k] = c.P.Bool(k, true)
			}
		}
		for _, k := range []string{"push_events_branch_filter", "name", "description", "custom_webhook_template"} {
			if c.P.Has(k) {
				set[k] = c.P.StrPtr(k)
			}
		}
		if v, ok := map[string]int{"wildcard": 0, "regex": 1, "all_branches": 2}[c.P.Str("branch_filter_strategy")]; ok {
			set["branch_filter_strategy"] = v
		}
		set["updated_at"] = core.Now()
		status := 200
		if old == nil {
			status = 201
			set["created_at"], set["type"] = core.Now(), "SystemHook"
			if col == "" {
				set["organization_id"] = 1
			} else {
				set["type"], set[col] = kinds[col], owner
			}
		}
		cols, vals, ups, args := []string{}, []string{}, []string{}, []any{}
		for k, v := range set {
			args = append(args, v)
			n := "$" + strconv.Itoa(len(args))
			cols, vals, ups = append(cols, k), append(vals, n), append(ups, k+" = "+n)
		}
		sql := `INSERT INTO web_hooks (` + strings.Join(cols, ", ") + `) VALUES (` + strings.Join(vals, ", ") + `) RETURNING id`
		if old != nil {
			args = append(args, old.ID)
			sql = `UPDATE web_hooks SET ` + strings.Join(ups, ", ") + `, recent_failures = 0, disabled_until = NULL WHERE id = $` + strconv.Itoa(len(args)) + ` RETURNING id`
		}
		id, err := core.One[int64](ctx, s.Pool, sql, args...)
		if err != nil {
			return err
		}
		l, err := load(ctx, col, owner, id)
		if err != nil || len(l) == 0 {
			return err
		}
		v, err := s.hookView(l[0])
		if err != nil {
			return err
		}
		return c.JSON(status, v)
	}
	remove := func(c *C, col string, owner int64) error {
		h, err := find(c, col, owner)
		if err != nil {
			return err
		}
		return s.deleted(c, "", `DELETE FROM web_hooks WHERE id = $1`, h.ID)
	}
	type hookLog struct {
		ID                            int64
		Trigger, URL                  *string
		RequestHeaders, RequestData   *string
		ResponseHeaders, ResponseBody *string
		ResponseStatus                *string
		ExecutionDuration             *float64
		CreatedAt                     *time.Time
	}
	parse := func(t *string) any {
		var v any
		_ = yaml.Unmarshal([]byte(core.Deref(t)), &v)
		if v == nil {
			return M{}
		}
		return plain(v)
	}
	events := func(c *C, col string, owner int64) error {
		h, err := find(c, col, owner)
		if err != nil {
			return err
		}
		l, err := core.Rows[hookLog](c.R.Context(), s.Pool, `SELECT id, trigger, url, request_headers, request_data, response_headers, response_body, response_status, execution_duration, created_at FROM web_hook_logs_daily WHERE web_hook_id = $1 AND created_at > now() - interval '7 days' ORDER BY id DESC LIMIT 500`, h.ID)
		if err != nil {
			return err
		}
		return httpx.Slice(c, views(l, func(l hookLog) M {
			return M{"id": l.ID, "url": l.URL, "trigger": l.Trigger, "request_headers": parse(l.RequestHeaders), "request_data": parse(l.RequestData), "response_headers": parse(l.ResponseHeaders), "response_body": l.ResponseBody, "execution_duration": l.ExecutionDuration, "response_status": l.ResponseStatus, "created_at": httpx.Time(l.CreatedAt)}
		}))
	}
	test := func(c *C, h *webhook, p *core.Project, u *core.User) error {
		kind := c.Param("trigger")
		if hookEvents[kind] == "" {
			return httpx.BadRequest("trigger does not have a valid value")
		}
		payload := M{"object_kind": strings.TrimSuffix(strings.TrimSuffix(kind, "_events"), "s"), "event_type": "test", "user": s.HookUser(u)}
		if p != nil {
			payload["project"], payload["repository"] = s.HookProject(c.R.Context(), p), s.HookRepository(p)
			if kind == "push_events" {
				repo := s.Repo(p)
				branch := repo.DefaultBranch(c.R.Context())
				list, err := repo.Log(c.R.Context(), "refs/heads/"+branch, gitx.LogOptions{Limit: 3})
				if err != nil {
					return httpx.Unprocessable("Ensure the project has at least one commit.")
				}
				payload = s.PushPayload(c.R.Context(), p, u, core.RefChange{Old: list[len(list)-1].ID, New: list[0].ID, Ref: "refs/heads/" + branch}, list, len(list))
			}
		}
		status, answer, err := s.deliver(c.R.Context(), h, kind, payload)
		if err != nil {
			return httpx.Unprocessable(err.Error())
		}
		if status >= 400 {
			return httpx.Unprocessable(fmt.Sprintf("%d %s", status, answer))
		}
		return c.Created(M{"message": "201 Created"})
	}
	fields := "url* string Address\ntoken string Sent back in X-Gitlab-Token\nname string Name\ndescription string Description\nenable_ssl_verification boolean Check the certificate\npush_events_branch_filter string Branches of the push events\nbranch_filter_strategy wildcard|regex|all_branches Kind of filter\ncustom_webhook_template string Body, with {{ fields }}\ncustom_headers object[] Headers: key, value\nurl_variables object[] Hidden parts of the address: key, value"
	names := []string{}
	for e := range hookEvents {
		names = append(names, e)
	}
	slices.Sort(names)
	for _, e := range names {
		fields += "\n" + e + " boolean " + hookEvents[e]
	}
	s.owned("GET", "/hooks", "Webhooks", "List the webhooks", "", "Webhook[]", ReadProject, core.Maintainer, func(c *C, o *owner) error { return list(c, o.col(), o.id()) })
	s.owned("GET", "/hooks/:hook_id", "Webhooks", "A webhook", "", "Webhook", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		h, err := find(c, o.col(), o.id())
		if err != nil {
			return err
		}
		v, err := s.hookView(*h)
		if err != nil {
			return err
		}
		return c.OK(v)
	})
	s.owned("POST", "/hooks", "Webhooks", "Create a webhook", fields, "Webhook", ReadProject, core.Maintainer, func(c *C, o *owner) error { return save(c, o.col(), o.id(), nil) })
	s.owned("PUT", "/hooks/:hook_id", "Webhooks", "Change a webhook", fields, "Webhook", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		h, err := find(c, o.col(), o.id())
		if err != nil {
			return err
		}
		return save(c, o.col(), o.id(), h)
	})
	s.owned("DELETE", "/hooks/:hook_id", "Webhooks", "Delete a webhook", "", "", ReadProject, core.Maintainer, func(c *C, o *owner) error { return remove(c, o.col(), o.id()) })
	s.owned("GET", "/hooks/:hook_id/events", "Webhooks", "The latest deliveries", "", "object[]", ReadProject, core.Maintainer, func(c *C, o *owner) error { return events(c, o.col(), o.id()) })
	s.owned("POST", "/hooks/:hook_id/test/:trigger", "Webhooks", "Try a webhook", "", "Message", ReadProject, core.Maintainer, func(c *C, o *owner) error {
		h, err := find(c, o.col(), o.id())
		if err != nil {
			return err
		}
		var p *core.Project
		if o.project != nil {
			p = o.project.Project
		}
		return test(c, h, p, o.user())
	})
	s.Add("GET", "/hooks", "Webhooks", "List the webhooks of the instance", "", "Webhook[]", s.admin(func(c *C, u *core.User) error { return list(c, "", 0) }))
	s.Add("POST", "/hooks", "Webhooks", "Create a webhook for the whole instance", fields, "Webhook", s.admin(func(c *C, u *core.User) error { return save(c, "", 0, nil) }))
	s.Add("PUT", "/hooks/:hook_id", "Webhooks", "Change a webhook of the instance", fields, "Webhook", s.admin(func(c *C, u *core.User) error {
		h, err := find(c, "", 0)
		if err != nil {
			return err
		}
		return save(c, "", 0, h)
	}))
	s.Add("DELETE", "/hooks/:hook_id", "Webhooks", "Delete a webhook of the instance", "", "", s.admin(func(c *C, u *core.User) error { return remove(c, "", 0) }))
}
