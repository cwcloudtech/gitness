package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
)

// newPipeline is a pipeline to create.
type newPipeline struct {
	Project *core.Project
	User    *core.User
	// Ref is a branch or a tag, or the reference of a merge request.
	Ref, SHA, Before string
	Tag              bool
	Source           string
	Given            varList
	Inputs           *ci.Map
	MR               *mergeRequest
	ScheduleID       *int64
	TriggerID        *int64
	// Content replaces the configuration of the project, for a child pipeline.
	Content, ConfigName string
	Options             []string
	// Bridge is the job which starts it, and From its pipeline.
	Bridge *build
	From   *pipeline
	// Dry creates nothing: it's for the lint.
	Dry bool
}

// refused is why no pipeline was created.
type refused struct {
	reason string
	list   []string
	noCI   bool // the project has no CI/CD: the push isn't the cause
}

func (r *refused) Error() string { return strings.Join(r.list, ", ") }

func refuse(reason, format string, args ...any) error {
	return &refused{reason: reason, list: []string{fmt.Sprintf(format, args...)}}
}

func withoutCI(reason, message string) error {
	return &refused{reason: reason, list: []string{message}, noCI: true}
}

const (
	filteredByRules    = "Pipeline will not run for the selected trigger. The rules configuration prevented any jobs from being added to the pipeline."
	filteredByWorkflow = "Pipeline filtered out by workflow rules."
)

// seed is a job about to be written.
type seed struct {
	*ci.Job
	decision ci.Decision
	vars     []yamlVar
	env      string
	group    string
}

type drawn struct {
	run    *ciRun
	config *ci.Config
	seeds  []*seed
	stages []string
	name   string
}

var skipCI = regexp.MustCompile(`(?i)\[(ci[ _-]skip|skip[ _-]ci)\]`)

// CreatePipeline reads the configuration, chooses the jobs and starts them. A pipeline
// whose configuration is wrong is created too, to show the errors.
func (s *API) CreatePipeline(ctx context.Context, n newPipeline) (*pipeline, error) {
	d, err := s.draw(ctx, &n)
	var why *refused
	if errors.As(err, &why) && why.reason == "config_error" && d != nil && !n.Dry {
		p, werr := s.savePipeline(ctx, &n, d, why.list)
		if werr != nil {
			return nil, werr
		}
		s.pipelineHook(ctx, p.ID)
		s.Warn("AI pipeline fix", s.queueFix(ctx, n.Project, p))
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := s.savePipeline(ctx, &n, d, nil)
	if err != nil {
		return nil, err
	}
	if p.Status == "skipped" {
		return p, nil
	}
	s.Warn("reference of the pipeline", s.Repo(n.Project).UpdateRef(ctx, fmt.Sprintf("refs/pipelines/%d", p.ID), p.SHA, ""))
	s.cancelRedundant(ctx, n.Project, p)
	if err := s.process(ctx, p.ID); err != nil {
		return nil, err
	}
	return pipelineByID(ctx, s.Pool, p.ID)
}

// draw reads the configuration and chooses the jobs, without writing anything.
func (s *API) draw(ctx context.Context, n *newPipeline) (*drawn, error) {
	p := n.Project
	switch {
	case p.PendingDelete:
		return nil, refuse("", "Pipelines are disabled!")
	case p.BuildsAccess == 0:
		return nil, withoutCI("", "Pipelines are disabled!")
	case p.Archived:
		return nil, refuse("", "Project is archived")
	case n.User == nil:
		return nil, refuse("", "Insufficient permissions to create a new pipeline")
	}
	commit, err := s.Repo(p).CommitByRev(ctx, n.SHA)
	if err != nil {
		return nil, refuse("", "Commit not found")
	}
	if n.Before == "" {
		n.Before = noSHA
	}
	protected := false
	if n.MR == nil {
		if protected, err = s.ProtectedRef(ctx, p, n.Ref, n.Tag); err != nil {
			return nil, err
		}
	}
	now := core.Now()
	pipe := &pipeline{ProjectID: p.ID, Ref: n.Ref, SHA: commit.ID, BeforeSHA: n.Before, Tag: n.Tag, Protected: protected, Status: "created", Source: pipelineSources[n.Source], CreatedAt: now, UpdatedAt: now, CommittedAt: &now, UserID: &n.User.ID,
		PipelineScheduleID: n.ScheduleID, TriggerID: n.TriggerID}
	if n.MR != nil {
		pipe.MergeRequestID, pipe.SourceSHA = &n.MR.ID, &commit.ID
	}
	run := &ciRun{s: s, project: p, pipe: pipe, user: n.User, mr: n.MR, commit: &commit, given: n.Given}
	d := &drawn{run: run}
	if n.From != nil {
		run.upstream.add("CI_UPSTREAM_PIPELINE_ID", fmt.Sprint(n.From.ID), "CI_UPSTREAM_PROJECT_ID", fmt.Sprint(n.From.ProjectID), "CI_UPSTREAM_JOB_ID", fmt.Sprint(n.Bridge.ID))
	}
	if err := s.scheduleOf(ctx, run); err != nil {
		return nil, err
	}

	src := s.source(n.User, p)
	src.from = n.From
	content, kind := n.Content, configBridge
	run.config = n.ConfigName
	if content == "" {
		if content, run.config, kind, err = s.configContent(ctx, src, p, commit.ID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(content) == "" {
			return nil, withoutCI("", "Missing CI config file")
		}
	} else if n.Bridge == nil {
		kind = configParameter
	}
	pipe.ConfigSource = &kind
	all, err := run.vars(ctx, jobInfo{User: n.User})
	if err != nil {
		return nil, err
	}
	var secrets []string
	for _, v := range all {
		if v.Masked {
			secrets = append(secrets, v.Value)
		}
	}
	rules := &ci.Rules{Place: ci.Place{Project: p.FullPath, SHA: commit.ID}, Ref: n.Ref, Tag: n.Tag, Branch: !n.Tag && n.MR == nil, Source: n.Source, Project: p.FullPath, Vars: all.hash(), Src: src,
		Changed: func(ctx context.Context, since string) ([]string, bool, error) { return s.changedFiles(ctx, n, since) }}
	bad := func(err error) (*drawn, error) {
		list := ci.Errors(err)
		if list == nil {
			return nil, err
		}
		return d, &refused{reason: "config_error", list: list}
	}
	cfg, err := ci.Load(ctx, ci.Request{Content: content, Inputs: n.Inputs, Rules: rules, Source: src, Secrets: secrets})
	if err != nil {
		return bad(err)
	}
	d.config = cfg
	globals := yamlVars(cfg.Variables)
	with := func(vars []yamlVar) map[string]string {
		l, _ := run.vars(ctx, jobInfo{User: n.User, YAML: vars})
		return l.hash()
	}
	rules.Vars = with(globals)
	if cfg.Workflow.HasRules {
		x, err := rules.Decide(ctx, cfg.Workflow.Rules, "always", rules.Vars)
		if err != nil {
			return bad(err)
		}
		if !x.Run && kind == configAutoDevOps { // nothing it knows how to build
			return nil, withoutCI("filtered_by_workflow_rules", filteredByWorkflow)
		}
		if !x.Run {
			return nil, refuse("filtered_by_workflow_rules", filteredByWorkflow)
		}
		globals = overlayVars(globals, yamlVars(x.Variables))
		rules.Vars = with(globals)
		if x.AutoCancel != nil {
			cfg.Workflow.AutoCancel = x.AutoCancel
		}
	}
	d.name = strings.TrimSpace(ci.Expand(cfg.Workflow.Name, rules.Vars, false))
	if r := []rune(d.name); len(r) > 255 {
		d.name = string(r[:255])
	}
	for _, j := range cfg.Jobs {
		x := &seed{Job: j, vars: globals}
		switch in := j.Inherit.(type) {
		case bool:
			if !in {
				x.vars = nil
			}
		case []string:
			x.vars = slices.DeleteFunc(slices.Clone(globals), func(v yamlVar) bool { return !slices.Contains(in, v.Key) })
		}
		x.vars = overlayVars(x.vars, yamlVars(j.Variables))
		info := x.info(n.User)
		l, err := run.vars(ctx, info)
		if err != nil {
			return nil, err
		}
		if j.HasRules {
			if x.decision, err = rules.Decide(ctx, j.Rules, j.When, l.hash()); err != nil {
				return bad(err)
			}
			if !x.decision.Run {
				continue
			}
			x.vars = overlayVars(x.vars, yamlVars(x.decision.Variables))
		} else {
			ok, err := rules.Policy(ctx, j.Only, j.Except, l.hash())
			if err != nil {
				return bad(err)
			}
			if !ok {
				continue
			}
			x.decision = ci.Decision{Run: true, When: j.When}
		}
		if x.decision.HasNeeds {
			x.Job = cloneJob(j)
			x.Needs, x.HasNeeds = x.decision.Needs, true
		}
		if j.Environment != "" {
			if x.env, err = run.environmentName(ctx, j.Environment, x.info(n.User)); err != nil {
				return nil, err
			}
			if x.env == "" {
				return d, &refused{reason: "config_error", list: []string{fmt.Sprintf("%s job: the name of the environment is empty", j.Name)}}
			}
		}
		if j.ResourceGroup != "" {
			info := x.info(n.User)
			info.Environment = x.env
			l, err := run.vars(ctx, info)
			if err != nil {
				return nil, err
			}
			x.group = strings.TrimSpace(ci.Expand(j.ResourceGroup, l.hash(), false))
		}
		d.seeds = append(d.seeds, x)
	}
	names := map[string]bool{}
	useful := false
	for _, x := range d.seeds {
		names[x.Name] = true
		useful = useful || x.Stage != ".pre" && x.Stage != ".post"
	}
	if !useful && kind == configAutoDevOps {
		return nil, withoutCI("filtered_by_rules", filteredByRules)
	}
	if !useful {
		return nil, refuse("filtered_by_rules", filteredByRules)
	}
	var missing []string
	for _, x := range d.seeds {
		for _, need := range x.Needs {
			if !names[need.Name] && !need.Optional {
				missing = append(missing, fmt.Sprintf("'%s' job needs '%s' job, but '%s' does not exist in the pipeline. This might be because of the only, except, or rules keywords. To need a job that sometimes does not exist in the pipeline, use needs:optional.", x.Name, need.Name, need.Name))
			}
		}
	}
	if len(missing) > 0 {
		return d, &refused{reason: "config_error", list: missing}
	}
	for _, stage := range cfg.Stages {
		if slices.ContainsFunc(d.seeds, func(x *seed) bool { return x.Stage == stage }) {
			d.stages = append(d.stages, stage)
		}
	}
	return d, nil
}

func cloneJob(j *ci.Job) *ci.Job { x := *j; return &x }

func yamlVars(l []ci.Variable) []yamlVar {
	var out []yamlVar
	for _, v := range l {
		out = append(out, yamlVar{Key: v.Key, Value: v.Value, Raw: v.Raw})
	}
	return out
}

func overlayVars(base, over []yamlVar) []yamlVar {
	out := slices.Clone(base)
	for _, v := range over {
		if i := slices.IndexFunc(out, func(x yamlVar) bool { return x.Key == v.Key }); i >= 0 {
			out[i] = v
		} else {
			out = append(out, v)
		}
	}
	return out
}

func toOpts(m *ci.Map) opts {
	raw, _ := json.Marshal(m)
	o := opts{}
	_ = json.Unmarshal(raw, &o)
	return o
}

func (x *seed) info(u *core.User) jobInfo {
	when := x.When
	if x.decision.When != "" {
		when = x.decision.When
	}
	o := toOpts(x.Options)
	return jobInfo{Name: x.Name, Stage: x.Stage, Manual: when == "manual" || when == "delayed", Tags: x.Tags, Options: o, YAML: x.vars, User: u, Environment: x.env, Tier: tierOf(o, x.env), URL: o.at("environment").str("url")}
}

// changedFiles are the files a pipeline brings: known is false when it can't be told.
func (s *API) changedFiles(ctx context.Context, n *newPipeline, since string) ([]string, bool, error) {
	repo := s.Repo(n.Project)
	list := func(from, to string) ([]string, bool, error) {
		l, err := repo.Changed(ctx, from, to)
		if err != nil {
			return nil, false, nil // the old commit is gone: a forced push
		}
		out := make([]string, 0, len(l))
		for _, x := range l {
			out = append(out, x.Path)
		}
		return out, true, nil
	}
	if since != "" {
		sha, err := repo.Resolve(ctx, since)
		if err != nil {
			return nil, false, &refused{reason: "config_error", list: []string{fmt.Sprintf("rules:changes:compare_to is not a valid ref")}}
		}
		base := repo.MergeBase(ctx, sha, n.SHA)
		if base == "" {
			return nil, false, nil
		}
		return list(base, n.SHA)
	}
	if n.MR != nil {
		if base := core.Deref(n.MR.BaseSHA); base != "" {
			return list(base, n.SHA)
		}
		return nil, false, nil
	}
	if n.Source != "push" || n.Tag || strings.Trim(n.Before, "0") == "" {
		return nil, false, nil
	}
	return list(n.Before, n.SHA)
}

// scheduleOf reads the variables which come from the schedule and the trigger.
func (s *API) scheduleOf(ctx context.Context, r *ciRun) error {
	if id := r.pipe.PipelineScheduleID; id != nil {
		x, err := s.schedule(ctx, r.project.ID, *id)
		if err != nil || x == nil {
			return err
		}
		r.schedule = core.Deref(x.Description)
		list, err := s.scheduleVariables(ctx, *id)
		if err != nil {
			return err
		}
		r.given = append(list, r.given...)
	}
	if id := r.pipe.TriggerID; id != nil {
		token, err := core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT token_encrypted FROM ci_triggers WHERE id = $1), '')`, *id)
		if err != nil {
			return err
		}
		if token != "" {
			if token, err = s.Box.DecryptToken(token); err == nil {
				token = strings.TrimPrefix(token, "glptt-")
				r.trigger = token[:min(4, len(token))]
			}
		}
	}
	return nil
}

func hashOf(v any) (raw, sum []byte) {
	raw, _ = json.Marshal(v)
	h := sha256.Sum256(raw)
	return raw, h[:]
}

// savePipeline writes the pipeline and its jobs. problems are the errors of the configuration.
func (s *API) savePipeline(ctx context.Context, n *newPipeline, d *drawn, problems []string) (*pipeline, error) {
	pipe, p := d.run.pipe, n.Project
	skipped := problems == nil && n.Source != "schedule" && n.Bridge == nil && n.Source != "web" && n.Source != "api" && n.Source != "trigger" && (d.run.commit != nil && skipCI.MatchString(d.run.commit.Message) || slices.Contains(n.Options, "ci.skip") || slices.Contains(n.Options, "ci.skip=true"))
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		part, err := db.CurrentCIPartition(ctx, tx)
		if err != nil {
			return err
		}
		if n.From != nil {
			part = n.From.PartitionID // GitLab keeps a family together
		}
		pipe.PartitionID = part
		iid, err := db.NextIID(ctx, tx, "project_id", p.ID, 5, "p_ci_pipelines", "project_id", p.ID)
		if err != nil {
			return err
		}
		pipe.IID = int(iid)
		path := "refs/heads/" + pipe.Ref
		if pipe.Tag {
			path = "refs/tags/" + pipe.Ref
		} else if n.MR != nil {
			path = pipe.Ref
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ci_refs (project_id, ref_path, lock_version, status) VALUES ($1, $2, 0, 0) ON CONFLICT (project_id, ref_path) DO UPDATE SET ref_path = excluded.ref_path RETURNING id`, p.ID, path).Scan(&pipe.CiRefID); err != nil {
			return err
		}
		var yamlErrors *string
		switch {
		case problems != nil:
			pipe.Status, yamlErrors, pipe.FailureReason, pipe.FinishedAt = "failed", core.Ptr(strings.Join(problems, "\n")), core.Ptr(pipelineFailures["config_error"]), &pipe.CreatedAt
			pipe.YAMLErrors = yamlErrors
		case skipped:
			pipe.Status, pipe.FinishedAt = "skipped", &pipe.CreatedAt
		}
		if err := tx.QueryRow(ctx, `INSERT INTO p_ci_pipelines (ref, sha, before_sha, tag, yaml_errors, committed_at, created_at, updated_at, finished_at, project_id, status, user_id, pipeline_schedule_id, source, config_source, protected, failure_reason, iid, merge_request_id, source_sha, ci_ref_id, locked, partition_id, trigger_id, lock_version)
			VALUES ($1, $2, $3, $4, $5, $6, $6, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, decode($18, 'hex'), $19, 1, $20, $21, 0) RETURNING id`,
			pipe.Ref, pipe.SHA, pipe.BeforeSHA, pipe.Tag, yamlErrors, pipe.CreatedAt, pipe.FinishedAt, p.ID, pipe.Status, pipe.UserID, pipe.PipelineScheduleID, pipe.Source, pipe.ConfigSource, pipe.Protected, pipe.FailureReason, pipe.IID, pipe.MergeRequestID, pipe.SourceSHA, pipe.CiRefID, part, pipe.TriggerID).Scan(&pipe.ID); err != nil {
			return err
		}
		if err := s.saveMetadata(ctx, tx, d, pipe); err != nil {
			return err
		}
		for _, v := range n.Given {
			value, iv, salt := s.Box.SealSalted(v.Value)
			if _, err := tx.Exec(ctx, `INSERT INTO p_ci_pipeline_variables (key, encrypted_value, encrypted_value_iv, encrypted_value_salt, variable_type, raw, partition_id, pipeline_id, project_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				v.Key, value, iv, salt, map[bool]int{false: 1, true: 2}[v.File], v.Raw, part, pipe.ID, p.ID); err != nil {
				return err
			}
		}
		if n.Bridge != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO ci_sources_pipelines (project_id, source_project_id, source_job_id, partition_id, source_partition_id, pipeline_id, source_pipeline_id) VALUES ($1, $2, $3, $4, $5, $6, $7)`, p.ID, n.From.ProjectID, n.Bridge.ID, part, n.Bridge.PartitionID, pipe.ID, n.From.ID); err != nil {
				return err
			}
		}
		if n.MR != nil && n.MR.ProjectID == p.ID || n.MR == nil && !pipe.Tag && n.Bridge == nil {
			if _, err := tx.Exec(ctx, `UPDATE merge_requests m SET head_pipeline_id = $1 FROM merge_request_diffs d WHERE d.id = m.latest_merge_request_diff_id AND d.head_commit_sha = $2 AND m.state_id = 1 AND (m.id = $3 OR $3 = 0 AND m.source_project_id = $4 AND m.source_branch = $5)
				AND ($3 > 0 OR NOT EXISTS (SELECT 1 FROM p_ci_pipelines x WHERE x.id = m.head_pipeline_id AND x.sha = $2 AND x.merge_request_id IS NOT NULL))`, pipe.ID, pipe.SHA, core.Deref(pipe.MergeRequestID), p.ID, pipe.Ref); err != nil {
				return err
			}
		}
		if problems != nil || skipped {
			return nil
		}
		// A pipeline is over once its last one succeeds: the older ones don't keep their files.
		return s.saveJobs(ctx, tx, n, d)
	})
	return pipe, err
}

func (s *API) saveMetadata(ctx context.Context, tx pgx.Tx, d *drawn, pipe *pipeline) error {
	commit, failure := 0, 0
	if d.config != nil {
		if a := d.config.Workflow.AutoCancel; a != nil {
			commit = map[string]int{"conservative": 0, "interruptible": 1, "none": 2}[jsonText(a.Get("on_new_commit"))]
			failure = map[string]int{"none": 0, "all": 1}[jsonText(a.Get("on_job_failure"))]
		}
	}
	if d.name == "" && commit == 0 && failure == 0 {
		return nil
	}
	var name *string
	if d.name != "" {
		name = &d.name
	}
	pipe.Name = name
	_, err := tx.Exec(ctx, `INSERT INTO ci_pipeline_metadata (project_id, pipeline_id, name, auto_cancel_on_new_commit, auto_cancel_on_job_failure, partition_id) VALUES ($1, $2, $3, $4, $5, $6)`, pipe.ProjectID, pipe.ID, name, commit, failure, pipe.PartitionID)
	return err
}

func (s *API) saveJobs(ctx context.Context, tx pgx.Tx, n *newPipeline, d *drawn) error {
	pipe := d.run.pipe
	stages := map[string]int64{}
	for _, name := range d.stages {
		position := slices.Index(d.config.Stages, name)
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO p_ci_stages (project_id, pipeline_id, partition_id, name, position, status, created_at, updated_at, lock_version) VALUES ($1, $2, $3, $4, $5, 0, $6, $6, 0) RETURNING id`, pipe.ProjectID, pipe.ID, pipe.PartitionID, name, position, pipe.CreatedAt).Scan(&id); err != nil {
			return err
		}
		stages[name] = id
	}
	for _, x := range d.seeds {
		o := x.Options.Clone()
		if x.decision.StartIn > 0 {
			o.Set("start_in", fmt.Sprintf("%d seconds", int(x.decision.StartIn/time.Second)))
		}
		if x.Cache != nil {
			o.Set("cache", x.Cache)
		}
		conf := jobConfig{Options: toOpts(o), YAMLVariables: x.vars, TagList: x.Tags}
		if x.IDTokens != nil {
			raw, _ := json.Marshal(x.IDTokens)
			_ = json.Unmarshal(raw, &conf.IDTokens)
		}
		b := &build{ProjectID: pipe.ProjectID, PipelineID: pipe.ID, PartitionID: pipe.PartitionID, Name: x.Name, Status: "created", Type: "Ci::Build", Stage: x.Stage, StageIdx: slices.Index(d.config.Stages, x.Stage), StageID: core.Ptr(stages[x.Stage]),
			Ref: pipe.Ref, Tag: pipe.Tag, Protected: pipe.Protected, When: x.decision.When, UserID: pipe.UserID, CreatedAt: pipe.CreatedAt, AllowFailure: x.AllowFailure, SchedulingType: core.Ptr(int16(0)), Interruptible: x.Interruptible, config: &conf}
		if x.decision.Interruptible != nil {
			b.Interruptible = x.decision.Interruptible
		}
		if x.HasNeeds {
			b.SchedulingType = core.Ptr(int16(1))
		}
		// With rules, a manual job blocks the pipeline unless something says otherwise.
		if x.HasRules && x.When != "manual" && x.decision.When == "manual" && x.decision.AllowFailure == nil {
			b.AllowFailure = x.AllowFailure
		}
		if x.decision.AllowFailure != nil {
			b.AllowFailure = *x.decision.AllowFailure
		}
		if x.Bridge {
			b.Type = "Ci::Bridge"
		}
		if x.Coverage != "" {
			b.CoverageRegex = &x.Coverage
		}
		if x.env != "" {
			b.Environment = &x.env
		}
		if x.group != "" {
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO ci_resource_groups (created_at, updated_at, project_id, key) VALUES ($1, $1, $2, $3) ON CONFLICT (project_id, key) DO UPDATE SET updated_at = excluded.updated_at RETURNING id`, pipe.CreatedAt, pipe.ProjectID, x.group).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO ci_resources (created_at, updated_at, resource_group_id, project_id) SELECT $1, $1, $2::bigint, $3 WHERE NOT EXISTS (SELECT 1 FROM ci_resources WHERE resource_group_id = $2)`, pipe.CreatedAt, id, pipe.ProjectID); err != nil {
				return err
			}
			b.ResourceGroupID = &id
		}
		if err := s.insertBuild(ctx, tx, b, x.Needs, nil); err != nil {
			return err
		}
		if x.env != "" {
			if err := s.deploy(ctx, tx, n.Project, pipe, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// insertBuild writes a job, its definition and its needs. from is the job it's a new try of.
func (s *API) insertBuild(ctx context.Context, tx pgx.Tx, b *build, needs []ci.Need, from *build) error {
	if err := tx.QueryRow(ctx, `INSERT INTO p_ci_builds (status, created_at, updated_at, name, allow_failure, stage_idx, tag, ref, type, description, environment, "when", lock_version, coverage_regex, protected, resource_group_id, scheduling_type, stage_id, partition_id, commit_id, project_id, user_id, retried, processed)
		VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 0, $12, $13, $14, $15, $16, $17, $18, $19, $20, false, false) RETURNING id`, b.Status, b.CreatedAt, b.Name, b.AllowFailure, b.StageIdx, b.Tag, b.Ref, b.Type, b.Description, b.Environment, b.When, b.CoverageRegex, b.Protected, b.ResourceGroupID,
		b.SchedulingType, b.StageID, b.PartitionID, b.PipelineID, b.ProjectID, b.UserID).Scan(&b.ID); err != nil {
		return err
	}
	if b.DefinitionID == nil {
		interruptible := core.Deref(b.Interruptible)
		raw, _ := json.Marshal(b.conf())
		_, sum := hashOf([]any{b.conf(), interruptible})
		var id int64
		if _, err := tx.Exec(ctx, `INSERT INTO p_ci_job_definitions (partition_id, project_id, created_at, interruptible, checksum, config) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (project_id, checksum, partition_id) DO NOTHING`, b.PartitionID, b.ProjectID, core.Now(), interruptible, sum, raw); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM p_ci_job_definitions WHERE project_id = $1 AND partition_id = $2 AND checksum = $3`, b.ProjectID, b.PartitionID, sum).Scan(&id); err != nil {
			return err
		}
		b.DefinitionID = &id
	}
	if _, err := tx.Exec(ctx, `INSERT INTO p_ci_job_definition_instances (job_id, job_definition_id, partition_id, project_id) VALUES ($1, $2, $3, $4)`, b.ID, *b.DefinitionID, b.PartitionID, b.ProjectID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO p_ci_build_names (build_id, partition_id, project_id, name) VALUES ($1, $2, $3, $4)`, b.ID, b.PartitionID, b.ProjectID, b.Name); err != nil {
		return err
	}
	if from != nil {
		_, err := tx.Exec(ctx, `INSERT INTO p_ci_build_needs (build_id, partition_id, project_id, name, artifacts, optional) SELECT $1, partition_id, project_id, name, artifacts, optional FROM p_ci_build_needs WHERE build_id = $2 AND partition_id = $3`, b.ID, from.ID, from.PartitionID)
		return err
	}
	for _, x := range needs {
		if _, err := tx.Exec(ctx, `INSERT INTO p_ci_build_needs (build_id, partition_id, project_id, name, artifacts, optional) VALUES ($1, $2, $3, $4, $5, $6)`, b.ID, b.PartitionID, b.ProjectID, x.Name, x.Artifacts, x.Optional); err != nil {
			return err
		}
	}
	return nil
}

var (
	notSlug  = regexp.MustCompile(`[^a-z0-9]`)
	dashes   = regexp.MustCompile(`-+`)
	tierExps = []struct {
		re   *regexp.Regexp
		tier string
	}{{regexp.MustCompile(`(?i)(dev|review|trunk)`), "development"}, {regexp.MustCompile(`(?i)(test|tst|int|ac(ce|)pt|qa|qc|control|quality)`), "testing"},
		{regexp.MustCompile(`(?i)(st(a|)g|mod(e|)l|pre|demo|non)`), "staging"}, {regexp.MustCompile(`(?i)(pr(o|)d|live)`), "production"}}
)

func tierOf(o opts, name string) string {
	if t := o.at("environment").str("deployment_tier"); t != "" {
		return t
	}
	for _, x := range tierExps {
		if x.re.MatchString(name) {
			return x.tier
		}
	}
	return "other"
}

// environmentSlug is the short name GitLab gives to an environment.
func environmentSlug(name string) string {
	slug := notSlug.ReplaceAllString(strings.ToLower(name), "-")
	if slug == "" || slug[0] < 'a' || slug[0] > 'z' {
		slug = "env-" + slug
	}
	slug = dashes.ReplaceAllString(slug, "-")
	if len(slug) <= 24 && slug == name {
		return strings.TrimSuffix(slug, "-")
	}
	slug = strings.TrimSuffix(slug[:min(17, len(slug))], "-") + "-"
	sum := sha256.Sum256([]byte(name))
	n := new(big.Int).SetBytes(sum[:]).Text(36)
	return slug + n[len(n)-6:]
}

// deploy creates the environment of a job, and its deployment when the job starts it.
func (s *API) deploy(ctx context.Context, tx pgx.Tx, p *core.Project, pipe *pipeline, b *build) error {
	name, o := *b.Environment, b.conf().Options
	env := o.at("environment")
	action := env.str("action")
	if action == "" {
		action = "start"
	}
	folder, _, nested := strings.Cut(name, "/")
	var kind *string
	if nested {
		kind = &folder
	}
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM environments WHERE project_id = $1 AND name = $2`, p.ID, name).Scan(&id)
	if db.NotFound(err) {
		err = tx.QueryRow(ctx, `INSERT INTO environments (project_id, name, created_at, updated_at, environment_type, state, slug, tier, merge_request_id) VALUES ($1, $2, $3, $3, $4, 'available', $5, $6, $7) ON CONFLICT (project_id, name) DO UPDATE SET updated_at = excluded.updated_at RETURNING id`,
			p.ID, name, b.CreatedAt, kind, environmentSlug(name), environmentTiers[tierOf(o, name)], pipe.MergeRequestID).Scan(&id)
	}
	if err != nil {
		return err
	}
	var deployment *int64
	if action == "start" {
		iid, err := db.NextIID(ctx, tx, "project_id", p.ID, 2, "deployments", "project_id", p.ID)
		if err != nil {
			return err
		}
		var onStop *string
		if v := env.str("on_stop"); v != "" {
			onStop = &v
		}
		if err := tx.QueryRow(ctx, `INSERT INTO deployments (iid, project_id, environment_id, ref, tag, sha, user_id, deployable_type, deployable_id, created_at, updated_at, on_stop, status) VALUES ($1, $2, $3, $4, $5, $6, $7, 'CommitStatus', $8, $9, $9, $10, 0) RETURNING id`,
			iid, p.ID, id, pipe.Ref, pipe.Tag, pipe.SHA, b.UserID, b.ID, b.CreatedAt, onStop).Scan(&deployment); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(M{"action": action, "deployment_tier": tierOf(o, name), "kubernetes": env["kubernetes"]})
	if env["kubernetes"] == nil {
		raw, _ = json.Marshal(M{"action": action, "deployment_tier": tierOf(o, name)})
	}
	_, err = tx.Exec(ctx, `INSERT INTO job_environments (project_id, environment_id, ci_pipeline_id, ci_job_id, deployment_id, expanded_environment_name, options) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`, p.ID, id, pipe.ID, b.ID, deployment, name, raw)
	return err
}

// PipelinesAfterPush starts the pipeline of a push. Without any CI/CD, the mirror rules have nothing to wait for.
func (s *API) PipelinesAfterPush(ctx context.Context, p *core.Project, u *core.User, c core.RefChange) {
	if c.Deleted() || !c.IsBranch() && !c.IsTag() || u == nil {
		return
	}
	given, inputs := pushOptions(c.Options)
	_, err := s.CreatePipeline(ctx, newPipeline{Project: p, User: u, Ref: c.Name(), SHA: c.New, Before: c.Old, Tag: c.IsTag(), Source: "push", Options: c.Options, Given: given, Inputs: inputs})
	s.warnPipeline(p, err)
	if why := (*refused)(nil); errors.As(err, &why) && why.noCI && c.IsBranch() {
		s.Warn("mirror of "+p.FullPath, s.mirrorPush(ctx, p, c.Name(), c.New))
	}
}

func (s *API) warnPipeline(p *core.Project, err error) {
	var why *refused
	if err != nil && !errors.As(err, &why) {
		s.Warn("pipeline of "+p.FullPath, err)
	}
}

// pushOptions reads git push -o ci.variable="A=b" and -o ci.input='a=b'.
func pushOptions(options []string) (varList, *ci.Map) {
	var given varList
	var inputs *ci.Map
	for _, o := range options {
		if v, ok := strings.CutPrefix(o, "ci.variable="); ok {
			if k, v, ok := strings.Cut(strings.Trim(v, `"`), "="); ok {
				given = append(given, ciVar{Key: k, Value: v})
			}
		}
		if v, ok := strings.CutPrefix(o, "ci.input="); ok {
			if k, v, ok := strings.Cut(strings.Trim(v, `"`), "="); ok {
				if inputs == nil {
					inputs = ci.NewMap()
				}
				inputs.Set(k, ci.ParseValue(v))
			}
		}
	}
	return given, inputs
}

// mergePipeline starts the pipeline of a merge request. The one of a fork runs in the fork.
func (s *API) mergePipeline(ctx context.Context, u *core.User, id int64) (*pipeline, error) {
	m, err := s.mergeByID(ctx, id)
	if err != nil || m == nil || m.StateID != 1 || m.HeadSHA == nil {
		return nil, err
	}
	src, err := s.ProjectByID(ctx, core.Deref(m.SourceProjectID))
	if err != nil || src == nil {
		return nil, err
	}
	return s.CreatePipeline(ctx, newPipeline{Project: src, User: u, Ref: fmt.Sprintf("refs/merge-requests/%d/head", m.IID), SHA: *m.HeadSHA, Source: "merge_request_event", MR: m})
}

var errNoRef = errors.New("no such reference")

// refFor reads the branch or the tag given to start a pipeline.
func (s *API) refFor(ctx context.Context, p *core.Project, ref string) (name, sha string, tag bool, err error) {
	repo := s.Repo(p)
	name = ref
	if v, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		name = v
	} else if v, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		sha = repo.Ref(ctx, "refs/tags/"+v)
		return v, sha, true, noRef(sha)
	}
	if sha = repo.Ref(ctx, "refs/heads/"+name); sha != "" {
		return name, sha, false, nil
	}
	sha = repo.Ref(ctx, "refs/tags/"+name)
	return name, sha, true, noRef(sha)
}

func noRef(sha string) error {
	if sha == "" {
		return errNoRef
	}
	return nil
}
