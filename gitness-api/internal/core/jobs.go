package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/db"
)

// The jobs, the periodic tasks and the locks are rows of the database, so that several
// instances share them. The locks follow cwmerch's internal/infra.

// ErrLocked means that someone else holds the lock.
var ErrLocked = errors.New("locked")

const (
	jobLease    = 2 * time.Minute
	jobPoll     = time.Second
	jobMaxDelay = 10 * time.Minute
	slowWorkers = 3
	longWorkers = 2
)

// Task is the content of a job. The user and the project are read again when it runs.
type Task struct {
	User    int64           `json:"user,omitempty"`
	Project int64           `json:"project,omitempty"`
	ID      int64           `json:"id,omitempty"`
	Action  string          `json:"action,omitempty"`
	Text    string          `json:"text,omitempty"`
	Changes map[string]any  `json:"changes,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// With puts a value in Data.
func (t Task) With(v any) Task {
	raw, err := json.Marshal(v)
	if err != nil {
		slog.Error("job data", "error", err)
	}
	t.Data = raw
	return t
}

// TaskData reads what With wrote.
func TaskData(t Task, v any) error {
	if err := json.Unmarshal(t.Data, v); err != nil {
		return Final{err}
	}
	return nil
}

// Options of a job.
type Options struct {
	Delay time.Duration
	// Key: when a waiting job has the same key, nothing is added.
	Key string
	// Attempts before giving up, 5 by default.
	Attempts int
}

// Worker does a job. It may run twice when an instance dies: an error puts it back for later.
type Worker func(ctx context.Context, t Task, p *Project, u *User) error

// Final is an error which another try wouldn't change.
type Final struct{ Err error }

func (e Final) Error() string { return e.Err.Error() }
func (e Final) Unwrap() error { return e.Err }

type shared struct {
	workers map[string]Worker
	pools   map[string]int // the workers of a kind which doesn't share the ones of the others
	every   []periodic
	kick    chan struct{}
	name    string
}

type periodic struct {
	name     string
	interval time.Duration
	run      func(ctx context.Context) error
}

func newShared() shared {
	host, _ := os.Hostname()
	return shared{workers: map[string]Worker{}, pools: map[string]int{}, kick: make(chan struct{}, 1), name: host + "-" + token()[:8]}
}

func token() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Handle says who does a kind of job. To call before Work.
func (a *App) Handle(kind string, w Worker) { a.jobs.workers[kind] = w }

// HandleSlow is Handle for the jobs which wait for a server outside: they have their own workers,
// so that a silent one doesn't hold the pipelines.
func (a *App) HandleSlow(kind string, w Worker) {
	a.Handle(kind, w)
	a.jobs.pools[kind] = slowWorkers
}

// HandleLong is Handle for the jobs which may last for hours: neither the pipelines nor the webhooks wait for them.
func (a *App) HandleLong(kind string, w Worker) {
	a.Handle(kind, w)
	a.jobs.pools[kind] = longWorkers
}

// HandleMany is Handle for the jobs which wait for a long time without any work here: they have n workers of their own.
func (a *App) HandleMany(kind string, n int, w Worker) {
	a.Handle(kind, w)
	a.jobs.pools[kind] = n
}

// Every runs a task at an interval, on one instance at a time. To call before Work.
func (a *App) Every(name string, interval time.Duration, run func(ctx context.Context) error) {
	a.jobs.every = append(a.jobs.every, periodic{name, interval, run})
}

// Enqueue adds a job, in the transaction q when there's one.
func (a *App) Enqueue(ctx context.Context, q db.Q, kind string, t Task, o Options) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if o.Attempts == 0 {
		o.Attempts = 5
	}
	var key *string
	if o.Key != "" {
		key = &o.Key
	}
	_, err = q.Exec(ctx, `INSERT INTO gitness_jobs (kind, payload, unique_key, max_attempts, run_at) VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))
		ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND locked_by IS NULL AND failed_at IS NULL DO NOTHING`, kind, raw, key, o.Attempts, o.Delay.Seconds())
	if err == nil && o.Delay == 0 {
		select {
		case a.jobs.kick <- struct{}{}:
		default:
		}
	}
	return err
}

// Later adds a job once the work of a request is done: a failure is only logged, and the
// end of the request doesn't cancel it.
func (a *App) Later(ctx context.Context, kind string, t Task) { a.later(ctx, kind, t, Options{}) }

// LaterDelete is Later for a deletion. Nobody sees what is being deleted, to ask for it again: it goes on for
// hours when the object storage doesn't answer.
func (a *App) LaterDelete(ctx context.Context, kind string, t Task) {
	a.later(ctx, kind, t, Options{Attempts: 50})
}

func (a *App) later(ctx context.Context, kind string, t Task, o Options) {
	if err := a.Enqueue(context.WithoutCancel(ctx), a.Pool, kind, t, o); err != nil {
		a.warn("job "+kind, err)
	}
}

type job struct {
	ID          int64
	Kind        string
	Payload     []byte
	Attempts    int
	MaxAttempts int
}

// Work does the jobs and the periodic tasks until the context ends, then waits for the
// ones it has begun. The others stay in the table, for another instance.
func (a *App) Work(ctx context.Context, workers int) {
	var wg sync.WaitGroup
	for _, p := range a.jobs.every {
		wg.Add(1)
		go func() { defer wg.Done(); a.repeat(ctx, p) }()
	}
	fast, pools := []string{}, map[int][]string{}
	for k := range a.jobs.workers {
		if n := a.jobs.pools[k]; n > 0 {
			pools[n] = append(pools[n], k)
		} else {
			fast = append(fast, k)
		}
	}
	for n, kinds := range pools {
		wg.Add(1)
		go func() { defer wg.Done(); a.workOn(ctx, kinds, n, nil) }()
	}
	a.workOn(ctx, fast, workers, a.jobs.kick)
	wg.Wait()
}

// workOn does the jobs of some kinds. kick tells that there's a new one.
func (a *App) workOn(ctx context.Context, kinds []string, workers int, kick <-chan struct{}) {
	var wg sync.WaitGroup
	free := make(chan struct{}, workers)
	for range workers {
		free <- struct{}{}
	}
	tick := time.NewTicker(jobPoll)
	defer tick.Stop()
	for ctx.Err() == nil {
		n := 0
		select {
		case <-free:
			n = 1
		case <-ctx.Done():
			continue
		}
		for more := true; more && n < workers; {
			select {
			case <-free:
				n++
			default:
				more = false
			}
		}
		list, err := a.claim(ctx, kinds, n)
		if err != nil && ctx.Err() == nil {
			a.warn("jobs", err)
		}
		for range n - len(list) {
			free <- struct{}{}
		}
		for _, j := range list {
			wg.Add(1)
			go func() {
				defer func() { free <- struct{}{}; wg.Done() }()
				a.do(context.WithoutCancel(ctx), j)
			}()
		}
		if len(list) < n { // nothing left
			select {
			case <-ctx.Done():
			case <-kick:
			case <-tick.C:
			}
		}
	}
	wg.Wait()
}

// claim takes n jobs at most. The ARRAY is read once: in a join, PostgreSQL may run the
// subquery again for each row, and lock more jobs than its LIMIT.
func (a *App) claim(ctx context.Context, kinds []string, n int) ([]job, error) {
	return Rows[job](ctx, a.Pool, `UPDATE gitness_jobs j SET locked_by = $1, locked_until = now() + make_interval(secs => $2), attempts = j.attempts + 1
		WHERE j.id = ANY (ARRAY(SELECT id FROM gitness_jobs WHERE failed_at IS NULL AND run_at <= now() AND (locked_by IS NULL OR locked_until < now()) AND kind = ANY($3)
			ORDER BY run_at, id LIMIT $4 FOR UPDATE SKIP LOCKED)) RETURNING j.id, j.kind, j.payload, j.attempts, j.max_attempts`, a.jobs.name, jobLease.Seconds(), kinds, n)
}

func (a *App) do(ctx context.Context, j job) {
	stop := a.renew(ctx, jobLease, func() (bool, error) {
		tag, err := a.Pool.Exec(ctx, `UPDATE gitness_jobs SET locked_until = now() + make_interval(secs => $3) WHERE id = $1 AND locked_by = $2`, j.ID, a.jobs.name, jobLease.Seconds())
		return tag.RowsAffected() > 0, err
	}, func() {})
	err := a.perform(ctx, j)
	stop()
	if err == nil {
		_, err = a.Pool.Exec(ctx, `DELETE FROM gitness_jobs WHERE id = $1 AND locked_by = $2`, j.ID, a.jobs.name)
		a.warn("job done", err)
		return
	}
	slog.Error("job failed", "kind", j.Kind, "id", j.ID, "attempt", j.Attempts, "error", err)
	if j.Attempts >= j.MaxAttempts || errors.As(err, new(Final)) {
		_, err = a.Pool.Exec(ctx, `UPDATE gitness_jobs SET failed_at = now(), locked_by = NULL, locked_until = NULL, last_error = left($3, 2000) WHERE id = $1 AND locked_by = $2`, j.ID, a.jobs.name, err.Error())
	} else {
		delay := min(time.Duration(j.Attempts*j.Attempts*5)*time.Second, jobMaxDelay)
		// The key is released: another job with the same one may be waiting already.
		_, err = a.Pool.Exec(ctx, `UPDATE gitness_jobs SET unique_key = NULL, locked_by = NULL, locked_until = NULL, last_error = left($3, 2000), run_at = now() + make_interval(secs => $4) WHERE id = $1 AND locked_by = $2`,
			j.ID, a.jobs.name, err.Error(), delay.Seconds())
	}
	a.warn("job failure", err)
}

func (a *App) perform(ctx context.Context, j job) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	// A job which took its instance down with it comes back without having failed.
	if j.Attempts > j.MaxAttempts {
		return errors.New("too many attempts")
	}
	var t Task
	if err := json.Unmarshal(j.Payload, &t); err != nil {
		return err
	}
	var p *Project
	var u *User
	if t.Project != 0 {
		if p, err = a.ProjectByID(ctx, t.Project); err != nil {
			return err
		}
		if p == nil {
			return nil // deleted meanwhile
		}
	}
	if t.User != 0 {
		if u, err = a.UserByID(ctx, t.User); err != nil {
			return err
		}
		if u == nil {
			return nil
		}
	}
	return a.jobs.workers[j.Kind](context.WithValue(ctx, tryKey{}, j), t, p, u)
}

type tryKey struct{}

// Try tells which attempt a job is at, and the most it may have.
func Try(ctx context.Context) (n, most int) {
	j, _ := ctx.Value(tryKey{}).(job)
	return j.Attempts, j.MaxAttempts
}

// repeat runs a periodic task when its time has come and no other instance took it.
func (a *App) repeat(ctx context.Context, p periodic) {
	_, err := a.Pool.Exec(ctx, `INSERT INTO gitness_schedules (name) VALUES ($1) ON CONFLICT DO NOTHING`, p.name)
	if err != nil && ctx.Err() == nil {
		a.warn("schedule "+p.name, err)
	}
	t := time.NewTicker(min(p.interval, 15*time.Second))
	defer t.Stop()
	for {
		tag, err := a.Pool.Exec(ctx, `UPDATE gitness_schedules SET next_run_at = now() + make_interval(secs => $2), last_run_at = now() WHERE name = $1 AND next_run_at <= now()`, p.name, p.interval.Seconds())
		if err == nil && tag.RowsAffected() > 0 {
			err = a.WithLock(ctx, "schedule:"+p.name, 0, p.run)
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrLocked) {
			slog.Error("periodic task failed", "task", p.name, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

const lockTTL = time.Minute

// WithLock runs f while holding a lock, whatever the instance. It waits for it, up to
// wait, then answers ErrLocked. The context of f ends if the lock is lost.
func (a *App) WithLock(ctx context.Context, name string, wait time.Duration, f func(ctx context.Context) error) error {
	me, deadline := token(), time.Now().Add(wait)
	for {
		tag, err := a.Pool.Exec(ctx, `INSERT INTO gitness_locks AS l (name, token, expires_at) VALUES ($1, $2, now() + make_interval(secs => $3))
			ON CONFLICT (name) DO UPDATE SET token = excluded.token, expires_at = excluded.expires_at, created_at = now() WHERE l.expires_at < now()`, name, me, lockTTL.Seconds())
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			break
		}
		if time.Now().After(deadline) {
			return ErrLocked
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	always := context.WithoutCancel(ctx)
	stop := a.renew(always, lockTTL, func() (bool, error) {
		tag, err := a.Pool.Exec(always, `UPDATE gitness_locks SET expires_at = now() + make_interval(secs => $3) WHERE name = $1 AND token = $2`, name, me, lockTTL.Seconds())
		return tag.RowsAffected() > 0, err
	}, cancel)
	defer func() {
		stop()
		_, err := a.Pool.Exec(always, `DELETE FROM gitness_locks WHERE name = $1 AND token = $2`, name, me)
		a.warn("lock release", err)
	}()
	return f(held)
}

// renew keeps a lease until the function it returns is called. lost is called when someone
// else has it, or when the database can't be reached for the whole lease.
func (a *App) renew(ctx context.Context, ttl time.Duration, extend func() (bool, error), lost func()) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(ttl / 4)
		defer t.Stop()
		last := time.Now()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				ok, err := extend()
				if err == nil && ok {
					last = time.Now()
				} else if err == nil || time.Since(last) > ttl {
					lost()
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

// PurgeShared removes the old failures and the locks of the dead instances.
func (a *App) PurgeShared(ctx context.Context) error {
	return a.Tx(ctx, func(tx pgx.Tx) error {
		for _, sql := range []string{`DELETE FROM gitness_jobs WHERE failed_at < now() - interval '7 days'`, `DELETE FROM gitness_locks WHERE expires_at < now() - interval '1 day'`,
			`DELETE FROM gitness_sessions WHERE expires_at < now()`} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}
		return nil
	})
}
