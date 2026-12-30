package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gitness-api/internal/geo"
)

// Trail is what a request leaves behind: the layers which answer it fill it, and Track reads it
// at the end.
type Trail struct {
	// IP is the address of the client, "" when it's unknown.
	IP, CID string
	// User is the caller, As the account an administrator acts for (sudo).
	User *User
	As   string
	// Via is how they came: session, token, job, password, ssh...
	Via string
	// Token is the name of their access token.
	Token string
	// Known: the caller proved who they are, from their own machine. Their address is then theirs.
	Known bool
	// Action is the method and the route. Empty: nothing to audit.
	Action, Path string
	// Target is what was changed: a project, a group, an account, an address.
	Target string
	// Fields are the names of the parameters, never their values.
	Fields  []string
	Details map[string]any
	Status  int
	Took    time.Duration
}

// ActionPush is the action of a push, over HTTP or SSH.
const ActionPush = "git push"

// ActionDockerPush is the action of a push to the container registry.
const ActionDockerPush = "docker push"

type trailKey struct{}

// WithTrail puts a trail in the context of a request.
func WithTrail(ctx context.Context, t *Trail) context.Context {
	return context.WithValue(ctx, trailKey{}, t)
}

// TrailOf is the trail of a request, never nil.
func TrailOf(ctx context.Context) *Trail {
	if t, ok := ctx.Value(trailKey{}).(*Trail); ok {
		return t
	}
	return &Trail{}
}

// Caller tells who makes the request.
func (t *Trail) Caller(x *Auth) {
	if x == nil {
		return
	}
	switch {
	case x.Job != nil:
		t.Via = "job"
	case x.Token != nil:
		t.Via, t.Token = "token", x.Token.Name
	case x.Session != nil:
		t.Via = "session"
	case x.Deploy != nil:
		t.Via = "deploy token"
	case x.User != nil:
		t.Via = "password"
	}
	t.User = x.User
	if x.Admin != nil {
		t.User, t.As = x.Admin, x.User.Username
	}
	// A job runs on the machine of its runner, not on the one of its user.
	t.Known = x.User != nil && x.Job == nil
}

const (
	banRefresh = 20 * time.Second
	visitEvery = time.Hour
	maxSeen    = 100000
	// adminLinked is an address which was seen with an administrator: it's never banned.
	adminLinked = `EXISTS (SELECT 1 FROM gitness_ip_users l JOIN users a ON a.id = l.user_id WHERE l.ip = i.ip AND a.admin)`
	// BannedIP is the condition of a banned address, i.
	BannedIP = `(i.data->'ban' IS NOT NULL AND NOT ` + adminLinked + `)`
)

// watch follows the addresses: the bans, the visits and the audit trail.
type watch struct {
	mu     sync.RWMutex
	bans   map[string]bool
	loaded time.Time
	load   sync.Mutex

	seenMu sync.Mutex
	seen   map[string]time.Time

	trails, places chan Trail
	geo            *geo.Locator
}

func newWatch(token string) *watch {
	return &watch{bans: map[string]bool{}, seen: map[string]time.Time{}, trails: make(chan Trail, 10000), places: make(chan Trail, 1000), geo: geo.New(token)}
}

// Banned reports a banned address. When the list can't be read, the last one is kept.
func (a *App) Banned(ctx context.Context, ip string) bool {
	w := a.watch
	if !a.Cfg.IPGuard || ip == "" {
		return false
	}
	stale := func() bool {
		w.mu.RLock()
		defer w.mu.RUnlock()
		return time.Since(w.loaded) > banRefresh
	}
	if stale() {
		w.load.Lock()
		if stale() {
			a.readBans(ctx)
		}
		w.load.Unlock()
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.bans[ip]
}

func (a *App) readBans(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	list, err := Col[string](ctx, a.Pool, `SELECT i.ip FROM gitness_ips i WHERE `+BannedIP)
	w := a.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loaded = time.Now()
	if err != nil {
		slog.Warn("the banned addresses can't be read", "error", err)
		return
	}
	w.bans = make(map[string]bool, len(list))
	for _, ip := range list {
		w.bans[ip] = true
	}
}

// BansChanged makes this instance read the list again. The others do within banRefresh.
func (a *App) BansChanged() {
	a.watch.mu.Lock()
	a.watch.loaded = time.Time{}
	a.watch.mu.Unlock()
}

// Refused tells a banned visitor on Discord and in the logs, once an hour.
func (a *App) Refused(ip, what, cid string) {
	if a.watch.first("ban:" + ip) {
		slog.Warn("banned address", "ip", ip, "tried", what, "cid", cid)
		a.Notify(fmt.Sprintf("[BAN] :rotating_light: banned address, ip = %s, tried %s, cid = %s", ip, what, cid))
	}
}

// first is true once an hour for a key.
func (w *watch) first(key string) bool {
	now := time.Now()
	w.seenMu.Lock()
	defer w.seenMu.Unlock()
	if at, ok := w.seen[key]; ok && now.Sub(at) < visitEvery {
		return false
	}
	if len(w.seen) >= maxSeen {
		for k, at := range w.seen {
			if now.Sub(at) >= visitEvery {
				delete(w.seen, k)
			}
		}
		if len(w.seen) >= maxSeen {
			clear(w.seen)
		}
	}
	w.seen[key] = now
	return true
}

// Track records a request once it's answered. It never slows it down: the work is done by Follow.
func (a *App) Track(t *Trail) {
	c := *t
	if !a.Cfg.Audit {
		c.Action = ""
	}
	visit := a.Cfg.IPGuard && c.IP != ""
	if c.Action == "" && !visit {
		return
	}
	if c.Action == "" { // most of the requests: nothing to write when they were seen in the hour
		w := a.watch
		key := visitKey(&c)
		w.seenMu.Lock()
		at, ok := w.seen[key]
		w.seenMu.Unlock()
		if ok && time.Since(at) < visitEvery {
			return
		}
	}
	select {
	case a.watch.trails <- c:
	default:
		slog.Warn("too many requests to record, one is dropped", "cid", c.CID)
	}
}

func visitKey(t *Trail) string {
	if t.Known && t.User != nil {
		return fmt.Sprintf("user:%d:%s", t.User.ID, t.IP)
	}
	return "ip:" + t.IP
}

// Follow writes what Track was given until the context ends, then what is left.
func (a *App) Follow(ctx context.Context) {
	var wg sync.WaitGroup
	run := func(queue chan Trail, do func(Trail) error, drain bool) {
		defer wg.Done()
		one := func(t Trail) {
			if err := do(t); err != nil {
				slog.Warn("a request isn't recorded", "cid", t.CID, "error", err)
			}
		}
		for {
			select {
			case t := <-queue:
				one(t)
			case <-ctx.Done():
				for drain {
					select {
					case t := <-queue:
						one(t)
					default:
						return
					}
				}
				return
			}
		}
	}
	wg.Add(3)
	go run(a.watch.trails, a.record, true)
	go run(a.watch.trails, a.record, true)
	go run(a.watch.places, func(t Trail) error { _, err := a.Locate(ctx, t.IP); return err }, false)
	wg.Wait()
}

func (a *App) record(t Trail) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if a.Cfg.IPGuard && t.IP != "" && a.watch.first(visitKey(&t)) {
		if err := a.visit(ctx, &t); err != nil {
			a.warn("visit of an address", err)
		}
	}
	if t.Action == "" {
		return nil
	}
	data := map[string]any{"path": clean(t.Path, 500), "status": t.Status, "cid": t.CID, "ms": t.Took.Milliseconds()}
	var user *int64
	if t.User != nil {
		user, data["username"] = &t.User.ID, t.User.Username
	}
	for k, v := range map[string]string{"as": t.As, "via": t.Via, "target": t.Target} {
		if v != "" {
			data[k] = clean(v, 500)
		}
	}
	if len(t.Fields) > 0 {
		data["fields"] = t.Fields
	}
	if len(t.Details) > 0 {
		data["details"] = t.Details
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var ip *string
	if t.IP != "" {
		ip = &t.IP
	}
	// The account may be deleted already, by this very request.
	_, err = a.Pool.Exec(ctx, `INSERT INTO gitness_audit (user_id, action, ip, data) VALUES ((SELECT id FROM users WHERE id = $1), $2, $3, $4)`, user, clean(t.Action, 255), ip, raw)
	return err
}

// clean makes a text which PostgreSQL accepts, of a limited size.
func clean(s string, size int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "")
	if r := []rune(s); len(r) > size {
		s = string(r[:size])
	}
	return s
}

func (a *App) visit(ctx context.Context, t *Trail) error {
	located, err := One[bool](ctx, a.Pool, `INSERT INTO gitness_ips AS i (ip) VALUES ($1) ON CONFLICT (ip) DO UPDATE SET last_seen_at = now() RETURNING i.data->'geo' IS NOT NULL`, t.IP)
	if err != nil {
		return err
	}
	if !located && a.Cfg.Geo && geo.Public(t.IP) {
		select {
		case a.watch.places <- *t:
		default: // at the next visit
		}
	}
	if !t.Known || t.User == nil {
		return nil
	}
	_, err = a.Pool.Exec(ctx, `INSERT INTO gitness_ip_users AS l (ip, user_id) SELECT $1, id FROM users WHERE id = $2
		ON CONFLICT (ip, user_id) DO UPDATE SET days = l.days + CASE WHEN l.last_seen_at::date < current_date THEN 1 ELSE 0 END, last_seen_at = now()`, t.IP, t.User.ID)
	return err
}

// Locate asks where an address is and keeps the answer. nil: the providers don't know.
func (a *App) Locate(ctx context.Context, ip string) (*geo.Info, error) {
	if !a.Cfg.Geo {
		return nil, nil
	}
	g := a.watch.geo.Locate(ctx, ip)
	if g == nil {
		return nil, nil
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	_, err = a.Pool.Exec(ctx, `UPDATE gitness_ips SET data = jsonb_set(data, '{geo}', $2) WHERE ip = $1`, ip, raw)
	return g, err
}

// PurgeAudit deletes what is older than the retention. The banned addresses stay.
func (a *App) PurgeAudit(ctx context.Context) error {
	days := a.Cfg.AuditDays
	if days <= 0 {
		return nil
	}
	if _, err := a.Pool.Exec(ctx, `DELETE FROM gitness_audit WHERE created_at < now() - make_interval(days => $1)`, days); err != nil {
		return err
	}
	_, err := a.Pool.Exec(ctx, `DELETE FROM gitness_ips WHERE last_seen_at < now() - make_interval(days => $1) AND data->'ban' IS NULL`, days)
	return err
}
