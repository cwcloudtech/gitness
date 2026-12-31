package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
)

// The version of GitLab whose jobs, runners and clients gitness stands for.
const (
	gitlabVersion  = "19.8.0"
	gitlabRevision = "gitness"
)

// ciVar is a variable of a job, in the form the runners read.
type ciVar struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Public bool   `json:"public"`
	Masked bool   `json:"masked"`
	File   bool   `json:"file,omitempty"`
	Raw    bool   `json:"raw,omitempty"`

	vault bool // the value is still a path in Vault
}

type varList []ciVar

func (l *varList) add(kv ...string) {
	for i := 0; i < len(kv); i += 2 {
		*l = append(*l, ciVar{Key: kv[i], Value: kv[i+1], Public: true}) // #nosec G602 -- called with pairs
	}
}

func (l *varList) secret(key, value string) {
	*l = append(*l, ciVar{Key: key, Value: value, Masked: true})
}

func (l varList) hash() map[string]string {
	m := make(map[string]string, len(l))
	for _, v := range l {
		m[v.Key] = v.Value
	}
	return m
}

// expanded replaces the variables used in the others, like GitLab does for the runners: the
// unknown ones, the files and the raw ones are left as they are written.
func (l varList) expanded() varList {
	last := map[string]int{}
	for i, v := range l {
		last[v.Key] = i
	}
	out := slices.Clone(l)
	state := make([]int, len(l))
	var visit func(i int) bool
	visit = func(i int) bool {
		if state[i] != 0 {
			return state[i] == 2
		}
		state[i] = 1
		v := &out[i]
		if v.Raw || !strings.ContainsAny(v.Value, "$%") {
			state[i] = 2
			return true
		}
		vars := map[string]string{}
		for _, m := range varName.FindAllString(v.Value, -1) {
			name := strings.Trim(m, "${}%")
			j, ok := last[name]
			if !ok || j == i {
				continue
			}
			if !visit(j) {
				return false // a circle: nothing is replaced
			}
			if !out[j].File && !out[j].Raw {
				vars[name] = out[j].Value
			}
		}
		v.Value = ci.Expand(v.Value, vars, true)
		state[i] = 2
		return true
	}
	for i := range out {
		if !visit(i) {
			return l
		}
	}
	return out
}

var varName = regexp.MustCompile(`\$[a-zA-Z_]\w*|\$\{[a-zA-Z_]\w*\}|%[a-zA-Z_]\w*%`)

// ciRun is a pipeline and what its jobs need to know. The lists are read once.
type ciRun struct {
	s        *API
	project  *core.Project
	pipe     *pipeline
	user     *core.User
	mr       *mergeRequest
	mrDiffID int64
	mrExtra  varList
	commit   *gitx.Commit
	config   string
	// given are the variables of the pipeline and of its schedule.
	given    varList
	base     varList // project and pipeline
	instance []variable
	groups   [][]variable
	own      []variable
	loaded   bool
	tagNote  *string
	schedule string
	upstream varList
	trigger  string
}

func (r *ciRun) load(ctx context.Context) error {
	if r.loaded {
		return nil
	}
	r.loaded = true
	s, p := r.s, r.project
	var err error
	if r.instance, err = s.InstanceVariables(ctx); err != nil {
		return err
	}
	for _, id := range p.TraversalIDs {
		list, err := s.Variables(ctx, "group_id", id)
		if err != nil {
			return err
		}
		r.groups = append(r.groups, list)
	}
	if r.own, err = s.Variables(ctx, "project_id", p.ID); err != nil {
		return err
	}
	if r.commit == nil {
		if c, err := s.Repo(p).CommitByRev(ctx, r.pipe.SHA); err == nil {
			r.commit = &c
		}
	}
	if r.pipe.MergeRequestID != nil && r.mr == nil {
		if r.mr, err = s.mergeByID(ctx, *r.pipe.MergeRequestID); err != nil {
			return err
		}
	}
	if r.mr != nil {
		if err := r.loadMerge(ctx); err != nil {
			return err
		}
	}
	if err := r.predefine(ctx); err != nil {
		return err
	}
	return nil
}

func (r *ciRun) loadMerge(ctx context.Context) error {
	s, m := r.s, r.mr
	type extra struct {
		DiffID    int64
		Milestone *string
		Assignees []string
		Labels    []string
	}
	x, err := core.Row[extra](ctx, s.Pool, `SELECT coalesce(m.latest_merge_request_diff_id, 0) AS diff_id, (SELECT title FROM milestones WHERE id = m.milestone_id) AS milestone,
		ARRAY(SELECT u.username::text FROM merge_request_assignees a JOIN users u ON u.id = a.user_id WHERE a.merge_request_id = m.id ORDER BY a.id) AS assignees,
		ARRAY(SELECT l.title::text FROM label_links k JOIN labels l ON l.id = k.label_id WHERE k.target_type = 'MergeRequest' AND k.target_id = m.id ORDER BY l.title) AS labels FROM merge_requests m WHERE m.id = $1`, m.ID)
	if err != nil || x == nil {
		return err
	}
	target, err := s.ProjectByID(ctx, m.ProjectID)
	if err != nil || target == nil {
		return err
	}
	protected, err := s.ProtectedRef(ctx, target, m.TargetBranch, false)
	if err != nil {
		return err
	}
	description := core.Deref(m.Description)
	cut := len([]rune(description)) > 2700
	if cut {
		description = string([]rune(description)[:2700])
	}
	l := &r.mrExtra
	*l = nil
	l.add("CI_MERGE_REQUEST_EVENT_TYPE", "detached", "CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", core.Deref(r.pipe.SourceSHA), "CI_MERGE_REQUEST_TARGET_BRANCH_SHA", core.Deref(r.pipe.TargetSHA),
		"CI_MERGE_REQUEST_DIFF_ID", fmt.Sprint(x.DiffID), "CI_MERGE_REQUEST_DIFF_BASE_SHA", core.Deref(m.BaseSHA), "CI_MERGE_REQUEST_PIPELINE_BASE_SHA", core.Deref(m.BaseSHA),
		"CI_MERGE_REQUEST_ID", fmt.Sprint(m.ID), "CI_MERGE_REQUEST_IID", fmt.Sprint(m.IID), "CI_MERGE_REQUEST_REF_PATH", fmt.Sprintf("refs/merge-requests/%d/head", m.IID), "CI_MERGE_REQUEST_PROJECT_ID", fmt.Sprint(target.ID),
		"CI_MERGE_REQUEST_PROJECT_PATH", target.FullPath, "CI_MERGE_REQUEST_PROJECT_URL", s.WebURL("%s", target.FullPath), "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", m.TargetBranch, "CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED", fmt.Sprint(protected),
		"CI_MERGE_REQUEST_TITLE", m.Title, "CI_MERGE_REQUEST_DRAFT", fmt.Sprint(m.Draft), "CI_MERGE_REQUEST_TITLE_WITHOUT_DRAFT", undraft(m.Title), "CI_MERGE_REQUEST_DESCRIPTION", description, "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED", fmt.Sprint(cut))
	if n := len(x.Assignees); n == 1 {
		l.add("CI_MERGE_REQUEST_ASSIGNEES", x.Assignees[0])
	} else if n > 1 {
		l.add("CI_MERGE_REQUEST_ASSIGNEES", strings.Join(x.Assignees[:n-1], ", ")+", and "+x.Assignees[n-1])
	}
	if x.Milestone != nil {
		l.add("CI_MERGE_REQUEST_MILESTONE", *x.Milestone)
	}
	if len(x.Labels) > 0 {
		l.add("CI_MERGE_REQUEST_LABELS", strings.Join(x.Labels, ","))
	}
	l.add("CI_MERGE_REQUEST_SQUASH_ON_MERGE", fmt.Sprint(m.Squash))
	src, err := s.ProjectByID(ctx, core.Deref(m.SourceProjectID))
	if err != nil || src == nil {
		return err
	}
	protected, err = s.ProtectedRef(ctx, src, m.SourceBranch, false)
	l.add("CI_MERGE_REQUEST_SOURCE_PROJECT_ID", fmt.Sprint(src.ID), "CI_MERGE_REQUEST_SOURCE_PROJECT_PATH", src.FullPath, "CI_MERGE_REQUEST_SOURCE_PROJECT_URL", s.WebURL("%s", src.FullPath),
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", m.SourceBranch, "CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED", fmt.Sprint(protected))
	return err
}

func topPath(p string) string {
	top, _, _ := strings.Cut(p, "/")
	return top
}

// sourceRef is the branch of a merge request, else the reference of the pipeline.
func (r *ciRun) sourceRef() string {
	if r.mr != nil {
		return r.mr.SourceBranch
	}
	return r.pipe.Ref
}

func (r *ciRun) refPath() string {
	if r.pipe.Tag {
		return "refs/tags/" + r.pipe.Ref
	}
	return "refs/heads/" + r.sourceRef()
}

// configPath is the name of the configuration file.
func (r *ciRun) configPath() string {
	if r.config != "" {
		return r.config
	}
	if p := strings.TrimSpace(core.Deref(r.project.CiConfigPath)); p != "" {
		return p
	}
	return ci.DefaultNames[1]
}

const maxCommitMessage = 100_000

func cutBytes(s string) string {
	if len(s) > maxCommitMessage {
		return strings.ToValidUTF8(s[:maxCommitMessage], "")
	}
	return s
}

// predefine makes the variables of the server, of the project and of the pipeline.
func (r *ciRun) predefine(ctx context.Context) error {
	s, p, pipe := r.s, r.project, r.pipe
	l := varList{}
	ext, err := url.Parse(s.Cfg.ExternalURL)
	if err != nil {
		return err
	}
	port := ext.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[ext.Scheme]
	}
	type extra struct {
		Topics   []string
		Label    *string
		Strategy *int
	}
	x, err := core.Row[extra](ctx, s.Pool, `SELECT ARRAY(SELECT t.name::text FROM project_topics k JOIN topics t ON t.id = k.topic_id WHERE k.project_id = p.id ORDER BY k.id LIMIT 20) AS topics,
		external_authorization_classification_label AS label, (SELECT deploy_strategy FROM project_auto_devops WHERE project_id = p.id) AS strategy FROM projects p WHERE p.id = $1`, p.ID)
	if err != nil {
		return err
	}
	if x == nil {
		x = &extra{}
	}
	var languages []string // the first five, like GitLab
	for _, l := range s.languages(ctx, p) {
		if len(languages) < 5 {
			languages = append(languages, l.Name)
		}
	}
	v := strings.Split(gitlabVersion, ".")
	branch := s.Repo(p).DefaultBranch(ctx)
	l.add("CI", "true", "GITLAB_CI", "true", "CI_SERVER_FQDN", ext.Host, "CI_SERVER_URL", s.Cfg.ExternalURL, "CI_SERVER_HOST", ext.Hostname(), "CI_SERVER_PORT", port, "CI_SERVER_PROTOCOL", ext.Scheme,
		"CI_SERVER_SHELL_SSH_HOST", s.Cfg.SSHHost, "CI_SERVER_SHELL_SSH_PORT", s.Cfg.SSHPublicPort, "CI_SERVER_NAME", "GitLab", "CI_SERVER_VERSION", gitlabVersion, "CI_SERVER_VERSION_MAJOR", v[0], "CI_SERVER_VERSION_MINOR", v[1], "CI_SERVER_VERSION_PATCH", v[2],
		"CI_SERVER_REVISION", gitlabRevision, "GITLAB_FEATURES", "", "CI_PROJECT_ID", fmt.Sprint(p.ID), "CI_PROJECT_NAME", p.Path, "CI_PROJECT_TITLE", p.Name, "CI_PROJECT_DESCRIPTION", core.Deref(p.Description),
		"CI_PROJECT_TOPICS", strings.ToLower(strings.Join(x.Topics, ",")), "CI_PROJECT_PATH", p.FullPath, "CI_PROJECT_PATH_SLUG", ci.Slug(p.FullPath), "CI_PROJECT_NAMESPACE", p.NamespacePath, "CI_PROJECT_NAMESPACE_SLUG", ci.Slug(p.NamespacePath),
		"CI_PROJECT_NAMESPACE_ID", fmt.Sprint(p.NamespaceID), "CI_PROJECT_ROOT_NAMESPACE", topPath(p.FullPath), "CI_PROJECT_ROOT_NAMESPACE_SLUG", ci.Slug(topPath(p.FullPath)), "CI_PROJECT_URL", s.WebURL("%s", p.FullPath),
		"CI_PROJECT_VISIBILITY", core.VisibilityName(p.VisibilityLevel), "CI_PROJECT_REPOSITORY_LANGUAGES", strings.ToLower(strings.Join(languages, ",")), "CI_PROJECT_CLASSIFICATION_LABEL", core.Deref(x.Label),
		"CI_DEFAULT_BRANCH", branch, "CI_DEFAULT_BRANCH_SLUG", ci.Slug(branch), "CI_CONFIG_PATH", r.configPath())
	if reg, err := s.projectRegistry(ctx, p); err == nil && reg != "" {
		l.add("CI_REGISTRY", reg, "CI_REGISTRY_IMAGE", reg+"/"+strings.ToLower(p.FullPath))
	}
	if host, _ := s.pagesPath(p.FullPath); host != "" {
		root, _ := url.Parse(s.Cfg.PagesURL)
		l.add("CI_PAGES_DOMAIN", root.Host, "CI_PAGES_HOSTNAME", host, "CI_PAGES_URL", s.pagesURL(p.FullPath, ""))
	}
	if p.AutoDevops != nil && *p.AutoDevops {
		l.add("AUTO_DEVOPS_EXPLICITLY_ENABLED", "1")
	}
	if core.Deref(pipe.ConfigSource) == configAutoDevOps {
		switch core.Deref(x.Strategy) {
		case 1:
			l.add("STAGING_ENABLED", "1", "INCREMENTAL_ROLLOUT_MODE", "manual")
		case 2:
			l.add("INCREMENTAL_ROLLOUT_MODE", "timed")
		}
	}
	l.add("CI_API_V4_URL", s.Cfg.ExternalURL+"/api/v4", "CI_API_GRAPHQL_URL", s.Cfg.ExternalURL+"/api/graphql", "CI_TEMPLATE_REGISTRY_HOST", "registry.gitlab.com")

	if pipe.IID > 0 {
		l.add("CI_PIPELINE_IID", fmt.Sprint(pipe.IID))
	}
	l.add("CI_PIPELINE_SOURCE", pipe.source(), "CI_PIPELINE_CREATED_AT", pipe.CreatedAt.UTC().Format(time.RFC3339))
	if pipe.Name != nil {
		l.add("CI_PIPELINE_NAME", *pipe.Name)
	}
	if pipe.PipelineScheduleID != nil {
		l.add("CI_PIPELINE_SCHEDULE_DESCRIPTION", r.schedule)
	}
	l.add("CI_CONFIG_REF_URI", ext.Host+"/"+p.FullPath+"//"+r.configPath()+"@"+r.refPath(),
		"CI_COMMIT_SHA", pipe.SHA, "CI_COMMIT_SHORT_SHA", pipe.SHA[:min(8, len(pipe.SHA))], "CI_COMMIT_BEFORE_SHA", pipe.BeforeSHA, "CI_COMMIT_REF_NAME", r.sourceRef(), "CI_COMMIT_REF_SLUG", ci.Slug(r.sourceRef()))
	isBranch := !pipe.Tag && pipe.MergeRequestID == nil
	if isBranch {
		l.add("CI_COMMIT_BRANCH", pipe.Ref)
		if pipe.Ref != branch {
			if base := s.Repo(p).MergeBase(ctx, pipe.SHA, "refs/heads/"+branch); base != "" {
				l.add("CI_COMMIT_DEFAULT_BRANCH_BASE_SHA", base)
			}
		}
	}
	if c := r.commit; c != nil {
		title, body, _ := strings.Cut(c.Message, "\n")
		l.add("CI_COMMIT_MESSAGE", cutBytes(c.Message), "CI_COMMIT_MESSAGE_IS_TRUNCATED", fmt.Sprint(len(c.Message) > maxCommitMessage), "CI_COMMIT_TITLE", cutBytes(title), "CI_COMMIT_DESCRIPTION", cutBytes(strings.TrimPrefix(body, "\n")))
	}
	l.add("CI_COMMIT_REF_PROTECTED", fmt.Sprint(pipe.Protected))
	if c := r.commit; c != nil {
		l.add("CI_COMMIT_TIMESTAMP", c.CommittedDate.Format(time.RFC3339), "CI_COMMIT_AUTHOR", c.AuthorName+" <"+c.AuthorEmail+">")
		login, err := core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT u.username FROM users u LEFT JOIN emails e ON e.user_id = u.id AND e.confirmed_at IS NOT NULL WHERE lower(u.email) = lower($1) OR lower(e.email) = lower($1) LIMIT 1), '')`, c.AuthorEmail)
		if err != nil {
			return err
		}
		if login != "" {
			l.add("CI_COMMIT_USER_LOGIN", login)
		}
	}
	if pipe.Tag {
		note := strings.TrimSpace(s.Repo(p).TagMessage(ctx, pipe.Ref))
		l.add("CI_COMMIT_TAG", pipe.Ref, "CI_COMMIT_TAG_MESSAGE", cutBytes(note))
	}
	l = append(l, r.mrExtra...)
	l = append(l, r.upstream...)
	if pipe.Source != pipelineSources["parent_pipeline"] || r.mr != nil {
		refs, err := core.Col[string](ctx, s.Pool, `SELECT ro.path || '!' || m.iid FROM merge_requests m JOIN routes ro ON ro.source_type = 'Project' AND ro.source_id = m.target_project_id
			WHERE m.source_project_id = $1 AND m.source_branch = $2 AND m.state_id = 1 AND ($3 OR m.id = $4) ORDER BY m.id DESC LIMIT 4`, p.ID, r.sourceRef(), isBranch, core.Deref(pipe.MergeRequestID))
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			l.add("CI_OPEN_MERGE_REQUESTS", strings.Join(refs, ","))
		}
	}
	r.base = l
	return nil
}

// secrets are the variables of the instance, of the groups and of the project which a job
// may see: the last one of a name wins.
func (r *ciRun) secrets(environment string) varList {
	var out varList
	add := func(list []variable) {
		type ranked struct {
			v    variable
			rank int
		}
		var ok []ranked
		for _, v := range list {
			if (v.Protected || v.Vault) && !r.pipe.Protected {
				continue
			}
			rank := 0
			switch scope := v.EnvironmentScope; {
			case scope == "*" || scope == "":
			case environment == "" || !core.WildcardMatch(scope, environment):
				continue
			case scope == environment:
				rank = 1 << 20
			default:
				rank = len(scope)
			}
			ok = append(ok, ranked{v, rank})
		}
		slices.SortStableFunc(ok, func(a, b ranked) int { return a.rank - b.rank })
		for _, x := range ok {
			out = append(out, ciVar{Key: x.v.Key, Value: x.v.Value, Masked: x.v.Masked, File: x.v.VariableType == 2, Raw: x.v.Raw || x.v.Vault, vault: x.v.Vault})
		}
	}
	add(r.instance)
	for _, g := range r.groups {
		add(g)
	}
	add(r.own)
	return out
}

// jobInfo is a job which may not be in the database yet.
type jobInfo struct {
	Name, Stage string
	Manual      bool
	Tags        []string
	Options     opts
	YAML        []yamlVar
	Environment string
	Runner      varList
	Dotenv      varList
	Own         varList
	User        *core.User
	Trace       varList
	Tier        string
	URL         string
}

var groupName = regexp.MustCompile(`([\s:]+((\[.*\])|(\d+[\s:/\\]+\d+))){1,3}\s*\z`)

// groupOf is the name of a job without what makes it one of a series.
func groupOf(name string) string { return strings.TrimSpace(groupName.ReplaceAllString(name, "")) }

// vars are the variables of a job, in GitLab's order: the last one of a name wins.
func (r *ciRun) vars(ctx context.Context, j jobInfo) (varList, error) {
	if err := r.load(ctx); err != nil {
		return nil, err
	}
	l := varList{}
	if j.Name != "" {
		l.add("CI_JOB_NAME", j.Name, "CI_JOB_NAME_SLUG", ci.Slug(j.Name), "CI_JOB_GROUP_NAME", groupOf(j.Name), "CI_JOB_STAGE", j.Stage)
		if j.Manual {
			l.add("CI_JOB_MANUAL", "true")
		}
		tags := make([]string, len(j.Tags))
		for i, t := range j.Tags {
			raw, _ := json.Marshal(t)
			tags[i] = string(raw)
		}
		l.add("CI_JOB_TAGS", "["+strings.Join(tags, ", ")+"]")
	}
	if r.pipe.TriggerID != nil {
		l.add("CI_PIPELINE_TRIGGERED", "true", "CI_TRIGGER_SHORT_TOKEN", r.trigger)
	}
	if n := j.Options.int("instance", 0); n > 0 {
		total := j.Options.at("parallel").int("total", 0)
		if total == 0 {
			total = j.Options.int("parallel", 1)
		}
		l.add("CI_NODE_INDEX", fmt.Sprint(n), "CI_NODE_TOTAL", fmt.Sprint(total))
	} else {
		l.add("CI_NODE_TOTAL", "1")
	}
	if j.Environment != "" {
		action := j.Options.at("environment").str("action")
		if action == "" {
			action = "start"
		}
		l.add("CI_ENVIRONMENT_NAME", j.Environment, "CI_ENVIRONMENT_ACTION", action, "CI_ENVIRONMENT_TIER", j.Tier)
		if j.URL != "" {
			l.add("CI_ENVIRONMENT_URL", j.URL)
		}
	}
	l = append(l, r.base...)
	l = append(l, j.Trace...)
	l = append(l, j.Runner...)
	for _, v := range j.YAML {
		l = append(l, ciVar{Key: v.Key, Value: v.text(), Public: true, Raw: v.Raw})
	}
	if u := j.User; u != nil {
		l.add("GITLAB_USER_ID", fmt.Sprint(u.ID), "GITLAB_USER_EMAIL", u.Email, "GITLAB_USER_LOGIN", u.Username, "GITLAB_USER_NAME", u.Name)
	}
	l = append(l, j.Dotenv...)
	l = append(l, r.secrets(j.Environment)...)
	l = append(l, r.given...)
	l = append(l, j.Own...)
	return l, nil
}

// environmentName replaces the variables in the name of an environment.
func (r *ciRun) environmentName(ctx context.Context, name string, j jobInfo) (string, error) {
	j.Environment = ""
	l, err := r.vars(ctx, j)
	return strings.TrimSpace(ci.Expand(name, l.hash(), false)), err
}
