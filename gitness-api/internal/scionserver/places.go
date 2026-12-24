package scionserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ai"
	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitx"
)

const (
	cleanJob = "scion_clean"
	// keepOld leaves a pack which was replaced to the instances which are reading it.
	keepOld = time.Hour
	// keepLost is after how long an upload which nobody finished is deleted.
	keepLost = 24 * time.Hour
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

func (s *Store) openBucket(b *Bucket) (files.Store, error) {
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
	store, err := s.openBucket(b)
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

// Usage is what a repository takes in its object storage and in the journal.
type Usage struct {
	BucketID             int64
	Packs, Rows          int64
	PackBytes, RowsBytes int64
}

// UsageOf is where a project is now, with its wiki. nil: on the disk.
func (s *Store) UsageOf(ctx context.Context, project int64) (*Usage, error) {
	return core.Row[Usage](ctx, s.Pool, `SELECT p.bucket_id, count(j.pack) AS packs, count(j.version) AS rows, coalesce(sum(j.size) FILTER (WHERE j.pack IS NOT NULL), 0)::bigint AS pack_bytes,
		coalesce(sum(j.size) FILTER (WHERE j.pack IS NULL), 0)::bigint AS rows_bytes
		FROM gitness_scion_places p LEFT JOIN gitness_scion_journal j ON j.project_id = p.project_id AND j.wiki = p.wiki WHERE p.project_id = $1 GROUP BY p.bucket_id`, project)
}

// CheckBucket writes, reads and deletes a small file. The error is for the person who gives the settings.
func (s *Store) CheckBucket(ctx context.Context, b *Bucket) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u, err := url.Parse(b.Endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return core.InputError("endpoint: an address such as https://s3.example.com")
	}
	store, err := s.openBucket(b)
	if err != nil {
		slog.Warn("object storage refused", "endpoint", u.Host, "error", err)
		return core.InputError("These settings of the object storage aren't valid")
	}
	content, name := rand.Text(), gitx.CopyPrefix+"-check-"+strings.ToLower(rand.Text())
	f, err := os.CreateTemp("", gitx.CopyPrefix+"-*")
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
	w.Add("EXISTS (SELECT 1 FROM gitness_scion_repositories sr WHERE sr.project_id = p.id) AND NOT coalesce(p.pending_delete, false)")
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
		if !l[i].Scion || same(want.BucketID, l[i].ScionBucket) {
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

// relocate moves a repository, which is locked, where its settings want it.
func (s *Store) relocate(ctx context.Context, p *core.Project) error {
	want, err := s.StorageOf(ctx, p.ID, p.TraversalIDs)
	if err != nil {
		return err
	}
	if want == nil {
		want = &Storage{}
	}
	if p.ScionBucket != nil && !same(p.ScionBucket, want.BucketID) {
		if err := s.detach(ctx, p); err != nil {
			return err
		}
		if p, err = s.ProjectByID(ctx, p.ID); err != nil || p == nil {
			return err
		}
	}
	if want.BucketID != nil && p.ScionBucket == nil {
		if err := s.attach(ctx, p, *want.BucketID); err != nil {
			return err
		}
		time.Sleep(grace)
		if err := s.follows(ctx, p); err != nil {
			return err
		}
	}
	_, err = s.Pool.Exec(ctx, converted, p.ID)
	return err
}

// Settle implements core.ScionStore.
func (s *Store) Settle(ctx context.Context, p *core.Project) (*core.Project, error) {
	want, err := s.StorageOf(ctx, p.ID, p.TraversalIDs)
	if err != nil || want == nil || want.BucketID == nil {
		return p, err
	}
	if err := s.attach(ctx, p, *want.BucketID); err != nil {
		slog.Error("a new scion repository can't go to its object storage", "project", p.ID, "error", err)
		return p, core.InputError("The object storage of the scion repositories doesn't answer: check its settings")
	}
	return s.ProjectByID(ctx, p.ID)
}

type cleaning struct {
	Bucket int64
	Prefix string
	// Packs are the only ones to delete. Empty: all, if no repository has this prefix.
	Packs []string `json:",omitempty"`
}

func (s *Store) clean(ctx context.Context, q db.Q, c cleaning, after time.Duration) error {
	return s.Enqueue(ctx, q, cleanJob, core.Task{}.With(c), core.Options{Delay: after, Attempts: 50})
}

// attach copies a repository of the disk, and its wiki, to a bucket. The copy of the disk then follows.
func (s *Store) attach(ctx context.Context, p *core.Project, bucket int64) error {
	type half struct {
		wiki          bool
		git           gitx.Repo
		prefix        string
		packs         []*gitx.Pack
		have          map[string]bool
		first, second parcel
		refs          map[string]*string
	}
	var halves []*half
	defer func() {
		for _, h := range halves {
			for _, x := range h.packs {
				x.Discard()
			}
		}
	}()
	pack := func(h *half) (out parcel, err error) {
		l, err := h.git.AllObjects(ctx)
		if err != nil {
			return out, err
		}
		var news []string
		for _, sha := range l {
			if !h.have[sha] {
				h.have[sha] = true
				news = append(news, sha)
			}
		}
		if len(news) == 0 {
			return out, nil
		}
		x, err := h.git.PackObjects(ctx, nil, news)
		if err != nil {
			return out, err
		}
		h.packs = append(h.packs, x)
		if x.File == "" && x.Size <= inlinePack {
			return parcel{data: x.Data, size: x.Size}, nil
		}
		name, err := s.upload(ctx, s.Pool, bucket, h.prefix, x)
		return parcel{pack: &name, size: x.Size}, err
	}
	for _, wiki := range []bool{false, true} {
		git := s.Repo(p).Copied()
		if wiki {
			git = s.WikiRepo(p).Copied()
		}
		h := &half{wiki: wiki, git: git, prefix: fmt.Sprintf("%d-%s", p.ID, strings.ToLower(rand.Text()[:16])), have: map[string]bool{}}
		halves = append(halves, h)
		if !git.Exists() {
			if !wiki { // moving nothing would lose everything
				return core.InputError("The repository isn't on the disk of the instance which had to move it: with several instances, they must share the disk until the end of the move")
			}
			continue
		}
		// What is uploaded goes away if this never ends.
		if err := s.clean(ctx, s.Pool, cleaning{Bucket: bucket, Prefix: h.prefix}, keepLost); err != nil {
			return err
		}
		var err error
		if h.first, err = pack(h); err != nil {
			return err
		}
	}
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		// Nobody writes in the repository from here on.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_scion_repositories WHERE project_id = $1 FOR UPDATE`, p.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE gitness_scion_repositories SET created_at = clock_timestamp() WHERE project_id = $1`, p.ID); err != nil {
			return err
		}
		for _, h := range halves {
			version := int64(0)
			if h.git.Exists() {
				var err error
				if h.refs, err = h.git.State(ctx); err != nil {
					return err
				}
				if h.second, err = pack(h); err != nil {
					return err
				}
				version = 2
			}
			if _, err := tx.Exec(ctx, `INSERT INTO gitness_scion_places (project_id, wiki, bucket_id, prefix, version) VALUES ($1, $2, $3, $4, $5)`, p.ID, h.wiki, bucket, h.prefix, version); err != nil {
				return err
			}
			if version == 0 {
				continue
			}
			if err := s.insert(ctx, tx, p.ID, h.wiki, 1, true, h.first, nil); err != nil {
				return err
			}
			if err := s.insert(ctx, tx, p.ID, h.wiki, 2, false, h.second, h.refs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	slog.Info("scion repository in an object storage", "project", p.ID, "bucket", bucket)
	now := *p
	now.ScionBucket = &bucket
	for _, h := range halves { // the directory is right already, unless it's in the old place
		if h.git.Exists() && h.git.Dir == s.repoDir(&now, h.wiki) {
			if err := writeState(h.git.Dir, state{prefix: h.prefix, version: 2, dirty: true}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) repoDir(p *core.Project, wiki bool) string {
	if wiki {
		return s.WikiRepo(p).Dir
	}
	return s.Repo(p).Dir
}

// follows adds the references which a task had begun to write on the disk before the move.
func (s *Store) follows(ctx context.Context, old *core.Project) error {
	disk := s.Repo(old).Copied()
	refs, err := disk.State(ctx)
	if err != nil {
		return err
	}
	p, err := s.ProjectByID(ctx, old.ID)
	if err != nil || p == nil {
		return err
	}
	m := &shared{s: s, project: p.ID, q: s.Pool}
	at, err := m.place(ctx)
	if err != nil {
		return err
	}
	l, err := m.entries(ctx, 0, at.version, false)
	if err != nil {
		return err
	}
	kept, _ := fold(l)
	for name, sha := range refs {
		if sha == nil || name == "HEAD" || strings.HasPrefix(name, "refs/heads/") || kept[name] != nil {
			continue
		}
		if _, known := kept[name]; known {
			continue // deleted since
		}
		if disk.Dir != s.Repo(p).Dir {
			if err := s.Repo(p).FetchFrom(ctx, disk, *sha); err != nil {
				return err
			}
		}
		if err := s.Repo(p).UpdateRef(ctx, name, *sha, ""); err != nil {
			return err
		}
	}
	return nil
}

// detach brings a repository and its wiki back to the disk, which must then be the one of all the instances.
func (s *Store) detach(ctx context.Context, p *core.Project) error {
	disk := *p
	disk.ScionBucket = nil
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_scion_repositories WHERE project_id = $1 FOR UPDATE`, p.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE gitness_scion_repositories SET created_at = clock_timestamp() WHERE project_id = $1`, p.ID); err != nil {
			return err
		}
		for _, wiki := range []bool{false, true} {
			dir := s.repoDir(p, wiki)
			m := &shared{s: s, project: p.ID, wiki: wiki, git: gitx.Repo{Dir: dir}, q: tx}
			var at place
			err := tx.QueryRow(ctx, `SELECT bucket_id, prefix, version FROM gitness_scion_places WHERE project_id = $1 AND wiki = $2 FOR UPDATE`, p.ID, wiki).Scan(&at.bucket, &at.prefix, &at.version)
			if db.NotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if at.version > 0 {
				c := s.copies.of(dir)
				free, err := m.bring(ctx, c, at, true)
				if err != nil {
					return err
				}
				err = os.Remove(filepath.Join(dir, stateFile))
				c.set(state{})
				free()
				if err != nil {
					return err
				}
				if to := s.repoDir(&disk, wiki); to != dir { // the place of the projects of an old GitLab
					if err := os.MkdirAll(filepath.Dir(to), 0o2770); err != nil { // #nosec G301 -- as git makes them
						return err
					}
					if err := os.RemoveAll(to); err != nil {
						return err
					}
					if err := os.Rename(dir, to); err != nil {
						return err
					}
				}
			}
			if _, err := tx.Exec(ctx, `DELETE FROM gitness_scion_places WHERE project_id = $1 AND wiki = $2`, p.ID, wiki); err != nil {
				return err
			}
			if err := s.clean(ctx, tx, cleaning{Bucket: at.bucket, Prefix: at.prefix}, keepOld); err != nil {
				return err
			}
		}
		return nil
	})
}

// Forget implements core.ScionStore.
func (s *Store) Forget(ctx context.Context, p *core.Project) error {
	type row struct {
		BucketID int64
		Prefix   string
	}
	l, err := core.Rows[row](ctx, s.Pool, `SELECT bucket_id, prefix FROM gitness_scion_places WHERE project_id = $1`, p.ID)
	if err != nil {
		return err
	}
	for _, x := range l {
		if err := s.clean(ctx, s.Pool, cleaning{Bucket: x.BucketID, Prefix: x.Prefix}, keepOld); err != nil {
			return err
		}
	}
	return nil
}

// Refresh implements core.ScionStore.
func (s *Store) Refresh(ctx context.Context) error {
	ids, err := core.Col[int64](ctx, s.Pool, `SELECT project_id FROM gitness_scion_places WHERE NOT wiki ORDER BY project_id`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		p, err := s.ProjectByID(ctx, id)
		if err != nil {
			return err
		}
		if p == nil || p.ScionBucket == nil {
			continue
		}
		if err := errors.Join(s.Repo(p).Ready(ctx), s.WikiRepo(p).Ready(ctx)); err != nil {
			return fmt.Errorf("project %d: %w", id, err)
		}
	}
	return nil
}

// StorageJobs adds the tasks of the object storages. To call before Work.
func (s *Store) StorageJobs() {
	s.HandleSlow(cleanJob, func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		var c cleaning
		if err := json.Unmarshal(t.Data, &c); err != nil {
			return core.Final{Err: err}
		}
		if c.Prefix == "" {
			return nil
		}
		b, err := s.BucketByID(ctx, c.Bucket)
		if err != nil || b == nil {
			return err
		}
		store, err := s.bucket(ctx, s.Pool, c.Bucket)
		if err != nil {
			return err
		}
		for _, name := range c.Packs {
			if err := store.Remove(ctx, name); err != nil {
				return err
			}
		}
		if len(c.Packs) > 0 {
			return nil
		}
		used, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_scion_places WHERE prefix = $1)`, c.Prefix)
		if err != nil || used {
			return err
		}
		return store.RemoveAll(ctx, c.Prefix)
	})
	s.Every("scion_compact", 10*time.Minute, s.CompactAll)
	s.Every("scion_buckets", 6*time.Hour, func(ctx context.Context) error {
		// A bucket stays as long as something has to be deleted there.
		_, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_buckets b WHERE updated_at < now() - interval '1 day' AND NOT EXISTS (SELECT 1 FROM gitness_scion_storages s WHERE s.bucket_id = b.id)
			AND NOT EXISTS (SELECT 1 FROM gitness_scion_places p WHERE p.bucket_id = b.id)
			AND NOT EXISTS (SELECT 1 FROM gitness_jobs j WHERE j.kind = $1 AND j.failed_at IS NULL AND (j.payload->'data'->>'Bucket')::bigint = b.id)`, cleanJob)
		return err
	})
}
