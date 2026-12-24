package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
)

// The files which aren't where the new ones go are moved by small jobs, one after the other: an
// instance which stops doesn't lose the work, and nobody waits for the end of it.
const (
	moveKind    = "files_move"
	moveStep    = 20 * time.Second
	moveBatch   = 100
	moveWorkers = 4                // each one has a connection to the database
	movePause   = 15 * time.Second // while a backup is running
	moveErrors  = 10               // in a batch: then it's the storage which doesn't work, not a file
)

// errBackup stops a move: a backup which reads the disk, then the bucket, would miss a file.
var errBackup = errors.New("a backup is running")

type fileMove struct {
	ID              int64
	UserID          *int64
	Status          string
	Kind            int
	LastID          int64
	Moved, Bytes    int64
	Missing, Failed int64
	Error           *string
	CreatedAt       time.Time
	FinishedAt      *time.Time
}

const moveColumns = `id, user_id, status, kind::int AS kind, last_id, moved, bytes, missing, failed, error, created_at, finished_at`

func (m *fileMove) view() any {
	if m == nil {
		return nil
	}
	return M{"id": m.ID, "status": m.Status, "moved": m.Moved, "bytes": m.Bytes, "missing": m.Missing, "failed": m.Failed, "error": m.Error, "user_id": m.UserID, "created_at": m.CreatedAt, "finished_at": m.FinishedAt}
}

// movable is a kind of files whose rows say where they are.
type movable struct {
	name string
	area *files.Area
	// table and where are its rows, column says where the file is.
	table, where, column, size string
	// names locks the row of a file, and gives its key on both sides. ok is false when the file has
	// gone or has already been moved.
	names func(ctx context.Context, tx pgx.Tx, id int64, from int) (keys [3]string, ok bool, err error)
	// mark writes where the file is now.
	mark func(ctx context.Context, tx pgx.Tx, id int64, to int, key string) error
}

func (s *API) movables() []movable {
	mark := func(table, column string) func(context.Context, pgx.Tx, int64, int, string) error {
		return func(ctx context.Context, tx pgx.Tx, id int64, to int, _ string) error {
			_, err := tx.Exec(ctx, `UPDATE `+table+` SET `+column+` = $2 WHERE id = $1`, id, to)
			return err
		}
	}
	same := func(key string) [3]string { return [3]string{files.Disk: key, files.Bucket: key} }
	return []movable{
		{name: "uploads", area: &s.Files.Uploads, table: "uploads", column: "store", size: "size",
			where: `(uploader = 'FileUploader' AND model_type = 'Project' OR uploader = 'AvatarUploader' AND model_type IN ('User', 'Project', 'Namespace') OR model_type = 'Appearance')`,
			names: s.uploadNames,
			mark: func(ctx context.Context, tx pgx.Tx, id int64, to int, key string) error {
				row := key
				if to == files.Disk {
					if strings.HasPrefix(key, files.Avatars) {
						row = "uploads/" + key
					} else {
						row = attachment(key)
					}
				}
				_, err := tx.Exec(ctx, `UPDATE uploads SET store = $2, path = $3 WHERE id = $1`, id, to, row)
				return err
			}},
		{name: "lfs_objects", area: &s.Files.LFS, table: "lfs_objects", column: "file_store", size: "size", where: `true`,
			names: func(ctx context.Context, tx pgx.Tx, id int64, from int) (keys [3]string, ok bool, err error) {
				oid, err := core.One[string](ctx, tx, `SELECT oid FROM lfs_objects WHERE id = $1 AND file_store = $2 FOR UPDATE`, id, from)
				if err != nil || !oidRe.MatchString(oid) {
					return keys, false, err
				}
				return same(files.LFSKey(oid)), true, nil
			}, mark: mark("lfs_objects", "file_store")},
		{name: "artifacts", area: &s.Files.Artifacts, table: "p_ci_job_artifacts", column: "file_store", size: "size", where: `true`,
			names: func(ctx context.Context, tx pgx.Tx, id int64, from int) (keys [3]string, ok bool, err error) {
				a, err := core.Row[artifact](ctx, tx, `SELECT `+artifactCols+` FROM p_ci_job_artifacts a WHERE a.id = $1 AND a.file_store = $2 FOR UPDATE`, id, from)
				if err != nil || a == nil {
					return keys, false, err
				}
				return same(a.key()), true, nil
			}, mark: mark("p_ci_job_artifacts", "file_store")},
		{name: "backups", area: &s.Files.Backups, table: "gitness_backups", column: "file_store", size: "size", where: `status = 'success'`,
			names: func(ctx context.Context, tx pgx.Tx, id int64, from int) (keys [3]string, ok bool, err error) {
				name, err := core.One[string](ctx, tx, `SELECT filename FROM gitness_backups WHERE id = $1 AND file_store = $2 FOR UPDATE`, id, from)
				return same(name), name != "", err
			}, mark: mark("gitness_backups", "file_store")},
	}
}

// attachment is the end of the path of an attached file: <secret>/<name>.
func attachment(p string) string { return path.Join(path.Base(path.Dir(p)), path.Base(p)) }

func (s *API) uploadNames(ctx context.Context, tx pgx.Tx, id int64, from int) (keys [3]string, ok bool, err error) {
	type row struct {
		Path, Uploader, ModelType string
		ModelID                   int64
	}
	u, err := core.Row[row](ctx, tx, `SELECT path, uploader, model_type, model_id FROM uploads WHERE id = $1 AND store = $2 FOR UPDATE`, id, from)
	if err != nil || u == nil {
		return keys, false, err
	}
	if u.ModelType == "Appearance" {
		key := pictureDir + strings.TrimPrefix(strings.TrimPrefix(u.Path, "uploads/"+files.Avatars), pictureDir)
		keys[files.Disk], keys[files.Bucket] = files.Avatars+key, key
		return keys, true, nil
	}
	if u.Uploader == "AvatarUploader" {
		name := strings.TrimPrefix(u.Path, "uploads/"+files.Avatars)
		part := strings.Split(name, "/")
		if len(part) != 4 {
			return keys, false, nil
		}
		for _, store := range []int{files.Disk, files.Bucket} {
			keys[store], _ = avatarKey(store, part[0], part[2], part[3])
		}
		return keys, true, nil
	}
	p, err := s.ProjectByID(ctx, u.ModelID)
	if err != nil || p == nil {
		return keys, false, err
	}
	for _, store := range []int{files.Disk, files.Bucket} {
		keys[store], _ = s.uploadKey(p, store, attachment(u.Path))
	}
	return keys, true, nil
}

func other(store int) int { return files.Disk + files.Bucket - store }

// moveFile moves a file, and its row with it. The row is locked meanwhile: whoever would replace or
// delete the file waits.
func (s *API) moveFile(ctx context.Context, k *movable, id int64) (size int64, done, missing bool, err error) {
	to := k.area.Target()
	from := other(to)
	var old string
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		keys, ok, err := k.names(ctx, tx, id, from)
		if err != nil || !ok {
			return err
		}
		n, err := copyFile(ctx, k.area, from, to, keys)
		if errors.Is(err, fs.ErrNotExist) {
			// A restored backup has on the disk what was in a bucket.
			f, err := k.area.In(to).Open(ctx, keys[to])
			if errors.Is(err, fs.ErrNotExist) {
				missing = true
				return nil
			}
			if err != nil {
				return err
			}
			f.Close()
		} else if err != nil {
			return err
		}
		if err := s.noBackup(ctx, tx); err != nil {
			return err
		}
		size, old = n, keys[from]
		return k.mark(ctx, tx, id, to, keys[to])
	})
	if err != nil || old == "" {
		return 0, false, missing, err
	}
	if err := k.area.In(from).Remove(ctx, old); err != nil {
		slog.Warn("a file which was moved is still at its old place", "file", k.area.Place(from, old), "error", err)
	}
	return size, true, false, nil
}

func copyFile(ctx context.Context, area *files.Area, from, to int, keys [3]string) (int64, error) {
	f, err := area.In(from).Open(ctx, keys[from])
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if from == files.Disk {
		return f.Size(), area.In(to).Put(ctx, keys[to], area.Path(keys[from]))
	}
	in, err := area.Receive(f)
	if err != nil {
		return 0, err
	}
	defer in.Discard()
	return in.Size, area.In(to).Put(ctx, keys[to], in.Path)
}

func (s *API) noBackup(ctx context.Context, q db.Q) error {
	running, err := core.One[bool](ctx, q, `SELECT EXISTS (SELECT 1 FROM gitness_backups WHERE status = 'running' AND heartbeat_at > now() - interval '2 minutes')`)
	if err == nil && running {
		err = errBackup
	}
	return err
}

// moveSome goes on with a move for a while. more is false at its end.
func (s *API) moveSome(ctx context.Context, m *fileMove) (more bool, err error) {
	kinds := s.movables()
	for end := time.Now().Add(moveStep); m.Kind < len(kinds); {
		if time.Now().After(end) {
			return true, nil
		}
		if err := s.noBackup(ctx, s.Pool); err != nil {
			return true, err
		}
		k := &kinds[m.Kind]
		ids, err := core.Col[int64](ctx, s.Pool, `SELECT id FROM `+k.table+` WHERE `+k.column+` = $1 AND id > $2 AND `+k.where+` ORDER BY id LIMIT $3`, other(k.area.Target()), m.LastID, moveBatch)
		if err != nil {
			return true, err
		}
		if len(ids) == 0 {
			m.Kind, m.LastID = m.Kind+1, 0
			continue
		}
		var moved, bytes, missing, failed atomic.Int64
		var g errgroup.Group
		g.SetLimit(moveWorkers)
		for _, id := range ids {
			g.Go(func() error {
				if failed.Load() >= moveErrors {
					return nil
				}
				n, done, gone, err := s.moveFile(ctx, k, id)
				switch {
				case errors.Is(err, errBackup):
					return err
				case err != nil:
					failed.Add(1)
					slog.Error("a file can't be moved", "files", k.name, "id", id, "error", err)
				case gone:
					missing.Add(1)
					slog.Warn("a file to move is missing", "files", k.name, "id", id)
				case done:
					moved.Add(1)
					bytes.Add(n)
				}
				return nil
			})
		}
		err = g.Wait()
		m.Moved, m.Bytes = m.Moved+moved.Load(), m.Bytes+bytes.Load()
		if err != nil { // the same files are looked at again: the moved ones aren't there anymore
			return true, err
		}
		m.LastID, m.Missing, m.Failed = ids[len(ids)-1], m.Missing+missing.Load(), m.Failed+failed.Load()
		if failed.Load() >= moveErrors {
			return true, errors.New("too many files can't be moved")
		}
	}
	return false, nil
}

// moveJob is a step of a move. The next one is written with what this one did.
func (s *API) moveJob(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
	m, err := core.Row[fileMove](ctx, s.Pool, `SELECT `+moveColumns+` FROM gitness_file_moves WHERE id = $1 AND status = 'running'`, t.ID)
	if err != nil || m == nil {
		return err
	}
	more, failure := s.moveSome(ctx, m)
	wait := time.Duration(0)
	if errors.Is(failure, errBackup) {
		wait, failure = movePause, nil
	}
	if failure == nil && !more && m.Failed > 0 {
		failure = fmt.Errorf("%d files can't be moved", m.Failed)
	}
	if failure != nil {
		slog.Error("the move of the files failed", "id", m.ID, "error", failure)
		s.Notify(fmt.Sprintf("[ERROR] :fire: the move of the files failed, id = %d", m.ID))
		m.Status, m.Error = "failed", core.Ptr("Some files are still at their old place: the logs of the API tell why. Another move takes them again")
	} else if !more {
		m.Status = "success"
		slog.Info("the files are moved", "id", m.ID, "moved", m.Moved, "bytes", m.Bytes, "missing", m.Missing)
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE gitness_file_moves SET status = $2, kind = $3, last_id = $4, moved = $5, bytes = $6, missing = $7, error = $8, failed = $9, finished_at = CASE WHEN $2 = 'running' THEN NULL ELSE now() END WHERE id = $1`,
			m.ID, m.Status, m.Kind, m.LastID, m.Moved, m.Bytes, m.Missing, m.Error, m.Failed); err != nil || m.Status != "running" {
			return err
		}
		return s.Enqueue(ctx, tx, moveKind, core.Task{ID: m.ID}, core.Options{Delay: wait})
	})
}

// startMove begins a move, nil when there's already one. One whose job is lost is closed.
func (s *API) startMove(ctx context.Context, u *core.User) (m *fileMove, err error) {
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE gitness_file_moves SET status = 'failed', error = 'The move was interrupted', finished_at = now()
			WHERE status = 'running' AND NOT EXISTS (SELECT 1 FROM gitness_jobs WHERE kind = $1 AND failed_at IS NULL)`, moveKind); err != nil {
			return err
		}
		if m, err = core.Row[fileMove](ctx, tx, `INSERT INTO gitness_file_moves (user_id) SELECT $1 WHERE NOT EXISTS (SELECT 1 FROM gitness_file_moves WHERE status = 'running') RETURNING `+moveColumns, u.ID); err != nil || m == nil {
			return err
		}
		return s.Enqueue(ctx, tx, moveKind, core.Task{ID: m.ID}, core.Options{})
	})
	if db.UniqueViolation(err) { // the index decides between two requests at once
		return nil, nil
	}
	return m, err
}

// StorageRoutes adds what an administrator needs to go from the disk to an object storage, or back.
func (s *API) StorageRoutes() {
	const tag = "Storage"
	s.Handle(moveKind, s.moveJob)
	s.Add("GET", "/v1/storage", tag, "Show where the files are: on the disk, or in the object storage", "", "Storage", s.admin(func(c *C, _ *core.User) error {
		ctx := c.R.Context()
		out := []M{}
		for _, k := range s.movables() {
			type total struct {
				Store       int
				Files, Size int64
			}
			list, err := core.Rows[total](ctx, s.Pool, `SELECT `+k.column+`::int AS store, count(*) AS files, coalesce(sum(`+k.size+`), 0)::bigint AS size FROM `+k.table+` WHERE `+k.where+` GROUP BY 1`)
			if err != nil {
				return err
			}
			v := M{"name": k.name, "new_files": k.area.Place(k.area.Target(), ""), "disk_files": 0, "disk_size": 0, "bucket_files": 0, "bucket_size": 0}
			for _, t := range list {
				at := map[bool]string{true: "bucket", false: "disk"}[t.Store == files.Bucket]
				v[at+"_files"], v[at+"_size"] = t.Files, t.Size
			}
			out = append(out, v)
		}
		m, err := core.Row[fileMove](ctx, s.Pool, `SELECT `+moveColumns+` FROM gitness_file_moves ORDER BY id DESC LIMIT 1`)
		if err != nil {
			return err
		}
		return c.OK(M{"files": out, "move": m.view()})
	}))
	s.Add("POST", "/v1/storage/move", tag, "Move the files which aren't where the new ones go, to the object storage or back to the disk, without waiting for the end: 409 when a move is already running", "", "FileMove",
		s.admin(func(c *C, u *core.User) error {
			m, err := s.startMove(c.R.Context(), u)
			if err != nil {
				return err
			}
			if m == nil {
				return &httpx.Error{Status: 409, Body: M{"message": "A move is already running", "code": "move_running"}}
			}
			return c.JSON(202, m.view())
		}))
}
