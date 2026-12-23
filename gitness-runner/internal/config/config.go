// Package config reads the runner's configuration, from environment variables only.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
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

	// SharedBuilds tells that BuildsDir is kept between the jobs, and shared by those that run together.
	SharedBuilds bool
	// HostConfig is merged in the HostConfig of the containers of the jobs.
	HostConfig map[string]any
	// AllowedImages and AllowedServices are patterns. Without any, everything is allowed.
	AllowedImages, AllowedServices []string

	// Environment is variables given to each job. Those of the job win.
	Environment                                       map[string]string
	PreBuildScript, PostBuildScript, PreSourcesScript string

	Kube Kube
	SSH  SSH
	// HelperDir has the runner for the other platforms, to copy it on the remote machines.
	HelperDir string
	VM        VM
	Custom    Custom
	Instance  Instance

	errs []error
}

// SSH is how to reach a machine.
type SSH struct {
	Host, Port, User, Password, IdentityFile, KnownHosts string
	Insecure                                             bool // any host key is accepted
	Timeout                                              time.Duration
}

// VM is the virtual machines of the virtualbox and of the parallels executors.
type VM struct {
	BaseName, BaseSnapshot, BaseFolder, TemplateName, StartType, TimeServer string
	DisableSnapshots                                                        bool
}

// Command is a program and its first arguments.
type Command struct {
	Exec    string
	Args    []string
	Timeout time.Duration
}

// Custom is the driver of the custom executor.
type Custom struct {
	Config, Prepare, Run, Cleanup Command
	KillTimeout                   time.Duration
}

// Instance is the machines created for the jobs, by the commands of the operator.
type Instance struct {
	Create, List, Remove, Ready string
	Max, Capacity, MaxUse, Idle int
	IdleTime, AcquireTimeout    time.Duration
	RemoveOnShutdown            bool
}

// Containers tells if the jobs run in the images that they ask for.
func (c Config) Containers() bool {
	switch c.Executor {
	case "docker", "docker-windows", "docker-autoscaler", "kubernetes":
		return true
	}
	return false
}

// Instances tells if the machines of the jobs are created on demand.
func (c Config) Instances() bool {
	return c.Executor == "instance" || c.Executor == "docker-autoscaler"
}

// PowerShell tells if the scripts are for PowerShell.
func (c Config) PowerShell() bool { return c.Shell == "pwsh" || c.Shell == "powershell" }

// Err is what can't be read in the environment.
func (c Config) Err() error { return errors.Join(c.errs...) }

// Kube is the configuration of the kubernetes executor.
type Kube struct {
	// Without a URL nor a kubeconfig file, it's the cluster the runner runs in, else the one of kubectl.
	URL, Token, CAFile, Kubeconfig, Context, Namespace string

	ServiceAccount, CacheClaim, RuntimeClass, PriorityClass string
	NodeSelector, Labels, Annotations                       map[string]string
	Tolerations                                             []Toleration
	PullSecrets                                             []string
	// PodSpec is merged in the spec of the pods.
	PodSpec    map[string]any
	PodTimeout time.Duration
	// Resources is the requests and the limits, by the end of their variable: CPU_REQUEST, SERVICE_MEMORY_LIMIT...
	Resources map[string]Resource
	// Regular expressions of what the variables KUBERNETES_*_OVERWRITE of a job can ask for.
	NamespaceAllowed, ServiceAccountAllowed, NodeSelectorAllowed string
}

// Resource is a quantity, and the most that a job can ask for instead.
type Resource struct{ Value, Max string }

// Toleration lets the pods run on tainted nodes.
type Toleration struct {
	Key      string `json:"key,omitempty"`
	Operator string `json:"operator"`
	Value    string `json:"value,omitempty"`
	Effect   string `json:"effect,omitempty"`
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

func envMap(name string) map[string]string {
	out := map[string]string{}
	for _, kv := range envList(name, "") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func (c *Config) envJSON(name string, out any) {
	if v := env(name, ""); v != "" {
		if err := json.Unmarshal([]byte(v), out); err != nil {
			c.errs = append(c.errs, fmt.Errorf("%s isn't a JSON object: %w", name, err))
		}
	}
}

// envCommand reads a program, its arguments (a JSON list, or words) and its timeout.
func (c *Config) envCommand(name string) Command {
	out := Command{Exec: env(name+"_EXEC", ""), Timeout: envSeconds(name+"_EXEC_TIMEOUT", 3600)}
	if args := env(name+"_ARGS", ""); !strings.HasPrefix(args, "[") {
		out.Args = strings.Fields(args)
	} else if err := json.Unmarshal([]byte(args), &out.Args); err != nil {
		c.errs = append(c.errs, fmt.Errorf("%s_ARGS isn't a JSON list: %w", name, err))
	}
	return out
}

// tolerations reads key=value:effect, where the value and the effect can be missing.
func tolerations(list []string) []Toleration {
	var out []Toleration
	for _, text := range list {
		head, effect, _ := strings.Cut(text, ":")
		key, value, equal := strings.Cut(head, "=")
		t := Toleration{Key: key, Operator: "Exists", Effect: effect}
		if equal && value != "" {
			t.Operator, t.Value = "Equal", value
		}
		out = append(out, t)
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
		Shell:           env("GITNESS_RUNNER_SHELL", defaultShell),
		ServicesTimeout: envSeconds("GITNESS_RUNNER_SERVICES_TIMEOUT", 30),
		DockerHost:      env("DOCKER_HOST", defaultDocker),

		AllowedImages:    envList("GITNESS_RUNNER_ALLOWED_IMAGES", ""),
		AllowedServices:  envList("GITNESS_RUNNER_ALLOWED_SERVICES", ""),
		PreSourcesScript: env("GITNESS_RUNNER_PRE_GET_SOURCES_SCRIPT", ""),
		PreBuildScript:   env("GITNESS_RUNNER_PRE_BUILD_SCRIPT", ""),
		PostBuildScript:  env("GITNESS_RUNNER_POST_BUILD_SCRIPT", ""),

		Kube: Kube{
			URL:                   strings.TrimRight(env("GITNESS_RUNNER_KUBERNETES_URL", ""), "/"),
			Token:                 env("GITNESS_RUNNER_KUBERNETES_TOKEN", ""),
			CAFile:                env("GITNESS_RUNNER_KUBERNETES_CA_FILE", ""),
			Kubeconfig:            env("GITNESS_RUNNER_KUBERNETES_KUBECONFIG", ""),
			Context:               env("GITNESS_RUNNER_KUBERNETES_CONTEXT", ""),
			Namespace:             env("GITNESS_RUNNER_KUBERNETES_NAMESPACE", ""),
			ServiceAccount:        env("GITNESS_RUNNER_KUBERNETES_SERVICE_ACCOUNT", ""),
			CacheClaim:            env("GITNESS_RUNNER_KUBERNETES_CACHE_CLAIM", ""),
			RuntimeClass:          env("GITNESS_RUNNER_KUBERNETES_RUNTIME_CLASS", ""),
			PriorityClass:         env("GITNESS_RUNNER_KUBERNETES_PRIORITY_CLASS", ""),
			NodeSelector:          envMap("GITNESS_RUNNER_KUBERNETES_NODE_SELECTOR"),
			Labels:                envMap("GITNESS_RUNNER_KUBERNETES_POD_LABELS"),
			Annotations:           envMap("GITNESS_RUNNER_KUBERNETES_POD_ANNOTATIONS"),
			Tolerations:           tolerations(envList("GITNESS_RUNNER_KUBERNETES_TOLERATIONS", "")),
			PullSecrets:           envList("GITNESS_RUNNER_KUBERNETES_PULL_SECRETS", ""),
			PodTimeout:            envSeconds("GITNESS_RUNNER_KUBERNETES_POD_TIMEOUT", 300),
			Resources:             map[string]Resource{},
			NamespaceAllowed:      env("GITNESS_RUNNER_KUBERNETES_NAMESPACE_OVERWRITE_ALLOWED", ""),
			ServiceAccountAllowed: env("GITNESS_RUNNER_KUBERNETES_SERVICE_ACCOUNT_OVERWRITE_ALLOWED", ""),
			NodeSelectorAllowed:   env("GITNESS_RUNNER_KUBERNETES_NODE_SELECTOR_OVERWRITE_ALLOWED", ""),
		},
		SSH: SSH{
			Host:         env("GITNESS_RUNNER_SSH_HOST", ""),
			Port:         env("GITNESS_RUNNER_SSH_PORT", "22"),
			User:         env("GITNESS_RUNNER_SSH_USER", "root"),
			Password:     env("GITNESS_RUNNER_SSH_PASSWORD", ""),
			IdentityFile: env("GITNESS_RUNNER_SSH_IDENTITY_FILE", ""),
			KnownHosts:   env("GITNESS_RUNNER_SSH_KNOWN_HOSTS_FILE", filepath.Join(home, ".ssh", "known_hosts")),
			Insecure:     envBool("GITNESS_RUNNER_SSH_DISABLE_STRICT_HOST_KEY_CHECKING", false),
			Timeout:      envSeconds("GITNESS_RUNNER_SSH_TIMEOUT", 180),
		},
		HelperDir: env("GITNESS_RUNNER_HELPER_DIR", "/usr/share/gitness-runner"),
		VM: VM{
			BaseName:         env("GITNESS_RUNNER_VM_BASE_NAME", ""),
			BaseSnapshot:     env("GITNESS_RUNNER_VM_BASE_SNAPSHOT", ""),
			BaseFolder:       env("GITNESS_RUNNER_VM_BASE_FOLDER", ""),
			TemplateName:     env("GITNESS_RUNNER_VM_TEMPLATE_NAME", ""),
			StartType:        env("GITNESS_RUNNER_VM_START_TYPE", "headless"),
			TimeServer:       env("GITNESS_RUNNER_VM_TIME_SERVER", "time.apple.com"),
			DisableSnapshots: envBool("GITNESS_RUNNER_VM_DISABLE_SNAPSHOTS", false),
		},
		Instance: Instance{
			Create:           env("GITNESS_RUNNER_INSTANCE_CREATE_COMMAND", ""),
			List:             env("GITNESS_RUNNER_INSTANCE_LIST_COMMAND", ""),
			Remove:           env("GITNESS_RUNNER_INSTANCE_REMOVE_COMMAND", ""),
			Ready:            env("GITNESS_RUNNER_INSTANCE_READY_COMMAND", ""),
			Max:              max(1, envInt("GITNESS_RUNNER_INSTANCE_MAX", 1)),
			Capacity:         max(1, envInt("GITNESS_RUNNER_INSTANCE_CAPACITY", 1)),
			MaxUse:           envInt("GITNESS_RUNNER_INSTANCE_MAX_USE", 1),
			Idle:             envInt("GITNESS_RUNNER_INSTANCE_IDLE", 0),
			IdleTime:         envSeconds("GITNESS_RUNNER_INSTANCE_IDLE_TIME", 300),
			AcquireTimeout:   envSeconds("GITNESS_RUNNER_INSTANCE_ACQUIRE_TIMEOUT", 900),
			RemoveOnShutdown: envBool("GITNESS_RUNNER_INSTANCE_REMOVE_ON_SHUTDOWN", true),
		},
	}
	c.envJSON("GITNESS_RUNNER_ENVIRONMENT", &c.Environment)
	c.envJSON("GITNESS_RUNNER_DOCKER_HOST_CONFIG", &c.HostConfig)
	c.envJSON("GITNESS_RUNNER_KUBERNETES_POD_SPEC", &c.Kube.PodSpec)
	c.Custom = Custom{
		Config: c.envCommand("GITNESS_RUNNER_CUSTOM_CONFIG"), Prepare: c.envCommand("GITNESS_RUNNER_CUSTOM_PREPARE"),
		Run: c.envCommand("GITNESS_RUNNER_CUSTOM_RUN"), Cleanup: c.envCommand("GITNESS_RUNNER_CUSTOM_CLEANUP"),
		KillTimeout: envSeconds("GITNESS_RUNNER_CUSTOM_GRACEFUL_KILL_TIMEOUT", 600),
	}
	for _, of := range []string{"", "SERVICE_", "HELPER_"} {
		for _, what := range []string{"CPU", "MEMORY", "EPHEMERAL_STORAGE"} {
			for _, kind := range []string{"_REQUEST", "_LIMIT"} {
				name := of + what + kind
				c.Kube.Resources[name] = Resource{env("GITNESS_RUNNER_KUBERNETES_"+name, ""), env("GITNESS_RUNNER_KUBERNETES_"+name+"_OVERWRITE_MAX_ALLOWED", "")}
			}
		}
	}
	c.RunUntagged = envBool("GITNESS_RUNNER_RUN_UNTAGGED", len(c.Tags) == 0)
	c.CPUs, _ = strconv.ParseFloat(env("GITNESS_RUNNER_CPUS", "0"), 64)
	c.AllowedPullPolicies = envList("GITNESS_RUNNER_ALLOWED_PULL_POLICIES", strings.Join(c.PullPolicy, ","))
	builds, cache := "/builds", ""
	switch c.Executor {
	case "shell":
		builds, cache = filepath.ToSlash(filepath.Join(data, "builds")), filepath.ToSlash(filepath.Join(data, "cache"))
	case "ssh", "virtualbox", "parallels", "instance", "custom":
		builds, cache = "/var/tmp/gitness-runner/builds", "/var/tmp/gitness-runner/cache"
	case "docker-windows":
		builds = "C:/builds"
		if !c.PowerShell() {
			c.Shell = "powershell"
		}
	}
	if c.BuildsDir == "" {
		c.BuildsDir = builds
	}
	if c.CacheDir == "" {
		c.CacheDir = cache
	}
	c.SharedBuilds = c.Executor == "shell" || c.Executor == "ssh" || c.Executor == "instance"
	return c
}

// Platform is the platform told to the server.
func Platform() (goos, arch string) { return runtime.GOOS, runtime.GOARCH }
