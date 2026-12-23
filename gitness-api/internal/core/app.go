// Package core holds what the API, git and the CI/CD share: the users, the groups, the
// projects, who may do what, and the events.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"gitness-api/internal/config"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/gitx"
)

// GitLabVersion is what /api/v4/version answers: the version of the API and of the
// runner protocol gitness follows.
const GitLabVersion = "19.8.0"

// App is the shared state.
type App struct {
	Cfg  config.Config
	Pool *pgxpool.Pool
	Box  *crypt.Box
	// HooksDir has the git hooks of the pushes.
	HooksDir string

	// OnPush is called after a push, for each reference.
	OnPush []func(ctx context.Context, p *Project, u *User, change RefChange)
	// Hook sends an event to the webhooks: kind is a column of web_hooks (push_events...).
	Hook func(ctx context.Context, p *Project, kind string, payload map[string]any)
	// Notify writes to Discord.
	Notify func(text string)

	background chan func(context.Context)
}

// New builds the application.
func New(cfg config.Config, pool *pgxpool.Pool) *App {
	return &App{Cfg: cfg, Pool: pool, Box: crypt.New(cfg.DBKeyBase),
		Hook:   func(context.Context, *Project, string, map[string]any) {},
		Notify: func(string) {}, background: make(chan func(context.Context), 10_000)}
}

// Go runs a task in the background. The tasks are lost when the process stops: the
// schedulers find again what matters (pipelines, deletions).
func (a *App) Go(name string, task func(ctx context.Context)) {
	job := func(ctx context.Context) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("background task failed", "task", name, "panic", v)
			}
		}()
		task(ctx)
	}
	select {
	case a.background <- job:
	default:
		slog.Warn("too many background tasks, this one is run at once", "task", name)
		job(context.Background())
	}
}

// Work runs the background tasks until the context ends, then the ones left.
func (a *App) Work(ctx context.Context, workers int) {
	done := make(chan struct{})
	for range workers {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case job := <-a.background:
					job(context.WithoutCancel(ctx))
				case <-ctx.Done():
					for {
						select {
						case job := <-a.background:
							job(context.WithoutCancel(ctx))
						default:
							return
						}
					}
				}
			}
		}()
	}
	for range workers {
		<-done
	}
}

// Tx runs f in a transaction.
func (a *App) Tx(ctx context.Context, f func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, a.Pool, f)
}

// Rows reads the rows of a query in structures, by column name.
func Rows[T any](ctx context.Context, q db.Q, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[T])
	if list == nil {
		list = []T{}
	}
	return list, err
}

// Row reads one row, nil when there's none.
func Row[T any](ctx context.Context, q db.Q, sql string, args ...any) (*T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	v, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByNameLax[T])
	if db.NotFound(err) {
		return nil, nil
	}
	return v, err
}

// Col reads a column.
func Col[T any](ctx context.Context, q db.Q, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[T])
}

// One reads a value: the zero value when there's no row.
func One[T any](ctx context.Context, q db.Q, sql string, args ...any) (v T, err error) {
	err = q.QueryRow(ctx, sql, args...).Scan(&v)
	if db.NotFound(err) {
		err = nil
	}
	return v, err
}

// Where builds the conditions of a list.
type Where struct {
	conds []string
	raw   []string
	Args  []any
}

// Add adds a condition: each ? takes the next argument.
func (w *Where) Add(cond string, args ...any) {
	w.raw = append(w.raw, "("+cond+")")
	for _, v := range args {
		w.Args = append(w.Args, v)
		cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(w.Args)), 1)
	}
	w.conds = append(w.conds, "("+cond+")")
}

// SQL is the whole condition.
// Raw is the condition with its question marks, to put it inside another one with the
// same arguments.
func (w *Where) Raw() string {
	if len(w.raw) == 0 {
		return "true"
	}
	return strings.Join(w.raw, " AND ")
}

func (w *Where) SQL() string {
	if len(w.conds) == 0 {
		return "true"
	}
	return strings.Join(w.conds, " AND ")
}

// Like escapes a search for ILIKE.
func Like(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s) + "%"
}

// Slugify is CI_*_SLUG: at most 63 characters, of [a-z0-9-].
func Slugify(s string) string {
	s = strings.ToLower(s)
	if len(s) > 63 {
		s = s[:63]
	}
	return strings.Trim(slugRe.ReplaceAllString(s, "-"), "-")
}

var (
	slugRe = regexp.MustCompile(`[^a-z0-9]`)
	pathRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	badRe  = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
)

// PathOf makes the path of a project or a group from its name.
func PathOf(name string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(name) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return strings.ToLower(strings.Trim(badRe.ReplaceAllString(b.String(), "-"), "-."))
}

var reserved = map[string]bool{"-": true, ".well-known": true, "admin": true, "api": true, "assets": true, "dashboard": true,
	"explore": true, "groups": true, "health": true, "help": true, "import": true, "login": true, "logout": true, "projects": true,
	"public": true, "search": true, "snippets": true, "static": true, "unsubscribes": true, "uploads": true, "users": true, "v1": true, "v2": true,
	"favicon.ico": true, "robots.txt": true, "sitemap.xml": true, "manifest.json": true, "metrics": true, "oauth": true, "profile": true}

// ValidPath checks the path of a namespace or a project.
func ValidPath(p string, root bool) bool {
	return len(p) <= 255 && pathRe.MatchString(p) && !strings.HasSuffix(p, ".git") && !strings.HasSuffix(p, ".atom") &&
		!strings.HasSuffix(p, ".") && !strings.Contains(p, "..") && !(root && reserved[strings.ToLower(p)])
}

// HashedDir is GitLab's hashed storage: @hashed/aa/bb/<sha256 of the project's id>.
func HashedDir(root string, id int64) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(id, 10)))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(root, h[:2], h[2:4], h)
}

// Repo is the project's repository.
func (a *App) Repo(p *Project) gitx.Repo { return a.repoAt(p, ".git") }

// WikiRepo is the project's wiki.
func (a *App) WikiRepo(p *Project) gitx.Repo { return a.repoAt(p, ".wiki.git") }

func (a *App) repoAt(p *Project, suffix string) gitx.Repo {
	rel := p.FullPath // the projects created before the hashed storage
	if p.StorageVersion != nil && *p.StorageVersion >= 1 {
		rel = HashedDir("@hashed", p.ID)
	}
	return gitx.Repo{Dir: filepath.Join(a.Cfg.ReposPath, rel+suffix), HooksDir: a.HooksDir}
}

// WebURL is an address of the interface.
func (a *App) WebURL(format string, args ...any) string {
	return a.Cfg.ExternalURL + "/" + strings.TrimPrefix(fmt.Sprintf(format, args...), "/")
}

// Ptr is the address of a value.
func Ptr[T any](v T) *T { return &v }

// Deref is the value, or its zero value.
func Deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// Now is the time written in GitLab's columns.
func Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
