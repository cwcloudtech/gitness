package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/infra"
	"gitness-api/internal/mail"
	"gitness-api/internal/scionserver"
)

// The infrastructure providers, which create the buckets and the container registries. Their drivers are in the package infra.

var errNoInfrastructure = httpx.Invalid("This instance has no infrastructure provider: an administrator has to set one")

// infraProvider is one which is set, with its own settings or the ones of the e-mail provider of the same name.
type infraProvider struct {
	Provider  string
	ReuseMail bool
	Settings  infra.Settings
	Secrets   *string
	SecretsIV *string `db:"secrets_iv"`
}

// infraProviders are the ones which are set, by name.
func (s *API) infraProviders(ctx context.Context) (map[string]*infraProvider, error) {
	list, err := core.Rows[infraProvider](ctx, s.Pool, `SELECT provider, reuse_mail, settings, secrets, secrets_iv FROM gitness_infrastructure_providers`)
	out := map[string]*infraProvider{}
	for i := range list {
		out[list[i].Provider] = &list[i]
	}
	return out, err
}

// driver is nil when the e-mail provider which x follows was removed.
func (s *API) driver(p *infra.Provider, x *infraProvider, mails map[string]mail.Settings) (infra.Driver, error) {
	if x.ReuseMail {
		m, ok := mails[p.ID]
		if !ok || !p.Mail {
			return nil, nil
		}
		return p.Driver(infra.Settings{URL: m.URL, Secret: m.Secret}), nil
	}
	key, err := s.Box.OpenGCM(core.Deref(x.Secrets), core.Deref(x.SecretsIV))
	if err != nil {
		return nil, fmt.Errorf("the key of the infrastructure provider %s can't be read: %w", p.ID, err)
	}
	set := x.Settings
	set.Secret = key
	return p.Driver(set), nil
}

// infrastructure is the provider which creates the buckets, as it's connected.
type infrastructure struct {
	*infra.Provider
	infra.Driver
}

// check is the one of the order: both have a Check.
func (x *infrastructure) check(o infra.Order) error { return x.Provider.Check(o) }

// infrastructure is the first one which is set and connected, nil without any.
func (s *API) infrastructure(ctx context.Context) (*infrastructure, error) {
	set, err := s.infraProviders(ctx)
	if err != nil || len(set) == 0 {
		return nil, err
	}
	mails, err := s.mailProviders(ctx)
	if err != nil {
		return nil, err
	}
	for i := range infra.Providers {
		p := &infra.Providers[i]
		if x := set[p.ID]; x != nil {
			if d, err := s.driver(p, x, mails); err != nil || d != nil {
				return &infrastructure{p, d}, err
			}
		}
	}
	return nil, nil
}

// mustInfrastructure refuses to go on without any.
func (s *API) mustInfrastructure(ctx context.Context) (*infrastructure, error) {
	x, err := s.infrastructure(ctx)
	if err == nil && x == nil {
		err = errNoInfrastructure
	}
	return x, err
}

// clouds are the ones where a bucket or a registry can be: gitness makes a registry of a bucket where there are none.
func (x *infrastructure) clouds(ctx context.Context, k infra.Kind) ([]string, error) {
	l, err := x.Driver.Clouds(ctx, k)
	if err != nil || k != infra.Registries {
		return l, err
	}
	more, err := x.Driver.Clouds(ctx, infra.Buckets)
	for _, name := range more {
		if !slices.Contains(l, name) {
			l = append(l, name)
		}
	}
	return l, err
}

// regions are the ones of a cloud: the ones of its registries first, else the ones of its buckets.
func (x *infrastructure) regions(ctx context.Context, k infra.Kind, cloud string) ([]string, error) {
	if k == infra.Registries && x.Provider.Clouds {
		l, err := x.Driver.Clouds(ctx, k)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(l, cloud) {
			k = infra.Buckets
		}
	}
	l, err := x.Driver.Regions(ctx, k, cloud)
	if err == nil && len(l) == 0 && k == infra.Registries {
		return x.Driver.Regions(ctx, infra.Buckets, cloud)
	}
	return l, err
}

// said gives the reason of the provider to the client. The one who asks can't change the key of the instance: the code lets
// the interface tell it in their language.
func said(err error) error {
	if errors.As(err, new(infra.Forbidden)) {
		return &httpx.Error{Status: http.StatusForbidden, Body: M{"message": "You don't have the right to manage the infrastructure (403): an administrator of the instance can check its API key", "code": "infrastructure_forbidden"}}
	}
	var not infra.Unsupported
	if errors.As(err, &not) {
		return &httpx.Error{Status: http.StatusMethodNotAllowed, Body: M{"message": not.Error(), "code": "infrastructure_unsupported"}}
	}
	var why infra.Error
	if errors.As(err, &why) {
		return httpx.Invalid(why.Error())
	}
	return err
}

// newBucket tells whether the bucket comes from the infrastructure provider: a new one, or one which it already has.
func newBucket(in httpx.Params) bool {
	return in.Str("type") == onS3 && (in.Bool("create_bucket", false) || existingID(in) != "")
}

func existingID(in httpx.Params) string { return strings.TrimSpace(in.Str("existing")) }

// mayImport is for the administrators of the instance: the key of the provider reaches everything of its account, which
// may have nothing to do with Gitness. An owner of a group must neither see it, nor renew its keys.
func mayImport(u *core.User) error {
	if u == nil || !u.Admin {
		return httpx.Forbidden("Only an administrator of the instance can import what already exists at the infrastructure provider")
	}
	return nil
}

// storeAt is the same for a bucket or a registry, however its address is written.
func storeAt(endpoint, name string) string {
	if _, host, ok := strings.Cut(endpoint, "://"); ok {
		endpoint = host
	}
	return strings.ToLower(strings.Trim(endpoint, "/") + " " + name)
}

// importable are the buckets or the registries which the provider has, and which nothing in Gitness uses.
func (s *API) importable(ctx context.Context, by *infrastructure, k infra.Kind) ([]infra.Existing, error) {
	all, err := by.Existing(ctx, k)
	if err != nil {
		return nil, said(err)
	}
	type row struct{ Endpoint, Name string }
	sql := `SELECT endpoint, name FROM gitness_artifact_stores WHERE kind = 'registry' AND NOT on_bucket`
	if k == infra.Buckets { // a scion repository may still be in a bucket which its settings don't have anymore
		sql = `SELECT endpoint, name FROM gitness_artifact_stores WHERE kind <> 'registry' OR on_bucket UNION SELECT endpoint, bucket FROM gitness_scion_buckets b
			WHERE EXISTS (SELECT 1 FROM gitness_scion_storages WHERE bucket_id = b.id) OR EXISTS (SELECT 1 FROM gitness_scion_stores WHERE bucket_id = b.id)`
	}
	rows, err := core.Rows[row](ctx, s.Pool, sql)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, r := range rows {
		used[storeAt(r.Endpoint, r.Name)] = true
	}
	if k == infra.Buckets { // the ones of the instance itself
		for _, place := range []string{s.Cfg.S3.Artifacts, s.Cfg.S3.Uploads, s.Cfg.S3.LFS, s.Cfg.S3.Backups} {
			name, _, _ := strings.Cut(place, "/")
			used[storeAt(s.Cfg.S3.Endpoint, name)] = true
		}
	}
	return slices.DeleteFunc(all, func(x infra.Existing) bool { return used[storeAt(x.Endpoint, x.Name)] }), nil
}

// existing is the one to import.
func (s *API) existing(ctx context.Context, by *infrastructure, k infra.Kind, id string) (*infra.Existing, error) {
	l, err := s.importable(ctx, by, k)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(l, func(x infra.Existing) bool { return x.ID == id }); i >= 0 {
		return &l[i], nil
	}
	return nil, httpx.Invalid("existing: " + by.Name + " doesn't have this " + string(k) + ", or it's already used")
}

// bucketFrom has a bucket created by the provider, or imports one of its own.
func (s *API) bucketFrom(ctx context.Context, u *core.User, by *infrastructure, in httpx.Params, path string) (*scionserver.Bucket, error) {
	id := existingID(in)
	if id == "" {
		return s.createBucket(ctx, by, orderOf(in, path))
	}
	if err := mayImport(u); err != nil {
		return nil, err
	}
	x, err := s.existing(ctx, by, infra.Buckets, id)
	if err != nil {
		return nil, err
	}
	if x.AccessKey == "" {
		return nil, withoutKey(by, x.Endpoint, x.Region, x.Name)
	}
	b := &scionserver.Bucket{Endpoint: x.Endpoint, Region: x.Region, Bucket: x.Name, PathStyle: "auto", AccessKey: x.AccessKey, SecretKey: s.Box.EncryptToken(x.SecretKey)}
	return b, asHTTP(s.Changesets.CheckBucket(ctx, b))
}

// withoutKey has the client ask for a key, then give everything as for any bucket.
func withoutKey(by *infrastructure, endpoint, region, name string) error {
	return &httpx.Error{Status: http.StatusUnprocessableEntity, Body: M{"message": by.Name + " gave no key for the bucket " + name + ": give its access key and its secret key",
		"code": "bucket_without_key", "provider": by.Name, "endpoint": endpoint, "region": region, "bucket": name}}
}

// orderOf asks for a bucket with the name of the project or of the group. The provider may add some characters to it,
// and gives the real name back.
func orderOf(in httpx.Params, path string) infra.Order {
	return infra.Order{Cloud: strings.TrimSpace(in.Str("cloud")), Region: strings.TrimSpace(in.Str("region")), Name: infra.NameFor(path)}
}

// untilTheEnd goes on when the client leaves, or when a proxy in front stops waiting: a bucket which
// is being created must be written somewhere.
func untilTheEnd(c *C) { c.R = c.R.WithContext(context.WithoutCancel(c.R.Context())) }

// A new key may take a while to work at the provider.
var keyDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second}

// createBucket has a bucket created, and tries it.
func (s *API) createBucket(ctx context.Context, by *infrastructure, o infra.Order) (*scionserver.Bucket, error) {
	if err := by.check(o); err != nil {
		return nil, said(err)
	}
	x, err := by.CreateBucket(ctx, o)
	if err != nil {
		slog.Warn("a bucket wasn't created", "provider", by.ID, "cloud", o.Cloud, "region", o.Region, "bucket", o.Name, "error", err)
		return nil, said(err)
	}
	slog.Info("a bucket was created", "provider", by.ID, "cloud", o.Cloud, "region", o.Region, "bucket", x.Name)
	if x.AccessKey == "" {
		return nil, withoutKey(by, x.Endpoint, x.Region, x.Name)
	}
	b := &scionserver.Bucket{Endpoint: x.Endpoint, Region: x.Region, Bucket: x.Name, PathStyle: "auto", AccessKey: x.AccessKey, SecretKey: s.Box.EncryptToken(x.SecretKey)}
	if err := s.checkNewKey(ctx, b, by.Name+" created the bucket "+x.Name+", but Gitness can't use it: "); err != nil {
		return nil, err
	}
	return b, nil
}

// checkNewKey tries a bucket until its new key works. but begins the error when it never does.
func (s *API) checkNewKey(ctx context.Context, b *scionserver.Bucket, but string) error {
	return patiently(but, func() error { return s.Changesets.CheckBucket(ctx, b) })
}

func patiently(but string, check func() error) error {
	for i := 0; ; i++ {
		err := check()
		var refused core.InputError
		if err == nil || !errors.As(err, &refused) {
			return err
		}
		if i == len(keyDelays) {
			return httpx.Invalid(but + refused.Error())
		}
		time.Sleep(keyDelays[i])
	}
}

// renewKey has the key of a bucket replaced by the provider. The new one is written before it's tried: the former is gone.
func (s *API) renewKey(c *C, x *scionserver.Storage, own bool) error {
	if x == nil || x.Bucket == nil {
		return httpx.Invalid("There is no bucket here: the repositories are on the disk")
	}
	if !own {
		return httpx.Invalid("The bucket is the one of " + x.FullPath + ": renew its key there")
	}
	by, err := s.mustInfrastructure(c.R.Context())
	if err != nil {
		return err
	}
	core.TrailOf(c.R.Context()).Target += " → " + x.Bucket.Bucket
	untilTheEnd(c)
	ctx := c.R.Context()
	err = s.Changesets.RenewKey(ctx, x.Bucket.ID, func(b *scionserver.Bucket) (string, string, error) {
		k, err := by.RefreshCredentials(ctx, b.Endpoint, b.Bucket)
		return k.AccessKey, k.SecretKey, err
	})
	var gone core.InputError
	if errors.As(err, &gone) {
		return httpx.Conflict(gone.Error())
	}
	if err != nil {
		slog.Warn("the key of a bucket wasn't renewed", "provider", by.ID, "bucket", x.Bucket.Bucket, "error", err)
		return said(err)
	}
	slog.Info("the key of a bucket was renewed", "provider", by.ID, "bucket", x.Bucket.Bucket)
	b, err := s.Changesets.BucketByID(ctx, x.Bucket.ID)
	if err != nil {
		return err
	}
	return s.checkNewKey(ctx, b, "The new key is saved, but Gitness can't use it yet: ")
}

// infrastructureView never has a key.
func (s *API) infrastructureView(ctx context.Context) (M, error) {
	set, err := s.infraProviders(ctx)
	if err != nil {
		return nil, err
	}
	mails, err := s.mailProviders(ctx)
	if err != nil {
		return nil, err
	}
	used, list := "", []M{}
	for _, p := range infra.Providers {
		x := set[p.ID]
		m, hasMail := mails[p.ID]
		hasMail = hasMail && p.Mail
		v := M{"id": p.ID, "name": p.Name, "configured": x != nil && (!x.ReuseMail || hasMail), "active": false, "reuse_mail": x != nil && x.ReuseMail,
			"mail_configured": hasMail, "mail_url": nil, "url": "", "default_url": p.URL, "key_set": x != nil && x.Secrets != nil}
		if hasMail {
			v["mail_url"] = first(m.URL, p.URL)
		}
		if x != nil {
			v["url"] = x.Settings.URL
		}
		if used == "" && v["configured"] == true {
			used, v["active"] = p.ID, true
		}
		list = append(list, v)
	}
	return M{"active": used, "providers": list}, nil
}

// setInfrastructure tries the settings of a provider, then writes them.
func (s *API) setInfrastructure(ctx context.Context, p *infra.Provider, in httpx.Params) error {
	set, err := s.infraProviders(ctx)
	if err != nil {
		return err
	}
	mails, err := s.mailProviders(ctx)
	if err != nil {
		return err
	}
	had := core.Deref(set[p.ID])
	x := infraProvider{ReuseMail: in.Bool("reuse_mail", had.ReuseMail)}
	if !x.ReuseMail {
		x.Settings, x.Secrets, x.SecretsIV = had.Settings, had.Secrets, had.SecretsIV
		if in.Has("url") {
			x.Settings.URL = in.Str("url")
		}
		if x.Settings.URL, err = mail.APIAddress(x.Settings.URL, p.URL); err != nil {
			return httpx.Invalid(err.Error())
		}
		switch key := strings.TrimSpace(in.Str("api_key")); {
		case key != "":
			value, iv := s.Box.SealGCM(key)
			x.Secrets, x.SecretsIV = &value, &iv
		case x.Secrets == nil:
			return httpx.Missing("api_key")
		case x.Settings.URL != had.Settings.URL: // never sent to another address
			return httpx.Invalid("the address has changed: type the key again")
		}
	}
	d, err := s.driver(p, &x, mails)
	if err != nil {
		return err
	}
	if d == nil {
		return httpx.Invalid("reuse_mail: " + p.Name + " isn't set in the e-mail providers")
	}
	if err := d.Check(ctx); err != nil {
		return httpx.Invalid(err.Error()) // for an administrator, who can change it
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO gitness_infrastructure_providers (provider, reuse_mail, settings, secrets, secrets_iv) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (provider) DO UPDATE SET reuse_mail = $2, settings = $3, secrets = $4, secrets_iv = $5, updated_at = now()`, p.ID, x.ReuseMail, x.Settings, x.Secrets, x.SecretsIV)
	return err
}

// InfrastructureRoutes adds the infrastructure providers.
func (s *API) InfrastructureRoutes() {
	const tag = "Infrastructure"
	show := func(c *C) error {
		v, err := s.infrastructureView(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	provider := func(run func(*C, *infra.Provider, *core.User) error) func(*C) error {
		return s.admin(func(c *C, u *core.User) error {
			p := infra.Find(c.Param("provider"))
			if p == nil {
				return httpx.NotFound("Provider")
			}
			return run(c, p, u)
		})
	}
	s.Add("GET", "/v1/admin/infrastructure", tag, "The infrastructure providers, which create the buckets and the container registries, without their keys (administrators)", "", "Infrastructure", s.admin(func(c *C, _ *core.User) error { return show(c) }))
	s.Add("PUT", "/v1/admin/infrastructure/providers/:provider", tag, "Set an infrastructure provider: cwcloud. The first one which is set creates the buckets. The key is tried first: for CWCloud, it must be the one of an administrator (administrators)", "reuse_mail boolean Follow the address and the key of the e-mail provider which has the same name. The other fields are then forgotten\napi_key string Key of the API: the stored one is kept without it\nurl string Address of the API, the provider's own by default", "Infrastructure", provider(func(c *C, p *infra.Provider, u *core.User) error {
		if err := s.setInfrastructure(c.R.Context(), p, c.P); err != nil {
			return err
		}
		s.Notify(fmt.Sprintf("[SECURITY] :cloud: infrastructure provider set, provider = %s, user = %s", p.ID, u.Username))
		return show(c)
	}))
	s.Add("DELETE", "/v1/admin/infrastructure/providers/:provider", tag, "Forget an infrastructure provider and its key. The buckets which it created stay, and are still used (administrators)", "", "Infrastructure", provider(func(c *C, p *infra.Provider, u *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_infrastructure_providers WHERE provider = $1`, p.ID); err != nil {
			return err
		}
		s.Notify(fmt.Sprintf("[SECURITY] :cloud: infrastructure provider removed, provider = %s, user = %s", p.ID, u.Username))
		return show(c)
	}))
	s.Add("GET", "/v1/infrastructure", tag, "The infrastructure provider which can create the buckets and the container registries, if there's one", "", "InfrastructureAccess", s.signedIn(func(c *C, u *core.User) error {
		x, err := s.infrastructure(c.R.Context())
		if err != nil {
			return err
		}
		if x == nil {
			return c.OK(M{"configured": false, "name": nil, "clouds": false, "imports": false})
		}
		return c.OK(M{"configured": true, "name": x.Name, "clouds": x.Provider.Clouds, "imports": mayImport(u) == nil})
	}))
	kindOf := func(c *C) (infra.Kind, error) {
		kind := infra.Kind(first(c.P.Str("kind"), string(infra.Buckets)))
		if kind != infra.Buckets && kind != infra.Registries {
			return "", httpx.Invalid("kind: bucket or registry")
		}
		return kind, nil
	}
	names := func(c *C, get func(*infrastructure, infra.Kind) ([]string, error)) error {
		x, err := s.mustInfrastructure(c.R.Context())
		if err != nil {
			return err
		}
		kind, err := kindOf(c)
		if err != nil {
			return err
		}
		l, err := get(x, kind)
		if err != nil {
			return said(err)
		}
		return c.OK(views(l, func(name string) M { return M{"name": name} }))
	}
	s.Add("GET", "/v1/infrastructure/clouds", tag, "The clouds where the infrastructure provider can create a bucket or a registry, when it has several of them", "kind bucket|registry What to create, a bucket by default", "InfrastructureName[]", s.signedIn(func(c *C, _ *core.User) error {
		return names(c, func(x *infrastructure, k infra.Kind) ([]string, error) { return x.clouds(c.R.Context(), k) })
	}))
	s.Add("GET", "/v1/infrastructure/existing", tag, "The private buckets or registries which are already on the account of the infrastructure provider, and which no group and no project uses: they can be imported (administrators)", "kind bucket|registry What to import, a bucket by default", "InfrastructureExisting[]", s.admin(func(c *C, _ *core.User) error {
		by, err := s.mustInfrastructure(c.R.Context())
		if err != nil {
			return err
		}
		kind, err := kindOf(c)
		if err != nil {
			return err
		}
		l, err := s.importable(c.R.Context(), by, kind)
		if err != nil {
			return err
		}
		return c.OK(views(l, func(x infra.Existing) M {
			return M{"id": x.ID, "name": x.Name, "cloud": x.Cloud, "region": x.Region, "endpoint": x.Endpoint, "key_set": x.AccessKey != ""}
		}))
	}))
	s.Add("GET", "/v1/infrastructure/regions", tag, "The regions where the infrastructure provider can create a bucket or a registry", "cloud string One of the clouds, when the provider has several of them\nkind bucket|registry What to create, a bucket by default", "InfrastructureName[]", s.signedIn(func(c *C, _ *core.User) error {
		return names(c, func(x *infrastructure, k infra.Kind) ([]string, error) {
			return x.regions(c.R.Context(), k, c.P.Str("cloud"))
		})
	}))
}
