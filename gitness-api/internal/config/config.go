// Package config reads gitness's configuration, from environment variables only.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the whole configuration. Every variable has a default value.
type Config struct {
	Features
	Port, SSHPort string
	DatabaseURL   string
	PoolSize      int
	// DBKeyBase is GitLab's db_key_base (gitlab-secrets.json): the tokens and the
	// CI variables of an existing instance can't be read without the same value.
	DBKeyBase string
	// ExternalURL is the public address of the interface, the API and git over HTTP.
	ExternalURL string
	// ScionURL is the public address of the scion clients: HTTPS, without a path.
	ScionURL string
	SSHHost  string
	// SSHPublicPort is the port shown in the SSH clone addresses.
	SSHPublicPort string
	SSHHostKeyDir string
	// SSHHostKeys are the private keys found there, read before leaving root.
	SSHHostKeys [][]byte

	// The directories of an existing GitLab, used as they are.
	ReposPath, ArtifactsPath, BuildsPath, UploadsPath, LFSPath string
	// BackupPath is where the backups of the instance are written.
	BackupPath string
	S3         S3

	RootUsername, RootEmail, RootPassword string
	// An administrator who is created if they don't exist, when the three are set.
	AdminUsername, AdminEmail, AdminPassword string
	// AllowLocalHooks lets the webhooks reach the local network.
	AllowLocalHooks       bool
	SessionTTL            time.Duration
	Version, ManifestPath string
	// Registry is the address of a container registry, given to the jobs as CI_REGISTRY.
	Registry                string
	OTELEndpoint, OTELProto string
	CORSOrigins             []string
	// TrustedProxies are the reverse proxies whose X-Real-Ip is believed, besides the private networks.
	TrustedProxies []netip.Prefix
	LogLevel       string
}

// S3 is the object storage of the files which aren't in the git repositories. A kind without a place
// (bucket or bucket/folder) stays on the disk, as everything does by default.
type S3 struct {
	Endpoint, Region, AccessKey, SecretKey string
	PathStyle                              string // auto, true or false
	Artifacts, Uploads, LFS, Backups       string
	// Write is false when the new files go to the disk: the ones of the bucket are only read.
	Write bool
}

func loadS3() S3 {
	bucket := strings.Trim(Env("GITNESS_S3_BUCKET", ""), "/")
	place := func(name, folder string) string {
		fallback := ""
		if bucket != "" {
			fallback = bucket + "/" + folder
		}
		if v := strings.Trim(Env(name, fallback), "/"); v != "off" {
			return v
		}
		return ""
	}
	return S3{
		Endpoint:  Env("GITNESS_S3_ENDPOINT", "https://s3.amazonaws.com"),
		Region:    Env("GITNESS_S3_REGION", "us-east-1"),
		AccessKey: Env("GITNESS_S3_ACCESS_KEY", ""),
		SecretKey: Env("GITNESS_S3_SECRET_KEY", ""),
		PathStyle: Env("GITNESS_S3_PATH_STYLE", "auto"),
		Artifacts: place("GITNESS_S3_ARTIFACTS", "artifacts"),
		Uploads:   place("GITNESS_S3_UPLOADS", "uploads"),
		LFS:       place("GITNESS_S3_LFS", "lfs-objects"),
		Backups:   place("GITNESS_S3_BACKUPS", "backups"),
		Write:     EnvBool("GITNESS_S3_WRITE", true),
	}
}

// version is the one of the deployed image: its manifest.json tells it.
func version() string {
	var m struct{ Version string }
	if raw, err := os.ReadFile(Env("GITNESS_MANIFEST_PATH", "/manifest.json")); err == nil && json.Unmarshal(raw, &m) == nil && m.Version != "" {
		return m.Version
	}
	return Env("GITNESS_VERSION", "dev")
}

// Env is an environment variable, or its default value when it's unset or empty.
func Env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// EnvInt is Env for an integer.
func EnvInt(name string, fallback int) int {
	if n, err := strconv.Atoi(Env(name, "")); err == nil {
		return n
	}
	return fallback
}

// EnvBool is Env for a boolean: true, on, yes and 1 are true.
func EnvBool(name string, fallback bool) bool {
	switch strings.ToLower(Env(name, "")) {
	case "true", "on", "yes", "1":
		return true
	case "false", "off", "no", "0":
		return false
	}
	return fallback
}

// EnvList is Env for a comma-separated list.
func EnvList(name string) []string {
	var out []string
	for _, v := range strings.Split(Env(name, ""), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Load reads the environment.
func Load() (Config, error) {
	data := Env("GITNESS_DATA_PATH", "/var/opt/gitlab")
	c := Config{
		Port:            Env("PORT", "8080"),
		SSHPort:         Env("GITNESS_SSH_PORT", "2222"),
		PoolSize:        EnvInt("POSTGRES_POOL_SIZE", 20),
		DBKeyBase:       Env("GITNESS_DB_KEY_BASE", ""),
		ExternalURL:     strings.TrimRight(Env("GITNESS_EXTERNAL_URL", "http://localhost:3000"), "/"),
		SSHPublicPort:   Env("GITNESS_SSH_PUBLIC_PORT", "22"),
		SSHHostKeyDir:   Env("GITNESS_SSH_HOST_KEY_DIR", filepath.Join(data, "gitness", "ssh")),
		ReposPath:       Env("GITNESS_REPOS_PATH", filepath.Join(data, "git-data", "repositories")),
		ArtifactsPath:   Env("GITNESS_ARTIFACTS_PATH", filepath.Join(data, "gitlab-rails", "shared", "artifacts")),
		BuildsPath:      Env("GITNESS_BUILDS_PATH", filepath.Join(data, "gitlab-ci", "builds")),
		UploadsPath:     Env("GITNESS_UPLOADS_PATH", filepath.Join(data, "gitlab-rails", "uploads")),
		LFSPath:         Env("GITNESS_LFS_PATH", filepath.Join(data, "gitlab-rails", "shared", "lfs-objects")),
		BackupPath:      Env("GITNESS_BACKUP_DIR", filepath.Join(data, "backups")),
		RootUsername:    Env("GITNESS_ROOT_USERNAME", "root"),
		RootEmail:       Env("GITNESS_ROOT_EMAIL", "admin@example.com"),
		RootPassword:    Env("GITNESS_ROOT_PASSWORD", ""),
		AdminUsername:   Env("GITNESS_ADMIN_USERNAME", ""),
		AdminEmail:      Env("GITNESS_ADMIN_EMAIL", ""),
		AdminPassword:   Env("GITNESS_ADMIN_PASSWORD", ""),
		AllowLocalHooks: EnvBool("GITNESS_ALLOW_LOCAL_WEBHOOKS", false),
		SessionTTL:      time.Duration(EnvInt("GITNESS_SESSION_TTL_HOURS", 24*14)) * time.Hour,
		Version:         version(),
		ManifestPath:    Env("GITNESS_MANIFEST_PATH", "/manifest.json"),
		Registry:        Env("GITNESS_REGISTRY", ""),
		OTELEndpoint:    Env("GITNESS_OTEL_ENDPOINT", ""),
		OTELProto:       Env("GITNESS_OTEL_PROTO", "otlp/grpc"),
		CORSOrigins:     EnvList("GITNESS_CORS_ALLOWED_ORIGINS"),
		LogLevel:        Env("LOG_LEVEL", "info"),
	}
	c.Features = loadFeatures()
	c.S3 = loadS3()
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(Env("POSTGRES_USER", "gitness"), Env("POSTGRES_PASSWORD", "gitness")),
		Host:     Env("POSTGRES_HOST", "localhost") + ":" + Env("POSTGRES_PORT", "5432"),
		Path:     "/" + Env("POSTGRES_DB", "gitness"),
		RawQuery: "sslmode=" + url.QueryEscape(Env("POSTGRES_SSLMODE", "disable")),
	}
	c.DatabaseURL = u.String()
	ext, err := url.Parse(c.ExternalURL)
	if err != nil || ext.Host == "" {
		return c, fmt.Errorf("GITNESS_EXTERNAL_URL must be an absolute address, got %q", c.ExternalURL)
	}
	if c.PagesURL != "" {
		p, err := url.Parse(c.PagesURL)
		if err != nil || p.Hostname() == "" || p.Path != "" || p.Scheme != "http" && p.Scheme != "https" {
			return c, fmt.Errorf("GITNESS_PAGES_URL must be an absolute address without a path, got %q", c.PagesURL)
		}
		if strings.EqualFold(p.Hostname(), ext.Hostname()) { // the scripts of the websites would have the sessions of gitness
			return c, errors.New("GITNESS_PAGES_URL must have another host than GITNESS_EXTERNAL_URL")
		}
	}
	c.ScionURL = strings.TrimRight(Env("GITNESS_SCION_URL", ext.Scheme+"://"+ext.Host), "/")
	for _, v := range EnvList("GITNESS_TRUSTED_PROXY") {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, err := netip.ParseAddr(v)
			if err != nil {
				return c, fmt.Errorf("GITNESS_TRUSTED_PROXY must have addresses or networks, got %q", v)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, p)
	}
	c.SSHHost = Env("GITNESS_SSH_HOST", ext.Hostname())
	if len(c.DBKeyBase) < 32 {
		return c, fmt.Errorf("GITNESS_DB_KEY_BASE needs at least 32 characters (db_key_base of gitlab-secrets.json for an existing GitLab, else: openssl rand -hex 64)")
	}
	return c, nil
}

// SSHURL is a project's SSH clone address, written like GitLab.
func (c Config) SSHURL(fullPath string) string {
	if c.SSHPublicPort == "22" {
		return "git@" + c.SSHHost + ":" + fullPath + ".git"
	}
	return "ssh://git@" + c.SSHHost + ":" + c.SSHPublicPort + "/" + fullPath + ".git"
}
