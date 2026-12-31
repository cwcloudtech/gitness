package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/files/s3test"
	"gitness-api/internal/httpx"
	"gitness-api/internal/infra"
	"gitness-api/internal/scionserver"
)

// withTables is an API with empty copies of some tables of GITNESS_TEST_DATABASE_URL, a PostgreSQL where
// the migrations have run. Without it, the test is skipped.
func withTables(t *testing.T, tables ...string) *API {
	t.Helper()
	url := os.Getenv("GITNESS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GITNESS_TEST_DATABASE_URL isn't set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "gitness_test_api_" + httpx.NewID()
	exec := func(sql string) {
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA ` + schema)
	t.Cleanup(func() {
		exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close(ctx)
	})
	for _, table := range tables {
		exec(`CREATE TABLE ` + schema + `.` + table + ` (LIKE public.` + table + ` INCLUDING ALL)`)
	}
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := db.Open(ctx, url+sep+"search_path="+schema+",public", 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app := &core.App{Cfg: config.Config{Features: config.Features{S3AllowPrivate: true}}, Pool: pool, Box: crypt.New(strings.Repeat("0123456789abcdef", 4)), Notify: func(string) {}}
	return New(app, nil, &scionserver.Store{App: app})
}

func TestSameBucket(t *testing.T) {
	old := &scionserver.Bucket{Endpoint: "https://s3.example.com", Bucket: "shop", Folder: "scion"}
	for in, want := range map[string]bool{
		`{"type":"s3","endpoint":"https://s3.example.com/","bucket":"shop","folder":"/scion","access_key":"NEW","secret_key":"x"}`: true,
		`{"type":"s3","endpoint":"https://s3.example.com","bucket":"shop","access_key":"NEW"}`:                                     false,
		`{"type":"s3","bucket":"shop","folder":"scion"}`:                                                                           false,
		`{"type":"s3","create_bucket":true,"endpoint":"https://s3.example.com","bucket":"shop","folder":"scion"}`:                  false,
		`{"type":"disk"}`: false,
	} {
		var p httpx.Params
		if err := json.Unmarshal([]byte(in), &p); err != nil || sameBucket(p, old) != want {
			t.Errorf("%s: want %v (%v)", in, want, err)
		}
	}
	if sameBucket(httpx.Params{"type": "s3"}, nil) {
		t.Error("the disk isn't a bucket")
	}
}

func TestInfrastructureProvider(t *testing.T) {
	s := withTables(t, "gitness_infrastructure_providers", "gitness_mail_providers", "gitness_scion_buckets", "gitness_scion_storages")
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(before)
	delays := keyDelays
	keyDelays = []time.Duration{time.Millisecond}
	defer func() { keyDelays = delays }()

	ctx := context.Background()
	cwcloud := infra.Find("cwcloud")
	s3 := s3test.New(t)
	endpoint, access, secret, refusal, admin, accepted, missing := s3.URL, "AK", "bucket-secret", "", "true", "infra-key", false
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch k := r.Header.Get("X-Auth-Token"); {
		case k != accepted:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v1/user":
			_, _ = io.WriteString(w, `{"email":"ops@example.com","is_admin":`+admin+`}`)
		case r.URL.Path == "/v1/user/resources":
			_, _ = io.WriteString(w, `{"buckets":[{"id":1,"provider":"scaleway","region":"fr-par","name":"shop","hash":"h4sh","endpoint":"`+endpoint+`","access_key":"`+access+`"}]}`)
		case missing:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case refusal != "":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"`+refusal+`"}`)
		default:
			if r.Method == http.MethodPatch {
				access, secret = "AK2", "renewed-secret"
			}
			_, _ = io.WriteString(w, `{"id":1,"name":"shop","hash":"h4sh","status":"active","endpoint":"`+endpoint+`","access_key":"`+access+`","secret_key":"`+secret+`"}`)
		}
	}))
	defer cloud.Close()
	refused := func(err error, want string) {
		t.Helper()
		e, ok := err.(*httpx.Error)
		if !ok || e.Status != 400 {
			t.Fatalf("%v, want a 400 with %q", err, want)
		}
		if raw, _ := json.Marshal(e.Body); !strings.Contains(string(raw), want) {
			t.Errorf("%s, want %q", raw, want)
		}
	}
	view := func() M {
		t.Helper()
		all, err := s.infrastructureView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v := all["providers"].([]M)[0]
		if v["active"] != v["configured"] || (all["active"] == "cwcloud") != (v["configured"] == true) {
			t.Errorf("which one is used: %v", all)
		}
		if raw, _ := json.Marshal(all); strings.Contains(string(raw), "-key") {
			t.Errorf("the key is shown: %s", raw)
		}
		return v
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	group := int64(5)
	create := func() error {
		c := &C{R: httptest.NewRequestWithContext(core.WithTrail(ctx, &core.Trail{}), http.MethodPut, "/", nil), P: httpx.Params{"type": "s3", "create_bucket": true, "cloud": "scaleway", "region": "fr-par"}}
		_, err := s.setScionStorage(c, &core.User{ID: 1}, &group, nil, "Shop", nil, false, false)
		return err
	}
	stored := func() int {
		t.Helper()
		n, err := core.One[int](ctx, s.Pool, `SELECT (SELECT count(*) FROM gitness_scion_buckets) + (SELECT count(*) FROM gitness_scion_storages)`)
		must(err)
		return n
	}

	// Nothing is set.
	refused(create(), "infrastructure provider")
	refused(s.setInfrastructure(ctx, cwcloud, httpx.Params{"reuse_mail": true}), "e-mail providers")
	refused(s.setInfrastructure(ctx, cwcloud, httpx.Params{"url": cloud.URL, "api_key": "wrong"}), "(401)")
	if v := view(); v["configured"] != false {
		t.Errorf("a wrong key was kept: %v", v)
	}

	// Its own key, which never goes to another address.
	must(s.setInfrastructure(ctx, cwcloud, httpx.Params{"url": cloud.URL, "api_key": "infra-key"}))
	if v := view(); v["configured"] != true || v["key_set"] != true || v["mail_configured"] != false {
		t.Errorf("%v", v)
	}
	must(s.setInfrastructure(ctx, cwcloud, httpx.Params{"url": cloud.URL}))
	refused(s.setInfrastructure(ctx, cwcloud, httpx.Params{"url": "https://other.example.com"}), "type the key again")

	// A failure keeps nothing.
	refusal = "region does not exist"
	refused(create(), "region does not exist")
	refusal, admin = "", "false"
	var forbidden *httpx.Error
	if err := create(); !errors.As(err, &forbidden) || forbidden.Status != 403 || forbidden.Body.(M)["code"] != "infrastructure_forbidden" {
		t.Errorf("without the rights: %v", err)
	}
	refused(s.setInfrastructure(ctx, cwcloud, httpx.Params{"url": cloud.URL, "api_key": "infra-key"}), "administrator of CWCloud")
	admin, missing = "true", true
	var unsupported *httpx.Error
	if err := create(); !errors.As(err, &unsupported) || unsupported.Status != 405 || unsupported.Body.(M)["code"] != "infrastructure_unsupported" {
		t.Errorf("a cloud which has no buckets: %v", err)
	}
	missing = false
	admin, endpoint = "true", "http://127.0.0.1:1"
	refused(create(), "shop-h4sh, but Gitness can't use it")
	if n := stored(); n != 0 {
		t.Errorf("%d rows after the failures", n)
	}
	endpoint, access = s3.URL, ""
	var without *httpx.Error
	if err := create(); !errors.As(err, &without) || without.Status != 422 || without.Body.(M)["code"] != "bucket_without_key" || without.Body.(M)["bucket"] != "shop-h4sh" || without.Body.(M)["endpoint"] != s3.URL {
		t.Errorf("without a key: %v", err)
	}
	if n := stored(); n != 0 {
		t.Errorf("%d rows without a key", n)
	}
	access = "AK"
	must(create())
	id, err := core.One[int64](ctx, s.Pool, `SELECT bucket_id FROM gitness_scion_storages WHERE group_id = $1`, group)
	must(err)
	b, err := s.Changesets.BucketByID(ctx, id)
	must(err)
	if b.Bucket != "shop-h4sh" || b.Endpoint != s3.URL || b.AccessKey != "AK" || strings.Contains(b.SecretKey, "bucket-secret") {
		t.Errorf("%+v", b)
	}
	if secret, err := s.Box.DecryptToken(b.SecretKey); err != nil || secret != "bucket-secret" {
		t.Errorf("the secret can't be read again: %v", err)
	}

	// A new key goes wherever the former was used, and only there.
	var others [2]int64
	for i, key := range []string{"AK", "ANOTHER"} {
		must(s.Pool.QueryRow(ctx, `INSERT INTO gitness_scion_buckets (endpoint, region, bucket, folder, access_key, secret_key) VALUES ($1, 'fr-par', 'shop-h4sh', $2, $2, 'x') RETURNING id`, s3.URL, key).Scan(&others[i]))
	}
	renew := func(own bool) error {
		c := &C{R: httptest.NewRequestWithContext(core.WithTrail(ctx, &core.Trail{}), http.MethodPost, "/", nil)}
		return s.renewKey(c, &scionserver.Storage{FullPath: "acme", BucketID: &id, Bucket: b}, own)
	}
	refused(renew(false), "renew its key there")
	refusal = "it has no keys of its own"
	refused(renew(true), refusal)
	refusal = ""
	if now, err := s.Changesets.BucketByID(ctx, id); err != nil || now.AccessKey != "AK" {
		t.Errorf("a refusal changed the key: %+v, %v", now, err)
	}
	must(renew(true))
	for at, want := range map[int64]string{id: "AK2", others[0]: "AK2", others[1]: "ANOTHER"} {
		now, err := s.Changesets.BucketByID(ctx, at)
		must(err)
		if now.AccessKey != want {
			t.Errorf("%d has the key %s, want %s", at, now.AccessKey, want)
		}
		if secret, _ := s.Box.DecryptToken(now.SecretKey); want == "AK2" && (secret != "renewed-secret" || !now.UpdatedAt.After(b.UpdatedAt)) {
			t.Errorf("the new secret isn't there: %+v", now)
		}
	}

	// The key of the e-mails, as it is now.
	accepted = "mail-key"
	value, iv := s.Box.SealGCM("mail-key")
	_, err = s.Pool.Exec(ctx, `INSERT INTO gitness_mail_providers (provider, settings, secrets, secrets_iv) VALUES ('cwcloud', $1, $2, $3)`, M{"url": cloud.URL}, value, iv)
	must(err)
	must(s.setInfrastructure(ctx, cwcloud, httpx.Params{"reuse_mail": true}))
	if v := view(); v["reuse_mail"] != true || v["key_set"] != false || v["configured"] != true || v["mail_url"] != cloud.URL {
		t.Errorf("%v", v)
	}
	must(create()) // the server only knows this key now
	if x, err := s.infrastructure(ctx); err != nil || x == nil || x.ID != "cwcloud" {
		t.Errorf("%v, %v", x, err)
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM gitness_mail_providers`)
	must(err)
	if v := view(); v["configured"] != false {
		t.Errorf("without the e-mail provider: %v", v)
	}
	refused(create(), "infrastructure provider")
	for _, secret := range []string{"infra-key", "mail-key", "bucket-secret", "renewed-secret"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("%s is in the logs", secret)
		}
	}
}

// single is a driver for a provider which is a cloud itself, as the next ones may be.
type single struct{ endpoint, key string }

func (d single) Check(context.Context) error                          { return nil }
func (d single) Clouds(context.Context, infra.Kind) ([]string, error) { return nil, nil }
func (d single) Regions(context.Context, infra.Kind, string) ([]string, error) {
	return []string{"here"}, nil
}
func (d single) Existing(context.Context, infra.Kind) ([]infra.Existing, error) { return nil, nil }
func (d single) CreateRegistry(context.Context, infra.Order) (*infra.Registry, error) {
	return nil, infra.Unsupported("no registry here")
}
func (d single) RefreshRegistryCredentials(context.Context, string, string) (infra.Credentials, error) {
	return infra.Credentials{}, infra.Unsupported("no registry here")
}
func (d single) CreateBucket(_ context.Context, o infra.Order) (*infra.Bucket, error) {
	return &infra.Bucket{Endpoint: d.endpoint, Region: o.Region, Name: o.Name, Credentials: infra.Credentials{AccessKey: "ONE", SecretKey: d.key}}, nil
}
func (d single) RefreshCredentials(context.Context, string, string) (infra.Credentials, error) {
	return infra.Credentials{AccessKey: "TWO", SecretKey: d.key}, nil
}

func TestAnotherInfrastructureProvider(t *testing.T) {
	s := withTables(t, "gitness_infrastructure_providers", "gitness_mail_providers", "gitness_scion_buckets", "gitness_scion_storages")
	ctx, s3 := context.Background(), s3test.New(t)
	before := infra.Providers
	defer func() { infra.Providers = before }()
	infra.Providers = append(slices.Clone(before), infra.Provider{ID: "single", Name: "Single", URL: s3.URL, New: func(x infra.Settings) infra.Driver { return single{x.URL, x.Secret} }})
	if err := s.setInfrastructure(ctx, infra.Find("single"), httpx.Params{"api_key": "its-key"}); err != nil {
		t.Fatal(err)
	}
	if err := s.setInfrastructure(ctx, infra.Find("single"), httpx.Params{"reuse_mail": true}); err == nil {
		t.Error("it has no e-mail provider to follow")
	}
	// CWCloud comes first, but follows an e-mail provider which isn't there.
	if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_infrastructure_providers (provider, reuse_mail) VALUES ('cwcloud', true)`); err != nil {
		t.Fatal(err)
	}
	if v, err := s.infrastructureView(ctx); err != nil || v["active"] != "single" {
		t.Errorf("%v, %v", v, err)
	}
	group := int64(5)
	c := &C{R: httptest.NewRequestWithContext(core.WithTrail(ctx, &core.Trail{}), http.MethodPut, "/", nil), P: httpx.Params{"type": "s3", "create_bucket": true, "region": "here"}}
	if _, err := s.setScionStorage(c, &core.User{ID: 1}, &group, nil, "shop", nil, false, false); err != nil {
		t.Fatal(err)
	}
	b, err := core.Row[scionserver.Bucket](ctx, s.Pool, `SELECT * FROM gitness_scion_buckets`)
	if err != nil || b.Bucket != "shop" || b.AccessKey != "ONE" {
		t.Fatalf("%+v, %v", b, err)
	}
	if err := s.renewKey(c, &scionserver.Storage{FullPath: "acme", BucketID: &b.ID, Bucket: b}, true); err != nil {
		t.Fatal(err)
	}
	if now, err := s.Changesets.BucketByID(ctx, b.ID); err != nil || now.AccessKey != "TWO" {
		t.Errorf("%+v, %v", now, err)
	}
}

// clouds has registries at one, and buckets at one and two.
type clouds struct{ single }

func (clouds) Clouds(_ context.Context, k infra.Kind) ([]string, error) {
	if k == infra.Registries {
		return []string{"one"}, nil
	}
	return []string{"one", "two"}, nil
}
func (clouds) Regions(_ context.Context, k infra.Kind, cloud string) ([]string, error) {
	if k == infra.Registries && cloud != "one" {
		return nil, infra.Error("no registry there")
	}
	return []string{cloud + "-" + string(k)}, nil
}

// A cloud which only has buckets is offered for the images too.
func TestCloudsOfTheRegistries(t *testing.T) {
	x := &infrastructure{&infra.Provider{Clouds: true}, clouds{}}
	ctx := context.Background()
	if l, err := x.clouds(ctx, infra.Registries); err != nil || strings.Join(l, " ") != "one two" {
		t.Errorf("%v %v", l, err)
	}
	for cloud, want := range map[string]string{"one": "one-registry", "two": "two-bucket"} {
		if l, err := x.regions(ctx, infra.Registries, cloud); err != nil || strings.Join(l, " ") != want {
			t.Errorf("%s: %v %v", cloud, l, err)
		}
	}
}
