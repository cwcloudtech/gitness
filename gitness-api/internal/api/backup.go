package api

import (
	"errors"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// BackupRoutes adds the backups of the instance, for the administrators. The archive has every
// secret: it's only on the disk or in the bucket, never in an answer.
func (s *API) BackupRoutes() {
	const tag = "Backup"
	s.Add("POST", "/v1/backup", tag, "Start a backup of the instance (repositories, uploads, LFS objects, database, secrets), without waiting for its end: 409 when one is already running", "purge_old_backups boolean Delete the files of the older backups before this one begins, false by default. They are gone even when it fails", "Backup",
		s.admin(func(c *C, u *core.User) error {
			b, err := s.StartBackup(c.R.Context(), u, c.P.Bool("purge_old_backups", false), c.CID)
			if errors.Is(err, core.ErrBackupRunning) {
				return &httpx.Error{Status: 409, Body: M{"message": "A backup is already running", "code": "backup_running"}}
			}
			if err != nil {
				return err
			}
			core.TrailOf(c.R.Context()).Target = b.Filename
			return c.JSON(202, s.backupView(b))
		}))
	s.Add("GET", "/v1/backup", tag, "List the backups, the last one first", "", "Backup[]", s.admin(func(c *C, _ *core.User) error {
		p := c.Page()
		total, list, err := s.Backups(c.R.Context(), p.PerPage, p.Offset())
		if err != nil {
			return err
		}
		out := []M{}
		for i := range list {
			out = append(out, s.backupView(&list[i]))
		}
		return c.Paginated(p, total, out)
	}))
	s.Add("GET", "/v1/backup/:id", tag, "Show a backup: its status is running, success or failed", "", "Backup", s.admin(func(c *C, _ *core.User) error {
		id, err := c.ID("id")
		if err != nil {
			return err
		}
		b, err := s.BackupByID(c.R.Context(), id)
		if err != nil {
			return err
		}
		if b == nil {
			return httpx.NotFound("Backup")
		}
		return c.OK(s.backupView(b))
	}))
}

func (s *API) backupView(b *core.Backup) M {
	return M{"id": b.ID, "status": b.Status, "path": s.Files.Backups.Place(b.FileStore, b.Filename), "size": b.Size, "error": b.Error,
		"user_id": b.UserID, "created_at": b.CreatedAt, "finished_at": b.FinishedAt, "deleted_at": b.DeletedAt}
}
