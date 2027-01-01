package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/gitx"
)

// Importing is the target of a conversion which fills the repository of a new project from another server.
const Importing = "import"

// Filling reports a project whose repository is being copied from another server.
func (p *Project) Filling() bool { return p.Import != nil && *p.Import == "running" }

const (
	importKind    = "import_repository"
	importWorkers = 4
	// importTries is for a network which was cut.
	importTries = 3
	withSkills  = "skills"

	// ErrImporting refuses a change of the repository while it's being filled.
	ErrImporting = InputError("The repository is being imported: it can't be changed until the end.")

	importAddress = "Check the address of the repository, and its credentials"
)

// importOrder is what a job needs. The address may have a password.
type importOrder struct {
	URL   string // encrypted
	Scion bool
}

// startImport asks for the copy, in the background. The project is already locked, and its repository is empty meanwhile.
func (a *App) startImport(ctx context.Context, p *Project, u *User, n NewProject) error {
	if _, err := gitx.Init(ctx, a.GitDir(p, ".git"), "main"); err != nil {
		return err
	}
	t := Task{Project: p.ID, User: u.ID}.With(importOrder{URL: a.Box.EncryptToken(n.ImportURL), Scion: n.Scion})
	if n.Skills {
		t.Action = withSkills
	}
	return a.Enqueue(ctx, a.Pool, importKind, t, Options{Attempts: 10})
}

// runImport copies the repository beside its place, then puts it there. A scion project goes on with a conversion,
// under the same lock.
func (a *App) runImport(ctx context.Context, t Task, p *Project, u *User) error {
	var o importOrder
	if err := TaskData(t, &o); err != nil {
		return err
	}
	repo := gitx.Repo{Dir: a.GitDir(p, ".git")}
	if !repo.Exists() || repo.IsEmpty(ctx) { // else it's there since a try which died
		url, err := a.Box.DecryptToken(o.URL)
		if err != nil {
			return Final{err}
		}
		tmp := a.GitDir(p, ".import")
		if err := os.RemoveAll(tmp); err != nil {
			return err
		}
		defer func() { a.warn("temporary repository", os.RemoveAll(tmp)) }()
		if _, err := gitx.CloneInto(ctx, url, tmp); err != nil {
			return err
		}
		c, err := a.Conversion(ctx, p.ID)
		if err != nil || c == nil || c.Status != "running" { // the project was deleted meanwhile
			return err
		}
		if err := errors.Join(os.RemoveAll(repo.Dir), os.Rename(tmp, repo.Dir)); err != nil {
			return err
		}
	}
	a.protectDefault(ctx, p)
	if o.Scion {
		return a.Enqueue(ctx, a.Pool, conversionJob, Task{Project: p.ID, User: u.ID, Action: t.Action}, Options{Attempts: conversionTries})
	}
	if _, err := a.Pool.Exec(ctx, `UPDATE gitness_conversions SET status = 'success', finished_at = now() WHERE project_id = $1 AND status = 'running'`, p.ID); err != nil {
		return err
	}
	slog.Info("repository imported", "project", p.ID)
	a.afterImport(ctx, t, p, u)
	return nil
}

// afterImport writes the skills in a repository which was just imported. A failure is told, and doesn't undo it.
func (a *App) afterImport(ctx context.Context, t Task, p *Project, u *User) {
	if t.Action != withSkills || a.FirstSkills == nil {
		return
	}
	if why := a.FirstSkills(ctx, p.ID, u); why != "" {
		_, err := a.Pool.Exec(ctx, `UPDATE gitness_conversions SET error = $2 WHERE project_id = $1 AND status = 'success'`, p.ID, why)
		a.warn("skills of an import", err)
	}
}

// failImport ends an import. The project stays, with an empty repository: it can be filled by a push.
func (a *App) failImport(ctx context.Context, p *Project, why string) error {
	if repo := (gitx.Repo{Dir: a.GitDir(p, ".git")}); !repo.Exists() {
		if _, err := gitx.Init(ctx, repo.Dir, "main"); err != nil {
			return err
		}
	}
	return a.Tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE gitness_conversions SET status = 'failed', error = $2, finished_at = now() WHERE project_id = $1 AND status = 'running'`, p.ID, why)
		return err
	})
}

// refused reports an answer of the other server which won't change with another try.
func refused(err error) bool {
	var e *gitx.Error
	if !errors.As(err, &e) {
		return false
	}
	text := strings.ToLower(e.Stderr)
	for _, s := range []string{"authentication failed", "could not read username", "could not read password", "not found", "error: 401", "error: 403", "access denied", "not valid: is this a git repository"} {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

func (a *App) importJobs() { a.HandleMany(importKind, importWorkers, a.importJob) }

func (a *App) importJob(ctx context.Context, t Task, p *Project, u *User) error {
	return a.WithLock(ctx, fmt.Sprint("conversion:", p.ID), 10*time.Minute, func(ctx context.Context) error {
		c, err := a.Conversion(ctx, p.ID)
		if err != nil || c == nil || c.Status != "running" || c.Target != Importing {
			return err
		}
		err = a.runImport(ctx, t, p, u)
		if n, _ := Try(ctx); err == nil || ctx.Err() != nil || n < importTries && !refused(err) {
			return err
		}
		slog.Error("import failed", "project", p.ID, "error", err)
		why := "An unexpected error stopped it"
		if errors.As(err, new(*gitx.Error)) {
			why = importAddress
		}
		return a.failImport(ctx, p, why)
	})
}
