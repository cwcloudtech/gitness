package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"gitness-api/internal/backup"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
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
	// DeletedAt is when a later backup deleted its file, before it began.
	DeletedAt *time.Time
}

const (
	backupColumns = `id, user_id, status, filename, size, error, created_at, finished_at, file_store::int AS file_store, deleted_at`
	backupBeat    = 20 * time.Second
	backupLease   = 2 * time.Minute
)

// ErrBackupRunning means that there is already one.
var ErrBackupRunning = errors.New("a backup is already running")

// errBackupLost is the cause of a backup which stopped because nothing said anymore that it was alive.
var errBackupLost = errors.New("the database couldn't be told for 2 minutes that the backup was alive, or has closed it")

// closeDeadBackups ends the backups whose instance stopped.
func (a *App) closeDeadBackups(ctx context.Context) error {
	dead, err := Col[int64](ctx, a.Pool, `UPDATE gitness_backups SET status = 'failed', error = 'The backup was interrupted', finished_at = now()
		WHERE status = 'running' AND heartbeat_at < now() - make_interval(secs => $1) RETURNING id`, backupLease.Seconds())
	for _, id := range dead {
		slog.Error("backup interrupted: its instance stopped, look at why it did (memory, disk, deployment)", "id", id)
		a.Notify(fmt.Sprintf("[ERROR] :fire: backup interrupted, id = %d: its instance stopped", id))
	}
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

// StartBackup begins a backup and doesn't wait for it. With purge, the older ones are deleted first:
// the disk may not have the room of both. cid is the one of the request, for the logs.
func (a *App) StartBackup(ctx context.Context, u *User, purge bool, cid string) (*Backup, error) {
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
	go a.runBackup(context.WithoutCancel(ctx), b, purge, cid)
	return b, nil
}

// purgeBackups deletes the files of the backups which are older than b, and tells how many there were. The ones which aren't
// in the table aren't touched, nor the ones of a bucket which isn't configured anymore.
func (a *App) purgeBackups(ctx context.Context, b *Backup) (n int, err error) {
	old, err := Rows[Backup](ctx, a.Pool, `SELECT `+backupColumns+` FROM gitness_backups WHERE id < $1 AND status <> 'running' AND deleted_at IS NULL ORDER BY id`, b.ID)
	if err != nil {
		return 0, err
	}
	var failed []error
	for _, x := range old {
		if x.FileStore == files.Bucket && !a.Files.Backups.HasBucket() {
			continue
		}
		store := a.Files.Backups.In(x.FileStore)
		f, err := store.Open(ctx, x.Filename)
		switch {
		case err == nil:
			if err = errors.Join(f.Close(), store.Remove(ctx, x.Filename)); err == nil {
				n++
			}
		case errors.Is(err, fs.ErrNotExist): // it failed, or was moved elsewhere
			err = nil
		}
		if err == nil {
			_, err = a.Pool.Exec(ctx, `UPDATE gitness_backups SET deleted_at = now() WHERE id = $1`, x.ID)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", x.Filename, err))
		}
	}
	return n, errors.Join(failed...)
}

func (a *App) runBackup(ctx context.Context, b *Backup, purge bool, cid string) {
	start := time.Now()
	slog.Info("backup started", "id", b.ID, "cid", cid, "file", b.Filename)
	a.Notify(fmt.Sprintf("[BACKUP] :rocket: started, id = %d, file = %s, cid = %s", b.ID, b.Filename, cid))
	held, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := a.renew(ctx, 4*backupBeat, func() (bool, error) {
		tag, err := a.Pool.Exec(ctx, `UPDATE gitness_backups SET heartbeat_at = now() WHERE id = $1 AND status = 'running'`, b.ID)
		return tag.RowsAffected() > 0, err
	}, func() { cancel(errBackupLost) })
	deleted := "" // what the chats are told of the purge
	size, err := func() (size int64, err error) {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("panic: %v\n%s", v, debug.Stack())
			}
		}()
		if purge {
			n, err := a.purgeBackups(held, b)
			deleted = fmt.Sprintf(", old backups deleted = %d", n)
			if err != nil { // the backup may still have the room it needs
				slog.Error("old backups not deleted", "id", b.ID, "cid", cid, "count", n, "error", err)
				deleted += ", not deleted = " + strings.Join(strings.Fields(err.Error()), " ")
			} else {
				slog.Info("old backups deleted", "id", b.ID, "cid", cid, "count", n)
			}
		}
		return backup.Create(held, a.Cfg, a.Files, b.Filename, a.Scion.Refresh)
	}()
	stop()
	status, message := "success", (*string)(nil)
	if err != nil {
		if cause := context.Cause(held); cause != nil {
			err = fmt.Errorf("%w: %w", cause, err)
		}
		slog.Error("backup failed", "id", b.ID, "cid", cid, "file", b.Filename, "to", a.Files.Backups.Place(b.FileStore, b.Filename), "ms", time.Since(start).Milliseconds(), "error", err)
		a.Notify(fmt.Sprintf("[ERROR] :fire: backup failed, id = %d, cid = %s, error = %s", b.ID, cid, strings.Join(strings.Fields(err.Error()), " ")) + deleted)
		status, message = "failed", Ptr("The backup failed: the logs of the API tell why, cid = "+cid)
	} else {
		slog.Info("backup done", "id", b.ID, "cid", cid, "file", b.Filename, "size", size, "ms", time.Since(start).Milliseconds())
	}
	took := time.Since(start).Round(time.Second)
	_, err = a.Pool.Exec(ctx, `UPDATE gitness_backups SET status = $2, error = $3, size = $4, finished_at = now() WHERE id = $1 AND status = 'running'`,
		b.ID, status, message, map[bool]*int64{true: &size}[status == "success"])
	a.warn("backup end", err)
	if status != "success" {
		return
	}
	a.Notify(fmt.Sprintf("[BACKUP] :white_check_mark: ended, result = success, id = %d, file = %s, size = %.1f MB, duration = %s", b.ID, b.Filename, float64(size)/1e6, took) + deleted)
}
