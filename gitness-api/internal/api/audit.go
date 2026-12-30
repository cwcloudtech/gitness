package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// notAudited are the writes which aren't an action of someone: the runners' requests, the
// protocols of MCP, scion, the container registry (a push is audited), OAuth2 and SAML (what they change is audited) and the check of a configuration.
var notAudited = regexp.MustCompile(`^(/api/v4/jobs/|/api/v4/runners/(verify|router/)|/v1/ai/mcp$|/oauth/|/v1/oauth/authorize$|/v1/saml/|/users/auth/|/scion\.v1\.|/v2|/api/v4/projects/\{id\}/ci/lint$)`)

// The reads which are audited: the end of a sign-in with a provider, and a secret of the Vault.
const (
	actionProvider = "GET /v1/oidc/{provider}/callback"
	actionSecret   = "GET /v1/admin/vault/secret" // #nosec G101 -- a route
	// An application gets a user: both protocols start with a page.
	actionAuthorize = "POST /v1/oauth/authorize"
	actionAssertion = "GET /v1/saml/idp/continue"
)

// probe reports the paths which never depend on the database.
func probe(path string) bool {
	return path == "/v1/health" || path == "/metrics" || strings.HasPrefix(path, "/-/")
}

// refuse answers a banned address.
func (s *API) refuse(w http.ResponseWriter, r *http.Request, ip, cid string) {
	s.Refused(ip, r.Method+" "+r.URL.Path, cid)
	if strings.Contains(r.URL.Path, ".git/") || strings.HasSuffix(r.URL.Path, "/info/refs") {
		http.Error(w, "This IP address is banned.", http.StatusForbidden) // git shows the text
		return
	}
	c := &C{W: w, R: r, CID: cid}
	_ = c.JSON(403, M{"message": "This IP address is banned", "code": "ip_banned", "cid": cid})
}

// track ends the trail of a request.
func (s *API) track(tr *core.Trail, r *http.Request, route string, status int, took time.Duration) {
	if probe(r.URL.Path) {
		return
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
	if tr.Action == "" && !read && route != "other" && !notAudited.MatchString(route) {
		tr.Action = r.Method + " " + route
	}
	if tr.Path, tr.Took = r.URL.Path, took; tr.Status == 0 { // a refusal may be a redirection
		tr.Status = status
	}
	s.Track(tr)
}

// authenticate reads the credentials, and puts the caller in the trail.
func (s *API) authenticate(c *C) error {
	err := s.Authenticate(c)
	tr := core.TrailOf(c.R.Context())
	tr.Caller(core.AuthOf(c))
	if c.R.Method != http.MethodGet {
		tr.Fields = fieldNames(c.P)
	}
	return err
}

// fieldNames are the names of the parameters, without the credentials.
func fieldNames(p httpx.Params) []string {
	var out []string
	for k := range p {
		if !neverSent[k] && !strings.HasPrefix(k, "_") && len(k) <= 60 && !strings.Contains(k, "\x00") {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), 30)]
}

type ipRow struct {
	IP         string
	Data       ipData
	Banned     bool
	CreatedAt  time.Time
	LastSeenAt time.Time
}

type ipData struct {
	Geo M `json:"geo"`
	Ban *struct {
		Reason string `json:"reason"`
		By     string `json:"by"`
		At     string `json:"at"`
	} `json:"ban"`
}

// auditUser is what UserView shows of an account.
const auditUser = `u.id, u.username, u.name, u.email, coalesce(u.public_email, '') AS public_email, coalesce(u.state, 'active') AS state, coalesce(u.admin, false) AS admin, u.avatar, u.locked_at`

const ipColumns = `i.ip, i.data, ` + core.BannedIP + ` AS banned, i.created_at, i.last_seen_at`

// AuditRoutes adds the audit trail and the addresses, for the administrators.
func (s *API) AuditRoutes() {
	const tag = "Audit"
	s.Every("purge_audit", 6*time.Hour, s.PurgeAudit)
	s.Add("GET", "/v1/admin/ips", tag, "List the IP addresses, the last seen first", "search string Address, country, city, organization, reason of a ban or account\nbanned boolean Only the banned ones, or only the others\nuser_id integer Seen with this account", "IP[]", s.admin(func(c *C, _ *core.User) error {
		w := &core.Where{}
		if c.P.Has("banned") {
			w.Add(core.BannedIP+` = ?`, c.P.Bool("banned", false))
		}
		if id := c.P.Int("user_id", 0); id > 0 {
			w.Add(`EXISTS (SELECT 1 FROM gitness_ip_users l WHERE l.ip = i.ip AND l.user_id = ?)`, id)
		}
		if q := strings.TrimSpace(c.P.Str("search")); q != "" {
			q = core.Like(q)
			w.Add(`concat_ws(' ', i.ip, i.data->'geo'->>'country', i.data->'geo'->>'region', i.data->'geo'->>'city', i.data->'geo'->>'org', i.data->'geo'->>'isp', i.data->'ban'->>'reason') ILIKE ?
				OR EXISTS (SELECT 1 FROM gitness_ip_users l JOIN users u ON u.id = l.user_id WHERE l.ip = i.ip AND (u.username ILIKE ? OR u.name ILIKE ? OR u.email ILIKE ?))`, q, q, q, q)
		}
		ctx, p := c.R.Context(), c.Page()
		total, err := core.One[int](ctx, s.Pool, `SELECT count(*) FROM gitness_ips i WHERE `+w.SQL(), w.Args...)
		if err != nil {
			return err
		}
		list, err := core.Rows[ipRow](ctx, s.Pool, fmt.Sprintf(`SELECT %s FROM gitness_ips i WHERE %s ORDER BY i.last_seen_at DESC, i.ip LIMIT %d OFFSET %d`, ipColumns, w.SQL(), p.PerPage, p.Offset()), w.Args...)
		if err != nil {
			return err
		}
		out, err := s.ipViews(ctx, list)
		if err != nil {
			return err
		}
		return c.Paginated(p, total, out)
	}))
	s.Add("GET", "/v1/admin/ips/stats", tag, "Count the IP addresses", "", "IPStats", s.admin(func(c *C, _ *core.User) error {
		type stats struct {
			Total     int `json:"total"`
			Banned    int `json:"banned"`
			SeenToday int `json:"seen_today"`
			NewToday  int `json:"new_today"`
		}
		x, err := core.Row[stats](c.R.Context(), s.Pool, `SELECT count(*) total, count(*) FILTER (WHERE `+core.BannedIP+`) banned, count(*) FILTER (WHERE last_seen_at >= current_date) seen_today,
			count(*) FILTER (WHERE created_at >= current_date) new_today FROM gitness_ips i`)
		if err != nil {
			return err
		}
		return c.OK(x)
	}))
	s.Add("GET", "/v1/admin/ips/:ip", tag, "Show an IP address", "", "IP", s.admin(s.withIP(s.showIP)))
	s.Add("POST", "/v1/admin/ips/:ip/ban", tag, "Ban an IP address, even one never seen", "reason string Why", "IP", s.admin(s.withIP(func(c *C, u *core.User, ip string) error {
		if ip == c.ClientIP() {
			return &httpx.Error{Status: 409, Body: M{"message": "You can't ban your own IP address", "code": "ip_ban_self"}}
		}
		reason := strings.TrimSpace(c.P.Str("reason"))
		if len(reason) > 500 {
			return httpx.Invalid("reason is too long (500 characters at most)")
		}
		ctx := c.R.Context()
		// The administrators are looked for by the same statement: one may just have come from there.
		n, err := s.Pool.Exec(ctx, `INSERT INTO gitness_ips AS i (ip, data) SELECT $1, jsonb_build_object('ban', $2::jsonb)
			WHERE NOT EXISTS (SELECT 1 FROM gitness_ip_users l JOIN users a ON a.id = l.user_id WHERE l.ip = $1 AND a.admin)
			ON CONFLICT (ip) DO UPDATE SET data = i.data || excluded.data`, ip, M{"reason": reason, "by": u.Username, "at": time.Now().UTC().Format(time.RFC3339)})
		if err != nil {
			return err
		}
		if n.RowsAffected() == 0 {
			return &httpx.Error{Status: 409, Body: M{"message": "This IP address is associated with an administrator", "code": "ip_ban_admin"}}
		}
		s.BansChanged()
		core.TrailOf(ctx).Details = M{"reason": reason}
		s.Notify(fmt.Sprintf("[BAN] :no_entry: ip = %s, reason = %s, by = %s", ip, reason, u.Username))
		return s.showIP(c, u, ip)
	})))
	s.Add("DELETE", "/v1/admin/ips/:ip/ban", tag, "Lift the ban of an IP address", "", "IP", s.admin(s.withIP(func(c *C, u *core.User, ip string) error {
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE gitness_ips SET data = data - 'ban' WHERE ip = $1`, ip); err != nil {
			return err
		}
		s.BansChanged()
		s.Notify(fmt.Sprintf("[UNBAN] :white_check_mark: ip = %s, by = %s", ip, u.Username))
		return s.showIP(c, u, ip)
	})))
	s.Add("POST", "/v1/admin/ips/:ip/locate", tag, "Ask again where an IP address is", "", "IP", s.admin(s.withIP(func(c *C, u *core.User, ip string) error {
		if _, err := s.Locate(c.R.Context(), ip); err != nil {
			return err
		}
		return s.showIP(c, u, ip)
	})))
	s.Add("GET", "/v1/admin/audit", tag, "Read the audit trail, the last actions first",
		"search string Action, account, path, target, address or correlation id\nuser_id integer Actions of this account\nip string Actions from this address\nresult success|failure Only the accepted ones, or only the refused ones\nfrom date From this day, or this time\nto date Until this day, included, or this time", "AuditEvent[]", s.admin(s.auditTrail))
}

func (s *API) withIP(h func(c *C, u *core.User, ip string) error) func(c *C, u *core.User) error {
	return func(c *C, u *core.User) error {
		ip := httpx.NormalIP(c.Param("ip"))
		if ip == "" {
			return httpx.Invalid("this isn't an IP address")
		}
		core.TrailOf(c.R.Context()).Target = ip
		return h(c, u, ip)
	}
}

func (s *API) showIP(c *C, _ *core.User, ip string) error {
	list, err := core.Rows[ipRow](c.R.Context(), s.Pool, `SELECT `+ipColumns+` FROM gitness_ips i WHERE i.ip = $1`, ip)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return httpx.NotFound("IP address")
	}
	out, err := s.ipViews(c.R.Context(), list)
	if err != nil {
		return err
	}
	return c.OK(out[0])
}

// ipViews adds the accounts seen behind each address.
func (s *API) ipViews(ctx context.Context, list []ipRow) ([]M, error) {
	type link struct {
		core.User
		LinkIP     string
		Days       int
		LastSeenAt time.Time
	}
	ips := make([]string, len(list))
	for i, x := range list {
		ips[i] = x.IP
	}
	links, err := core.Rows[link](ctx, s.Pool, `SELECT `+auditUser+`, l.ip AS link_ip, l.days, l.last_seen_at FROM gitness_ip_users l JOIN users u ON u.id = l.user_id WHERE l.ip = ANY ($1) ORDER BY l.last_seen_at DESC`, ips)
	if err != nil {
		return nil, err
	}
	users := map[string][]M{}
	for _, l := range links {
		users[l.LinkIP] = append(users[l.LinkIP], merge(s.UserView(&l.User), M{"is_admin": l.Admin, "days": l.Days, "last_seen_at": httpx.Time(&l.LastSeenAt)}))
	}
	out := []M{}
	for _, x := range list {
		m := M{"ip": x.IP, "banned": x.Banned, "ban": nil, "geo": x.Data.Geo, "created_at": httpx.Time(&x.CreatedAt), "last_seen_at": httpx.Time(&x.LastSeenAt), "users": append([]M{}, users[x.IP]...)}
		if x.Banned {
			m["ban"] = x.Data.Ban
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *API) auditTrail(c *C, _ *core.User) error {
	w := &core.Where{}
	if id := c.P.Int("user_id", 0); id > 0 {
		w.Add(`e.user_id = ?`, id)
	}
	if ip := strings.TrimSpace(c.P.Str("ip")); ip != "" {
		if n := httpx.NormalIP(ip); n != "" {
			ip = n
		}
		w.Add(`e.ip = ?`, ip)
	}
	switch c.P.Str("result") {
	case "":
	case "success":
		w.Add(`(e.data->>'status')::int < 400`)
	case "failure":
		w.Add(`(e.data->>'status')::int >= 400`)
	default:
		return httpx.Invalid("result must be success or failure")
	}
	for name, cond := range map[string]string{"from": `e.created_at >= ?`, "to": `e.created_at < ?`} {
		v := strings.TrimSpace(c.P.Str(name))
		if v == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, v)
		if err != nil {
			if at, err = time.ParseInLocation(time.DateOnly, v, time.Local); err != nil {
				return httpx.Invalid(name + " isn't a date")
			}
			if name == "to" {
				at = at.AddDate(0, 0, 1)
			}
		}
		w.Add(cond, at)
	}
	if q := strings.TrimSpace(c.P.Str("search")); q != "" {
		like := core.Like(q)
		// The summary of a route is searched here: the database only has the route.
		var actions []string
		for action, summary := range s.summaries() {
			if strings.Contains(strings.ToLower(summary), strings.ToLower(q)) {
				actions = append(actions, action)
			}
		}
		w.Add(`concat_ws(' ', e.action, e.ip, e.data->>'username', e.data->>'as', e.data->>'path', e.data->>'target', e.data->>'cid') ILIKE ? OR u.username ILIKE ? OR u.name ILIKE ? OR u.email ILIKE ? OR e.action = ANY (?)`,
			like, like, like, like, actions)
	}
	ctx, p := c.R.Context(), c.Page()
	const from = ` FROM gitness_audit e LEFT JOIN users u ON u.id = e.user_id WHERE `
	total, err := core.One[int](ctx, s.Pool, `SELECT count(*)`+from+w.SQL(), w.Args...)
	if err != nil {
		return err
	}
	// The page first, then its accounts: the anonymous events have none.
	type raw struct {
		ID     int64
		UserID *int64
		Action string
		IP     *string
		Data   M
		Geo    M
		At     time.Time
	}
	list, err := core.Rows[raw](ctx, s.Pool, fmt.Sprintf(`SELECT e.id, e.user_id, e.action, e.ip, e.data, (SELECT i.data->'geo' FROM gitness_ips i WHERE i.ip = e.ip) AS geo, e.created_at AS at%s%s ORDER BY e.id DESC LIMIT %d OFFSET %d`, from, w.SQL(), p.PerPage, p.Offset()), w.Args...)
	if err != nil {
		return err
	}
	ids := []int64{}
	for _, e := range list {
		if e.UserID != nil {
			ids = append(ids, *e.UserID)
		}
	}
	found, err := core.Rows[core.User](ctx, s.Pool, `SELECT `+auditUser+` FROM users u WHERE u.id = ANY ($1)`, ids)
	if err != nil {
		return err
	}
	users := map[int64]M{}
	for i := range found {
		users[found[i].ID] = s.UserView(&found[i])
	}
	summaries, out := s.summaries(), []M{}
	for _, e := range list {
		m := M{"id": e.ID, "action": e.Action, "summary": summaries[e.Action], "ip": e.IP, "geo": e.Geo, "user": nil, "created_at": httpx.Time(&e.At)}
		if e.UserID != nil && users[*e.UserID] != nil {
			m["user"] = users[*e.UserID]
		}
		for _, k := range []string{"path", "status", "cid", "username", "as", "via", "target", "fields", "details", "ms"} {
			m[k] = e.Data[k]
		}
		out = append(out, m)
	}
	return c.Paginated(p, total, out)
}

// summaries tells in words what each audited route does.
func (s *API) summaries() map[string]string {
	s.summariesOnce.Do(func() {
		s.summaryOf = map[string]string{core.ActionPush: "Push commits", actionProvider: "Sign in with a provider", actionAuthorize: "Sign in to an application", actionAssertion: "Sign in to a SAML application"}
		for _, d := range s.docs {
			if key := d.Method + " " + patternOf(d.Path); d.Method != "GET" && s.summaryOf[key] == "" {
				s.summaryOf[key] = d.Summary
			}
		}
	})
	return s.summaryOf
}

// patternOf is the route of a documented path, for the router.
func patternOf(path string) string {
	if !rooted(path) {
		path = "/api/v4" + path
	}
	return pathParam.ReplaceAllString(path, "{$1}")
}

// newTrail starts the trail of a request. The router of the request is needed at the end.
func newTrail(r *http.Request, rctx *chi.Context, cid string) (*core.Trail, *http.Request) {
	tr := &core.Trail{IP: httpx.ClientIP(r), CID: cid}
	ctx := context.WithValue(r.Context(), chi.RouteCtxKey, rctx)
	return tr, r.WithContext(core.WithTrail(ctx, tr))
}
