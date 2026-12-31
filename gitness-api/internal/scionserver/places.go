package scionserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ai"
	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
)

// Bucket is an object storage which a group or a project has given.
type Bucket struct {
	ID        int64
	Endpoint  string
	Region    string
	Bucket    string
	Folder    string
	PathStyle string
	AccessKey string
	SecretKey string // encrypted
	UpdatedAt time.Time
}

const bucketColumns = `b.id, b.endpoint, b.region, b.bucket, b.folder, b.path_style, b.access_key, b.secret_key, b.updated_at`

type buckets struct {
	mu   sync.Mutex
	open map[int64]opened
}

type opened struct {
	at    time.Time
	store files.Store
}

// OpenBucket connects to an object storage.
func (s *Store) OpenBucket(b *Bucket) (files.Objects, error) {
	secret, err := s.Box.DecryptToken(b.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("the secret of the object storage %d can't be read: %w", b.ID, err)
	}
	return files.Remote(config.S3{Endpoint: b.Endpoint, Region: b.Region, AccessKey: b.AccessKey, SecretKey: secret, PathStyle: b.PathStyle},
		b.Bucket+"/"+b.Folder, ai.Transport(s.Cfg.S3AllowPrivate))
}

// bucket opens an object storage. It stays open until its settings change.
func (s *Store) bucket(ctx context.Context, q db.Q, id int64) (files.Store, error) {
	b, err := core.Row[Bucket](ctx, q, `SELECT `+bucketColumns+` FROM gitness_scion_buckets b WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("the object storage %d doesn't exist anymore", id)
	}
	s.buckets.mu.Lock()
	defer s.buckets.mu.Unlock()
	if o, ok := s.buckets.open[id]; ok && o.at.Equal(b.UpdatedAt) {
		return o.store, nil
	}
	store, err := s.OpenBucket(b)
	if err != nil {
		return nil, err
	}
	if s.buckets.open == nil {
		s.buckets.open = map[int64]opened{}
	}
	s.buckets.open[id] = opened{b.UpdatedAt, store}
	return store, nil
}

// Storage is a setting: where the scion repositories of a group, or the one of a project, must go.
type Storage struct {
	GroupID, ProjectID *int64
	FullPath           string
	BucketID           *int64
	Bucket             *Bucket `db:"-"`
}

// StorageOf is the setting a project or a group follows, its own or an inherited one. nil: nobody has any.
func (s *Store) StorageOf(ctx context.Context, project int64, groups []int64) (*Storage, error) {
	x, err := core.Row[Storage](ctx, s.Pool, `SELECT s.group_id, s.project_id, s.bucket_id, r.path AS full_path FROM gitness_scion_storages s
		JOIN routes r ON r.source_type = CASE WHEN s.group_id IS NULL THEN 'Project' ELSE 'Namespace' END AND r.source_id = coalesce(s.group_id, s.project_id)
		WHERE s.project_id = $1 OR s.group_id = ANY($2) ORDER BY s.project_id NULLS LAST, array_position($2, s.group_id) DESC LIMIT 1`, project, groups)
	if err != nil || x == nil || x.BucketID == nil {
		return x, err
	}
	x.Bucket, err = s.BucketByID(ctx, *x.BucketID)
	return x, err
}

// BucketByID reads an object storage.
func (s *Store) BucketByID(ctx context.Context, id int64) (*Bucket, error) {
	return core.Row[Bucket](ctx, s.Pool, `SELECT `+bucketColumns+` FROM gitness_scion_buckets b WHERE id = $1`, id)
}

// CheckBucket writes, reads and deletes a small file. The error is for the person who gives the settings.
func (s *Store) CheckBucket(ctx context.Context, b *Bucket) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u, err := url.Parse(b.Endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return core.InputError("endpoint: an address such as https://s3.example.com")
	}
	store, err := s.OpenBucket(b)
	if err != nil {
		slog.Warn("object storage refused", "endpoint", u.Host, "error", err)
		return core.InputError("These settings of the object storage aren't valid")
	}
	content, name := rand.Text(), "gitness-check-"+strings.ToLower(rand.Text())
	f, err := os.CreateTemp("", "gitness-check-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(content)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	step := "write in"
	err = store.Put(ctx, name, f.Name())
	if err == nil {
		step = "read in"
		var in files.File
		if in, err = store.Open(ctx, name); err == nil {
			var got []byte
			got, err = io.ReadAll(in)
			if err = errors.Join(err, in.Close()); err == nil && string(got) != content {
				err = errors.New("another content came back")
			}
		}
	}
	if err == nil {
		step = "delete in"
		err = store.Remove(ctx, name)
	}
	if err != nil {
		slog.Warn("object storage refused", "endpoint", u.Host, "bucket", b.Bucket, "step", step, "error", err)
		return core.InputError("Gitness can't " + step + " this bucket: check its address, its name and its key")
	}
	return nil
}

// SetStorage writes a setting. b is nil for the disk, and its secret is encrypted. The same bucket with
// another key stays the same: nothing has to move.
func (s *Store) SetStorage(ctx context.Context, u *core.User, group, project *int64, b *Bucket) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var id *int64
		if b != nil {
			old, err := core.Row[Bucket](ctx, tx, `SELECT `+bucketColumns+` FROM gitness_scion_buckets b JOIN gitness_scion_storages s ON s.bucket_id = b.id
				WHERE (s.group_id = $1 OR s.project_id = $2) FOR UPDATE OF b`, group, project)
			if err != nil {
				return err
			}
			if old != nil && old.Endpoint == b.Endpoint && old.Bucket == b.Bucket && old.Folder == b.Folder {
				id = &old.ID
				_, err = tx.Exec(ctx, `UPDATE gitness_scion_buckets SET region = $2, path_style = $3, access_key = $4, secret_key = $5, updated_at = clock_timestamp() WHERE id = $1`,
					old.ID, b.Region, b.PathStyle, b.AccessKey, b.SecretKey)
			} else {
				id = new(int64)
				err = tx.QueryRow(ctx, `INSERT INTO gitness_scion_buckets (endpoint, region, bucket, folder, path_style, access_key, secret_key) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
					b.Endpoint, b.Region, b.Bucket, b.Folder, b.PathStyle, b.AccessKey, b.SecretKey).Scan(id)
			}
			if err != nil {
				return err
			}
		}
		if err := s.dropStorage(ctx, tx, group, project); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_storages (group_id, project_id, bucket_id, user_id) VALUES ($1, $2, $3, $4)`, group, project, id, u.ID)
		return err
	})
}

// RenewKey replaces the key of a bucket by the one which renew gets, wherever this key is used: another group or
// project may have the same bucket. The row is locked meanwhile, so that two renewals don't cross.
func (s *Store) RenewKey(ctx context.Context, id int64, renew func(*Bucket) (access, secret string, err error)) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		b, err := core.Row[Bucket](ctx, tx, `SELECT `+bucketColumns+` FROM gitness_scion_buckets b WHERE id = $1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		if b == nil {
			return core.InputError("The bucket has changed meanwhile")
		}
		access, secret, err := renew(b)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE gitness_scion_buckets SET access_key = $4, secret_key = $5, updated_at = clock_timestamp() WHERE endpoint = $1 AND bucket = $2 AND access_key = $3`,
			b.Endpoint, b.Bucket, b.AccessKey, access, s.Box.EncryptToken(secret))
		return err
	})
}

func (s *Store) dropStorage(ctx context.Context, q db.Q, group, project *int64) error {
	_, err := q.Exec(ctx, `DELETE FROM gitness_scion_storages WHERE group_id = $1 OR project_id = $2`, group, project)
	return err
}

// DropStorage goes back to the inherited setting.
func (s *Store) DropStorage(ctx context.Context, group, project *int64) error {
	return s.dropStorage(ctx, s.Pool, group, project)
}

func same(a, b *int64) bool { return a == b || a != nil && b != nil && *a == *b }

// MoveAll asks for the move of the scion repositories which aren't where they must be, in a group and
// below or for one project. It gives how many have begun.
func (s *Store) MoveAll(ctx context.Context, u *core.User, group, project *int64) (n int, err error) {
	w := &core.Where{}
	w.Add("ss.id IS NOT NULL AND NOT coalesce(p.pending_delete, false)")
	if project != nil {
		w.Add("p.id = ?", *project)
	} else {
		w.Add("? = ANY(n.traversal_ids)", *group)
	}
	l, err := s.Projects(ctx, w, "ORDER BY p.id")
	if err != nil {
		return 0, err
	}
	for i := range l {
		want, err := s.StorageOf(ctx, l[i].ID, l[i].TraversalIDs)
		if err != nil {
			return n, err
		}
		if want == nil {
			want = &Storage{}
		}
		if settled, err := s.Settled(ctx, l[i].ID, want.BucketID); err != nil {
			return n, err
		} else if !l[i].Scion || settled {
			continue
		}
		started, err := s.App.Convert(ctx, &l[i], u, core.ScionStorage)
		if err != nil {
			return n, err
		}
		if started {
			n++
		}
	}
	return n, nil
}
