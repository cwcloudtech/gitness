package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ai"
	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
	"gitness-api/internal/infra"
	"gitness-api/internal/oci"
	"gitness-api/internal/scionserver"
)

// The artifact registry: the images and the charts are in a container registry, the packages in a bucket, and the
// infrastructure provider creates both. Nothing of it is there without such a provider.

const (
	registryKind = "registry"
	packagesKind = "packages"
)

// artifactStore is a registry or a bucket, which a group or a project uses.
type artifactStore struct {
	ID                   int64
	Kind                 string
	GroupID, ProjectID   *int64
	FullPath             *string // of the group or of the project
	Provider, Cloud      string
	Region               string
	Endpoint, Name       string
	AccessKey, SecretKey *string // the second one is encrypted
	CreatedAt, UpdatedAt time.Time
}

const storeColumns = `a.id, a.kind, a.group_id, a.project_id, a.provider, a.cloud, a.region, a.endpoint, a.name, a.access_key, a.secret_key, a.created_at, a.updated_at,
	(SELECT r.path FROM routes r WHERE r.source_type = CASE WHEN a.group_id IS NULL THEN 'Project' ELSE 'Namespace' END AND r.source_id = coalesce(a.group_id, a.project_id)) AS full_path`

func (a *artifactStore) bucket() *scionserver.Bucket {
	return &scionserver.Bucket{ID: a.ID, Endpoint: a.Endpoint, Region: a.Region, Bucket: a.Name, PathStyle: "auto",
		AccessKey: core.Deref(a.AccessKey), SecretKey: core.Deref(a.SecretKey), UpdatedAt: a.UpdatedAt}
}

// artifactState is what is kept in memory: the connections, and whether there's a provider.
type artifactState struct {
	mu      sync.Mutex
	open    map[int64]connected
	on      bool
	checked time.Time
}

type connected struct {
	at       time.Time
	files    files.Store
	registry *oci.Registry
}

const onFor = 5 * time.Second

// artifactsOn tells whether an infrastructure provider is set: nothing of the artifact registry exists without it.
func (s *API) artifactsOn(ctx context.Context) (bool, error) {
	a := &s.artifacts
	a.mu.Lock()
	on, fresh := a.on, time.Since(a.checked) < onFor
	a.mu.Unlock()
	if fresh {
		return on, nil
	}
	x, err := s.infrastructure(ctx)
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.on, a.checked = x != nil, time.Now()
	return a.on, nil
}

// forgetArtifacts asks for it again, once a provider has changed.
func (s *API) forgetArtifacts() {
	s.artifacts.mu.Lock()
	defer s.artifacts.mu.Unlock()
	s.artifacts.checked = time.Time{}
}

// withArtifacts hides a route while there's no infrastructure provider.
func (s *API) withArtifacts(h httpx.Handler) httpx.Handler {
	return func(c *C) error {
		on, err := s.artifactsOn(c.R.Context())
		if err != nil {
			return err
		}
		if !on {
			return httpx.NotFound("")
		}
		return h(c)
	}
}

// connection opens a store. It stays open until its key changes.
func (s *API) connection(a *artifactStore) (connected, error) {
	m := &s.artifacts
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.open[a.ID]; ok && o.at.Equal(a.UpdatedAt) {
		return o, nil
	}
	o, err := s.connect(a)
	if err != nil {
		return o, err
	}
	if m.open == nil {
		m.open = map[int64]connected{}
	}
	m.open[a.ID] = o
	return o, nil
}

func (s *API) connect(a *artifactStore) (o connected, err error) {
	if a.AccessKey == nil {
		return o, httpx.Conflict("The " + a.label() + " " + a.Name + " has no key yet: an owner has to give it in the settings")
	}
	o.at = a.UpdatedAt
	if a.Kind == packagesKind {
		o.files, err = s.Changesets.OpenBucket(a.bucket())
		return o, err
	}
	secret, err := s.Box.DecryptToken(core.Deref(a.SecretKey))
	if err != nil {
		return o, fmt.Errorf("the password of the registry %d can't be read: %w", a.ID, err)
	}
	o.registry, err = oci.Open(a.Endpoint, *a.AccessKey, secret, ai.Transport(s.Cfg.S3AllowPrivate))
	return o, err
}

func (a *artifactStore) label() string {
	if a.Kind == registryKind {
		return string(infra.Registries)
	}
	return string(infra.Buckets)
}

// storeOf is where a project or a group puts its new artifacts: its own store, else the one of its nearest group.
func (s *API) storeOf(ctx context.Context, kind string, project int64, groups []int64) (*artifactStore, error) {
	return core.Row[artifactStore](ctx, s.Pool, `SELECT `+storeColumns+` FROM gitness_artifact_stores a WHERE a.kind = $1 AND (a.project_id = $2 OR a.group_id = ANY($3))
		ORDER BY a.project_id NULLS LAST, array_position($3, a.group_id) DESC LIMIT 1`, kind, project, groups)
}

func (s *API) storeByID(ctx context.Context, id int64) (*artifactStore, error) {
	a, err := core.Row[artifactStore](ctx, s.Pool, `SELECT `+storeColumns+` FROM gitness_artifact_stores a WHERE a.id = $1`, id)
	if err == nil && a == nil {
		err = fmt.Errorf("the artifact store %d doesn't exist anymore", id)
	}
	return a, err
}

func (o *owner) projectID() int64 {
	if o.project != nil {
		return o.project.ID
	}
	return 0
}

func (o *owner) path() string {
	if o.group != nil {
		return o.group.Path
	}
	return o.project.Path
}

func (o *owner) fullPath() string {
	if o.group != nil {
		return o.group.FullPath
	}
	return o.project.FullPath
}

func (a *artifactStore) own(o *owner) bool {
	mine := a.ProjectID
	if o.group != nil {
		mine = a.GroupID
	}
	return mine != nil && *mine == o.id()
}

// storeView never has the secret. The key is only shown where the store is set.
func (s *API) storeView(ctx context.Context, o *owner, kind string) (M, *artifactStore, error) {
	m := M{"kind": kind, "enabled": false, "own": false, "inherited_from": nil}
	a, err := s.storeOf(ctx, kind, o.projectID(), o.groups())
	if err != nil || a == nil {
		return m, nil, err
	}
	own := a.own(o)
	merge(m, M{"enabled": true, "own": own, "provider": a.Provider, "cloud": a.Cloud, "region": a.Region, "endpoint": a.Endpoint, "name": a.Name,
		"key_set": a.AccessKey != nil, "created_at": httpx.Time(&a.CreatedAt)})
	if p := infra.Find(a.Provider); p != nil {
		m["provider"] = p.Name
	}
	if !own {
		m["inherited_from"] = a.FullPath
		return m, a, nil
	}
	m["access_key"] = a.AccessKey
	m["used"], err = s.storeUsed(ctx, a.ID)
	return m, a, err
}

func (s *API) storeUsed(ctx context.Context, id int64) (bool, error) {
	return core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_artifact_images WHERE store_id = $1) OR EXISTS (SELECT 1 FROM gitness_artifact_files WHERE store_id = $1)`, id)
}

// checkStore tries a store until its new key works.
func (s *API) checkStore(ctx context.Context, a *artifactStore, but string) error {
	if a.Kind == packagesKind {
		return s.checkNewKey(ctx, a.bucket(), but)
	}
	return patiently(but, func() error { return s.checkRegistry(ctx, a) })
}

// checkRegistry tries the user and the password of a registry. The error is for the person who gives them.
func (s *API) checkRegistry(ctx context.Context, a *artifactStore) error {
	o, err := s.connect(a)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := o.registry.Check(ctx); err != nil {
		slog.Warn("container registry refused", "endpoint", a.Endpoint, "error", err)
		if errors.Is(err, oci.ErrRefused) {
			return core.InputError("the registry refuses the user and the password")
		}
		return core.InputError("the registry can't be reached")
	}
	return nil
}

var errOwnStore = httpx.Conflict("There is one already: delete it first")

// newStore has the provider create a registry or a bucket.
func newStore(ctx context.Context, by *infrastructure, kind string, o infra.Order) (*infra.Existing, error) {
	if kind == registryKind {
		x, err := by.CreateRegistry(ctx, o)
		if err != nil {
			return nil, err
		}
		return &infra.Existing{Cloud: o.Cloud, Region: x.Region, Endpoint: x.Endpoint, Name: x.Name, Credentials: x.Credentials}, nil
	}
	x, err := by.CreateBucket(ctx, o)
	if err != nil {
		return nil, err
	}
	return &infra.Existing{Cloud: o.Cloud, Region: x.Region, Endpoint: x.Endpoint, Name: x.Name, Credentials: x.Credentials}, nil
}

// createStore has the infrastructure provider create a registry or a bucket, or imports one which it already has. A new
// one is written before it's tried: it exists from then on, with the real name which the provider gave.
func (s *API) createStore(c *C, o *owner, kind string) (*artifactStore, error) {
	by, err := s.mustInfrastructure(c.R.Context())
	if err != nil {
		return nil, err
	}
	order, id := orderOf(c.P, o.path()), existingID(c.P)
	lock := fmt.Sprintf("artifacts:%s:%s:%d", kind, o.col(), o.id())
	if id != "" {
		lock = "artifacts:import" // so that two groups don't take the same
		err = mayImport(o.user())
	} else {
		err = said(by.check(order))
	}
	if err != nil {
		return nil, err
	}
	untilTheEnd(c)
	var a *artifactStore
	err = s.WithLock(c.R.Context(), lock, 0, func(ctx context.Context) error {
		old, err := s.storeOf(ctx, kind, o.projectID(), o.groups())
		if err != nil {
			return err
		}
		if old != nil && old.own(o) {
			return errOwnStore
		}
		var x *infra.Existing
		if id != "" {
			if x, err = s.importStore(ctx, by, kind, id); err != nil {
				return err
			}
		} else if x, err = newStore(ctx, by, kind, order); err != nil {
			slog.Warn("an artifact store wasn't created", "provider", by.ID, "kind", kind, "cloud", order.Cloud, "region", order.Region, "name", order.Name, "error", err)
			return said(err)
		}
		slog.Info("an artifact store was added", "provider", by.ID, "kind", kind, "cloud", x.Cloud, "region", x.Region, "name", x.Name, "imported", id != "")
		core.TrailOf(ctx).Target += " → " + x.Name
		var access, secret *string
		if x.AccessKey != "" {
			access, secret = &x.AccessKey, core.Ptr(s.Box.EncryptToken(x.SecretKey))
		}
		id, err := core.One[int64](ctx, s.Pool, `INSERT INTO gitness_artifact_stores (kind, `+o.col()+`, provider, cloud, region, endpoint, name, access_key, secret_key, user_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`, kind, o.id(), by.ID, x.Cloud, x.Region, x.Endpoint, x.Name, access, secret, o.user().ID)
		if err != nil {
			slog.Error("an artifact store exists at the provider, but isn't written", "provider", by.ID, "kind", kind, "name", x.Name)
			return err
		}
		a, err = s.storeByID(ctx, id)
		return err
	})
	if errors.Is(err, core.ErrLocked) {
		return nil, httpx.Conflict("It's already being created")
	}
	if err != nil {
		return nil, err
	}
	if a.AccessKey != nil && id == "" {
		err = s.checkStore(c.R.Context(), a, by.Name+" created "+a.Name+", but Gitness can't use it yet: ")
	}
	return a, err
}

// importStore is one which the provider already has. Its key is tried first: nothing is written when it doesn't work.
func (s *API) importStore(ctx context.Context, by *infrastructure, kind, id string) (*infra.Existing, error) {
	k := infra.Buckets
	if kind == registryKind {
		k = infra.Registries
	}
	x, err := s.existing(ctx, by, k, id)
	if err != nil || x.AccessKey == "" {
		return x, err
	}
	return x, asHTTP(s.tryStore(ctx, &artifactStore{Kind: kind, Region: x.Region, Endpoint: x.Endpoint, Name: x.Name, AccessKey: &x.AccessKey, SecretKey: core.Ptr(s.Box.EncryptToken(x.SecretKey))}))
}

func (s *API) tryStore(ctx context.Context, a *artifactStore) error {
	if a.Kind == packagesKind {
		return s.Changesets.CheckBucket(ctx, a.bucket())
	}
	return s.checkRegistry(ctx, a)
}

// setStoreKey replaces the key of a store by one which was typed. It's tried first.
func (s *API) setStoreKey(c *C, a *artifactStore) error {
	access, err := need(c, "access_key")
	if err != nil {
		return err
	}
	secret, err := need(c, "secret_key")
	if err != nil {
		return err
	}
	next := *a
	next.AccessKey, next.SecretKey = &access, core.Ptr(s.Box.EncryptToken(secret))
	ctx := c.R.Context()
	if err := s.tryStore(ctx, &next); err != nil {
		return asHTTP(err)
	}
	_, err = s.Pool.Exec(ctx, `UPDATE gitness_artifact_stores SET access_key = $2, secret_key = $3, updated_at = clock_timestamp() WHERE id = $1`, a.ID, next.AccessKey, next.SecretKey)
	return err
}

// renewStoreKey has the provider replace the key. The new one is written before it's tried: the former is gone.
func (s *API) renewStoreKey(c *C, a *artifactStore) error {
	by, err := s.mustInfrastructure(c.R.Context())
	if err != nil {
		return err
	}
	untilTheEnd(c)
	ctx := c.R.Context()
	refresh := by.RefreshCredentials
	if a.Kind == registryKind {
		refresh = by.RefreshRegistryCredentials
	}
	err = s.Tx(ctx, func(tx pgx.Tx) error { // locked, so that two renewals don't cross
		if _, err := tx.Exec(ctx, `SELECT 1 FROM gitness_artifact_stores WHERE id = $1 FOR UPDATE`, a.ID); err != nil {
			return err
		}
		k, err := refresh(ctx, a.Endpoint, a.Name)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE gitness_artifact_stores SET access_key = $2, secret_key = $3, updated_at = clock_timestamp() WHERE id = $1`, a.ID, k.AccessKey, s.Box.EncryptToken(k.SecretKey))
		return err
	})
	if err != nil {
		slog.Warn("the key of an artifact store wasn't renewed", "provider", by.ID, "kind", a.Kind, "name", a.Name, "error", err)
		return said(err)
	}
	slog.Info("the key of an artifact store was renewed", "provider", by.ID, "kind", a.Kind, "name", a.Name)
	if a, err = s.storeByID(ctx, a.ID); err != nil {
		return err
	}
	return s.checkStore(ctx, a, "The new key is saved, but Gitness can't use it yet: ")
}

// artifactAccess tells what the caller may do with the images or the packages of a project.
func (s *API) artifactAccess(ctx context.Context, x *core.Auth, p *core.Project, kind string) (read, write bool, err error) {
	if p == nil || p.PendingDelete {
		return false, false, nil
	}
	if d := x.Deploy; d != nil {
		read, write = d.ReadPackageRegistry || d.WritePackageRegistry, d.WritePackageRegistry
		if kind == registryKind {
			read, write = d.ReadRegistry || d.WriteRegistry, d.WriteRegistry
		}
		in := d.Reaches(p)
		return in && read, in && write && !p.Archived, nil
	}
	q := &Project{Project: p, User: x.User}
	if q.Level, err = s.ProjectAccess(ctx, x.User, p); err != nil {
		return false, false, err
	}
	own := true
	if x.Job != nil {
		if ok, err := s.JobMayRead(ctx, x.Job, p); err != nil || !ok {
			return false, false, err
		}
		own = x.Job.ProjectID == p.ID // a job only publishes in its own project
	}
	// GitLab may have kept it for the members of a public project. 0 says nothing: gitness doesn't write it.
	col := "package_registry_access_level"
	if kind == registryKind {
		col = "container_registry_access_level"
	}
	members, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT `+col+` = 10 FROM project_features WHERE project_id = $1 LIMIT 1), false)`, p.ID)
	if err != nil {
		return false, false, err
	}
	access := p.RepositoryAccess
	if members {
		access = min(access, 10)
	}
	readers, writers := []string{"api", "read_api"}, []string{"api"}
	if kind == registryKind {
		readers, writers = append(readers, "read_registry", "write_registry"), append(writers, "write_registry")
	}
	read = q.Can(ReadProject) && q.feature(access, core.Reporter) && x.Can(readers...)
	write = access != 0 && q.Level >= core.Developer && own && !p.Archived && x.Can(writers...)
	return read, write, nil
}

// readArtifacts checks the access of a route of the interface to a project.
func (s *API) readArtifacts(c *C, p *Project, kind string, write bool) error {
	r, w, err := s.artifactAccess(c.R.Context(), core.AuthOf(c), p.Project, kind)
	switch {
	case err != nil:
		return err
	case write && w, !write && r:
		return nil
	case p.User == nil:
		return httpx.Unauthorized()
	}
	return httpx.Forbidden("")
}

// eraseArtifacts are what is left at the provider once the rows are gone.
type eraseArtifacts struct {
	Store int64
	Keys  []string `json:",omitempty"` // of files
	Image string   `json:",omitempty"`
}

func (s *API) erase(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
	var e eraseArtifacts
	if err := core.TaskData(t, &e); err != nil {
		return err
	}
	a, err := s.storeByID(ctx, e.Store)
	if err != nil {
		return core.Final{Err: err}
	}
	o, err := s.connection(a)
	if err != nil {
		return err
	}
	if e.Image != "" {
		return o.registry.DeleteImage(ctx, e.Image)
	}
	for _, k := range e.Keys {
		if err := o.files.Remove(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

const eraseJob = "artifacts_erase"

// eraseFiles forgets the files of a condition, and has them deleted from their buckets afterwards.
func (s *API) eraseFiles(ctx context.Context, tx pgx.Tx, cond string, args ...any) error {
	type group struct {
		StoreID int64
		Keys    []string
	}
	l, err := core.Rows[group](ctx, tx, `SELECT a.store_id, array_agg(a.key) AS keys FROM gitness_artifact_files a JOIN packages_package_files f ON f.id = a.file_id WHERE `+cond+` GROUP BY a.store_id`, args...)
	if err != nil {
		return err
	}
	for _, g := range l {
		if err := s.Enqueue(ctx, tx, eraseJob, core.Task{}.With(eraseArtifacts{Store: g.StoreID, Keys: g.Keys}), core.Options{}); err != nil {
			return err
		}
	}
	return nil
}

// eraseImages does the same for the images. Their rows are deleted: nothing else does it with their project.
func (s *API) eraseImages(ctx context.Context, tx pgx.Tx, cond string, args ...any) error {
	type image struct {
		StoreID int64
		Path    string
	}
	l, err := core.Rows[image](ctx, tx, `SELECT a.store_id, a.path FROM gitness_artifact_images a JOIN container_repositories r ON r.id = a.repository_id WHERE `+cond, args...)
	if err != nil {
		return err
	}
	for _, i := range l {
		if err := s.Enqueue(ctx, tx, eraseJob, core.Task{}.With(eraseArtifacts{Store: i.StoreID, Image: i.Path}), core.Options{}); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM container_repositories r WHERE `+cond, args...)
	return err
}

func (s *API) eraseProject(ctx context.Context, tx pgx.Tx, id int64) error {
	if err := s.eraseFiles(ctx, tx, `f.project_id = $1`, id); err != nil {
		return err
	}
	return s.eraseImages(ctx, tx, `r.project_id = $1`, id)
}

// ArtifactRoutes adds the registries and the packages.
func (s *API) ArtifactRoutes() {
	const tag = "Artifact registry"
	s.OnDestroy = s.eraseProject
	s.Handle(eraseJob, s.erase)
	kindOf := func(c *C) (string, error) {
		if k := c.Param("kind"); k == registryKind || k == packagesKind {
			return k, nil
		}
		return "", httpx.NotFound("")
	}
	show := func(c *C, o *owner, kind string, status int) error {
		m, _, err := s.storeView(c.R.Context(), o, kind)
		if err != nil {
			return err
		}
		return c.JSON(status, m)
	}
	add := func(method, path, summary, params, returns string, level int, h func(c *C, o *owner, kind string) error) {
		s.ownedAt("/v1", method, "/artifacts/:kind"+path, tag, summary, params, returns, ReadProject, level, func(c *C, o *owner) error {
			return s.withArtifacts(func(c *C) error {
				kind, err := kindOf(c)
				if err != nil {
					return err
				}
				return h(c, o, kind)
			})(c)
		})
	}
	// own is the store which is set here: an inherited one is changed in its group.
	own := func(h func(c *C, o *owner, a *artifactStore) error) func(c *C, o *owner, kind string) error {
		return func(c *C, o *owner, kind string) error {
			a, err := s.storeOf(c.R.Context(), kind, o.projectID(), o.groups())
			if err != nil {
				return err
			}
			if a == nil {
				return httpx.NotFound("")
			}
			if !a.own(o) {
				return httpx.Invalid("It's the one of " + core.Deref(a.FullPath) + ": change it there")
			}
			core.TrailOf(c.R.Context()).Target += " → " + a.Name
			return h(c, o, a)
		}
	}
	add("GET", "", "Where the images and the Helm charts (registry), or the packages (packages), are", "", "ArtifactStore", core.Maintainer, func(c *C, o *owner, kind string) error {
		return show(c, o, kind, 200)
	})
	add("POST", "", "Have the infrastructure provider create the container registry (registry) or the bucket of the packages (packages). The projects and the subgroups without their own follow it. Its name is the path of the project or of the group, with a few characters which make it unique: the answer has the real one, and comes once it's ready, which may take a few minutes. When key_set is false, the provider gave no key: send it with PUT. With existing, one which the provider already has is imported instead",
		"cloud string One of GET /v1/infrastructure/clouds, when the provider has several of them\nregion string One of GET /v1/infrastructure/regions. Required, but with existing\nexisting string Import this one, which is in GET /v1/infrastructure/existing: nothing else is read. Only for the administrators of the instance", "ArtifactStore", core.Owner, func(c *C, o *owner, kind string) error {
			if _, err := s.createStore(c, o, kind); err != nil {
				return err
			}
			return show(c, o, kind, 201)
		})
	add("PUT", "", "Replace the key of the registry or of the bucket. It's tried first", "access_key* string Access key, or user of the registry\nsecret_key* string Secret key, or password of the registry. It's encrypted and never shown", "ArtifactStore", core.Owner, own(func(c *C, o *owner, a *artifactStore) error {
		if err := s.setStoreKey(c, a); err != nil {
			return err
		}
		return show(c, o, a.Kind, 200)
	}))
	add("POST", "/key", "Have the infrastructure provider replace the key of the registry or of the bucket, and keep the new one. The former stops working at once", "", "ArtifactStore", core.Owner, own(func(c *C, o *owner, a *artifactStore) error {
		if err := s.renewStoreKey(c, a); err != nil {
			return err
		}
		return show(c, o, a.Kind, 200)
	}))
	add("DELETE", "", "Forget the registry or the bucket, once it's empty. It stays at the provider", "", "ArtifactStore", core.Owner, own(func(c *C, o *owner, a *artifactStore) error {
		tag, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_artifact_stores a WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM gitness_artifact_images WHERE store_id = a.id)
			AND NOT EXISTS (SELECT 1 FROM gitness_artifact_files WHERE store_id = a.id)`, a.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.Conflict("It isn't empty: delete its images or its packages first")
		}
		return show(c, o, a.Kind, http.StatusOK)
	}))
	s.registryRoutes()
	s.packageRoutes()
}
