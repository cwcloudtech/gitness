package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
)

// The numbers GitLab writes in the database.
var (
	pipelineSources = map[string]int{"push": 1, "web": 2, "trigger": 3, "schedule": 4, "api": 5, "external": 6, "pipeline": 7, "chat": 8, "webide": 9, "merge_request_event": 10,
		"external_pull_request_event": 11, "parent_pipeline": 12, "ondemand_dast_scan": 13, "ondemand_dast_validation": 14, "security_orchestration_policy": 15, "container_registry_push": 16}
	stageStatuses = map[string]int{"created": 0, "waiting_for_resource": 1, "preparing": 2, "pending": 3, "running": 4, "success": 5, "failed": 6, "canceled": 7, "skipped": 8, "manual": 9, "scheduled": 10, "canceling": 11, "waiting_for_callback": 12}
	jobFailures   = map[string]int{"unknown_failure": 0, "script_failure": 1, "api_failure": 2, "stuck_or_timeout_failure": 3, "runner_system_failure": 4, "missing_dependency_failure": 5, "runner_unsupported": 6, "stale_schedule": 7,
		"job_execution_timeout": 8, "archived_failure": 9, "unmet_prerequisites": 10, "scheduler_failure": 11, "data_integrity_failure": 12, "forward_deployment_failure": 13, "user_blocked": 14, "project_deleted": 15,
		"no_matching_runner": 18, "trace_size_exceeded": 19, "builds_disabled": 20, "environment_creation_failure": 21, "deployment_rejected": 22, "failed_outdated_deployment_job": 23, "job_execution_server_timeout": 24,
		"stuck_pending_with_matching_runners": 25, "stuck_pending_no_matching_runners": 26, "no_updates_running": 27, "runner_configuration_error": 31, "runner_external_dependency_failure": 32, "runner_interrupted": 33,
		"protected_environment_failure": 1000, "insufficient_bridge_permissions": 1001, "downstream_bridge_project_not_found": 1002, "invalid_bridge_trigger": 1003, "upstream_bridge_project_not_found": 1004,
		"insufficient_upstream_permissions": 1005, "bridge_pipeline_is_child_pipeline": 1006, "downstream_pipeline_creation_failed": 1007, "secrets_provider_not_found": 1008, "reached_max_descendant_pipelines_depth": 1009,
		"ip_restriction_failure": 1010, "reached_max_pipeline_hierarchy_size": 1011, "job_token_expired": 1015}
	pipelineFailures = map[string]int{"unknown_failure": 0, "config_error": 1, "external_validation_failure": 2, "user_not_verified": 3, "activity_limit_exceeded": 20, "size_limit_exceeded": 21, "job_activity_limit_exceeded": 22,
		"deployments_limit_exceeded": 23, "project_deleted": 25, "filtered_by_rules": 26, "filtered_by_workflow_rules": 27}
	deploymentStatuses = map[string]int{"created": 0, "running": 1, "success": 2, "failed": 3, "canceled": 4, "skipped": 5, "blocked": 6}
	environmentTiers   = map[string]int{"production": 0, "staging": 1, "testing": 2, "development": 3, "other": 4}
	runnerTypes        = map[int]string{1: "instance_type", 2: "group_type", 3: "project_type"}
)

func nameOf(m map[string]int, n int) string {
	for k, v := range m {
		if v == n {
			return k
		}
	}
	return ""
}

var (
	finishedStatuses   = []string{"success", "failed", "canceled", "skipped"}
	cancelableStatuses = []string{"created", "waiting_for_resource", "preparing", "waiting_for_callback", "pending", "running", "manual", "scheduled"}
	activeStatuses     = []string{"waiting_for_resource", "preparing", "waiting_for_callback", "pending", "running"}
)

func finished(status string) bool { return slices.Contains(finishedStatuses, status) }

const noSHA = "0000000000000000000000000000000000000000"

type pipeline struct {
	ID, PartitionID, ProjectID int64
	IID                        int `db:"iid"`
	Ref                        string
	SHA                        string `db:"sha"`
	BeforeSHA                  string `db:"before_sha"`
	Tag, Protected             bool
	Status                     string
	Source                     int
	ConfigSource               *int
	FailureReason              *int
	YAMLErrors                 *string `db:"yaml_errors"`
	CreatedAt, UpdatedAt       time.Time
	StartedAt, FinishedAt      *time.Time
	CommittedAt                *time.Time
	Duration                   *int
	UserID                     *int64
	MergeRequestID             *int64
	SourceSHA                  *string `db:"source_sha"`
	TargetSHA                  *string `db:"target_sha"`
	PipelineScheduleID         *int64
	TriggerID                  *int64
	CiRefID                    *int64
	Name                       *string
	AutoCancelOnNewCommit      *int16
	AutoCancelOnJobFailure     *int16
}

const pipelineSelect = `SELECT p.id, p.partition_id, p.project_id, coalesce(p.iid, 0) AS iid, coalesce(p.ref, '') AS ref, coalesce(p.sha, '') AS sha, coalesce(p.before_sha, '') AS before_sha, coalesce(p.tag, false) AS tag, coalesce(p.protected, false) AS protected, coalesce(p.status, 'created') AS status, coalesce(p.source, 0) AS source,
	p.config_source, p.failure_reason, p.yaml_errors, coalesce(p.created_at, now()) AS created_at, coalesce(p.updated_at, p.created_at, now()) AS updated_at, p.started_at, p.finished_at, p.committed_at, p.duration, p.user_id, p.merge_request_id, encode(p.source_sha, 'hex') AS source_sha, encode(p.target_sha, 'hex') AS target_sha,
	p.pipeline_schedule_id, p.trigger_id, p.ci_ref_id, md.name, md.auto_cancel_on_new_commit, md.auto_cancel_on_job_failure
	FROM p_ci_pipelines p LEFT JOIN ci_pipeline_metadata md ON md.pipeline_id = p.id `

func (p *pipeline) source() string { return nameOf(pipelineSources, p.Source) }

func pipelines(ctx context.Context, q db.Q, w *core.Where, tail string) ([]pipeline, error) {
	return core.Rows[pipeline](ctx, q, pipelineSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

func pipelineByID(ctx context.Context, q db.Q, id int64) (*pipeline, error) {
	return core.Row[pipeline](ctx, q, pipelineSelect+`WHERE p.id = $1`, id)
}

// yamlVar is a variable of a job, like GitLab writes it in the definition of the job.
type yamlVar struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
	Raw   bool   `json:"raw,omitempty"`
}

func (v yamlVar) text() string { return jsonText(v.Value) }

// jobConfig is what the configuration file says of a job.
type jobConfig struct {
	Options       opts           `json:"options"`
	YAMLVariables []yamlVar      `json:"yaml_variables,omitempty"`
	IDTokens      map[string]any `json:"id_tokens,omitempty"`
	TagList       []string       `json:"tag_list,omitempty"`
}

// opts are the options of a job, read from the database.
type opts map[string]any

func (o opts) at(k string) opts {
	m, _ := o[k].(map[string]any)
	return m
}
func (o opts) str(k string) string { return jsonText(o[k]) }
func (o opts) list(k string) []any {
	l, _ := o[k].([]any)
	return l
}
func (o opts) strs(k string) []string {
	var out []string
	for _, v := range o.list(k) {
		out = append(out, jsonText(v))
	}
	return out
}
func (o opts) int(k string, fallback int) int {
	if v, ok := o[k].(float64); ok {
		return int(v)
	}
	if n, err := strconv.Atoi(o.str(k)); err == nil {
		return n
	}
	return fallback
}

type build struct {
	ID, PartitionID, ProjectID, PipelineID int64
	Name, Status, Type, Stage              string
	StageIdx                               int
	StageID                                *int64
	Ref                                    string
	Tag, Protected, AllowFailure           bool
	Retried, Processed                     bool
	When                                   string
	SchedulingType                         *int16
	CreatedAt                              time.Time
	QueuedAt, StartedAt, FinishedAt        *time.Time
	ErasedAt, ArtifactsExpireAt            *time.Time
	ScheduledAt                            *time.Time
	Coverage                               *float64
	CoverageRegex                          *string
	Environment                            *string
	TargetURL, Description                 *string
	FailureReason                          *int
	ExitCode                               *int16
	UserID, RunnerID, ResourceGroupID      *int64
	Timeout                                *int
	TokenEncrypted                         *string
	DefinitionID                           *int64
	Interruptible                          *bool
	Config                                 json.RawMessage

	config *jobConfig
}

const buildSelect = `SELECT b.id, b.partition_id, b.project_id, b.commit_id AS pipeline_id, coalesce(b.name, '') AS name, coalesce(b.status, 'created') AS status, coalesce(b.type, 'Ci::Build') AS type, coalesce(st.name, '') AS stage, coalesce(b.stage_idx, 0) AS stage_idx, b.stage_id, coalesce(b.ref, '') AS ref,
	coalesce(b.tag, false) AS tag, coalesce(b.protected, false) AS protected, b.allow_failure, coalesce(b.retried, false) AS retried, coalesce(b.processed, false) AS processed, coalesce(b."when", 'on_success') AS "when", b.scheduling_type, coalesce(b.created_at, now()) AS created_at, b.queued_at, b.started_at, b.finished_at,
	b.erased_at, b.artifacts_expire_at, b.scheduled_at, b.coverage, b.coverage_regex, b.environment, b.target_url, b.description, b.failure_reason, b.exit_code, b.user_id, b.runner_id, b.resource_group_id, b.timeout, b.token_encrypted, d.id AS definition_id, d.interruptible, coalesce(d.config, '{}') AS config
	FROM p_ci_builds b LEFT JOIN p_ci_stages st ON st.id = b.stage_id AND st.partition_id = b.partition_id
	LEFT JOIN p_ci_job_definition_instances di ON di.job_id = b.id AND di.partition_id = b.partition_id LEFT JOIN p_ci_job_definitions d ON d.id = di.job_definition_id AND d.partition_id = di.partition_id `

func builds(ctx context.Context, q db.Q, w *core.Where, tail string) ([]build, error) {
	return core.Rows[build](ctx, q, buildSelect+`WHERE `+w.SQL()+` `+tail, w.Args...)
}

func buildByID(ctx context.Context, q db.Q, id int64) (*build, error) {
	return core.Row[build](ctx, q, buildSelect+`WHERE b.id = $1`, id)
}

func (b *build) conf() *jobConfig {
	if b.config == nil {
		b.config = &jobConfig{}
		_ = json.Unmarshal(b.Config, b.config)
		if b.config.Options == nil {
			b.config.Options = opts{}
		}
	}
	return b.config
}

func (b *build) bridge() bool { return b.Type == "Ci::Bridge" }
func (b *build) runs() bool   { return b.Type == "Ci::Build" }
func (b *build) dag() bool    { return b.SchedulingType != nil && *b.SchedulingType == 1 }

// action reports a job someone starts by hand.
func (b *build) action() bool { return b.When == "manual" || b.When == "delayed" }

func seconds(from, to *time.Time) any {
	if from == nil {
		return nil
	}
	end := time.Now()
	if to != nil {
		end = *to
	}
	return max(0, end.Sub(*from).Seconds())
}

func (b *build) duration() any { return seconds(b.StartedAt, b.FinishedAt) }
func (b *build) queued() any {
	if b.QueuedAt == nil {
		return nil
	}
	return seconds(b.QueuedAt, b.StartedAt)
}

func (b *build) failure() any {
	if b.Status != "failed" || b.FailureReason == nil {
		return nil
	}
	if s := nameOf(jobFailures, *b.FailureReason); s != "" {
		return s
	}
	return "unknown_failure"
}

func (p *pipeline) queued() any {
	end := p.StartedAt
	if end == nil {
		end = p.FinishedAt
	}
	if end == nil {
		return nil
	}
	if n := int(end.Sub(p.CreatedAt).Seconds()); n > 0 {
		return n
	}
	return nil
}

// shortPipeline is a pipeline in a list, or in a job.
func (s *API) shortPipeline(path string, p *pipeline) M {
	return M{"id": p.ID, "iid": p.IID, "project_id": p.ProjectID, "sha": p.SHA, "ref": p.Ref, "status": p.Status, "source": p.source(), "created_at": p.CreatedAt, "updated_at": p.UpdatedAt,
		"web_url": s.WebURL("%s/-/pipelines/%d", path, p.ID), "name": p.Name}
}

func statusLabel(status string) (icon, text, label, group string) {
	text = strings.ReplaceAll(status, "_", " ")
	label, group = text, strings.ReplaceAll(status, "_", "-")
	switch status {
	case "success":
		text, label = "Passed", "passed"
	case "manual":
		text, label = "Manual", "waiting for manual action"
	case "waiting_for_resource":
		text, label = "Waiting", "waiting for resource"
	case "scheduled":
		text, label = "Scheduled", "waiting for delayed job"
	default:
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	return "status_" + strings.ReplaceAll(status, "waiting_for_resource", "pending"), text, label, group
}

func (s *API) detailed(status, path string, warnings bool) M {
	icon, text, label, group := statusLabel(status)
	if warnings && status == "success" {
		icon, text, label, group = "status_warning", "Warning", "passed with warnings", "success-with-warnings"
	}
	return M{"icon": icon, "text": text, "label": label, "group": group, "tooltip": label, "has_details": true, "details_path": path, "illustration": nil}
}

// fullPipeline is a pipeline alone.
func (s *API) fullPipeline(ctx context.Context, path string, p *pipeline) (M, error) {
	m := s.shortPipeline(path, p)
	type sums struct {
		Coverage *float64
		Warnings bool
	}
	x, err := core.Row[sums](ctx, s.Pool, `SELECT avg(coverage) FILTER (WHERE coverage >= 0) AS coverage, coalesce(bool_or(allow_failure AND status IN ('failed', 'canceled')), false) AS warnings
		FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(retried, false)`, p.ID, p.PartitionID)
	if err != nil {
		return nil, err
	}
	u, err := s.maybeUser(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	var coverage any
	if x.Coverage != nil {
		coverage = fmt.Sprintf("%.2f", *x.Coverage)
	}
	return merge(m, M{"before_sha": p.BeforeSHA, "tag": p.Tag, "yaml_errors": p.YAMLErrors, "user": u, "started_at": p.StartedAt, "finished_at": p.FinishedAt, "committed_at": p.CommittedAt, "duration": p.Duration, "queued_duration": p.queued(),
		"coverage": coverage, "archived": false, "detailed_status": s.detailed(p.Status, fmt.Sprintf("/%s/-/pipelines/%d", path, p.ID), x.Warnings)}), nil
}

func (s *API) maybeUser(ctx context.Context, id *int64) (any, error) {
	if id == nil {
		return nil, nil
	}
	u, err := s.UserByID(ctx, *id)
	if err != nil || u == nil {
		return nil, err
	}
	return s.UserView(u), nil
}

func (s *API) runnerViews(ctx context.Context, ids []int64) (map[int64]M, error) {
	out := map[int64]M{}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := s.runners(ctx, func(w *core.Where) { w.Add("r.id = ANY(?)", ids) }, "")
	for i := range list {
		out[list[i].ID] = s.runnerView(&list[i])
	}
	return out, err
}

// jobViews are the jobs of one project, like the API gives them.
func (s *API) jobViews(ctx context.Context, p *core.Project, list []build) ([]M, error) {
	out := make([]M, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	var ids, users, runners, pipes []int64
	for i := range list {
		b := &list[i]
		ids, pipes = append(ids, b.ID), append(pipes, b.PipelineID)
		if b.UserID != nil {
			users = append(users, *b.UserID)
		}
		if b.RunnerID != nil {
			runners = append(runners, *b.RunnerID)
		}
	}
	people, err := s.UsersByID(ctx, users)
	if err != nil {
		return nil, err
	}
	machines, err := s.runnerViews(ctx, runners)
	if err != nil {
		return nil, err
	}
	w := &core.Where{}
	w.Add("p.id = ANY(?)", pipes)
	found, err := pipelines(ctx, s.Pool, w, "")
	if err != nil {
		return nil, err
	}
	of := map[int64]*pipeline{}
	for i := range found {
		of[found[i].ID] = &found[i]
	}
	files, err := s.artifactsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	managers, err := s.managersOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	down, err := s.downstreamOf(ctx, list)
	if err != nil {
		return nil, err
	}
	inbound, err := core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT inbound_job_token_scope_enabled FROM project_ci_cd_settings WHERE project_id = $1), true)`, p.ID)
	if err != nil {
		return nil, err
	}
	commits, repo := map[string]any{}, s.Repo(p)
	for i := range list {
		b := &list[i]
		pipe := of[b.PipelineID]
		if pipe == nil {
			continue
		}
		commit, ok := commits[pipe.SHA]
		if !ok {
			if c, err := repo.CommitByRev(ctx, pipe.SHA); err == nil {
				commit = s.commitView(p, c, false)
			}
			commits[pipe.SHA] = commit
		}
		var user any
		if u := people[core.Deref(b.UserID)]; u != nil {
			user = s.UserView(u)
		}
		var environment any
		if b.Environment != nil {
			environment = M{"name": *b.Environment}
		}
		m := M{"id": b.ID, "status": b.Status, "stage": b.Stage, "name": b.Name, "ref": b.Ref, "tag": b.Tag, "coverage": b.Coverage, "allow_failure": b.AllowFailure, "created_at": b.CreatedAt, "started_at": b.StartedAt, "finished_at": b.FinishedAt,
			"erased_at": b.ErasedAt, "duration": b.duration(), "queued_duration": b.queued(), "user": user, "commit": commit, "pipeline": s.shortPipeline(p.FullPath, pipe), "web_url": s.WebURL("%s/-/jobs/%d", p.FullPath, b.ID),
			"project": M{"ci_job_token_scope_enabled": inbound}, "environment": environment, "when": b.When, "manual": b.action(), "scheduled_at": b.ScheduledAt}
		if f := b.failure(); f != nil {
			m["failure_reason"] = f
		}
		if b.bridge() {
			m["downstream_pipeline"] = down[b.ID]
			out = append(out, m)
			continue
		}
		artifacts := []M{}
		for _, a := range files[b.ID] {
			v := M{"file_type": a.kind(), "size": a.Size, "filename": a.File, "file_format": a.format()}
			artifacts = append(artifacts, v)
			if a.FileType == artifactArchive {
				m["artifacts_file"] = M{"filename": a.File, "size": a.Size}
			}
		}
		var runner any
		if v := machines[core.Deref(b.RunnerID)]; v != nil {
			runner = v
		}
		tags := b.conf().TagList
		if tags == nil {
			tags = []string{}
		}
		m["artifacts"], m["runner"], m["runner_manager"], m["artifacts_expire_at"], m["archived"], m["tag_list"] = artifacts, runner, managers[b.ID], b.ArtifactsExpireAt, false, tags
		out = append(out, m)
	}
	return out, nil
}

func (s *API) managersOf(ctx context.Context, ids []int64) (map[int64]any, error) {
	type row struct {
		BuildID int64
		manager
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT x.build_id, `+managerCols+` FROM p_ci_runner_machine_builds x JOIN ci_runner_machines m ON m.id = x.runner_machine_id WHERE x.build_id = ANY($1)`, ids)
	out := map[int64]any{}
	for i := range list {
		out[list[i].BuildID] = list[i].view()
	}
	return out, err
}

func (s *API) downstreamOf(ctx context.Context, list []build) (map[int64]any, error) {
	var ids []int64
	for i := range list {
		if list[i].bridge() {
			ids = append(ids, list[i].ID)
		}
	}
	out := map[int64]any{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct{ SourceJobID, PipelineID int64 }
	links, err := core.Rows[row](ctx, s.Pool, `SELECT source_job_id, pipeline_id FROM ci_sources_pipelines WHERE source_job_id = ANY($1) AND pipeline_id IS NOT NULL ORDER BY id`, ids)
	for _, l := range links {
		pipe, err := pipelineByID(ctx, s.Pool, l.PipelineID)
		if err != nil {
			return nil, err
		}
		if pipe == nil {
			continue
		}
		p, err := s.ProjectByID(ctx, pipe.ProjectID)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out[l.SourceJobID] = s.shortPipeline(p.FullPath, pipe)
		}
	}
	return out, err
}

func intParam(c *C, name string) (int64, error) {
	n, err := c.ID(name)
	if err != nil {
		return 0, httpx.NotFound("")
	}
	return n, nil
}
