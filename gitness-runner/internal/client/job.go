package client

import (
	"encoding/json"

	"gitness-runner/internal/vars"
)

// Job is the answer of POST /jobs/request.
type Job struct {
	ID            int64           `json:"id"`
	Token         string          `json:"token"`
	AllowGitFetch bool            `json:"allow_git_fetch"`
	JobInfo       JobInfo         `json:"job_info"`
	GitInfo       GitInfo         `json:"git_info"`
	RunnerInfo    RunnerInfo      `json:"runner_info"`
	Variables     []vars.Variable `json:"variables"`
	Steps         []Step          `json:"steps"`
	Hooks         []Hook          `json:"hooks"`
	Image         Image           `json:"image"`
	Services      []Service       `json:"services"`
	Artifacts     []Artifact      `json:"artifacts"`
	Cache         []Cache         `json:"cache"`
	Credentials   []Credential    `json:"credentials"`
	Dependencies  []Dependency    `json:"dependencies"`
	Features      Features        `json:"features"`
}

// JobInfo tells which job it is.
type JobInfo struct {
	Name            string `json:"name"`
	Stage           string `json:"stage"`
	ProjectID       int64  `json:"project_id"`
	ProjectName     string `json:"project_name"`
	ProjectFullPath string `json:"project_full_path"`
}

// GitInfo is what to check out.
type GitInfo struct {
	RepoURL      string   `json:"repo_url"`
	Ref          string   `json:"ref"`
	Sha          string   `json:"sha"`
	RefType      string   `json:"ref_type"`
	Refspecs     []string `json:"refspecs"`
	Depth        int      `json:"depth"`
	ObjectFormat string   `json:"repo_object_format"`
}

// RunnerInfo has the timeout of the job, in seconds.
type RunnerInfo struct {
	Timeout int `json:"timeout"`
}

// Step is a script: script, release or after_script.
type Step struct {
	Name         string   `json:"name"`
	Script       []string `json:"script"`
	Timeout      int      `json:"timeout"`
	When         string   `json:"when"`
	AllowFailure bool     `json:"allow_failure"`
}

// Hook is a script run around the sources.
type Hook struct {
	Name   string   `json:"name"`
	Script []string `json:"script"`
}

// Image is a container image and its options.
type Image struct {
	Name         string       `json:"name"`
	Entrypoint   []string     `json:"entrypoint"`
	PullPolicy   []string     `json:"pull_policy"`
	ExecutorOpts ExecutorOpts `json:"executor_opts"`
}

// ExecutorOpts is image:docker and image:kubernetes.
type ExecutorOpts struct {
	Docker struct {
		Platform string `json:"platform"`
		User     any    `json:"user"`
	} `json:"docker"`
	Kubernetes struct {
		User any `json:"user"`
	} `json:"kubernetes"`
}

// UnmarshalJSON takes the empty list that some servers send instead of an empty object.
func (o *ExecutorOpts) UnmarshalJSON(b []byte) error {
	type plain ExecutorOpts
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	return json.Unmarshal(b, (*plain)(o))
}

// Service is a container next to the job's.
type Service struct {
	Image
	Alias     string          `json:"alias"`
	Command   []string        `json:"command"`
	Variables []vars.Variable `json:"variables"`
}

// Artifact is files to upload after the job.
type Artifact struct {
	Name      string   `json:"name"`
	Untracked bool     `json:"untracked"`
	Paths     []string `json:"paths"`
	Exclude   []string `json:"exclude"`
	When      string   `json:"when"`
	ExpireIn  string   `json:"expire_in"`
	Type      string   `json:"artifact_type"`
	Format    string   `json:"artifact_format"`
}

// Cache is files kept from a job to the next ones.
type Cache struct {
	Key          string   `json:"key"`
	Untracked    bool     `json:"untracked"`
	Paths        []string `json:"paths"`
	Policy       string   `json:"policy"`
	When         string   `json:"when"`
	FallbackKeys []string `json:"fallback_keys"`
}

// Credential is an access to a registry.
type Credential struct {
	Type     string `json:"type"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Dependency is a job whose artifacts are downloaded.
type Dependency struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Token         string `json:"token"`
	ArtifactsFile *struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
	} `json:"artifacts_file"`
}

// Features is what the server asks to the runner.
type Features struct {
	TokenMaskPrefixes []string `json:"token_mask_prefixes"`
}
