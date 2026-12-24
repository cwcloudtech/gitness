package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gitness-api/internal/backup"
	"gitness-api/internal/db"
)

// Backup is a backup asked by an administrator.
type Backup struct {
	ID         int64
	UserID     *int64
	Status     string
	Filename   string
	Size       *int64
	Error      *string
	CreatedAt  time.Time
	FinishedAt *time.Time
	FileStore  int
}

const (
	backupColumns = `id, user_id, status, filename, size, error, created_at, finished_at, file_store::int AS file_store`
	backupBeat    = 20 * time.Second
	backupLease   = 2 * time.Minute
)

// ErrBackupRunning means that there is already one.
var ErrBackupRunning = errors.New("a backup is already running")

// closeDeadBackups ends the backups whose instance stopped.
func (a *App) closeDeadBackups(ctx context.Context) error {
	_, err := a.Pool.Exec(ctx, `UPDATE gitness_backups SET status = 'failed', error = 'The backup was interrupted', finished_at = now()
		WHERE status = 'running' AND heartbeat_at < now() - make_interval(secs => $1)`, backupLease.Seconds())
	return err
}

// Backups lists the backups, the last one first.
func (a *App) Backups(ctx context.Context, limit, offset int) (total int, list []Backup, err error) {
	if err = a.closeDeadBackups(ctx); err != nil {
		return 0, nil, err
	}
	if total, err = One[int](ctx, a.Pool, `SELECT count(*) FROM gitness_backups`); err != nil {
		return 0, nil, err
	}
	list, err = Rows[Backup](ctx, a.Pool, `SELECT `+backupColumns+` FROM gitness_backups ORDER BY id DESC LIMIT $1 OFFSET $2`, limit, offset)
	return total, list, err
}

// BackupByID is a backup, nil when there's none.
func (a *App) BackupByID(ctx context.Context, id int64) (*Backup, error) {
	if err := a.closeDeadBackups(ctx); err != nil {
		return nil, err
	}
	return Row[Backup](ctx, a.Pool, `SELECT `+backupColumns+` FROM gitness_backups WHERE id = $1`, id)
}

// StartBackup begins a backup and doesn't wait for it. cid is the one of the request, for the logs.
func (a *App) StartBackup(ctx context.Context, u *User, cid string) (*Backup, error) {
	if err := a.closeDeadBackups(ctx); err != nil {
		return nil, err
	}
	b, err := Row[Backup](ctx, a.Pool, `INSERT INTO gitness_backups (user_id, filename, file_store) SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM gitness_backups WHERE status = 'running') RETURNING `+backupColumns,
		u.ID, backup.Name(time.Now()), a.Files.Backups.Target())
	if err == nil && b == nil || db.UniqueViolation(err) { // the index decides between two requests at once
		return nil, ErrBackupRunning
	}
	if err != nil {
		return nil, err
	}
	go a.runBackup(context.WithoutCancel(ctx), b, cid)
	return b, nil
}

func (a *App) runBackup(ctx context.Context, b *Backup, cid string) {
	start := time.Now()
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := a.renew(ctx, 4*backupBeat, func() (bool, error) {
		tag, err := a.Pool.Exec(ctx, `UPDATE gitness_backups SET heartbeat_at = now() WHERE id = $1 AND status = 'running'`, b.ID)
		return tag.RowsAffected() > 0, err
	}, cancel)
	size, err := func() (size int64, err error) {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("panic: %v", v)
			}
		}()
		return backup.Create(held, a.Cfg, a.Files, b.Filename, a.Scion.Refresh)
	}()
	stop()
	status, message := "success", (*string)(nil)
	if err != nil {
		slog.Error("backup failed", "id", b.ID, "cid", cid, "error", err)
		a.Notify(fmt.Sprintf("[ERROR] :fire: backup failed, id = %d, cid = %s", b.ID, cid))
		status, message = "failed", Ptr("The backup failed: the logs of the API tell why, cid = "+cid)
	} else {
		slog.Info("backup done", "id", b.ID, "file", b.Filename, "size", size, "ms", time.Since(start).Milliseconds())
	}
	_, err = a.Pool.Exec(ctx, `UPDATE gitness_backups SET status = $2, error = $3, size = $4, finished_at = now() WHERE id = $1 AND status = 'running'`,
		b.ID, status, message, map[bool]*int64{true: &size}[status == "success"])
	a.warn("backup end", err)
}
