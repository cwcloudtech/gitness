package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
	"gitness-api/internal/httpx"
	"gitness-api/internal/infra"
	"gitness-api/internal/oci"
	"gitness-api/internal/oci/ocitest"
	"gitness-api/internal/scionserver"
)

// maker is an infrastructure provider which creates both kinds of stores, with a few more characters in their names.
type maker struct {
	registry *ocitest.Server
	s3       *s3test.Server
	keyless  *bool
	missing  *[]infra.Kind // what it doesn't implement
	existing *[]infra.Existing
}

func (m maker) Check(context.Context) error                          { return nil }
func (m maker) Clouds(context.Context, infra.Kind) ([]string, error) { return nil, nil }
func (m maker) Regions(context.Context, infra.Kind, string) ([]string, error) {
	return []string{"here"}, nil
}
func (m maker) Existing(context.Context, infra.Kind) ([]infra.Existing, error) {
	return slices.Clone(*m.existing), nil
}
func (m maker) CreateBucket(_ context.Context, o infra.Order) (*infra.Bucket, error) {
	if slices.Contains(*m.missing, infra.Buckets) {
		return nil, infra.Unsupported("not here: choose another one")
	}
	return &infra.Bucket{Endpoint: m.s3.URL, Region: o.Region, Name: o.Name + "-x1", Credentials: infra.Credentials{AccessKey: "test", SecretKey: "test"}}, nil
}
func (m maker) CreateRegistry(_ context.Context, o infra.Order) (*infra.Registry, error) {
	if slices.Contains(*m.missing, infra.Registries) {
		return nil, infra.Unsupported("not here: choose another one")
	}
	x := &infra.Registry{Endpoint: m.registry.URL + "/" + o.Name + "-x1", Region: o.Region, Name: o.Name + "-x1"}
	if !*m.keyless {
		x.Credentials = infra.Credentials{AccessKey: m.registry.User, SecretKey: m.registry.Password}
	}
	return x, nil
}
func (m maker) RefreshCredentials(context.Context, string, string) (infra.Credentials, error) {
	return infra.Credentials{AccessKey: "test", SecretKey: "second"}, nil
}
func (m maker) RefreshRegistryCredentials(context.Context, string, string) (infra.Credentials, error) {
	m.registry.Password = "second"
	return infra.Credentials{AccessKey: m.registry.User, SecretKey: "second"}, nil
}

type bench struct {
	*testing.T
	api      *API
	h        http.Handler
	registry *ocitest.Server
	s3       *s3test.Server
	keyless  bool
	missing  []infra.Kind
	existing []infra.Existing
	tokens   map[string]string
}

const outside = "https://gitness.example.com"

// newBench has the private project acme/shop, the public one acme/open, their owner ann, the reporter bob and carl, who
// is nobody there.
func newBench(t *testing.T) *bench {
	t.Helper()
	s := withTables(t, "gitness_infrastructure_providers", "gitness_mail_providers", "gitness_artifact_stores", "gitness_artifact_images", "gitness_artifact_files", "container_repositories", "users", "namespaces", "routes",
		"projects", "project_features", "members", "personal_access_tokens", "deploy_tokens", "namespace_package_settings", "gitness_jobs", "packages_packages", "packages_package_files", "packages_tags", "packages_npm_metadata",
		"packages_maven_metadata", "packages_pypi_metadata", "packages_nuget_metadata", "packages_composer_metadata", "packages_build_infos",
		"namespace_settings", "namespace_details", "project_settings", "project_ci_cd_settings", "project_statistics", "gitness_scion_repositories",
		"gitness_scion_storages", "gitness_scion_buckets", "gitness_scion_stores", "p_ci_builds", "p_ci_job_artifacts", "pages_deployments", "pages_domains", "gitness_pages", "gitness_pages_problems")
	b := &bench{T: t, registry: ocitest.New(t, "robot", "first"), s3: s3test.New(t), tokens: map[string]string{}}
	b.registry.Bearer = true
	before := infra.Providers
	t.Cleanup(func() { infra.Providers = before })
	infra.Providers = append(slices.Clone(before), infra.Provider{ID: "maker", Name: "Maker", URL: "https://maker.example.com", New: func(infra.Settings) infra.Driver {
		return maker{b.registry, b.s3, &b.keyless, &b.missing, &b.existing}
	}})
	cfg := config.Config{ExternalURL: outside, DBKeyBase: strings.Repeat("0123456789abcdef", 4), Features: config.Features{S3AllowPrivate: true, PackageSize: 1 << 20}}
	dir := t.TempDir()
	cfg.ArtifactsPath, cfg.UploadsPath, cfg.LFSPath, cfg.BackupPath = dir+"/a", dir+"/u", dir+"/l", dir+"/b"
	stored, err := files.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := core.New(cfg, s.Pool, stored)
	b.api = New(app, nil, &scionserver.Store{App: app})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(sql, err)
		}
	}
	// The copies of the tables have no foreign key: these are the ones which delete what goes with a package.
	for table, col := range map[string]string{"packages_package_files": "package_id", "packages_tags": "package_id", "packages_npm_metadata": "package_id", "packages_build_infos": "package_id"} {
		exec(`ALTER TABLE ` + table + ` ADD FOREIGN KEY (` + col + `) REFERENCES packages_packages (id) ON DELETE CASCADE`)
	}
	exec(`ALTER TABLE gitness_artifact_files ADD FOREIGN KEY (file_id) REFERENCES packages_package_files (id) ON DELETE CASCADE`)
	exec(`ALTER TABLE gitness_pages ADD FOREIGN KEY (deployment_id) REFERENCES pages_deployments (id) ON DELETE CASCADE`)
	exec(`ALTER TABLE gitness_artifact_images ADD FOREIGN KEY (repository_id) REFERENCES container_repositories (id) ON DELETE CASCADE`)
	exec(`INSERT INTO namespaces (id, name, path, type, visibility_level, traversal_ids, organization_id) VALUES (10, 'Acme', 'acme', 'Group', 20, '{10}', 1)`)
	exec(`INSERT INTO routes (source_id, source_type, path, name, namespace_id) VALUES (10, 'Namespace', 'acme', 'Acme', 10), (21, 'Project', 'acme/Shop', 'Shop', 31), (22, 'Project', 'acme/open', 'Open', 32)`)
	exec(`INSERT INTO projects (id, name, path, namespace_id, project_namespace_id, visibility_level, organization_id) VALUES (21, 'Shop', 'Shop', 10, 31, 0, 1), (22, 'Open', 'open', 10, 32, 20, 1)`)
	exec(`INSERT INTO project_features (project_id, repository_access_level, pages_access_level, model_experiments_access_level, model_registry_access_level) VALUES (21, 20, 20, 20, 20), (22, 20, 20, 20, 20)`)
	for i, name := range []string{"ann", "bob", "carl"} {
		id := int64(i + 1)
		exec(`INSERT INTO users (id, username, name, email, projects_limit, organization_id, state, confirmed_at) VALUES ($1, $2::text, $2::text, $2::text || '@example.com', 10, 1, 'active', now())`, id, name)
		_, token, err := app.CreateToken(ctx, id, "test", "", []string{"api"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		b.tokens[name] = token
	}
	exec(`INSERT INTO members (user_id, source_id, source_type, access_level, notification_level, type, member_namespace_id) VALUES (1, 10, 'Namespace', 50, 3, 'GroupMember', 10), (2, 21, 'Project', 20, 3, 'ProjectMember', 31)`)
	b.api.ArtifactRoutes()
	b.api.PagesRoutes()
	b.api.ProjectRoutes()
	b.api.ScionStorageRoutes()
	b.api.InfrastructureRoutes()
	b.api.CIRoutes()
	b.h = b.api.Handler()
	return b
}

func (b *bench) provider() {
	b.Helper()
	if err := b.api.setInfrastructure(context.Background(), infra.Find("maker"), httpx.Params{"api_key": "x"}); err != nil {
		b.Fatal(err)
	}
}

// stores creates both stores in the group.
func (b *bench) stores() {
	b.Helper()
	b.provider()
	for _, kind := range []string{"registry", "packages"} {
		b.want(201, b.as("ann", "POST", "/v1/groups/acme/artifacts/"+kind, M{"region": "here"}))
	}
}

func (b *bench) send(method, path string, body io.Reader, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), method, path, body)
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

// as sends a request of someone, with a body in JSON or as it is.
func (b *bench) as(user, method, path string, body any) *httptest.ResponseRecorder {
	b.Helper()
	h, in := http.Header{}, io.Reader(http.NoBody)
	if user != "" {
		h.Set("Private-Token", b.tokens[user])
	}
	switch x := body.(type) {
	case nil:
	case string:
		in = strings.NewReader(x)
	default:
		raw, err := json.Marshal(x)
		if err != nil {
			b.Fatal(err)
		}
		in = bytes.NewReader(raw)
		h.Set("Content-Type", "application/json")
	}
	return b.send(method, path, in, h)
}

func (b *bench) want(status int, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	b.Helper()
	if w.Code != status {
		b.Fatalf("%d instead of %d: %s", w.Code, status, w.Body)
	}
	return w
}

func (b *bench) object(w *httptest.ResponseRecorder) (out M) {
	b.Helper()
	if err := json.Unmarshal(b.want(200, w).Body.Bytes(), &out); err != nil {
		b.Fatal(err)
	}
	return out
}

func (b *bench) list(w *httptest.ResponseRecorder) (out []M) {
	b.Helper()
	if err := json.Unmarshal(b.want(200, w).Body.Bytes(), &out); err != nil {
		b.Fatal(err)
	}
	return out
}

func basic(user, password string) http.Header {
	r := http.Request{Header: http.Header{}}
	r.SetBasicAuth(user, password)
	return r.Header
}

// An owner gives a bucket, with or without an infrastructure provider: the images and the packages work in it.
func TestGivenBuckets(t *testing.T) {
	b := newBench(t)
	at := "/v1/projects/21/artifacts/"
	if m := b.object(b.as("ann", "GET", at+"registry", nil)); m["enabled"] != false {
		t.Errorf("%v", m)
	}
	b.want(400, b.as("ann", "POST", at+"registry", M{"region": "here"})) // nobody can create one
	given := M{"bucket": "mine", "folder": "/some/where/", "endpoint": b.s3.URL, "region": "here", "path_style": "true", "access_key": "a", "secret_key": "hidden"}
	b.want(403, b.as("bob", "POST", at+"registry", given))
	b.want(400, b.as("ann", "POST", at+"registry", M{"bucket": "mine", "endpoint": b.s3.URL}))
	b.want(400, b.as("ann", "POST", at+"registry", M{"bucket": "mine", "endpoint": "http://127.0.0.1:1", "access_key": "a", "secret_key": "b"}))
	for _, kind := range []string{"registry", "packages"} {
		if w := b.want(201, b.as("ann", "POST", at+kind, given)); strings.Contains(w.Body.String(), "hidden") {
			t.Error(w.Body)
		}
		m := b.object(b.as("ann", "GET", at+kind, nil))
		if m["provider"] != "" || m["name"] != "mine" || m["folder"] != "some/where" || m["path_style"] != "true" || m["on_bucket"] != (kind == "registry") || m["access_key"] != "a" {
			t.Errorf("%v", m)
		}
		b.want(409, b.as("ann", "POST", at+kind, given))
	}
	digest := b.pushImage("ann", "acme/shop", "1.0", "a layer")
	b.want(200, b.docker("bob", "GET", "/v2/acme/shop/manifests/"+digest, nil))
	b.want(201, b.as("ann", "PUT", "/api/v4/projects/21/packages/generic/tool/1.0/tool.bin", "content"))
	if w := b.want(200, b.as("bob", "GET", "/api/v4/projects/21/packages/generic/tool/1.0/tool.bin", nil)); w.Body.String() != "content" {
		t.Error(w.Body)
	}
	for _, k := range b.s3.Keys() {
		if !strings.HasPrefix(k, "mine/some/where/images/") && !strings.HasPrefix(k, "mine/some/where/packages/") {
			t.Errorf("outside of its folder: %s", k)
		}
	}
	// The provider doesn't offer it to the others.
	b.provider()
	if _, err := b.api.Pool.Exec(context.Background(), `UPDATE users SET admin = true WHERE username = 'carl'`); err != nil {
		t.Fatal(err)
	}
	b.existing = []infra.Existing{{ID: "1", Name: "mine", Endpoint: b.s3.URL}}
	if l := b.list(b.as("carl", "GET", "/v1/infrastructure/existing", nil)); len(l) != 0 {
		t.Errorf("%v", l)
	}
}

// What the provider doesn't implement stops the creation, and leaves nothing behind.
func TestArtifactsNotImplemented(t *testing.T) {
	b := newBench(t)
	b.provider()
	b.missing = []infra.Kind{infra.Buckets, infra.Registries}
	refused := func(path string, body M) {
		t.Helper()
		answer := b.want(405, b.as("ann", "POST", path, body)).Body.String()
		if !strings.Contains(answer, "infrastructure_unsupported") || !strings.Contains(answer, "choose another one") {
			t.Errorf("%s: %s", path, answer)
		}
	}
	for _, kind := range []string{"registry", "packages"} {
		refused("/v1/projects/21/artifacts/"+kind, M{"region": "here"})
		if m := b.object(b.as("ann", "GET", "/v1/projects/21/artifacts/"+kind, nil)); m["enabled"] != false {
			t.Errorf("%s: %v", kind, m)
		}
	}
	refused("/api/v4/projects", M{"name": "Code", "namespace_id": 10, "repository_type": "scion", "scion_storage": M{"type": "s3", "create_bucket": true, "region": "here"}})
	if n, err := core.One[int](context.Background(), b.api.Pool, `SELECT count(*) FROM projects`); err != nil || n != 2 {
		t.Errorf("%d projects, %v", n, err)
	}
}

// A provider without registries gives a bucket, and docker sees no difference.
func TestRegistryInABucket(t *testing.T) {
	b := newBench(t)
	b.provider()
	b.missing = []infra.Kind{infra.Registries}
	b.s3.Modified = time.Now()
	b.want(201, b.as("ann", "POST", "/v1/projects/21/artifacts/registry", M{"region": "here"}))
	m := b.object(b.as("ann", "GET", "/v1/projects/21/artifacts/registry", nil))
	if m["on_bucket"] != true || m["enabled"] != true || m["key_set"] != true || m["endpoint"] != b.s3.URL {
		t.Fatalf("%v", m)
	}
	bucket := m["name"].(string)
	digest := b.pushImage("ann", "acme/shop/api", "1.0", "a layer")
	b.pushImage("ann", "acme/shop/api", "latest", "a layer")
	b.pushImage("ann", "acme/shop/api", "2.0", "another")
	w := b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/manifests/1.0", nil))
	if w.Header().Get("Docker-Content-Digest") != digest || w.Header().Get("Content-Type") != "application/vnd.oci.image.manifest.v1+json" || oci.Digest(w.Body.Bytes()) != digest {
		t.Errorf("%v %s", w.Header(), w.Body)
	}
	layer := oci.Digest([]byte("a layer"))
	if w := b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/blobs/"+layer, nil)); w.Body.String() != "a layer" {
		t.Error(w.Body)
	}
	if w := b.want(206, b.docker("bob", "GET", "/v2/acme/shop/api/blobs/"+layer, nil, "Range", "bytes=2-")); w.Body.String() != "layer" {
		t.Error(w.Body)
	}
	b.want(401, b.docker("bob", "DELETE", "/v2/acme/shop/api/manifests/1.0", nil))
	b.want(201, b.docker("ann", "POST", "/v2/acme/shop/blobs/uploads/?mount="+url.QueryEscape(layer)+"&from=acme/shop/api", nil, "scope", "repository:acme/shop/api:pull"))

	// The administrators import what isn't used: this bucket is.
	ctx := context.Background()
	if _, err := b.api.Pool.Exec(ctx, `UPDATE users SET admin = true WHERE username = 'carl'`); err != nil {
		t.Fatal(err)
	}
	b.existing = []infra.Existing{{ID: "1", Name: bucket, Endpoint: b.s3.URL}, {ID: "2", Name: "free", Endpoint: b.s3.URL}}
	if l := b.list(b.as("carl", "GET", "/v1/infrastructure/existing?kind=bucket", nil)); len(l) != 1 || l[0]["name"] != "free" {
		t.Errorf("%v", l)
	}
	// Its key is the one of a bucket.
	if b.object(b.as("ann", "POST", "/v1/projects/21/artifacts/registry/key", nil)); b.registry.Password != "first" {
		t.Error("the key of a registry was renewed")
	}

	// What a deleted tag leaves goes, except what another tag has.
	one := fmt.Sprintf("/api/v4/projects/21/registry/repositories/%v", b.list(b.as("bob", "GET", "/api/v4/projects/21/registry/repositories?search=api", nil))[0]["id"])
	b.s3.Modified = time.Now().Add(-48 * time.Hour)
	b.want(200, b.as("ann", "DELETE", one+"/tags/1.0", nil))
	b.want(200, b.as("ann", "DELETE", one+"/tags/2.0", nil))
	has := func(part string) bool {
		return slices.ContainsFunc(b.s3.Keys(), func(k string) bool { return strings.Contains(k, "shop-api-") && strings.Contains(k, part) })
	}
	b.work(func() bool {
		return !has(strings.TrimPrefix(oci.Digest([]byte("another")), "sha256:")) && !has("/deleted/")
	})
	b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/manifests/latest", nil))
	b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/blobs/"+layer, nil))
	b.want(409, b.as("ann", "DELETE", "/v1/projects/21/artifacts/registry", nil))
	b.want(202, b.as("ann", "DELETE", one, nil))
	b.work(func() bool { return !has("/") })
}

// A bucket may be preferred to the registry which the provider has.
func TestRegistryAskedInABucket(t *testing.T) {
	b := newBench(t)
	b.provider()
	at := "/v1/projects/21/artifacts/registry"
	b.missing = []infra.Kind{infra.Buckets}
	b.want(405, b.as("ann", "POST", at, M{"region": "here", "in_bucket": true}))
	b.missing = nil
	b.want(201, b.as("ann", "POST", at, M{"region": "here", "in_bucket": true}))
	if m := b.object(b.as("ann", "GET", at, nil)); m["on_bucket"] != true || m["endpoint"] != b.s3.URL {
		t.Errorf("%v", m)
	}
	b.pushImage("ann", "acme/shop", "1.0", "a layer")
	if len(b.registry.Images()) != 0 {
		t.Error("the image is in the registry of the provider")
	}
}

// Only an administrator imports what the provider has, and nothing is used twice.
func TestImport(t *testing.T) {
	b := newBench(t)
	b.provider()
	ctx := context.Background()
	if _, err := b.api.Pool.Exec(ctx, `UPDATE users SET admin = true WHERE username = 'carl'`); err != nil {
		t.Fatal(err)
	}
	good, bad := infra.Credentials{AccessKey: b.registry.User, SecretKey: b.registry.Password}, infra.Credentials{AccessKey: b.registry.User, SecretKey: "wrong"}
	listed := func(kind string) string {
		t.Helper()
		res := b.want(200, b.as("carl", "GET", "/v1/infrastructure/existing?kind="+kind, nil))
		if strings.Contains(res.Body.String(), b.registry.Password) || strings.Contains(res.Body.String(), "wrong") {
			t.Errorf("a secret is shown: %s", res.Body)
		}
		var l []struct{ ID string }
		if err := json.Unmarshal(res.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, x := range l {
			ids = append(ids, x.ID)
		}
		return strings.Join(ids, " ")
	}

	b.existing = []infra.Existing{
		{ID: "1", Cloud: "one", Region: "here", Endpoint: b.registry.URL + "/old", Name: "old", Credentials: good},
		{ID: "2", Region: "here", Endpoint: b.registry.URL + "/broken", Name: "broken", Credentials: bad},
		{ID: "3", Region: "here", Endpoint: b.registry.URL + "/keyless", Name: "keyless"},
	}
	const group, project = "/v1/groups/acme/artifacts/registry", "/v1/projects/21/artifacts/registry"
	b.want(403, b.as("ann", "GET", "/v1/infrastructure/existing?kind=registry", nil)) // an owner of the group
	b.want(403, b.as("ann", "POST", group, M{"existing": "1"}))
	if m := b.object(b.as("ann", "GET", "/v1/infrastructure", nil)); m["imports"] != false {
		t.Errorf("for an owner: %v", m)
	}
	if got := listed("registry"); got != "1 2 3" {
		t.Errorf("to import: %s", got)
	}
	b.want(400, b.as("carl", "POST", group, M{"existing": "2"})) // its key doesn't work
	b.want(400, b.as("carl", "POST", group, M{"existing": "9"}))
	if m := b.object(b.as("carl", "GET", group, nil)); m["enabled"] != false {
		t.Errorf("a refusal is written: %v", m)
	}
	b.want(201, b.as("carl", "POST", group, M{"existing": "1"}))
	if m := b.object(b.as("carl", "GET", group, nil)); m["name"] != "old" || m["cloud"] != "one" || m["key_set"] != true || m["own"] != true {
		t.Errorf("imported: %v", m)
	}
	if got := listed("registry"); got != "2 3" {
		t.Errorf("once it's used: %s", got)
	}
	b.want(400, b.as("carl", "POST", project, M{"existing": "1"}))
	b.want(201, b.as("carl", "POST", project, M{"existing": "3"}))
	if m := b.object(b.as("carl", "GET", project, nil)); m["name"] != "keyless" || m["key_set"] != false {
		t.Errorf("without a key: %v", m)
	}
	b.object(b.as("carl", "DELETE", group, nil))
	if got := listed("registry"); got != "1 2" {
		t.Errorf("once it's removed: %s", got)
	}

	// A bucket has the packages, or scion repositories: never both.
	key := infra.Credentials{AccessKey: "test", SecretKey: "test"}
	b.existing = nil
	for i, name := range []string{"first", "second", "third"} {
		b.existing = append(b.existing, infra.Existing{ID: fmt.Sprint(i + 1), Region: "here", Endpoint: b.s3.URL, Name: name, Credentials: key})
	}
	b.api.Cfg.S3.Endpoint, b.api.Cfg.S3.Uploads = b.s3.URL+"/", "third/uploads" // the one of the instance
	b.want(201, b.as("carl", "POST", "/v1/groups/acme/artifacts/packages", M{"existing": "1"}))
	const scion = "/api/v4/groups/acme/scion_storage"
	b.want(403, b.as("ann", "PUT", scion, M{"type": "s3", "existing": "2"}))
	b.want(400, b.as("carl", "PUT", scion, M{"type": "s3", "existing": "1"}))
	if got := listed("bucket"); got != "2" {
		t.Errorf("the buckets to import: %s", got)
	}
	if m := b.object(b.as("carl", "PUT", scion, M{"type": "s3", "existing": "2"})); m["bucket"] != "second" || m["access_key"] != "test" {
		t.Errorf("scion: %v", m)
	}
	if got := listed("bucket"); got != "" {
		t.Errorf("nothing is left, but %s", got)
	}
	b.want(403, b.as("ann", "POST", "/api/v4/projects", M{"name": "Code", "namespace_id": 10, "repository_type": "scion", "scion_storage": M{"type": "s3", "existing": "2"}}))
}

// The pages only count the jobs which have something to show.
func TestJobsWithArtifacts(t *testing.T) {
	b := newBench(t)
	for i := 1; i <= 30; i++ {
		if _, err := b.api.Pool.Exec(context.Background(), `INSERT INTO p_ci_builds (id, partition_id, project_id, commit_id, type, status, name, stage_idx) VALUES ($1, 100, 21, 1, 'Ci::Build', 'success', 'build', 0)`, i); err != nil {
			t.Fatal(err)
		}
		types := []int{3} // the log
		switch i {
		case 4:
			types = []int{1, 2, 3}
		case 9:
			types = []int{3, 4} // only a report
		case 12:
			types = []int{2}
		}
		for _, kind := range types {
			if _, err := b.api.Pool.Exec(context.Background(), `INSERT INTO p_ci_job_artifacts (id, project_id, job_id, partition_id, file_type, size, file, created_at, updated_at) VALUES ($1 * 10 + $2, 21, $1, 100, $2, 5, 'x', now(), now())`, i, kind); err != nil {
				t.Fatal(err)
			}
		}
	}
	for query, want := range map[string]string{"": "30", "&with_artifacts=true": "2", "&with_artifacts=true&scope[]=failed": "0"} {
		if res := b.want(200, b.as("ann", "GET", "/api/v4/projects/21/jobs?per_page=20"+query, nil)); res.Header().Get("X-Total") != want {
			t.Errorf("%q: %s jobs, want %s", query, res.Header().Get("X-Total"), want)
		}
	}
}

func TestArtifactStores(t *testing.T) {
	b := newBench(t)
	b.provider()
	b.want(403, b.as("bob", "POST", "/v1/projects/21/artifacts/registry", M{"region": "here"}))
	b.want(404, b.as("ann", "POST", "/v1/projects/21/artifacts/other", M{"region": "here"}))
	b.want(201, b.as("ann", "POST", "/v1/groups/acme/artifacts/registry", M{"region": "here"}))
	b.want(409, b.as("ann", "POST", "/v1/groups/acme/artifacts/registry", M{"region": "here"}))
	m := b.object(b.as("ann", "GET", "/v1/projects/21/artifacts/registry", nil))
	if m["enabled"] != true || m["own"] != false || m["inherited_from"] != "acme" || m["name"] != "acme-x1" || m["key_set"] != true || m["access_key"] != nil {
		t.Errorf("the one of the group: %v", m)
	}
	b.want(400, b.as("ann", "POST", "/v1/projects/21/artifacts/registry/key", nil)) // it's the one of the group
	m = b.object(b.as("ann", "POST", "/v1/groups/acme/artifacts/registry/key", nil))
	if m["key_set"] != true || strings.Contains(fmt.Sprint(m), "second") {
		t.Errorf("a new key: %v", m)
	}
	if a, err := b.api.storeOf(context.Background(), registryKind, 21, []int64{10}); err != nil || strings.Contains(*a.SecretKey, "second") {
		t.Errorf("the password isn't encrypted: %v", err)
	} else if s, err := b.api.Box.DecryptToken(*a.SecretKey); err != nil || s != "second" {
		t.Errorf("%q, %v", s, err)
	}
	// Without a key from the provider, two fields are asked for.
	b.keyless = true
	m = M{}
	_ = json.Unmarshal(b.want(201, b.as("ann", "POST", "/v1/projects/21/artifacts/registry", M{"region": "here"})).Body.Bytes(), &m)
	if m["key_set"] != false || m["own"] != true || m["name"] != "shop-x1" {
		t.Errorf("without a key: %v", m)
	}
	b.want(400, b.as("ann", "PUT", "/v1/projects/21/artifacts/registry", M{"access_key": "robot", "secret_key": "wrong"}))
	b.object(b.as("ann", "PUT", "/v1/projects/21/artifacts/registry", M{"access_key": "robot", "secret_key": "second"}))
	m = b.object(b.as("ann", "DELETE", "/v1/projects/21/artifacts/registry", nil))
	if m["inherited_from"] != "acme" {
		t.Errorf("back to the group: %v", m)
	}
}

var asks = regexp.MustCompile(`Bearer realm="([^"]*)",service="([^"]*)"(?:,scope="([^"]*)")?`)

// docker does as docker does: it asks, gets a token for what the answer wants, and asks again.
func (b *bench) docker(user, method, path string, body []byte, extra ...string) *httptest.ResponseRecorder {
	b.Helper()
	h := http.Header{}
	for i := 0; i+1 < len(extra); i += 2 {
		h.Set(extra[i], extra[i+1])
	}
	w := b.send(method, path, bytes.NewReader(body), h)
	m := asks.FindStringSubmatch(w.Header().Get("WWW-Authenticate"))
	if w.Code != 401 || m == nil || m[1] != outside+"/jwt/auth" {
		b.Fatalf("no challenge: %d %v", w.Code, w.Header())
	}
	auth := http.Header{}
	if user != "" {
		auth = basic(user, b.tokens[user])
	}
	q := url.Values{"service": {m[2]}, "scope": {m[3]}}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i] == "scope" {
			q.Add("scope", extra[i+1])
		}
	}
	t := b.object(b.send("GET", "/jwt/auth?"+q.Encode(), nil, auth))
	h.Set("Authorization", "Bearer "+t["token"].(string))
	return b.send(method, path, bytes.NewReader(body), h)
}

func here(at string) string { return strings.TrimPrefix(at, outside) }

func (b *bench) pushImage(user, name, tag, layer string) string {
	b.Helper()
	blob := func(x []byte) M {
		w := b.want(202, b.docker(user, "POST", "/v2/"+name+"/blobs/uploads/", nil))
		at := w.Header().Get("Location")
		if !strings.HasPrefix(at, outside+"/v2/"+name+"/blobs/uploads/") || strings.Contains(at, "state") {
			b.Fatalf("the address of the registry is shown: %s", at)
		}
		w = b.want(202, b.docker(user, "PATCH", here(at), x[:len(x)/2]))
		w = b.want(201, b.docker(user, "PUT", here(w.Header().Get("Location"))+"?digest="+url.QueryEscape(oci.Digest(x)), x[len(x)/2:]))
		if w.Header().Get("Location") != outside+"/v2/"+name+"/blobs/"+oci.Digest(x) {
			b.Errorf("%s", w.Header().Get("Location"))
		}
		return M{"digest": oci.Digest(x), "size": len(x), "mediaType": "application/octet-stream"}
	}
	raw, _ := json.Marshal(M{"schemaVersion": 2, "config": blob([]byte(`{"created":"2026-03-04T05:06:07Z"}`)), "layers": []any{blob([]byte(layer))}})
	b.want(201, b.docker(user, "PUT", "/v2/"+name+"/manifests/"+tag, raw, "Content-Type", "application/vnd.oci.image.manifest.v1+json"))
	return oci.Digest(raw)
}

func TestContainerRegistry(t *testing.T) {
	b := newBench(t)
	b.provider()
	// Without a registry, docker shows what to do.
	if w := b.want(403, b.docker("ann", "POST", "/v2/acme/shop/blobs/uploads/", nil)); !strings.Contains(w.Body.String(), "Packages and registries") {
		t.Error(w.Body)
	}
	b.stores()
	digest := b.pushImage("ann", "acme/shop/api", "1.0", "a layer")
	b.pushImage("ann", "acme/shop/api", "latest", "a layer")
	b.pushImage("ann", "acme/shop", "1.0", "another")
	b.pushImage("ann", "acme/open", "1.0", "a layer")
	if l := b.registry.Images(); len(l) != 3 || !slices.ContainsFunc(l, func(x string) bool { return regexp.MustCompile(`^acme-x1/shop-api-\d+$`).MatchString(x) }) {
		t.Errorf("the names in the registry: %v", l)
	}
	// Who may read.
	w := b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/manifests/1.0", nil))
	if w.Header().Get("Docker-Content-Digest") != digest || w.Header().Get("Content-Type") != "application/vnd.oci.image.manifest.v1+json" {
		t.Errorf("%v", w.Header())
	}
	b.want(401, b.docker("carl", "GET", "/v2/acme/shop/api/manifests/1.0", nil))
	b.want(401, b.docker("", "GET", "/v2/acme/shop/api/manifests/1.0", nil))
	b.want(200, b.docker("", "GET", "/v2/acme/open/manifests/1.0", nil))
	b.want(401, b.docker("bob", "POST", "/v2/acme/shop/api/blobs/uploads/", nil))
	b.want(401, b.docker("bob", "DELETE", "/v2/acme/shop/api/manifests/1.0", nil))
	b.want(401, b.send("GET", "/jwt/auth?service=container_registry", nil, basic("ann", "wrong")))
	// The tags, page after page.
	w = b.want(200, b.docker("bob", "GET", "/v2/acme/shop/api/tags/list?n=1", nil))
	if !strings.Contains(w.Body.String(), `"name":"acme/shop/api"`) || !strings.Contains(w.Header().Get("Link"), "/v2/acme/shop/api/tags/list?last=1.0") {
		t.Errorf("%s, %v", w.Body, w.Header())
	}
	// A layer of another image is only reused by who can read it.
	layer := url.QueryEscape(oci.Digest([]byte("a layer")))
	b.want(202, b.docker("ann", "POST", "/v2/acme/open/blobs/uploads/?mount="+layer+"&from=acme/shop/api", nil))
	if len(b.registry.Mounted) != 0 {
		t.Error("a layer was mounted without the right to read it")
	}
	b.want(201, b.docker("ann", "POST", "/v2/acme/open/blobs/uploads/?mount="+layer+"&from=acme/shop/api", nil, "scope", "repository:acme/shop/api:pull"))
	if len(b.registry.Mounted) != 1 {
		t.Errorf("%v", b.registry.Mounted)
	}
	// An upload of an image isn't one of another image.
	at := here(b.want(202, b.docker("ann", "POST", "/v2/acme/shop/api/blobs/uploads/", nil)).Header().Get("Location"))
	b.want(404, b.docker("ann", "PATCH", strings.Replace(at, "acme/shop/api", "acme/open", 1), []byte("x")))
	// The layers which the provider keeps elsewhere are read there.
	b.registry.Elsewhere = "https://layers.example.com"
	if w := b.want(307, b.docker("bob", "GET", "/v2/acme/shop/api/blobs/"+oci.Digest([]byte("a layer")), nil)); !strings.HasPrefix(w.Header().Get("Location"), "https://layers.example.com/") {
		t.Errorf("%v", w.Header())
	}
	b.registry.Elsewhere = ""

	// GitLab's API.
	l := b.list(b.as("bob", "GET", "/api/v4/projects/21/registry/repositories?tags=true&tags_count=true", nil))
	if len(l) != 2 || l[0]["location"] != "gitness.example.com/acme/shop" || l[1]["path"] != "acme/shop/api" || l[1]["tags_count"] != 2.0 {
		t.Fatalf("%v", l)
	}
	if n := len(b.list(b.as("carl", "GET", "/api/v4/groups/acme/registry/repositories", nil))); n != 1 {
		t.Errorf("the images of the group which anyone can read: %d", n)
	}
	b.want(404, b.as("", "GET", "/api/v4/projects/21/registry/repositories", nil))
	one := fmt.Sprintf("/api/v4/projects/21/registry/repositories/%v", l[1]["id"])
	if m := b.object(b.as("bob", "GET", one+"/tags/1.0", nil)); m["digest"] != digest || m["location"] != "gitness.example.com/acme/shop/api:1.0" || m["kind"] != "image" {
		t.Errorf("%v", m)
	}
	b.want(404, b.as("ann", "GET", strings.Replace(one, "/21/", "/22/", 1), nil))
	b.want(403, b.as("bob", "DELETE", one+"/tags/1.0", nil))
	b.object(b.as("ann", "DELETE", one+"/tags/1.0", nil))
	if l := b.list(b.as("bob", "GET", one+"/tags", nil)); len(l) != 1 || l[0]["name"] != "latest" {
		t.Errorf("%v", l)
	}
	b.want(409, b.as("ann", "DELETE", "/v1/groups/acme/artifacts/registry", nil)) // it isn't empty
	b.want(202, b.as("ann", "DELETE", one, nil))
	b.want(404, b.docker("ann", "GET", "/v2/acme/shop/api/manifests/latest", nil))
	b.work(func() bool { return len(b.registry.Images()) == 2 })
}

// work runs the background tasks until something is done.
func (b *bench) work(done func() bool) {
	b.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { b.api.Work(ctx, 1); close(over) }()
	defer func() { cancel(); <-over }()
	for end := time.Now().Add(15 * time.Second); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			b.Fatal("the background task isn't done")
		}
	}
}

func TestDeployTokenOfTheRegistries(t *testing.T) {
	b := newBench(t)
	b.stores()
	b.pushImage("ann", "acme/shop/api", "1.0", "a layer")
	b.want(201, b.as("ann", "PUT", "/api/v4/projects/21/packages/generic/tool/1.0/tool.bin", "content"))
	add := func(name, col string, project any) http.Header {
		if _, err := b.api.Pool.Exec(context.Background(), `INSERT INTO deploy_tokens (name, username, token_encrypted, expires_at, created_at, project_id, `+col+`) VALUES ($1, $1, $2, '3000-01-01', now(), $3, true)`, name, b.api.Box.EncryptToken("gldt-"+name), project); err != nil {
			t.Fatal(err)
		}
		return basic(name, "gldt-"+name)
	}
	file := "/api/v4/projects/21/packages/generic/tool/1.0/tool.bin"
	reader, elsewhere := add("reader", "read_package_registry", 21), add("elsewhere", "read_package_registry", 22)
	puller := add("puller", "read_registry", 21)
	b.want(200, b.send("GET", file, nil, reader))
	b.want(200, b.send("GET", file, nil, http.Header{"Deploy-Token": {"gldt-reader"}}))
	b.want(403, b.send("PUT", file, strings.NewReader("x"), reader))
	b.want(404, b.send("GET", file, nil, elsewhere))
	b.want(404, b.send("GET", file, nil, puller))
	scopes := func(h http.Header) string {
		m := b.object(b.send("GET", "/jwt/auth?service=container_registry&scope="+url.QueryEscape("repository:acme/shop/api:pull,push"), nil, h))
		c, ok := b.api.signed(m["token"].(string), registryService)
		if !ok {
			t.Fatal("the token can't be read")
		}
		return strings.Join(c.Access[0].Actions, ",")
	}
	if a, x := scopes(puller), scopes(reader); a != "pull" || x != "" {
		t.Errorf("%q, %q", a, x)
	}
}

func TestGenericPackages(t *testing.T) {
	b := newBench(t)
	file := "/api/v4/projects/21/packages/generic/tool/1.0/tool.bin"
	b.provider()
	b.want(403, b.as("ann", "PUT", file, "content")) // no bucket
	b.stores()
	b.want(403, b.as("bob", "PUT", file, "content"))
	b.want(401, b.as("", "PUT", file, "content"))
	b.want(201, b.as("ann", "PUT", file, "content"))
	b.want(413, b.as("ann", "PUT", file+"2", strings.Repeat("x", 1<<20+1)))
	b.want(400, b.as("ann", "PUT", "/api/v4/projects/21/packages/generic/tool/1.0/a%2Fb", "content"))
	w := b.want(200, b.as("bob", "GET", file, nil))
	if w.Body.String() != "content" || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("%q, %v", w.Body, w.Header())
	}
	if w := b.send("GET", file, nil, http.Header{"Private-Token": {b.tokens["bob"]}, "Range": {"bytes=2-3"}}); w.Code != 206 || w.Body.String() != "nt" {
		t.Errorf("a part: %d %q", w.Code, w.Body)
	}
	if w := b.want(401, b.as("", "GET", file, nil)); w.Header().Get("WWW-Authenticate") == "" {
		t.Error("the clients wait for this header to send their credentials")
	}
	b.want(404, b.as("carl", "GET", file, nil))
	b.want(201, b.as("ann", "PUT", file, "changed"))
	if w := b.want(200, b.as("bob", "GET", file, nil)); w.Body.String() != "changed" {
		t.Errorf("%q", w.Body)
	}
	if _, err := b.api.Pool.Exec(context.Background(), `INSERT INTO namespace_package_settings (namespace_id, generic_duplicates_allowed) VALUES (10, false)`); err != nil {
		t.Fatal(err)
	}
	b.want(403, b.as("ann", "PUT", file, "again"))

	l := b.list(b.as("bob", "GET", "/api/v4/projects/21/packages", nil))
	if len(l) != 1 || l[0]["name"] != "tool" || l[0]["package_type"] != "generic" || l[0]["size"] != 14.0 {
		t.Fatalf("%v", l)
	}
	if n := len(b.list(b.as("carl", "GET", "/api/v4/groups/acme/packages", nil))); n != 0 {
		t.Errorf("%d packages of a private project", n)
	}
	one := fmt.Sprintf("/api/v4/projects/21/packages/%v", l[0]["id"])
	sent := b.list(b.as("bob", "GET", one+"/package_files", nil))
	if len(sent) != 2 || sent[0]["file_sha256"] != strings.TrimPrefix(oci.Digest([]byte("changed")), "sha256:") {
		t.Fatalf("%v", sent)
	}
	b.want(403, b.as("bob", "DELETE", one, nil))
	b.want(204, b.as("ann", "DELETE", one, nil))
	b.want(404, b.as("ann", "GET", file, nil))
	left := func() int {
		n, err := core.One[int](context.Background(), b.api.Pool, `SELECT count(*)::int FROM gitness_artifact_files`)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := left(); n != 0 {
		t.Fatalf("%d files", n)
	}
	b.work(func() bool { return len(b.s3.Keys()) == 0 })
}

func npmBody(name, version, content string, tags M) M {
	return M{"name": name, "dist-tags": tags, "versions": M{version: M{"name": name, "version": version, "readme": "long", "dependencies": M{"left-pad": "1.0.0"}, "dist": M{"integrity": "sha512-x"}}},
		"_attachments": M{name + "-" + version + ".tgz": M{"data": base64.StdEncoding.EncodeToString([]byte(content))}}}
}

func TestNPM(t *testing.T) {
	b := newBench(t)
	b.stores()
	root := "/api/v4/projects/21/packages/npm/"
	b.want(200, b.as("ann", "PUT", root+"@acme%2fui", npmBody("@acme/ui", "1.2.0", "first", M{"latest": "1.2.0"})))
	b.want(403, b.as("ann", "PUT", root+"@acme%2fui", npmBody("@acme/ui", "1.2.0", "other", M{"latest": "1.2.0"})))
	b.want(200, b.as("ann", "PUT", root+"@acme%2fui", npmBody("@acme/ui", "2.0.0-beta.1", "second", M{"next": "2.0.0-beta.1"})))
	b.want(400, b.as("ann", "PUT", root+"@acme%2fui", npmBody("@acme/other", "1.0.0", "x", M{})))
	b.want(400, b.as("ann", "PUT", root+"@acme%2fui", npmBody("@acme/ui", "one", "x", M{})))
	for _, at := range []string{root, "/api/v4/groups/10/-/packages/npm/", "/api/v4/packages/npm/"} {
		m := b.object(b.as("bob", "GET", at+"@acme%2fui", nil))
		tags, versions := m["dist-tags"].(map[string]any), m["versions"].(map[string]any)
		if tags["latest"] != "1.2.0" || tags["next"] != "2.0.0-beta.1" || len(versions) != 2 {
			t.Fatalf("%s: %v", at, m)
		}
		v := versions["1.2.0"].(map[string]any)
		if v["readme"] != nil || v["dependencies"] == nil {
			t.Errorf("%v", v)
		}
		dist := v["dist"].(map[string]any)
		if w := b.want(200, b.as("bob", "GET", here(dist["tarball"].(string)), nil)); w.Body.String() != "first" || dist["shasum"] != "4b2b8f0a4e0f2bcb21ab4f8b8b8b1fe5d2dd8ea0" && len(dist["shasum"].(string)) != 40 {
			t.Errorf("%q %v", w.Body, dist)
		}
		b.want(404, b.as("carl", "GET", at+"@acme%2fui", nil))
	}
	tags := root + "-/package/@acme%2fui/dist-tags"
	b.want(204, b.as("ann", "PUT", tags+"/stable", json.RawMessage(`"1.2.0"`)))
	b.want(204, b.as("ann", "DELETE", tags+"/next", nil))
	if m := b.object(b.as("bob", "GET", tags, nil)); len(m) != 2 || m["stable"] != "1.2.0" {
		t.Errorf("%v", m)
	}
	b.want(200, b.as("ann", "PUT", root+"@acme%2fui", M{"versions": M{"1.2.0": M{"deprecated": "too old"}}}))
	if m := b.object(b.as("bob", "GET", root+"@acme/ui", nil)); m["versions"].(map[string]any)["1.2.0"].(map[string]any)["deprecated"] != "too old" {
		t.Errorf("%v", m)
	}
}

func TestMaven(t *testing.T) {
	b := newBench(t)
	b.stores()
	root := "/api/v4/projects/21/packages/maven/com/acme/app/"
	b.want(200, b.as("ann", "PUT", root+"1.0/app-1.0.jar", "jar"))
	sum := b.want(200, b.as("bob", "GET", root+"1.0/app-1.0.jar.sha1", nil)).Body.String()
	b.want(200, b.as("ann", "PUT", root+"1.0/app-1.0.jar.sha1", sum))
	b.want(409, b.as("ann", "PUT", root+"1.0/app-1.0.jar.sha1", "0000"))
	b.want(200, b.as("ann", "PUT", root+"maven-metadata.xml", "<one/>"))
	b.want(200, b.as("ann", "PUT", root+"maven-metadata.xml", "<two/>"))
	for _, at := range []string{"/api/v4/groups/10/-/packages/maven/", "/api/v4/packages/maven/"} {
		if w := b.want(200, b.as("bob", "GET", at+"com/acme/app/maven-metadata.xml", nil)); w.Body.String() != "<two/>" {
			t.Errorf("%q", w.Body)
		}
		b.want(404, b.as("carl", "GET", at+"com/acme/app/1.0/app-1.0.jar", nil))
	}
	b.want(400, b.as("ann", "PUT", "/api/v4/projects/21/packages/maven/com/acme/..%2f/app.jar", "x"))
	if l := b.list(b.as("bob", "GET", "/api/v4/projects/21/packages", nil)); len(l) != 1 || l[0]["name"] != "com/acme/app" || l[0]["version"] != "1.0" {
		t.Errorf("the index isn't a version: %v", l)
	}
}

func TestMavenPath(t *testing.T) {
	for in, want := range map[string]string{
		"com/acme/app/1.0/app-1.0.jar":                                 "com/acme/app|1.0|app-1.0.jar|",
		"com/acme/app/1.0/app-1.0.pom.sha256":                          "com/acme/app|1.0|app-1.0.pom|.sha256",
		"com/acme/app/maven-metadata.xml":                              "com/acme/app||maven-metadata.xml|",
		"com/acme/app/1.0-SNAPSHOT/maven-metadata.xml.md5":             "com/acme/app|1.0-SNAPSHOT|maven-metadata.xml|.md5",
		"com/acme/app/1.0-SNAPSHOT/app-1.0-20260102.030405-1.jar":      "com/acme/app|1.0-SNAPSHOT|app-1.0-20260102.030405-1.jar|",
		"com/acme/app/1.0-SNAPSHOT/app-1.0-20260102.030405-1.jar.sha1": "com/acme/app|1.0-SNAPSHOT|app-1.0-20260102.030405-1.jar|.sha1",
	} {
		name, version, file, sum, ok := mavenPath(in)
		if got := strings.Join([]string{name, version, file, sum}, "|"); !ok || got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	for _, bad := range []string{"", "app.jar", "1.0/app.jar", "com/../app/1.0/x.jar", "com//app/1.0/x.jar"} {
		if _, _, _, _, ok := mavenPath(bad); ok {
			t.Errorf("%q", bad)
		}
	}
}

func form(field, name string, content []byte, values ...string) (io.Reader, string) {
	out := &bytes.Buffer{}
	w := multipart.NewWriter(out)
	for i := 0; i+1 < len(values); i += 2 {
		_ = w.WriteField(values[i], values[i+1])
	}
	f, _ := w.CreateFormFile(field, name)
	_, _ = f.Write(content)
	_ = w.Close()
	return out, w.FormDataContentType()
}

func TestPyPI(t *testing.T) {
	b := newBench(t)
	b.stores()
	publish := func(user string, values ...string) *httptest.ResponseRecorder {
		body, kind := form("content", "my_lib-1.0-py3-none-any.whl", []byte("wheel"), append([]string{"name", "My.Lib", "version", "1.0", "requires_python", ">=3.9"}, values...)...)
		h := basic(user, b.tokens[user])
		h.Set("Content-Type", kind)
		return b.send("POST", "/api/v4/projects/21/packages/pypi", body, h)
	}
	b.want(403, publish("bob"))
	b.want(400, publish("ann", "sha256_digest", "0000"))
	b.want(201, publish("ann"))
	b.want(400, publish("ann")) // the same file
	link := regexp.MustCompile(`<a href="([^"#]*)#sha256=[0-9a-f]{64}" data-requires-python="&gt;=3.9">my_lib-1.0-py3-none-any.whl</a>`)
	for _, at := range []string{"/api/v4/projects/21/packages/pypi/simple/", "/api/v4/groups/10/-/packages/pypi/simple/"} {
		w := b.want(200, b.send("GET", at+"my-lib/", nil, basic("bob", b.tokens["bob"])))
		m := link.FindStringSubmatch(w.Body.String())
		if m == nil {
			t.Fatal(w.Body)
		}
		if w := b.want(200, b.as("bob", "GET", here(m[1]), nil)); w.Body.String() != "wheel" {
			t.Errorf("%q", w.Body)
		}
		if w := b.want(200, b.as("bob", "GET", at, nil)); !strings.Contains(w.Body.String(), `<a href="my-lib/">my-lib</a>`) {
			t.Error(w.Body)
		}
	}
	b.want(401, b.as("", "GET", "/api/v4/projects/21/packages/pypi/simple/my-lib", nil))
}

func TestNormalNuget(t *testing.T) {
	for in, want := range map[string]string{"1.0": "1.0.0", "1.0.0.0": "1.0.0", "1.2.3.4": "1.2.3.4", "01.02.3": "1.2.3", "1.0.0-Beta.1+build": "1.0.0-beta.1"} {
		if got := normalNuget(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestNuGet(t *testing.T) {
	b := newBench(t)
	b.stores()
	pack := func(version string) []byte {
		out := &bytes.Buffer{}
		z := zip.NewWriter(out)
		f, _ := z.Create("Acme.Tools.nuspec")
		_, _ = fmt.Fprintf(f, `<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd"><metadata><id>Acme.Tools</id><version>%s</version><authors>Ann</authors><description>Tools</description><projectUrl>javascript:alert(1)</projectUrl></metadata></package>`, version)
		_ = z.Close()
		return out.Bytes()
	}
	push := func(user string, content []byte) *httptest.ResponseRecorder {
		body, kind := form("package", "package.nupkg", content)
		return b.send("PUT", "/api/v4/projects/21/packages/nuget/", body, http.Header{"Content-Type": {kind}, "X-Nuget-Apikey": {b.tokens[user]}})
	}
	b.want(201, push("ann", pack("1.0")))
	b.want(201, push("ann", pack("1.10.0")))
	b.want(201, push("ann", pack("1.9.0")))
	b.want(201, push("ann", pack("2.0.0-beta")))
	b.want(403, push("bob", pack("3.0.0")))
	b.want(400, push("ann", []byte("not an archive")))
	for _, at := range []string{"/api/v4/projects/21/packages/nuget", "/api/v4/groups/10/-/packages/nuget"} {
		if m := b.object(b.as("bob", "GET", at+"/index.json", nil)); m["version"] != "3.0.0" {
			t.Errorf("%v", m)
		}
		if m := b.object(b.as("bob", "GET", at+"/download/acme.tools/index.json", nil)); fmt.Sprint(m["versions"]) != "[1.0.0 1.10.0 1.9.0 2.0.0-beta]" {
			t.Errorf("%v", m)
		}
		m := b.object(b.as("bob", "GET", at+"/metadata/acme.tools/index.json", nil))
		page := m["items"].([]any)[0].(map[string]any)
		if page["lower"] != "1.0.0" || page["upper"] != "2.0.0-beta" || strings.Contains(fmt.Sprint(m), "javascript") {
			t.Errorf("%v", m)
		}
		q := b.object(b.as("bob", "GET", at+"/query?q=tools", nil))
		if d := q["data"].([]any)[0].(map[string]any); d["version"] != "1.10.0" || len(d["versions"].([]any)) != 3 {
			t.Errorf("%v", d)
		}
		if w := b.want(200, b.as("bob", "GET", at+"/download/acme.tools/1.0.0/acme.tools.1.0.0.nupkg", nil)); !bytes.Equal(w.Body.Bytes(), pack("1.0")) {
			t.Error("another file")
		}
		if w := b.want(200, b.as("bob", "GET", at+"/download/acme.tools/1.0.0/acme.tools.nuspec", nil)); !strings.Contains(w.Body.String(), "<id>Acme.Tools</id>") {
			t.Error(w.Body)
		}
	}
	b.want(403, b.as("bob", "DELETE", "/api/v4/projects/21/packages/nuget/Acme.Tools/1.0.0", nil))
	b.want(204, b.as("ann", "DELETE", "/api/v4/projects/21/packages/nuget/Acme.Tools/1.0.0", nil))
}

func TestTerraform(t *testing.T) {
	b := newBench(t)
	b.stores()
	file := "/api/v4/projects/21/packages/terraform/modules/net/aws/1.%d.0/file"
	b.want(201, b.as("ann", "PUT", fmt.Sprintf(file, 9), "nine"))
	b.want(201, b.as("ann", "PUT", fmt.Sprintf(file, 10), "ten"))
	b.want(403, b.as("ann", "PUT", fmt.Sprintf(file, 9), "again"))
	at := b.object(b.as("", "GET", "/.well-known/terraform.json", nil))["modules.v1"].(string)
	bearer := func(path string) *httptest.ResponseRecorder {
		return b.send("GET", path, nil, http.Header{"Authorization": {"Bearer " + b.tokens["bob"]}})
	}
	m := b.object(bearer(here(at) + "acme/net/aws/versions"))
	if n := len(m["modules"].([]any)[0].(map[string]any)["versions"].([]any)); n != 2 {
		t.Errorf("%v", m)
	}
	if w := b.want(302, bearer(here(at)+"acme/net/aws/download")); !strings.HasSuffix(w.Header().Get("Location"), "/aws/1.10.0/download") {
		t.Error(w.Header())
	}
	get := b.want(204, bearer(here(at)+"acme/net/aws/1.9.0/download")).Header().Get("X-Terraform-Get")
	if w := b.want(200, b.send("GET", here(get), nil, nil)); w.Body.String() != "nine" { // without credentials
		t.Errorf("%q", w.Body)
	}
	b.want(401, b.send("GET", strings.Split(here(get), "?")[0]+"?token=x", nil, nil))
	// The token of docker isn't one of a module.
	docker, err := b.api.sign(registryService, "1", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.want(401, b.send("GET", strings.Split(here(get), "?")[0]+"?token="+docker, nil, nil))
	b.want(404, b.as("carl", "GET", here(at)+"acme/net/aws/versions", nil))
}
