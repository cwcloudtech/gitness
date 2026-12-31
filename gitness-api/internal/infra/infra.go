// Package infra creates buckets and container registries, and renews their keys. Each infrastructure provider is a Driver, registered under
// its name, like the ways of sending of the package mail: the first one which is set is used.
//
// To add one: implement Driver in a new file, and register it in Providers. The table, the routes, the administration,
// the forms and the command line then have it.
package infra

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// Driver is a connection to an infrastructure provider. What it refuses is an Error, a Forbidden or an Unsupported.
type Driver interface {
	// Check tells whether the key can create buckets and registries.
	Check(ctx context.Context) error
	// Clouds are the ones where it can create a bucket or a registry, for a provider which has several of them.
	Clouds(ctx context.Context, k Kind) ([]string, error)
	// Regions are the ones where a bucket or a registry can be, at a cloud if the provider has several of them.
	Regions(ctx context.Context, k Kind, cloud string) ([]string, error)
	// CreateBucket makes a private bucket, and returns once it's ready, with the real name which it has. Its
	// credentials are empty when the provider could only create the bucket.
	CreateBucket(ctx context.Context, o Order) (*Bucket, error)
	// RefreshCredentials replaces the ones of a bucket, which stop working. endpoint and bucket are what gitness has.
	RefreshCredentials(ctx context.Context, endpoint, bucket string) (Credentials, error)
	// CreateRegistry makes a private container registry, as CreateBucket makes a bucket.
	CreateRegistry(ctx context.Context, o Order) (*Registry, error)
	// RefreshRegistryCredentials replaces the ones of a registry, as RefreshCredentials does.
	RefreshRegistryCredentials(ctx context.Context, endpoint, registry string) (Credentials, error)
	// Existing are the private buckets or registries which are ready on the account of the key, to import one of them.
	// The credentials are empty when the provider doesn't have them.
	Existing(ctx context.Context, k Kind) ([]Existing, error)
}

// Kind is what a provider creates.
type Kind string

// The kinds, as they are written in the errors.
const (
	Buckets    Kind = "bucket"
	Registries Kind = "registry"
)

// Settings are what a provider needs. The secret is stored apart, encrypted.
type Settings struct {
	// URL is the address of the API, the provider's own by default.
	URL string `json:"url,omitempty"`

	Secret string `json:"-"`
}

// Provider describes a driver.
type Provider struct {
	ID, Name string
	// URL is the default address of its API.
	URL string
	// Clouds: it creates the buckets at several clouds, and an order names one of them.
	Clouds bool
	// Mail: the connection of the e-mail provider which has the same ID works here too.
	Mail bool
	New  func(Settings) Driver
}

// Providers are the drivers, by priority.
var Providers = []Provider{
	{ID: "cwcloud", Name: "CWCloud", URL: "https://api.cwcloud.tech", Clouds: true, Mail: true, New: newCWCloud},
}

// Find is the provider of a name, nil when there's none.
func Find(id string) *Provider {
	if i := slices.IndexFunc(Providers, func(p Provider) bool { return p.ID == id }); i >= 0 {
		return &Providers[i]
	}
	return nil
}

// Driver connects to the provider with its settings.
func (p *Provider) Driver(s Settings) Driver {
	if s.URL == "" {
		s.URL = p.URL
	}
	s.URL = strings.TrimRight(s.URL, "/")
	return p.New(s)
}

// Error is why a provider didn't do something, for the person who asked.
type Error string

func (e Error) Error() string { return string(e) }

// Forbidden is the refusal of a key which doesn't have the rights on the infrastructure.
type Forbidden string

func (e Forbidden) Error() string { return string(e) }

// Unsupported is what a provider, or the cloud behind it, doesn't implement: trying again is useless.
type Unsupported string

func (e Unsupported) Error() string { return string(e) }

// Order is a bucket or a registry to create. Cloud is empty for a provider which is only one.
type Order struct{ Cloud, Region, Name string }

// Credentials are the key of a bucket, or the user and the password of a registry.
type Credentials struct{ AccessKey, SecretKey string }

// Bucket is what an S3 client needs.
type Bucket struct {
	Endpoint, Region, Name string
	Credentials
}

// Registry is what a client such as docker needs. Endpoint is what the name of an image begins with:
// registry.example.com/shop-abc123.
type Registry struct {
	Endpoint, Region, Name string
	Credentials
}

// Existing is a bucket or a registry which is already there. ID is the one of the provider, and Cloud is empty when it's
// only one.
type Existing struct {
	ID, Cloud, Region, Endpoint, Name string
	Credentials
}

var (
	segment    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}[a-z0-9]$`)
	notInName  = regexp.MustCompile(`[^a-z0-9]+`)
)

// Check refuses the order which the provider or S3 would.
func (p *Provider) Check(o Order) error {
	switch {
	case p.Clouds && !segment.MatchString(o.Cloud):
		return Error("cloud: one of the clouds of " + p.Name)
	case !p.Clouds && o.Cloud != "":
		return Error("cloud: " + p.Name + " has only one")
	case !segment.MatchString(o.Region):
		return Error("region: one of the regions of the provider")
	case !bucketName.MatchString(o.Name):
		return Error("name: from 3 to 50 lowercase letters, digits and dashes")
	}
	return nil
}

// NameFor is the name to ask for the bucket or the registry of a project or of a group: its path, with what S3 accepts.
func NameFor(path string) string {
	name := strings.Trim(notInName.ReplaceAllString(strings.ToLower(path), "-"), "-")
	if len(name) < 3 {
		name = strings.TrimRight("gitness-"+name, "-")
	}
	return strings.TrimRight(name[:min(len(name), 50)], "-")
}
