// Package config reads the runner's configuration, from environment variables only.
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config is the whole configuration. Every variable has a default value.
type Config struct {
	URL, Token, RegistrationToken string
	// CloneURL replaces the address of the server in the containers of the jobs, when they can't reach URL.
	CloneURL                  string
	DataDir, Name             string
	Tags                      []string
	RunUntagged, Locked       bool
	MaxTimeout                int
	Concurrency               int
	CheckInterval             time.Duration
	ShutdownTimeout           time.Duration
	OutputLimit               int
	CAFile                    string
	MetricsAddr, OTELEndpoint string
	LogLevel, LogFormat       string

	Executor            string
	Image, HelperImage  string
	PullPolicy          []string
	AllowedPullPolicies []string
	Privileged          bool
	Volumes, ExtraHosts []string
	Network             string
	Memory              int64
	CPUs                float64
	// CacheDir is a directory of the host. Empty with docker: a named volume.
	CacheDir        string
	BuildsDir       string
	Shell           string
	ServicesTimeout time.Duration
	DockerHost      string

	Kube Kube
}

// Kube is the configuration of the kubernetes executor. Without a URL, it's the cluster the runner runs in.
type Kube struct {
	URL, Token, CAFile, Namespace, ServiceAccount, CacheClaim string
	NodeSelector                                              map[string]string
	PodTimeout                                                time.Duration
}

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func envInt(name string, fallback int) int {
	if n, err := strconv.Atoi(env(name, "")); err == nil {
		return n
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	switch strings.ToLower(env(name, "")) {
	case "true", "on", "yes", "1":
		return true
	case "false", "off", "no", "0":
		return false
	}
	return fallback
}

func envList(name, fallback string) []string {
	var out []string
	for v := range strings.SplitSeq(env(name, fallback), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envSeconds(name string, fallback int) time.Duration {
	return time.Duration(envInt(name, fallback)) * time.Second
}

// Bytes reads a size such as 512m, 2g, 2Gi or 1048576. It's 0 when it isn't one.
func Bytes(s string) int64 {
	s = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "b"), "i")
	unit := int64(1)
	if i := strings.IndexAny(s, "kmgt"); i >= 0 && i == len(s)-1 {
		unit = 1 << (10 * (strings.IndexByte("kmgt", s[i]) + 1))
		s = s[:i]
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n < 0 {
		return 0
	}
	return int64(n * float64(unit))
}

// Load reads the environment. version is the one of the binary, used for the default helper image.
func Load(version string) Config {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	data := env("GITNESS_RUNNER_DATA", filepath.Join(home, ".gitness-runner"))
	tag := version
	if tag == "dev" {
		tag = "latest"
	}
	c := Config{
		URL:               strings.TrimRight(env("GITNESS_URL", "http://localhost:8080"), "/"),
		Token:             env("GITNESS_RUNNER_TOKEN", ""),
		RegistrationToken: env("GITNESS_RUNNER_REGISTRATION_TOKEN", ""),
		CloneURL:          strings.TrimRight(env("GITNESS_RUNNER_CLONE_URL", ""), "/"),
		DataDir:           data,
		Name:              env("GITNESS_RUNNER_NAME", host),
		Tags:              envList("GITNESS_RUNNER_TAGS", ""),
		Locked:            envBool("GITNESS_RUNNER_LOCKED", false),
		MaxTimeout:        envInt("GITNESS_RUNNER_MAX_TIMEOUT", 0),
		Concurrency:       max(1, envInt("GITNESS_RUNNER_CONCURRENCY", 1)),
		CheckInterval:     max(time.Second, envSeconds("GITNESS_RUNNER_CHECK_INTERVAL", 3)),
		ShutdownTimeout:   envSeconds("GITNESS_RUNNER_SHUTDOWN_TIMEOUT", 3600),
		OutputLimit:       envInt("GITNESS_RUNNER_OUTPUT_LIMIT", 4096) << 10,
		CAFile:            env("GITNESS_RUNNER_TLS_CA_FILE", ""),
		MetricsAddr:       env("GITNESS_RUNNER_METRICS_ADDR", ":9252"),
		OTELEndpoint:      strings.TrimRight(env("GITNESS_OTEL_ENDPOINT", ""), "/"),
		LogLevel:          env("LOG_LEVEL", "info"),
		LogFormat:         env("LOG_FORMAT", "json"),

		Executor:        strings.ToLower(env("GITNESS_RUNNER_EXECUTOR", "docker")),
		Image:           env("GITNESS_RUNNER_IMAGE", "alpine:3.22"),
		HelperImage:     env("GITNESS_RUNNER_HELPER_IMAGE", "gitness-runner:"+tag),
		PullPolicy:      envList("GITNESS_RUNNER_PULL_POLICY", "if-not-present"),
		Privileged:      envBool("GITNESS_RUNNER_PRIVILEGED", false),
		Volumes:         envList("GITNESS_RUNNER_VOLUMES", ""),
		ExtraHosts:      envList("GITNESS_RUNNER_EXTRA_HOSTS", ""),
		Network:         env("GITNESS_RUNNER_NETWORK", ""),
		Memory:          Bytes(env("GITNESS_RUNNER_MEMORY", "")),
		CacheDir:        env("GITNESS_RUNNER_CACHE_DIR", ""),
		BuildsDir:       env("GITNESS_RUNNER_BUILDS_DIR", ""),
		Shell:           env("GITNESS_RUNNER_SHELL", "bash"),
		ServicesTimeout: envSeconds("GITNESS_RUNNER_SERVICES_TIMEOUT", 30),
		DockerHost:      env("DOCKER_HOST", "unix:///var/run/docker.sock"),

		Kube: Kube{
			URL:            strings.TrimRight(env("GITNESS_RUNNER_KUBERNETES_URL", ""), "/"),
			Token:          env("GITNESS_RUNNER_KUBERNETES_TOKEN", ""),
			CAFile:         env("GITNESS_RUNNER_KUBERNETES_CA_FILE", ""),
			Namespace:      env("GITNESS_RUNNER_KUBERNETES_NAMESPACE", ""),
			ServiceAccount: env("GITNESS_RUNNER_KUBERNETES_SERVICE_ACCOUNT", ""),
			CacheClaim:     env("GITNESS_RUNNER_KUBERNETES_CACHE_CLAIM", ""),
			NodeSelector:   map[string]string{},
			PodTimeout:     envSeconds("GITNESS_RUNNER_KUBERNETES_POD_TIMEOUT", 300),
		},
	}
	c.RunUntagged = envBool("GITNESS_RUNNER_RUN_UNTAGGED", len(c.Tags) == 0)
	c.CPUs, _ = strconv.ParseFloat(env("GITNESS_RUNNER_CPUS", "0"), 64)
	c.AllowedPullPolicies = envList("GITNESS_RUNNER_ALLOWED_PULL_POLICIES", strings.Join(c.PullPolicy, ","))
	for _, kv := range envList("GITNESS_RUNNER_KUBERNETES_NODE_SELECTOR", "") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			c.Kube.NodeSelector[k] = v
		}
	}
	if c.Executor == "shell" {
		if c.BuildsDir == "" {
			c.BuildsDir = filepath.Join(data, "builds")
		}
		if c.CacheDir == "" {
			c.CacheDir = filepath.Join(data, "cache")
		}
	} else if c.BuildsDir == "" {
		c.BuildsDir = "/builds"
	}
	return c
}

// Platform is the platform told to the server.
func Platform() (goos, arch string) { return runtime.GOOS, runtime.GOARCH }
