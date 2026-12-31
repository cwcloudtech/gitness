package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// maxAnswer is far more than the list of the providers, which has all their machines.
	maxAnswer = 8 << 20
	maxSaid   = 300
	private   = "private"
)

// cwcloud calls the API of CWCloud, which creates the buckets and the registries at several clouds.
type cwcloud struct {
	URL, Key string
	HTTP     *http.Client
	// Every is the time between two looks at what is being created, and Patience when to give up.
	Every, Patience time.Duration
}

func newCWCloud(s Settings) Driver {
	return &cwcloud{URL: s.URL, Key: s.Secret, Every: 3 * time.Second, Patience: 5 * time.Minute,
		// The key must not follow a redirection to another server.
		HTTP: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

const errNotAdmin = Forbidden("CWCloud refuses the API key (403): it must be the one of an administrator of CWCloud")

func (c *cwcloud) call(ctx context.Context, method, path string, body, out any) error {
	var send io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		send = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.URL+"/v1"+path, send)
	if err != nil {
		return err
	}
	r.Header.Set("X-Auth-Token", c.Key)
	r.Header.Set("Accept", "application/json")
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(r)
	if err != nil {
		var why *url.Error
		if errors.As(err, &why) {
			err = why.Err // without the address
		}
		return Error("CWCloud can't be reached: " + err.Error())
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return Error("CWCloud can't be read: " + err.Error())
	}
	if res.StatusCode/100 != 2 {
		return c.refusal(method, res.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return Error("CWCloud gave an answer which can't be read: check the address of its API")
	}
	return nil
}

func (c *cwcloud) refusal(method string, status int, raw []byte) error {
	switch status {
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		switch method { // a list which is missing is rather a wrong address
		case http.MethodPost:
			return Unsupported(fmt.Sprintf("This provider doesn't implement it (CWCloud answered %d): choose another one", status))
		case http.MethodPatch:
			return Unsupported(fmt.Sprintf("This provider doesn't implement it (CWCloud answered %d): replace the key by hand", status))
		}
	case http.StatusUnauthorized:
		return Error("CWCloud refuses the API key (401)")
	case http.StatusForbidden:
		return errNotAdmin
	}
	var said struct{ Error string }
	_ = json.Unmarshal(raw, &said)
	text := []rune(strings.Join(strings.Fields(said.Error), " "))
	if len(text) == 0 || status >= 500 {
		return Error(fmt.Sprintf("CWCloud answered %d", status))
	}
	if c.Key != "" {
		text = []rune(strings.ReplaceAll(string(text), c.Key, "***"))
	}
	return Error(fmt.Sprintf("CWCloud answered %d: %s", status, string(text[:min(len(text), maxSaid)])))
}

type user struct {
	Email string
	Admin bool `json:"is_admin"`
}

// owner is the administrator who has the key.
func (c *cwcloud) owner(ctx context.Context) (user, error) {
	var u user
	if err := c.call(ctx, http.MethodGet, "/user", nil, &u); err != nil {
		return u, err
	}
	if u.Email == "" {
		return u, Error("CWCloud gave an answer which can't be read: check the address of its API")
	}
	if !u.Admin {
		return u, errNotAdmin
	}
	return u, nil
}

// Check tells whether the key can create buckets and registries.
func (c *cwcloud) Check(ctx context.Context) error {
	_, err := c.owner(ctx)
	return err
}

type cwcloudProvider struct {
	Name            string
	BucketTypes     []string `json:"bucket_types"`
	BucketRegions   []string `json:"bucket_available_regions"`
	RegistryTypes   []string `json:"registry_types"`
	RegistryRegions []string `json:"registry_available_regions"`
}

func (p *cwcloudProvider) has(k Kind) (types, regions []string) {
	if k == Registries {
		return p.RegistryTypes, p.RegistryRegions
	}
	return p.BucketTypes, p.BucketRegions
}

// providers are the ones whose configuration in CWCloud has the kind, in private.
func (c *cwcloud) providers(ctx context.Context, k Kind) ([]cwcloudProvider, error) {
	var x struct{ Providers []cwcloudProvider }
	err := c.call(ctx, http.MethodGet, "/provider", nil, &x)
	return slices.DeleteFunc(x.Providers, func(p cwcloudProvider) bool {
		types, _ := p.has(k)
		return !slices.Contains(types, private)
	}), err
}

// Clouds are what CWCloud calls its providers: the ones which have private buckets with an S3 API, or private registries.
func (c *cwcloud) Clouds(ctx context.Context, k Kind) ([]string, error) {
	l, err := c.providers(ctx, k)
	out := []string{}
	for _, p := range l {
		out = append(out, p.Name)
	}
	return out, err
}

// Regions are the ones of a cloud where a bucket or a registry can be: some only have machines.
func (c *cwcloud) Regions(ctx context.Context, k Kind, name string) ([]string, error) {
	l, err := c.providers(ctx, k)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(p cwcloudProvider) bool { return p.Name == name })
	if i < 0 {
		return nil, Error("CWCloud has no " + string(k) + " at this provider")
	}
	_, possible := l[i].has(k)
	var x struct{ Regions []struct{ Name string } }
	if err := c.call(ctx, http.MethodGet, "/provider/"+url.PathEscape(name)+"/region", nil, &x); err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range x.Regions {
		if slices.Contains(possible, r.Name) {
			out = append(out, r.Name)
		}
	}
	return out, nil
}

type created struct {
	ID        int64
	Provider  string
	Region    string
	Name      string
	Hash      string
	Status    string
	Type      string
	Endpoint  string
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

// name is the one at the provider: CWCloud adds a hash, so that nobody has it already.
func (b *created) name() string {
	if b.Hash == "" {
		return b.Name
	}
	return b.Name + "-" + b.Hash
}

// create asks for a private bucket or registry, and waits for its keys: CWCloud creates it in the background. Both are
// empty when CWCloud could only create it, which happens with some accounts of the providers.
func (c *cwcloud) create(ctx context.Context, k Kind, o Order) (*created, error) {
	u, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	kind, at := string(k), "/"+url.PathEscape(o.Cloud)+"/"+url.PathEscape(o.Region)
	var b created
	if err := c.call(ctx, http.MethodPost, "/admin/"+kind+at+"/provision", map[string]string{"name": o.Name, "email": u.Email, "type": private}, &b); err != nil {
		return nil, err
	}
	if b.ID == 0 || b.Name == "" {
		return nil, Error("CWCloud gave an answer which can't be read: look for the " + kind + " in its console")
	}
	name := b.name()
	ctx, cancel := context.WithTimeout(ctx, c.Patience)
	defer cancel()
	for b.Status != "active" {
		select {
		case <-ctx.Done():
			// A failure in the background isn't told by CWCloud: it stays "starting".
			return nil, Error("CWCloud hasn't finished to create the " + kind + " " + name + ": look at it in its console")
		case <-time.After(c.Every):
		}
		var now created
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/%s%s/%d", kind, at, b.ID), nil, &now); err == nil {
			b = now
		} // else it's tried again: it exists, or soon will
	}
	return &b, nil
}

// credentials are empty unless both are there.
func (b *created) credentials() Credentials {
	if b.AccessKey == "" || b.SecretKey == "" {
		return Credentials{}
	}
	return Credentials{b.AccessKey, b.SecretKey}
}

// CreateBucket makes a private bucket.
func (c *cwcloud) CreateBucket(ctx context.Context, o Order) (*Bucket, error) {
	b, err := c.create(ctx, Buckets, o)
	if err != nil {
		return nil, err
	}
	endpoint, region, err := place(b.Endpoint, b.name(), o.Region)
	if err != nil {
		return nil, err
	}
	return &Bucket{Endpoint: endpoint, Region: region, Name: b.name(), Credentials: b.credentials()}, nil
}

// CreateRegistry makes a private registry.
func (c *cwcloud) CreateRegistry(ctx context.Context, o Order) (*Registry, error) {
	r, err := c.create(ctx, Registries, o)
	if err != nil {
		return nil, err
	}
	if r.registry() == "" {
		return nil, Error("CWCloud created the registry " + r.name() + ", but its address can't be read")
	}
	return &Registry{Endpoint: r.registry(), Region: o.Region, Name: r.name(), Credentials: r.credentials()}, nil
}

// registry is the address of a registry, without the scheme which some providers write.
func (b *created) registry() string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(b.Endpoint), "https://"), "/")
}

// is tells whether it's what gitness has.
func (b *created) is(k Kind, endpoint, name string) bool {
	if k == Registries {
		return b.name() == name && strings.EqualFold(b.registry(), endpoint)
	}
	at, _, err := place(b.Endpoint, b.name(), b.Region)
	return err == nil && b.name() == name && strings.EqualFold(at, endpoint)
}

// mine are the ones of the administrator who has the key, as the ones which gitness has created.
func (c *cwcloud) mine(ctx context.Context, k Kind) ([]created, error) {
	if _, err := c.owner(ctx); err != nil {
		return nil, err
	}
	var own struct{ Buckets, Registries []created }
	err := c.call(ctx, http.MethodGet, "/user/resources", nil, &own)
	if k == Registries {
		return own.Registries, err
	}
	return own.Buckets, err
}

// Existing never has what belongs to the other users of CWCloud, nor what anyone can read.
func (c *cwcloud) Existing(ctx context.Context, k Kind) ([]Existing, error) {
	l, err := c.mine(ctx, k)
	if err != nil {
		return nil, err
	}
	out := []Existing{}
	for i := range l {
		b := &l[i]
		if b.ID == 0 || b.Name == "" || b.Status != "active" || b.Type != private || b.registry() == "" {
			continue
		}
		x := Existing{ID: strconv.FormatInt(b.ID, 10), Cloud: b.Provider, Region: b.Region, Endpoint: b.registry(), Name: b.name(), Credentials: b.credentials()}
		if k == Buckets {
			if x.Endpoint, x.Region, err = place(b.Endpoint, b.name(), b.Region); err != nil {
				continue
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// find looks for a bucket or a registry: among the ones of the administrator, as the ones of gitness, then everywhere.
func (c *cwcloud) find(ctx context.Context, k Kind, endpoint, name string) (*created, error) {
	among := func(l []created) *created {
		if i := slices.IndexFunc(l, func(b created) bool { return b.is(k, endpoint, name) }); i >= 0 {
			return &l[i]
		}
		return nil
	}
	mine, err := c.mine(ctx, k)
	if err != nil {
		return nil, err
	}
	if b := among(mine); b != nil {
		return b, nil
	}
	l, err := c.providers(ctx, k)
	if err != nil {
		return nil, err
	}
	var failure error
	for _, p := range l {
		_, regions := p.has(k)
		for _, region := range regions {
			var all []created
			if err := c.call(ctx, http.MethodGet, "/admin/"+string(k)+"/"+url.PathEscape(p.Name)+"/"+url.PathEscape(region)+"/all", nil, &all); err != nil {
				failure = err
			} else if b := among(all); b != nil {
				return b, nil
			}
		}
	}
	if failure != nil {
		return nil, failure
	}
	return nil, Error("CWCloud doesn't have the " + string(k) + " " + name + ": replace its key by hand")
}

// RefreshCredentials has the key of a bucket replaced by a new one: the former stops working at once. endpoint and name are
// what gitness has.
func (c *cwcloud) RefreshCredentials(ctx context.Context, endpoint, name string) (Credentials, error) {
	return c.refresh(ctx, Buckets, endpoint, name)
}

// RefreshRegistryCredentials does the same for a registry.
func (c *cwcloud) RefreshRegistryCredentials(ctx context.Context, endpoint, name string) (Credentials, error) {
	return c.refresh(ctx, Registries, endpoint, name)
}

func (c *cwcloud) refresh(ctx context.Context, k Kind, endpoint, name string) (Credentials, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Patience)
	defer cancel()
	b, err := c.find(ctx, k, endpoint, name)
	if err != nil {
		return Credentials{}, err
	}
	path := fmt.Sprintf("/admin/%s/%d", k, b.ID)
	slow, web := *c, *c.HTTP // CWCloud answers once the provider has made the key
	web.Timeout, slow.HTTP = c.Patience, &web
	failure := slow.call(ctx, http.MethodPatch, path, map[string]bool{"update_creds": true}, &struct{}{})
	// The answer has no key, and the former one may be gone even after a failure.
	for i := 0; ; i++ {
		var now created
		err := c.call(ctx, http.MethodGet, path, nil, &now)
		switch {
		case err == nil && failure != nil && now.AccessKey == b.AccessKey && now.SecretKey == b.SecretKey:
			return Credentials{}, failure
		case err == nil && now.AccessKey != "" && now.SecretKey != "":
			return Credentials{now.AccessKey, now.SecretKey}, nil
		case err == nil:
			return Credentials{}, Error("CWCloud gave no key for the " + string(k) + " " + name + ": replace it by hand")
		case i == 4:
			return Credentials{}, Error("CWCloud may have replaced the key of the " + string(k) + " " + name + ", but it can't be read: try again (" + err.Error() + ")")
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.Every):
		}
	}
}

// place turns the address of a bucket, such as https://name.s3.fr-par.scw.cloud, into the one of its storage.
// Its region may have another name in S3 than in CWCloud: GRA11 is gra.
func place(address, name, region string) (endpoint, s3Region string, err error) {
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "", "", Error("CWCloud created the bucket " + name + ", but its address can't be read")
	}
	host := strings.TrimPrefix(u.Host, name+".")
	if host == "www.googleapis.com" { // the address of its other API
		host = "storage.googleapis.com"
	}
	if parts := strings.Split(host, "."); parts[0] == "s3" && len(parts) > 3 {
		region = parts[1]
	}
	return u.Scheme + "://" + host, region, nil
}
