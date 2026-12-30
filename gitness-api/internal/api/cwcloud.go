package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/cwcloud"
	"gitness-api/internal/httpx"
	"gitness-api/internal/mail"
	"gitness-api/internal/scionserver"
)

const cwcloudID = "cwcloud" // among the e-mail providers

var errNoCWCloud = httpx.Invalid("CWCloud isn't the infrastructure provider of this instance: an administrator has to set it")

// cwcloudSettings is the infrastructure provider of the instance, with its own address and key or the
// ones of the e-mail provider.
type cwcloudSettings struct {
	ReuseMail        bool
	URL              string
	Secret, SecretIV *string
}

// theCWCloud is nil when there's none.
func (s *API) theCWCloud(ctx context.Context) (*cwcloudSettings, error) {
	return core.Row[cwcloudSettings](ctx, s.Pool, `SELECT reuse_mail, url, secret, secret_iv FROM gitness_cwcloud`)
}

func cwcloudURL(address string) string { return first(address, mail.Find(cwcloudID).URL) }

// cwcloudClient is nil when the e-mail provider it follows was removed.
func (s *API) cwcloudClient(ctx context.Context, x *cwcloudSettings) (*cwcloud.Client, error) {
	if x.ReuseMail {
		set, err := s.mailProviders(ctx)
		m, ok := set[cwcloudID]
		if err != nil || !ok {
			return nil, err
		}
		return cwcloud.New(cwcloudURL(m.URL), m.Secret), nil
	}
	key, err := s.Box.OpenGCM(core.Deref(x.Secret), core.Deref(x.SecretIV))
	return cwcloud.New(cwcloudURL(x.URL), key), err
}

// infrastructure is the client of the instance, nil without any.
func (s *API) infrastructure(ctx context.Context) (*cwcloud.Client, error) {
	x, err := s.theCWCloud(ctx)
	if err != nil || x == nil {
		return nil, err
	}
	return s.cwcloudClient(ctx, x)
}

// mustInfrastructure refuses to go on without any.
func (s *API) mustInfrastructure(ctx context.Context) (*cwcloud.Client, error) {
	x, err := s.infrastructure(ctx)
	if err == nil && x == nil {
		err = errNoCWCloud
	}
	return x, err
}

// said gives the reason of CWCloud to the client. The one who asks can't change the key of the instance: the code lets
// the interface tell it in their language.
func said(err error) error {
	if errors.Is(err, cwcloud.ErrForbidden) {
		return &httpx.Error{Status: http.StatusForbidden, Body: M{"message": "You don't have the right to manage the buckets of the infrastructure: CWCloud answered 403, an administrator of the instance can check its API key", "code": "infrastructure_forbidden"}}
	}
	var why cwcloud.Error
	if errors.As(err, &why) {
		return httpx.Invalid(why.Error())
	}
	return err
}

func newBucket(in httpx.Params) bool {
	return in.Str("type") == onS3 && in.Bool("create_bucket", false)
}

// orderOf asks for a bucket with the name of the project or of the group. CWCloud adds some characters to it, and gives
// the real name back.
func orderOf(in httpx.Params, path string) cwcloud.Order {
	return cwcloud.Order{Provider: strings.TrimSpace(in.Str("provider")), Region: strings.TrimSpace(in.Str("region")), Name: cwcloud.NameFor(path)}
}

// untilTheEnd goes on when the client leaves, or when a proxy in front stops waiting: a bucket which
// is being created must be written somewhere.
func untilTheEnd(c *C) { c.R = c.R.WithContext(context.WithoutCancel(c.R.Context())) }

// A new key may take a while to work at the provider.
var keyDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second}

// createBucket creates a bucket with CWCloud, and tries it.
func (s *API) createBucket(ctx context.Context, client *cwcloud.Client, o cwcloud.Order) (*scionserver.Bucket, error) {
	x, err := client.Create(ctx, o)
	if err != nil {
		slog.Warn("CWCloud didn't create a bucket", "provider", o.Provider, "region", o.Region, "bucket", o.Name, "error", err)
		return nil, said(err)
	}
	slog.Info("CWCloud created a bucket", "provider", o.Provider, "region", o.Region, "bucket", x.Name)
	if x.AccessKey == "" { // the client asks for one, then gives everything as for any bucket
		return nil, &httpx.Error{Status: http.StatusUnprocessableEntity, Body: M{"message": "CWCloud created the bucket " + x.Name + " without a key: give its access key and its secret key",
			"code": "bucket_without_key", "endpoint": x.Endpoint, "region": x.Region, "bucket": x.Name}}
	}
	b := &scionserver.Bucket{Endpoint: x.Endpoint, Region: x.Region, Bucket: x.Name, PathStyle: "auto", AccessKey: x.AccessKey, SecretKey: s.Box.EncryptToken(x.SecretKey)}
	if err := s.checkNewKey(ctx, b, "CWCloud created the bucket "+x.Name+", but Gitness can't use it: "); err != nil {
		return nil, err
	}
	return b, nil
}

// checkNewKey tries a bucket until its new key works. but begins the error when it never does.
func (s *API) checkNewKey(ctx context.Context, b *scionserver.Bucket, but string) error {
	for i := 0; ; i++ {
		err := s.Changesets.CheckBucket(ctx, b)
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

// renewKey has the key of a bucket replaced by CWCloud. The new one is written before it's tried: the former is gone.
func (s *API) renewKey(c *C, x *scionserver.Storage, own bool) error {
	if x == nil || x.Bucket == nil {
		return httpx.Invalid("There is no bucket here: the repositories are on the disk")
	}
	if !own {
		return httpx.Invalid("The bucket is the one of " + x.FullPath + ": renew its key there")
	}
	client, err := s.mustInfrastructure(c.R.Context())
	if err != nil {
		return err
	}
	core.TrailOf(c.R.Context()).Target += " → " + x.Bucket.Bucket
	untilTheEnd(c)
	ctx := c.R.Context()
	err = s.Changesets.RenewKey(ctx, x.Bucket.ID, func(b *scionserver.Bucket) (string, string, error) {
		return client.Renew(ctx, b.Endpoint, b.Bucket)
	})
	var gone core.InputError
	if errors.As(err, &gone) {
		return httpx.Conflict(gone.Error())
	}
	if err != nil {
		slog.Warn("CWCloud didn't renew the key of a bucket", "bucket", x.Bucket.Bucket, "error", err)
		return said(err)
	}
	slog.Info("CWCloud renewed the key of a bucket", "bucket", x.Bucket.Bucket)
	b, err := s.Changesets.BucketByID(ctx, x.Bucket.ID)
	if err != nil {
		return err
	}
	return s.checkNewKey(ctx, b, "The new key is saved, but Gitness can't use it yet: ")
}

// cwcloudView never has a key.
func (s *API) cwcloudView(ctx context.Context) (M, error) {
	x, err := s.theCWCloud(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.mailProviders(ctx)
	if err != nil {
		return nil, err
	}
	m, hasMail := set[cwcloudID]
	out := M{"configured": x != nil && (!x.ReuseMail || hasMail), "reuse_mail": x != nil && x.ReuseMail, "mail_configured": hasMail, "mail_url": nil,
		"url": "", "default_url": cwcloudURL(""), "key_set": x != nil && x.Secret != nil}
	if hasMail {
		out["mail_url"] = cwcloudURL(m.URL)
	}
	if x != nil {
		out["url"] = x.URL
	}
	return out, nil
}

// setCWCloud tries the settings, then writes them.
func (s *API) setCWCloud(ctx context.Context, in httpx.Params) error {
	old, err := s.theCWCloud(ctx)
	if err != nil {
		return err
	}
	had := core.Deref(old)
	x := cwcloudSettings{ReuseMail: in.Bool("reuse_mail", had.ReuseMail)}
	if !x.ReuseMail {
		x.URL, x.Secret, x.SecretIV = had.URL, had.Secret, had.SecretIV
		if in.Has("url") {
			x.URL = in.Str("url")
		}
		key := strings.TrimSpace(in.Str("api_key"))
		if key == "" && x.Secret == nil {
			return httpx.Missing("api_key")
		}
		clean, err := mail.Find(cwcloudID).Check(mail.Settings{URL: x.URL, Secret: first(key, "kept")})
		if err != nil {
			return httpx.Invalid(err.Error())
		}
		if x.URL = clean.URL; key != "" {
			value, iv := s.Box.SealGCM(key)
			x.Secret, x.SecretIV = &value, &iv
		} else if x.URL != had.URL { // never sent to another address
			return httpx.Invalid("the address has changed: type the key again")
		}
	}
	client, err := s.cwcloudClient(ctx, &x)
	if err != nil {
		return err
	}
	if client == nil {
		return httpx.Invalid("reuse_mail: CWCloud isn't set in the e-mail providers")
	}
	if err := client.Check(ctx); err != nil {
		return httpx.Invalid(err.Error()) // for an administrator, who can change it
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO gitness_cwcloud (reuse_mail, url, secret, secret_iv) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET reuse_mail = $1, url = $2, secret = $3, secret_iv = $4, updated_at = now()`, x.ReuseMail, x.URL, x.Secret, x.SecretIV)
	return err
}

// CWCloudRoutes adds the infrastructure provider.
func (s *API) CWCloudRoutes() {
	const tag = "CWCloud"
	show := func(c *C) error {
		v, err := s.cwcloudView(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	s.Add("GET", "/v1/admin/cwcloud", tag, "The infrastructure provider which creates the buckets of the scion repositories, without its key (administrators)", "", "CWCloud", s.admin(func(c *C, _ *core.User) error { return show(c) }))
	s.Add("PUT", "/v1/admin/cwcloud", tag, "Set CWCloud as the infrastructure provider. The key is tried first: it must be the one of an administrator of CWCloud (administrators)", "reuse_mail boolean Follow the address and the key of the e-mail provider cwcloud. The other fields are then forgotten\napi_key string Key of the API: the stored one is kept without it\nurl string Address of the API, the public one by default", "CWCloud", s.admin(func(c *C, u *core.User) error {
		if err := s.setCWCloud(c.R.Context(), c.P); err != nil {
			return err
		}
		s.Notify("[SECURITY] :cloud: infrastructure provider set, provider = cwcloud, user = " + u.Username)
		return show(c)
	}))
	s.Add("DELETE", "/v1/admin/cwcloud", tag, "Forget the infrastructure provider and its key. The buckets which it created stay, and are still used (administrators)", "", "", s.admin(func(c *C, u *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_cwcloud`); err != nil {
			return err
		}
		s.Notify("[SECURITY] :cloud: infrastructure provider removed, provider = cwcloud, user = " + u.Username)
		return c.NoContent()
	}))
	s.Add("GET", "/v1/cwcloud", tag, "Whether CWCloud can create the bucket of a scion repository", "", "CWCloudAccess", s.signedIn(func(c *C, _ *core.User) error {
		x, err := s.infrastructure(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"configured": x != nil})
	}))
	names := func(c *C, get func(*cwcloud.Client) ([]string, error)) error {
		client, err := s.mustInfrastructure(c.R.Context())
		if err != nil {
			return err
		}
		l, err := get(client)
		if err != nil {
			return said(err)
		}
		return c.OK(views(l, func(name string) M { return M{"name": name} }))
	}
	s.Add("GET", "/v1/cwcloud/providers", tag, "The cloud providers where CWCloud can create a bucket", "", "CWCloudName[]", s.signedIn(func(c *C, _ *core.User) error {
		return names(c, func(x *cwcloud.Client) ([]string, error) { return x.Providers(c.R.Context()) })
	}))
	s.Add("GET", "/v1/cwcloud/providers/:provider/regions", tag, "The regions of a provider where CWCloud can create a bucket", "", "CWCloudName[]", s.signedIn(func(c *C, _ *core.User) error {
		return names(c, func(x *cwcloud.Client) ([]string, error) { return x.Regions(c.R.Context(), c.Param("provider")) })
	}))
}
