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
	"strings"
	"time"
)

const (
	// maxAnswer is far more than the list of the providers, which has all their machines.
	maxAnswer = 8 << 20
	maxSaid   = 300
	private   = "private"
	azure     = "AzureDriver" // its storage has no S3 API
)

// cwcloud calls the API of CWCloud, which creates the buckets at several clouds.
type cwcloud struct {
	URL, Key string
	HTTP     *http.Client
	// Every is the time between two looks at a bucket which is being created, and Patience when to give up.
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
		return c.refusal(res.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return Error("CWCloud gave an answer which can't be read: check the address of its API")
	}
	return nil
}

func (c *cwcloud) refusal(status int, raw []byte) error {
	switch status {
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

// Check tells whether the key can create buckets.
func (c *cwcloud) Check(ctx context.Context) error {
	_, err := c.owner(ctx)
	return err
}

type cwcloudProvider struct {
	Name, Driver string
	Types        []string `json:"bucket_types"`
	Regions      []string `json:"bucket_available_regions"`
}

func (c *cwcloud) providers(ctx context.Context) ([]cwcloudProvider, error) {
	var x struct{ Providers []cwcloudProvider }
	err := c.call(ctx, http.MethodGet, "/provider", nil, &x)
	return slices.DeleteFunc(x.Providers, func(p cwcloudProvider) bool { return !slices.Contains(p.Types, private) || p.Driver == azure }), err
}

// Clouds are what CWCloud calls its providers: the ones which have private buckets with an S3 API.
func (c *cwcloud) Clouds(ctx context.Context) ([]string, error) {
	l, err := c.providers(ctx)
	out := []string{}
	for _, p := range l {
		out = append(out, p.Name)
	}
	return out, err
}

const errNoBucketThere = Error("CWCloud has no bucket at this provider")

// Regions are the ones of a cloud where a bucket can be: some only have machines.
func (c *cwcloud) Regions(ctx context.Context, name string) ([]string, error) {
	l, err := c.providers(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(p cwcloudProvider) bool { return p.Name == name })
	if i < 0 {
		return nil, errNoBucketThere
	}
	var x struct{ Regions []struct{ Name string } }
	if err := c.call(ctx, http.MethodGet, "/provider/"+url.PathEscape(name)+"/region", nil, &x); err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range x.Regions {
		if slices.Contains(l[i].Regions, r.Name) {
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

// CreateBucket asks for a private bucket, and waits for its keys: CWCloud creates it in the background. Both are
// empty when CWCloud could only create the bucket, which happens with some accounts of the providers.
func (c *cwcloud) CreateBucket(ctx context.Context, o Order) (*Bucket, error) {
	u, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	at := "/" + url.PathEscape(o.Cloud) + "/" + url.PathEscape(o.Region)
	var b created
	if err := c.call(ctx, http.MethodPost, "/admin/bucket"+at+"/provision", map[string]string{"name": o.Name, "email": u.Email, "type": private}, &b); err != nil {
		return nil, err
	}
	if b.ID == 0 || b.Name == "" {
		return nil, Error("CWCloud gave an answer which can't be read: look for the bucket in its console")
	}
	name := b.name()
	ctx, cancel := context.WithTimeout(ctx, c.Patience)
	defer cancel()
	for b.Status != "active" {
		select {
		case <-ctx.Done():
			// A failure in the background isn't told by CWCloud: the bucket stays "starting".
			return nil, Error("CWCloud hasn't finished to create the bucket " + name + ": look at it in its console")
		case <-time.After(c.Every):
		}
		var now created
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/bucket%s/%d", at, b.ID), nil, &now); err == nil {
			b = now
		} // else it's tried again: the bucket exists, or soon will
	}
	if b.AccessKey == "" || b.SecretKey == "" {
		b.AccessKey, b.SecretKey = "", ""
	}
	endpoint, region, err := place(b.Endpoint, name, o.Region)
	if err != nil {
		return nil, err
	}
	return &Bucket{Endpoint: endpoint, Region: region, Name: name, Credentials: Credentials{AccessKey: b.AccessKey, SecretKey: b.SecretKey}}, nil
}

// find looks for a bucket: among the ones of the administrator, as the ones of gitness, then everywhere.
func (c *cwcloud) find(ctx context.Context, endpoint, name string) (*created, error) {
	among := func(l []created) *created {
		i := slices.IndexFunc(l, func(b created) bool {
			at, _, err := place(b.Endpoint, b.name(), b.Region)
			return err == nil && b.name() == name && strings.EqualFold(at, endpoint)
		})
		if i < 0 {
			return nil
		}
		return &l[i]
	}
	if _, err := c.owner(ctx); err != nil {
		return nil, err
	}
	var own struct{ Buckets []created }
	if err := c.call(ctx, http.MethodGet, "/user/resources", nil, &own); err != nil {
		return nil, err
	}
	if b := among(own.Buckets); b != nil {
		return b, nil
	}
	l, err := c.providers(ctx)
	if err != nil {
		return nil, err
	}
	var failure error
	for _, p := range l {
		for _, region := range p.Regions {
			var all []created
			if err := c.call(ctx, http.MethodGet, "/admin/bucket/"+url.PathEscape(p.Name)+"/"+url.PathEscape(region)+"/all", nil, &all); err != nil {
				failure = err
			} else if b := among(all); b != nil {
				return b, nil
			}
		}
	}
	if failure != nil {
		return nil, failure
	}
	return nil, Error("CWCloud doesn't have the bucket " + name + ": replace its key by hand")
}

// RefreshCredentials has the key of a bucket replaced by a new one: the former stops working at once. endpoint and name are
// what gitness has.
func (c *cwcloud) RefreshCredentials(ctx context.Context, endpoint, name string) (Credentials, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Patience)
	defer cancel()
	b, err := c.find(ctx, endpoint, name)
	if err != nil {
		return Credentials{}, err
	}
	path := fmt.Sprintf("/admin/bucket/%d", b.ID)
	slow, web := *c, *c.HTTP // CWCloud answers once the provider has made the key
	web.Timeout, slow.HTTP = c.Patience, &web
	failure := slow.call(ctx, http.MethodPatch, path, map[string]bool{"update_creds": true}, &struct{}{})
	// The answer has no key, and the former one may be gone even after a failure.
	for i := 0; ; i++ {
		var now created
		err := c.call(ctx, http.MethodGet, path, nil, &now)
		switch {
		case err == nil && failure != nil && now.AccessKey == b.AccessKey:
			return Credentials{}, failure
		case err == nil && now.AccessKey != "" && now.SecretKey != "":
			return Credentials{now.AccessKey, now.SecretKey}, nil
		case err == nil:
			return Credentials{}, Error("CWCloud gave no key for the bucket " + name + ": replace it by hand")
		case i == 4:
			return Credentials{}, Error("CWCloud may have replaced the key of the bucket " + name + ", but it can't be read: try again (" + err.Error() + ")")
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
