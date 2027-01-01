package core

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Conversion is the last change of type of a repository, from git to scion or back.
type Conversion struct {
	ProjectID  int64
	Target     string
	Status     string
	Error      *string
	Total      int64
	UserID     *int64
	StartedAt  time.Time
	FinishedAt *time.Time
}

const (
	conversionJob = "convert_repository"
	// conversionTries counts the instances which stopped meanwhile too: a long conversion goes on with another one.
	conversionTries = 10
)

// ErrConverting refuses a change of the branches or the tags during a conversion.
const ErrConverting = InputError("The repository is being converted: it's read-only until the end.")

// Conversion reads the last conversion of a project, nil when there was none.
func (a *App) Conversion(ctx context.Context, project int64) (*Conversion, error) {
	return Row[Conversion](ctx, a.Pool, `SELECT project_id, target, status, error, total, user_id, started_at, finished_at FROM gitness_conversions WHERE project_id = $1`, project)
}

// Writable refuses the changes of a repository which is being converted or imported. It's read each time:
// the project may have been loaded before.
func (a *App) Writable(ctx context.Context, project int64) error {
	running, err := One[string](ctx, a.Pool, `SELECT target FROM gitness_conversions WHERE project_id = $1 AND status = 'running'`, project)
	switch {
	case err != nil || running == "":
		return err
	case running == Importing:
		return ErrImporting
	default:
		return ErrConverting
	}
}

// Locked reports a refusal of Writable.
func Locked(err error) bool { return err == ErrConverting || err == ErrImporting }

// Convert locks the repository and asks for its conversion, in the background. false: one is
// already running.
func (a *App) Convert(ctx context.Context, p *Project, u *User, target string) (started bool, err error) {
	err = a.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO gitness_conversions AS c (project_id, target, user_id) VALUES ($1, $2, $3)
			ON CONFLICT (project_id) DO UPDATE SET target = excluded.target, user_id = excluded.user_id, status = 'running', error = NULL, total = 0, started_at = now(), finished_at = NULL
			WHERE c.status <> 'running'`, p.ID, target, u.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		started = true
		return a.Enqueue(ctx, tx, conversionJob, Task{Project: p.ID, User: u.ID}, Options{Attempts: conversionTries})
	})
	return started && err == nil, err
}

// Conversions says who converts the repositories, and who puts one back as it was when its
// job died. To call before Work.
func (a *App) Conversions(run func(ctx context.Context, c *Conversion, p *Project, u *User) error, undo func(ctx context.Context, c *Conversion, why string) error) {
	a.importJobs()
	a.HandleLong(conversionJob, func(ctx context.Context, t Task, p *Project, u *User) error {
		return a.WithLock(ctx, fmt.Sprint("conversion:", p.ID), 10*time.Minute, func(ctx context.Context) error {
			c, err := a.Conversion(ctx, p.ID)
			if err != nil || c == nil || c.Status != "running" {
				return err
			}
			if err := run(ctx, c, p, u); err != nil || c.Target != Importing {
				return err
			}
			if now, err := a.Conversion(ctx, p.ID); err != nil || now == nil || now.Status != "success" {
				return err
			}
			a.afterImport(ctx, t, p, u)
			return nil
		})
	})
	a.Every("conversions", time.Minute, func(ctx context.Context) error {
		l, err := Rows[Conversion](ctx, a.Pool, `SELECT project_id, target, status, error, total, user_id, started_at, finished_at FROM gitness_conversions c WHERE status = 'running' AND started_at < now() - interval '5 minutes'
			AND NOT EXISTS (SELECT 1 FROM gitness_jobs j WHERE j.kind IN ($1, $2) AND j.failed_at IS NULL AND (j.payload->>'project')::bigint = c.project_id)`, conversionJob, importKind)
		if err != nil {
			return err
		}
		for i := range l {
			if l[i].Target == Importing {
				p, err := a.ProjectByID(ctx, l[i].ProjectID)
				if err != nil || p == nil {
					return err
				}
				if err := undo(ctx, &l[i], "It stopped before its end"); err != nil {
					return err
				}
				if err := a.failImport(ctx, p, ""); err != nil { // an empty repository, if there's none
					return err
				}
			} else if err := undo(ctx, &l[i], "The conversion stopped before its end. Nothing has changed."); err != nil {
				return err
			}
		}
		return nil
	})
}
