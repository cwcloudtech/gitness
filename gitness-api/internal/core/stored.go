package core

import (
	"context"
	"path"
	"path/filepath"
	"strconv"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"gitness-api/internal/files"
)

const eraseWorkers = 4 // each one has a connection to the database

// SaveLFS gives an LFS object to a project. ok is false when the project is being deleted. The row
// of the object is locked until the end: a deletion or a move of the same object waits, or is over.
func (a *App) SaveLFS(ctx context.Context, project int64, oid string, in *files.Incoming) (ok bool, err error) {
	area := &a.Files.LFS
	err = a.Tx(ctx, func(tx pgx.Tx) error {
		type row struct {
			ID    int64
			Store int
			Added bool
		}
		// Another project may have sent the same object: it stays where it is, unless its bucket is gone.
		o, err := Row[row](ctx, tx, `INSERT INTO lfs_objects (oid, size, file, file_store, created_at, updated_at) VALUES ($1, $2, $3, $4, now(), now())
			ON CONFLICT (oid) DO UPDATE SET updated_at = now(), file_store = CASE WHEN $5 THEN lfs_objects.file_store ELSE excluded.file_store END
			RETURNING id, file_store::int AS store, xmax = 0 AS added`, oid, in.Size, oid[4:], area.Target(), area.HasBucket())
		if err != nil {
			return err
		}
		if err := area.In(o.Store).Put(ctx, files.LFSKey(oid), in.Path); err != nil {
			return err
		}
		// A deletion marks the project, then reads its objects: it waits for this one, or is seen here.
		id, err := One[int64](ctx, tx, `SELECT id FROM projects WHERE id = $1 AND NOT coalesce(pending_delete, false) FOR SHARE`, project)
		if err != nil {
			return err
		}
		if ok = id != 0; !ok {
			if !o.Added {
				return nil
			}
			if _, err := tx.Exec(ctx, `DELETE FROM lfs_objects WHERE id = $1`, o.ID); err != nil {
				return err
			}
			return area.In(o.Store).Remove(ctx, files.LFSKey(oid))
		}
		_, err = tx.Exec(ctx, `INSERT INTO lfs_objects_projects (lfs_object_id, project_id, oid, created_at, updated_at) SELECT $1::bigint, $2::bigint, $3, now(), now()
			WHERE NOT EXISTS (SELECT 1 FROM lfs_objects_projects WHERE lfs_object_id = $1 AND project_id = $2)`, o.ID, project, oid)
		return err
	})
	return ok && err == nil, err
}

// eraseLFS takes the LFS objects of a project away from it, and deletes the ones nobody else has.
func (a *App) eraseLFS(ctx context.Context, project int64) error {
	ids, err := Col[int64](ctx, a.Pool, `SELECT DISTINCT lfs_object_id FROM lfs_objects_projects WHERE project_id = $1 AND lfs_object_id IS NOT NULL`, project)
	if err != nil {
		return err
	}
	var g errgroup.Group // a failure doesn't keep the others
	g.SetLimit(eraseWorkers)
	for _, id := range ids {
		g.Go(func() error { return a.eraseObject(ctx, project, id) })
	}
	return g.Wait()
}

func (a *App) eraseObject(ctx context.Context, project, id int64) error {
	return a.Tx(ctx, func(tx pgx.Tx) error {
		type row struct {
			OID   string
			Store int
		}
		// The lock comes first: the next query then sees the project of a push which had it.
		o, err := Row[row](ctx, tx, `SELECT oid, file_store::int AS store FROM lfs_objects WHERE id = $1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM lfs_objects_projects WHERE lfs_object_id = $1 AND project_id = $2`, id, project); err != nil || o == nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM lfs_objects WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM lfs_objects_projects WHERE lfs_object_id = $1)`, id)
		if err != nil || tag.RowsAffected() == 0 || len(o.OID) < 5 {
			return err
		}
		// Before the end of the transaction: when it fails, the row is still there for the next attempt.
		return a.Files.LFS.In(o.Store).Remove(ctx, files.LFSKey(o.OID))
	})
}

// eraseUploads deletes the attachments and the picture of a project.
func (a *App) eraseUploads(ctx context.Context, p *Project) error {
	return a.Tx(ctx, func(tx pgx.Tx) error {
		paths, err := Col[string](ctx, tx, `WITH u AS (DELETE FROM uploads WHERE model_type = 'Project' AND model_id = $1 RETURNING path, uploader, store)
			SELECT path FROM u WHERE uploader = 'FileUploader' AND store = 1`, p.ID)
		if err != nil {
			return err
		}
		return removeUploads(ctx, &a.Files.Uploads, p, paths)
	})
}

// removeUploads deletes the files. paths are the attachments on the disk, as in GitLab's table.
func removeUploads(ctx context.Context, area *files.Area, p *Project, paths []string) error {
	attachments, picture := filepath.ToSlash(HashedDir("@hashed", p.ID)), "project/avatar/"+strconv.FormatInt(p.ID, 10)
	disk, bucket := area.In(files.Disk), area.In(files.Bucket)
	var g errgroup.Group
	g.Go(func() error { return disk.RemoveAll(ctx, attachments) })
	g.Go(func() error { return disk.RemoveAll(ctx, files.Avatars+picture) })
	g.Go(func() error { return bucket.RemoveAll(ctx, attachments) })
	g.Go(func() error { return bucket.RemoveAll(ctx, picture) })
	if err := g.Wait(); err != nil || Deref(p.StorageVersion) >= 2 {
		return err
	}
	// Before the hashed storage, they are under the path of the project: only the known ones are deleted.
	for _, name := range paths {
		if err := disk.Remove(ctx, path.Join(p.FullPath, name)); err != nil {
			return err
		}
	}
	return nil
}
