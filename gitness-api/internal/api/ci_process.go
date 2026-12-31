package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
)

// ciTx changes the jobs of a pipeline: one instance at a time, then what follows is decided
// in the same transaction. What reaches the outside (webhooks...) is left to the jobs.
func (s *API) ciTx(ctx context.Context, pipelineID int64, f func(tx pgx.Tx, p *pipeline) error) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM p_ci_pipelines WHERE id = $1 FOR NO KEY UPDATE`, pipelineID); err != nil {
			return err
		}
		p, err := pipelineByID(ctx, tx, pipelineID)
		if err != nil || p == nil {
			return err
		}
		if f != nil {
			if err := f(tx, p); err != nil {
				return err
			}
		}
		return s.advance(ctx, tx, p)
	})
}

func (s *API) process(ctx context.Context, pipelineID int64) error {
	return s.ciTx(ctx, pipelineID, nil)
}

type step struct {
	ID, PartitionID       int64
	Name, Status, Type    string
	StageIdx              int
	StageID               *int64
	AllowFailure          bool
	Processed             bool
	When                  string
	SchedulingType        *int16
	Needs                 []string
	StartedAt, FinishedAt *time.Time
}

// advance starts, skips or keeps the jobs whose turn has come, then sums up the pipeline.
func (s *API) advance(ctx context.Context, tx pgx.Tx, p *pipeline) error {
	list, err := core.Rows[step](ctx, tx, `SELECT b.id, b.partition_id, coalesce(b.name, '') AS name, coalesce(b.status, 'created') AS status, b.type, coalesce(b.stage_idx, 0) AS stage_idx, b.stage_id, b.allow_failure, coalesce(b.processed, false) AS processed, coalesce(b."when", 'on_success') AS "when", b.scheduling_type, b.started_at, b.finished_at,
		ARRAY(SELECT n.name FROM p_ci_build_needs n WHERE n.build_id = b.id AND n.partition_id = b.partition_id) AS needs FROM p_ci_builds b WHERE b.commit_id = $1 AND b.partition_id = $2 AND NOT coalesce(b.retried, false) ORDER BY b.stage_idx, b.id`, p.ID, p.PartitionID)
	if err != nil || len(list) == 0 {
		return err
	}
	byName, needs := map[string]*step{}, map[string][]string{}
	var stages []int
	names := map[int][]string{}
	for i := range list {
		x := &list[i]
		byName[x.Name], needs[x.Name] = x, x.Needs
		if len(stages) == 0 || stages[len(stages)-1] != x.StageIdx {
			stages = append(stages, x.StageIdx)
		}
		names[x.StageIdx] = append(names[x.StageIdx], x.Name)
	}
	states := func(ok func(x *step) bool) []ci.State {
		var out []ci.State
		for i := range list {
			if ok(&list[i]) {
				out = append(out, ci.State{Status: list[i].Status, AllowFailure: list[i].AllowFailure})
			}
		}
		return out
	}
	for _, stage := range stages {
		for _, name := range ci.Order(names[stage], needs) {
			x := byName[name]
			if x.Status != "created" || x.Type == "GenericCommitStatus" {
				continue
			}
			dag := x.SchedulingType != nil && *x.SchedulingType == 1
			var before string
			if dag {
				before = ci.Status(states(func(o *step) bool { return slices.Contains(x.Needs, o.Name) }), true)
			} else {
				before = ci.Status(states(func(o *step) bool { return o.StageIdx < stage }), false)
			}
			if before == "" {
				before = "success"
			}
			if !finished(before) {
				continue
			}
			b, err := buildByID(ctx, tx, x.ID)
			if err != nil || b == nil {
				return err
			}
			if err := s.next(ctx, tx, p, b, ci.Next(x.When, before, dag)); err != nil {
				return err
			}
			x.Status = b.Status
		}
	}
	for _, stage := range stages {
		status := ci.Status(states(func(x *step) bool { return x.StageIdx == stage }), false)
		if id := byName[names[stage][0]].StageID; id != nil {
			if _, err := tx.Exec(ctx, `UPDATE p_ci_stages SET status = $3, updated_at = $4 WHERE id = $1 AND partition_id = $2 AND status IS DISTINCT FROM $3`, *id, p.PartitionID, stageStatuses[status], core.Now()); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET processed = true WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(processed, false) AND status <> 'created'`, p.ID, p.PartitionID); err != nil {
		return err
	}
	return s.setPipeline(ctx, tx, p, ci.Status(states(func(*step) bool { return true }), false), list)
}

// next applies what ci.Next decided for a job.
func (s *API) next(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, what string) error {
	switch what {
	case "skip":
		return s.setJob(ctx, tx, p, b, "skipped")
	case "manual":
		return s.setJob(ctx, tx, p, b, "manual")
	case "delayed":
		d, _ := ci.ParseDuration(b.conf().Options.str("start_in"))
		b.ScheduledAt = core.Ptr(core.Now().Add(d))
		if err := s.Enqueue(ctx, tx, "ci_delayed", core.Task{ID: b.ID}, core.Options{Delay: d}); err != nil {
			return err
		}
		return s.setJob(ctx, tx, p, b, "scheduled")
	}
	return s.start(ctx, tx, p, b)
}

// start puts a job in the queue of the runners, or of its resource group.
func (s *API) start(ctx context.Context, tx pgx.Tx, p *pipeline, b *build) error {
	if b.ResourceGroupID != nil {
		if err := s.Enqueue(ctx, tx, "ci_resource", core.Task{ID: *b.ResourceGroupID}, core.Options{}); err != nil {
			return err
		}
		return s.setJob(ctx, tx, p, b, "waiting_for_resource")
	}
	return s.setJob(ctx, tx, p, b, "pending")
}

// setJob gives a status to a job and does what goes with it.
func (s *API) setJob(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, status string) error {
	now, old := core.Now(), b.Status
	b.Status = status
	switch {
	case status == "pending":
		b.QueuedAt = &now
	case status == "running":
		if b.StartedAt == nil {
			b.StartedAt = &now
		}
	case finished(status):
		b.FinishedAt = &now
	case status == "created":
		b.QueuedAt, b.StartedAt, b.FinishedAt, b.FailureReason = nil, nil, nil, nil
	}
	if status != "failed" {
		b.FailureReason = nil
	}
	if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET status = $3::text, updated_at = $4::timestamp, queued_at = $5, started_at = $6, finished_at = $7, failure_reason = $8, scheduled_at = $9, user_id = $10, allow_failure = $11, exit_code = $12, runner_id = $13, timeout = $14, token_encrypted = $15,
		processed = false, lock_version = lock_version + 1, waiting_for_resource_at = CASE WHEN $3::text = 'waiting_for_resource' THEN $4::timestamp AT TIME ZONE 'UTC' ELSE waiting_for_resource_at END WHERE id = $1 AND partition_id = $2`,
		b.ID, b.PartitionID, status, now, b.QueuedAt, b.StartedAt, b.FinishedAt, b.FailureReason, b.ScheduledAt, b.UserID, b.AllowFailure, b.ExitCode, b.RunnerID, b.Timeout, b.TokenEncrypted); err != nil {
		return err
	}
	if old == "pending" {
		if _, err := tx.Exec(ctx, `DELETE FROM ci_pending_builds WHERE build_id = $1`, b.ID); err != nil {
			return err
		}
	}
	if old == "running" || old == "canceling" {
		if status != "canceling" {
			if _, err := tx.Exec(ctx, `DELETE FROM ci_running_builds WHERE build_id = $1`, b.ID); err != nil {
				return err
			}
		}
	}
	if status == "pending" && b.runs() {
		if err := s.queue(ctx, tx, b); err != nil {
			return err
		}
	}
	if status == "pending" && b.bridge() {
		if err := s.Enqueue(ctx, tx, "ci_bridge", core.Task{ID: b.ID}, core.Options{}); err != nil {
			return err
		}
	}
	if finished(status) {
		if b.ResourceGroupID != nil {
			tag, err := tx.Exec(ctx, `UPDATE ci_resources SET build_id = NULL, partition_id = NULL, updated_at = $2 WHERE build_id = $1`, b.ID, now)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err := s.Enqueue(ctx, tx, "ci_resource", core.Task{ID: *b.ResourceGroupID}, core.Options{}); err != nil {
					return err
				}
			}
		}
		if b.runs() && b.StartedAt != nil {
			if err := s.Enqueue(ctx, tx, "ci_finished", core.Task{Project: b.ProjectID, ID: b.ID, Action: status}, core.Options{}); err != nil {
				return err
			}
		}
	}
	if b.Environment != nil {
		if err := s.setDeployment(ctx, tx, b, status, now); err != nil {
			return err
		}
	}
	if status == "failed" && !b.AllowFailure && core.Deref(p.AutoCancelOnJobFailure) == 1 {
		if err := s.Enqueue(ctx, tx, "ci_cancel", core.Task{ID: p.ID}, core.Options{}); err != nil {
			return err
		}
	}
	return s.Enqueue(ctx, tx, "job_hook", core.Task{Project: b.ProjectID, ID: b.ID, Action: status}, core.Options{})
}

// queue writes a job where the runners look for one.
func (s *API) queue(ctx context.Context, tx pgx.Tx, b *build) error {
	p, err := s.ProjectByID(ctx, b.ProjectID)
	if err != nil || p == nil {
		return err
	}
	ids := []int64{}
	if tags := b.conf().TagList; len(tags) > 0 {
		if ids, err = tagIDs(ctx, tx, tags); err != nil {
			return err
		}
	}
	groups := []int64{}
	if p.GroupRunnersEnabled {
		groups = p.TraversalIDs
	}
	_, err = tx.Exec(ctx, `INSERT INTO ci_pending_builds (build_id, project_id, created_at, protected, instance_runners_enabled, namespace_id, tag_ids, namespace_traversal_ids, partition_id) VALUES ($1, $2, now(), $3, $4, $5, $6, $7, $8) ON CONFLICT (build_id) DO NOTHING`,
		b.ID, b.ProjectID, b.Protected, p.SharedRunnersEnabled, p.NamespaceID, ids, groups, b.PartitionID)
	return err
}

func tagIDs(ctx context.Context, tx pgx.Tx, names []string) ([]int64, error) {
	names = slices.Clone(names)
	slices.Sort(names)
	if _, err := tx.Exec(ctx, `INSERT INTO tags (name) SELECT DISTINCT unnest($1::text[]) ON CONFLICT (name) DO NOTHING`, names); err != nil {
		return nil, err
	}
	return core.Col[int64](ctx, tx, `SELECT id FROM tags WHERE name = ANY($1) ORDER BY id`, names)
}

func (s *API) setDeployment(ctx context.Context, tx pgx.Tx, b *build, status string, now time.Time) error {
	action := b.conf().Options.at("environment").str("action")
	if action == "stop" {
		state := map[string]string{"success": "stopped", "running": "stopping", "pending": "stopping", "failed": "available", "canceled": "available"}[status]
		if state != "" {
			_, err := tx.Exec(ctx, `UPDATE environments SET state = $3, auto_stop_at = NULL, updated_at = $4 WHERE project_id = $1 AND name = $2 AND ($3 <> 'stopping' OR state = 'available')`, b.ProjectID, *b.Environment, state, now)
			return err
		}
		return nil
	}
	n, ok := deploymentStatuses[status]
	if !ok || status == "created" {
		return nil
	}
	var finishedAt *time.Time
	if finished(status) {
		finishedAt = &now
	}
	var id int64
	err := tx.QueryRow(ctx, `UPDATE deployments SET status = $2, updated_at = $3, finished_at = $4 WHERE deployable_type = 'CommitStatus' AND deployable_id = $1 AND status <> $2 RETURNING id`, b.ID, n, now, finishedAt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Enqueue(ctx, tx, "ci_deployment", core.Task{Project: b.ProjectID, ID: id, Action: status}, core.Options{})
}

// worked is the time at least one job was running.
func worked(list []step) int {
	type span struct{ from, to time.Time }
	var all []span
	for _, x := range list {
		if x.StartedAt != nil && x.FinishedAt != nil && x.Type != "Ci::Bridge" && x.FinishedAt.After(*x.StartedAt) {
			all = append(all, span{*x.StartedAt, *x.FinishedAt})
		}
	}
	slices.SortFunc(all, func(a, b span) int { return a.from.Compare(b.from) })
	var total time.Duration
	var end time.Time
	for _, x := range all {
		if x.from.After(end) {
			end = x.from
		}
		if x.to.After(end) {
			total += x.to.Sub(end)
			end = x.to
		}
	}
	return int(total / time.Second)
}

func (s *API) setPipeline(ctx context.Context, tx pgx.Tx, p *pipeline, status string, list []step) error {
	if status == "" || status == p.Status {
		return nil
	}
	old, now := p.Status, core.Now()
	p.Status = status
	switch {
	case status == "running" && p.StartedAt == nil:
		p.StartedAt = &now
	case finished(status):
		p.FinishedAt = &now
		if p.StartedAt == nil {
			for _, x := range list {
				if x.StartedAt != nil && (p.StartedAt == nil || x.StartedAt.Before(*p.StartedAt)) {
					p.StartedAt = x.StartedAt
				}
			}
		}
		// The times of this very transaction are in the database only.
		fresh, err := core.Rows[step](ctx, tx, `SELECT id, type, started_at, finished_at FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(retried, false) AND started_at IS NOT NULL`, p.ID, p.PartitionID)
		if err != nil {
			return err
		}
		p.Duration = core.Ptr(worked(fresh))
	}
	if _, err := tx.Exec(ctx, `UPDATE p_ci_pipelines SET status = $3, started_at = $4, finished_at = $5, duration = $6, updated_at = $7, lock_version = lock_version + 1 WHERE id = $1 AND partition_id = $2`, p.ID, p.PartitionID, status, p.StartedAt, p.FinishedAt, p.Duration, now); err != nil {
		return err
	}
	return s.Enqueue(ctx, tx, "pipeline_status", core.Task{Project: p.ProjectID, ID: p.ID, Action: status, Text: old}, core.Options{})
}

// cancelJobs stops the jobs which are not over, without waiting for their runners: a slow or a lost one would keep the
// pipeline busy. The runner learns it from the answers to its next requests. pick is nil for all of them.
func (s *API) cancelJobs(ctx context.Context, pipelineID int64, by *int64, pick func(b *build) bool) error {
	return s.ciTx(ctx, pipelineID, func(tx pgx.Tx, p *pipeline) error {
		w := &core.Where{}
		w.Add("b.commit_id = ? AND NOT coalesce(b.retried, false) AND b.status = ANY(?)", pipelineID, append([]string{"canceling"}, cancelableStatuses...))
		list, err := builds(ctx, tx, w, "ORDER BY b.stage_idx DESC, b.id DESC")
		if err != nil {
			return err
		}
		for i := range list {
			if pick != nil && !pick(&list[i]) {
				continue
			}
			if by != nil {
				if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET auto_canceled_by_id = $2::bigint, auto_canceled_by_partition_id = (SELECT partition_id FROM p_ci_pipelines WHERE id = $2) WHERE id = $1`, list[i].ID, *by); err != nil {
					return err
				}
			}
			if err := s.cancelJob(ctx, tx, p, &list[i], true); err != nil {
				return err
			}
		}
		if by != nil {
			_, err = tx.Exec(ctx, `UPDATE p_ci_pipelines SET auto_canceled_by_id = $2::bigint, auto_canceled_by_partition_id = (SELECT partition_id FROM p_ci_pipelines WHERE id = $2) WHERE id = $1`, pipelineID, *by)
		}
		return err
	})
}

func (s *API) cancelJob(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, force bool) error {
	if b.Status == "running" && b.runs() && !force {
		soft, err := core.One[bool](ctx, tx, `SELECT coalesce((SELECT (m.runtime_features->>'cancel_gracefully')::boolean FROM p_ci_runner_machine_builds x JOIN ci_runner_machines m ON m.id = x.runner_machine_id WHERE x.build_id = $1 LIMIT 1), false)`, b.ID)
		if err != nil {
			return err
		}
		if soft {
			return s.setJob(ctx, tx, p, b, "canceling")
		}
	}
	return s.setJob(ctx, tx, p, b, "canceled")
}

// cancelPipeline stops a pipeline and the ones its jobs started in the same project.
func (s *API) cancelPipeline(ctx context.Context, id int64) error {
	if err := s.cancelJobs(ctx, id, nil, nil); err != nil {
		return err
	}
	children, err := core.Col[int64](ctx, s.Pool, `SELECT pipeline_id FROM ci_sources_pipelines WHERE source_pipeline_id = $1 AND source_project_id = project_id AND pipeline_id IS NOT NULL`, id)
	for _, c := range children {
		if err := s.cancelPipeline(ctx, c); err != nil {
			return err
		}
	}
	return err
}

// cancelRedundant stops the older pipelines of the branch, when the project wants it.
func (s *API) cancelRedundant(ctx context.Context, project *core.Project, p *pipeline) {
	if project.AutoCancelPending == 0 || p.source() == "parent_pipeline" || p.Tag {
		return
	}
	w := &core.Where{}
	w.Add("p.project_id = ? AND p.ref = ? AND p.id < ? AND p.sha <> ? AND p.status = ANY(?) AND p.created_at > now() - interval '7 days' AND p.source <> ALL(?) AND NOT coalesce(p.tag, false)",
		p.ProjectID, p.Ref, p.ID, p.SHA, cancelableStatuses, []int{9, 13, 14, 15})
	list, err := pipelines(ctx, s.Pool, w, "ORDER BY p.id")
	if err != nil {
		s.Warn("redundant pipelines", err)
		return
	}
	head := s.Repo(project).Ref(ctx, "refs/heads/"+p.Ref)
	for i := range list {
		x := &list[i]
		if x.SHA == head {
			continue
		}
		var pick func(b *build) bool
		switch core.Deref(x.AutoCancelOnNewCommit) {
		case 2:
			continue
		case 1:
			pick = func(b *build) bool { return core.Deref(b.Interruptible) }
		default:
			started, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM p_ci_builds b JOIN p_ci_job_definition_instances i ON i.job_id = b.id AND i.partition_id = b.partition_id JOIN p_ci_job_definitions d ON d.id = i.job_definition_id AND d.partition_id = i.partition_id
				WHERE b.commit_id = $1 AND b.type = 'Ci::Build' AND b.started_at IS NOT NULL AND NOT coalesce(d.interruptible, false))`, x.ID)
			if err != nil || started {
				s.Warn("redundant pipelines", err)
				continue
			}
		}
		s.Warn("redundant pipeline", s.cancelJobs(ctx, x.ID, &p.ID, pick))
	}
}

var retryable = []string{"success", "failed", "canceled"}

// again writes a new try of a job, in the state created.
func (s *API) again(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, userID *int64) (*build, error) {
	n := *b
	n.ID, n.Status, n.CreatedAt, n.UserID, n.ExitCode, n.FailureReason = 0, "created", core.Now(), userID, nil, nil
	n.QueuedAt, n.StartedAt, n.FinishedAt, n.ScheduledAt, n.RunnerID, n.Timeout, n.TokenEncrypted = nil, nil, nil, nil, nil, nil, nil
	if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET retried = true, processed = true WHERE id = $1 AND partition_id = $2`, b.ID, b.PartitionID); err != nil {
		return nil, err
	}
	if err := s.insertBuild(ctx, tx, &n, nil, b); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ci_job_variables (key, encrypted_value, encrypted_value_iv, job_id, variable_type, source, raw, partition_id, project_id) SELECT key, encrypted_value, encrypted_value_iv, $2, variable_type, source, raw, partition_id, project_id FROM ci_job_variables WHERE job_id = $1 AND source = 0`, b.ID, n.ID); err != nil {
		return nil, err
	}
	if n.Environment != nil {
		project, err := s.ProjectByID(ctx, n.ProjectID)
		if err != nil || project == nil {
			return nil, err
		}
		if err := s.deploy(ctx, tx, project, p, &n); err != nil {
			return nil, err
		}
	}
	return &n, nil
}

// wake lets the jobs skipped because of these ones have another chance.
func (s *API) wake(ctx context.Context, tx pgx.Tx, p *pipeline, from int, names []string) error {
	_, err := tx.Exec(ctx, `WITH RECURSIVE after(name) AS (SELECT unnest($4::text[]) UNION SELECT b.name FROM p_ci_builds b JOIN p_ci_build_needs n ON n.build_id = b.id AND n.partition_id = b.partition_id JOIN after a ON a.name = n.name WHERE b.commit_id = $1 AND b.partition_id = $2 AND NOT coalesce(b.retried, false))
		UPDATE p_ci_builds SET status = 'created', processed = false, finished_at = NULL, updated_at = now() WHERE commit_id = $1 AND partition_id = $2 AND NOT coalesce(retried, false) AND status = 'skipped' AND type IN ('Ci::Build', 'Ci::Bridge') AND (stage_idx > $3 OR name IN (SELECT name FROM after))`,
		p.ID, p.PartitionID, from, names)
	return err
}

// retryJob runs a finished job again.
func (s *API) retryJob(ctx context.Context, b *build, u *core.User, given varList) (*build, error) {
	var out *build
	err := s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
		now, err := buildByID(ctx, tx, b.ID)
		if err != nil || now == nil {
			return err
		}
		if now.Retried || !slices.Contains(retryable, now.Status) || now.Type == "GenericCommitStatus" {
			return core.InputError("403 Forbidden - Job is not retryable")
		}
		if out, err = s.again(ctx, tx, p, now, &u.ID); err != nil {
			return err
		}
		if err := s.saveJobVariables(ctx, tx, out, given); err != nil {
			return err
		}
		if out.action() {
			if err := s.start(ctx, tx, p, out); err != nil {
				return err
			}
		}
		return s.wake(ctx, tx, p, out.StageIdx, []string{out.Name})
	})
	if err != nil || out == nil {
		return nil, err
	}
	s.restarted(ctx, b.PipelineID)
	return buildByID(ctx, s.Pool, out.ID)
}

// restarted tells the pipeline which started this one that it's running again.
func (s *API) restarted(ctx context.Context, pipelineID int64) {
	id, err := core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT source_job_id FROM ci_sources_pipelines WHERE pipeline_id = $1 LIMIT 1), 0)`, pipelineID)
	if err != nil || id == 0 {
		s.Warn("upstream pipeline", err)
		return
	}
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil || b == nil || b.conf().Options.at("trigger").str("strategy") == "" || !finished(b.Status) || b.Retried {
		s.Warn("upstream pipeline", err)
		return
	}
	s.Warn("upstream pipeline", s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
		b.FinishedAt = nil
		if err := s.setJob(ctx, tx, p, b, "running"); err != nil {
			return err
		}
		return s.wake(ctx, tx, p, b.StageIdx, []string{b.Name})
	}))
	s.restarted(ctx, b.PipelineID)
}

// retryPipeline runs again what failed or was canceled.
func (s *API) retryPipeline(ctx context.Context, id int64, u *core.User) error {
	err := s.ciTx(ctx, id, func(tx pgx.Tx, p *pipeline) error {
		w := &core.Where{}
		w.Add("b.commit_id = ? AND NOT coalesce(b.retried, false) AND b.status IN ('failed', 'canceled') AND b.type IN ('Ci::Build', 'Ci::Bridge')", id)
		list, err := builds(ctx, tx, w, "ORDER BY b.stage_idx, b.id")
		if err != nil {
			return err
		}
		from, names := 1<<30, []string{}
		for i := range list {
			n, err := s.again(ctx, tx, p, &list[i], &u.ID)
			if err != nil {
				return err
			}
			from, names = min(from, n.StageIdx), append(names, n.Name)
		}
		return s.wake(ctx, tx, p, from, names)
	})
	if err == nil {
		s.restarted(ctx, id)
	}
	return err
}

// playJob starts a manual or a delayed job, or runs a finished one again.
func (s *API) playJob(ctx context.Context, b *build, u *core.User, given varList) (*build, error) {
	if slices.Contains(retryable, b.Status) && b.action() {
		return s.retryJob(ctx, b, u, given)
	}
	err := s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
		now, err := buildByID(ctx, tx, b.ID)
		if err != nil || now == nil {
			return err
		}
		if now.Status != "manual" && now.Status != "scheduled" && (now.Status != "skipped" || !now.action()) {
			return core.InputError("400 Bad request - Unplayable Job")
		}
		now.UserID = &u.ID
		if err := s.saveJobVariables(ctx, tx, now, given); err != nil {
			return err
		}
		if err := s.start(ctx, tx, p, now); err != nil {
			return err
		}
		return s.wake(ctx, tx, p, now.StageIdx, []string{now.Name})
	})
	if err != nil {
		return nil, err
	}
	return buildByID(ctx, s.Pool, b.ID)
}

func (s *API) saveJobVariables(ctx context.Context, tx pgx.Tx, b *build, given varList) error {
	for _, v := range given {
		value, iv := s.Box.SealGCM(v.Value)
		if _, err := tx.Exec(ctx, `INSERT INTO ci_job_variables (key, encrypted_value, encrypted_value_iv, job_id, variable_type, source, raw, partition_id, project_id) VALUES ($1, $2, $3, $4, $5, 0, $6, $7, $8) ON CONFLICT (key, job_id) DO UPDATE SET encrypted_value = excluded.encrypted_value, encrypted_value_iv = excluded.encrypted_value_iv`,
			v.Key, value, iv, b.ID, map[bool]int{false: 1, true: 2}[v.File], v.Raw, b.PartitionID, b.ProjectID); err != nil {
			return err
		}
	}
	return nil
}

// finishJob ends a job which ran: a failure may be allowed, or tried again.
func (s *API) finishJob(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, status, reason string, exit *int) error {
	if b.Status == "canceling" {
		status = "canceled"
	}
	if exit != nil {
		b.ExitCode = core.Ptr(int16(min(max(*exit, 0), 32767)))
	}
	if status == "failed" {
		n, ok := jobFailures[reason]
		if !ok {
			n = 0
		}
		b.FailureReason = &n
		o := b.conf().Options
		if codes := o.at("allow_failure_criteria").list("exit_codes"); exit != nil {
			for _, c := range codes {
				if jsonText(c) == strconv.Itoa(*exit) {
					b.AllowFailure = true
				}
			}
		}
	}
	reasonID := b.FailureReason
	if err := s.setJobFailed(ctx, tx, p, b, status, reasonID); err != nil {
		return err
	}
	if status == "success" {
		return s.publishLater(ctx, tx, b)
	}
	if status != "failed" {
		return nil
	}
	ok, err := s.mayRetry(ctx, tx, b, reason, exit)
	if err != nil || !ok {
		return err
	}
	n, err := s.again(ctx, tx, p, b, b.UserID)
	if err != nil || !n.action() {
		return err
	}
	return s.start(ctx, tx, p, n)
}

func (s *API) setJobFailed(ctx context.Context, tx pgx.Tx, p *pipeline, b *build, status string, reason *int) error {
	b.FailureReason = reason
	return s.setJob(ctx, tx, p, b, status)
}

// mayRetry reads retry: of the job. GitLab tries again by itself what its own scheduler broke.
func (s *API) mayRetry(ctx context.Context, tx pgx.Tx, b *build, reason string, exit *int) (bool, error) {
	limit := map[string]int{"scheduler_failure": 2, "runner_interrupted": 2, "data_integrity_failure": 0}[reason]
	if r := b.conf().Options.at("retry"); r != nil {
		when, codes := r.strs("when"), r.strs("exit_codes")
		ok := len(when) == 0 && len(codes) == 0 || slices.Contains(when, "always") || slices.Contains(when, reason)
		if exit != nil && slices.Contains(codes, strconv.Itoa(*exit)) {
			ok = true
		}
		if ok {
			limit = r.int("max", 2)
		}
	}
	if limit == 0 {
		return false, nil
	}
	n, err := core.One[int](ctx, tx, `SELECT count(*)::int FROM p_ci_builds WHERE commit_id = $1 AND partition_id = $2 AND name = $3 AND retried`, b.PipelineID, b.PartitionID, b.Name)
	return n < limit, err
}

// dropJob ends a job from the outside: a timeout, a runner which is gone...
func (s *API) dropJob(ctx context.Context, b *build, reason string) error {
	return s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
		now, err := buildByID(ctx, tx, b.ID)
		if err != nil || now == nil || finished(now.Status) {
			return err
		}
		return s.finishJob(ctx, tx, p, now, "failed", reason, nil)
	})
}

// bridge starts the pipeline of a trigger job.
func (s *API) runBridge(ctx context.Context, id int64) error {
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil || b == nil || b.Status != "pending" && b.Status != "running" {
		return err
	}
	drop := func(reason string, messages ...string) error {
		for _, m := range messages {
			if _, err := s.Pool.Exec(ctx, `INSERT INTO p_ci_job_messages (job_id, partition_id, project_id, severity, content) VALUES ($1, $2, $3, 0, $4)`, b.ID, b.PartitionID, b.ProjectID, m[:min(len(m), 10000)]); err != nil {
				return err
			}
		}
		return s.dropJob(ctx, b, reason)
	}
	from, err := pipelineByID(ctx, s.Pool, b.PipelineID)
	if err != nil || from == nil {
		return err
	}
	project, err := s.ProjectByID(ctx, b.ProjectID)
	if err != nil || project == nil {
		return err
	}
	u, err := s.UserByID(ctx, core.Deref(b.UserID))
	if err != nil {
		return err
	}
	run := &ciRun{s: s, project: project, pipe: from, user: u}
	if err := s.givenTo(ctx, run); err != nil {
		return err
	}
	info := infoOf(b, u)
	if info.Dotenv, err = s.dotenvOf(ctx, b); err != nil {
		return err
	}
	all, err := run.vars(ctx, info)
	if err != nil {
		return err
	}
	vars := all.hash()
	vars["CI_PIPELINE_ID"], vars["CI_PIPELINE_URL"] = fmt.Sprint(from.ID), s.WebURL("%s/-/pipelines/%d", project.FullPath, from.ID)
	o := b.conf().Options
	if up := o.at("bridge_needs"); up != nil && o["trigger"] == nil {
		return s.mirrorUpstream(ctx, b, u, ci.Expand(up.str("pipeline"), vars, false), drop)
	}
	t := o.at("trigger")
	n := newPipeline{User: u, Bridge: b, From: from, Source: "pipeline"}
	child := t["include"] != nil
	if child {
		n.Project, n.Source, n.Ref, n.SHA, n.Before, n.Tag = project, "parent_pipeline", from.Ref, from.SHA, from.BeforeSHA, from.Tag
		if from.MergeRequestID != nil {
			if n.MR, err = s.mergeByID(ctx, *from.MergeRequestID); err != nil {
				return err
			}
		}
		depth, err := core.One[int](ctx, s.Pool, `WITH RECURSIVE up(id) AS (SELECT $1::bigint UNION ALL SELECT l.source_pipeline_id FROM ci_sources_pipelines l JOIN up ON l.pipeline_id = up.id WHERE l.source_project_id = l.project_id) SELECT count(*)::int FROM up`, from.ID)
		if err != nil {
			return err
		}
		if depth > 2 {
			return drop("reached_max_descendant_pipelines_depth")
		}
		n.Content = s.childContent(ctx, t, vars)
	} else {
		path := ci.Expand(t.str("project"), vars, false)
		target, err := s.ProjectByRef(ctx, path)
		if err != nil {
			return err
		}
		var x *Project
		if target != nil {
			level, err := s.ProjectAccess(ctx, u, target)
			if err != nil {
				return err
			}
			x = &Project{Project: target, Level: level, User: u}
		}
		switch {
		case x == nil || !x.Can(ReadProject):
			return drop("downstream_bridge_project_not_found")
		case target.ID == project.ID:
			return drop("invalid_bridge_trigger")
		case !x.Can(Develop):
			return drop("insufficient_bridge_permissions")
		}
		n.Project = target
		ref := ci.Expand(t.str("branch"), vars, false)
		if ref == "" {
			ref = s.Repo(target).DefaultBranch(ctx)
		}
		if n.Ref, n.SHA, n.Tag, err = s.refFor(ctx, target, ref); errors.Is(err, errNoRef) {
			return drop("downstream_pipeline_creation_failed", "Reference not found")
		}
		loop, err := core.One[bool](ctx, s.Pool, `WITH RECURSIVE up(id) AS (SELECT $1::bigint UNION ALL SELECT l.source_pipeline_id FROM ci_sources_pipelines l JOIN up ON l.pipeline_id = up.id)
			SELECT EXISTS (SELECT 1 FROM up JOIN p_ci_pipelines p ON p.id = up.id WHERE p.source <> 12 GROUP BY p.project_id, p.ref, p.source HAVING count(*) > 2)`, from.ID)
		if err != nil {
			return err
		}
		if loop {
			return drop("pipeline_loop_detected")
		}
	}
	n.Given = s.forwarded(b, run, t, info.Dotenv, vars)
	if in := t.at("inputs"); in != nil {
		n.Inputs = ci.NewMap()
		m, _ := ci.FromJSON(map[string]any(in)).(*ci.Map)
		for _, k := range m.Keys {
			v := m.Get(k)
			if text, ok := v.(string); ok {
				v = ci.Expand(text, vars, false)
			}
			n.Inputs.Set(k, v)
		}
	}
	if done, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM ci_sources_pipelines WHERE source_job_id = $1)`, b.ID); err != nil || done {
		return err // the instance which began this stopped after its creation
	}
	if err := s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error { return s.setJob(ctx, tx, p, b, "running") }); err != nil {
		return err
	}
	down, err := s.CreatePipeline(ctx, n)
	var why *refused
	switch {
	case errors.As(err, &why):
		return drop("downstream_pipeline_creation_failed", why.list...)
	case err != nil:
		return err
	case down.YAMLErrors != nil:
		return drop("downstream_pipeline_creation_failed", *down.YAMLErrors)
	case t.str("strategy") != "":
		return s.followDownstream(ctx, down)
	}
	return s.endBridge(ctx, b, "success")
}

func (s *API) endBridge(ctx context.Context, b *build, status string) error {
	return s.ciTx(ctx, b.PipelineID, func(tx pgx.Tx, p *pipeline) error {
		now, err := buildByID(ctx, tx, b.ID)
		if err != nil || now == nil || now.Status == status {
			return err
		}
		if status == "failed" {
			now.FailureReason = core.Ptr(0)
		}
		return s.setJobFailed(ctx, tx, p, now, status, now.FailureReason)
	})
}

// childContent is the configuration of a child pipeline: the files named by the job, and
// the ones made by other jobs.
func (s *API) childContent(ctx context.Context, t opts, vars map[string]string) string {
	list := []any{}
	src := t.list("include")
	if src == nil {
		src = []any{t["include"]}
	}
	for _, x := range src {
		if m, ok := x.(map[string]any); ok && m["artifact"] != nil {
			c := map[string]any{"artifact": ci.Expand(jsonText(m["artifact"]), vars, false), "job": jsonText(m["job"])}
			if m["inputs"] != nil {
				c["inputs"] = m["inputs"]
			}
			list = append(list, c)
			continue
		}
		list = append(list, x)
	}
	return ci.ToYAML(ci.FromJSON(map[string]any{"include": list}))
}

// forwarded are the variables given to the pipeline a job starts.
func (s *API) forwarded(b *build, run *ciRun, t opts, dotenv varList, vars map[string]string) varList {
	f := t.at("forward")
	var all varList
	if f["yaml_variables"] != false {
		for _, v := range b.conf().YAMLVariables {
			all = append(all, ciVar{Key: v.Key, Value: v.text(), Raw: v.Raw})
		}
	}
	if f["pipeline_variables"] == true {
		all = append(append(all, dotenv...), run.given...)
	}
	last := map[string]ciVar{}
	var keys []string
	for _, v := range all {
		if !v.Raw {
			v.Value = ci.Expand(v.Value, vars, false)
		}
		if _, ok := last[v.Key]; !ok {
			keys = append(keys, v.Key)
		}
		last[v.Key] = v
	}
	out := varList{}
	for _, k := range keys {
		out = append(out, last[k])
	}
	return out
}

// followDownstream gives the status of a pipeline to the job which waits for it.
func (s *API) followDownstream(ctx context.Context, down *pipeline) error {
	ids, err := core.Col[int64](ctx, s.Pool, `SELECT source_job_id FROM ci_sources_pipelines WHERE pipeline_id = $1 AND source_job_id IS NOT NULL UNION SELECT id FROM p_ci_builds WHERE upstream_pipeline_id = $1 AND status IN ('pending', 'running')`, down.ID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		b, err := buildByID(ctx, s.Pool, id)
		if err != nil || b == nil {
			return err
		}
		strategy := b.conf().Options.at("trigger").str("strategy")
		if strategy == "" && b.conf().Options["bridge_needs"] == nil || b.Retried {
			continue
		}
		status := down.Status
		switch {
		case strategy == "mirror" && (status == "manual" || status == "skipped" || status == "scheduled"):
		case status == "manual" || !finished(status):
			continue
		case status == "skipped" && strategy != "mirror":
			status = "failed"
			if b.conf().Options["bridge_needs"] != nil {
				status = "skipped"
			}
		}
		if err := s.endBridge(ctx, b, status); err != nil {
			return err
		}
	}
	return nil
}

func (s *API) mirrorUpstream(ctx context.Context, b *build, u *core.User, path string, drop func(string, ...string) error) error {
	p, err := s.ProjectByRef(ctx, path)
	if err != nil {
		return err
	}
	if p == nil {
		return drop("upstream_bridge_project_not_found")
	}
	level, err := s.ProjectAccess(ctx, u, p)
	if err != nil {
		return err
	}
	if !(&Project{Project: p, Level: level, User: u}).Can(ReadBuilds) {
		return drop("insufficient_upstream_permissions")
	}
	w := &core.Where{}
	w.Add("p.project_id = ? AND p.ref = ? AND p.source <> 12", p.ID, s.Repo(p).DefaultBranch(ctx))
	list, err := pipelines(ctx, s.Pool, w, "ORDER BY p.id DESC LIMIT 1")
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return drop("upstream_bridge_project_not_found")
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE p_ci_builds SET upstream_pipeline_id = $2, upstream_pipeline_partition_id = $3 WHERE id = $1`, b.ID, list[0].ID, list[0].PartitionID); err != nil {
		return err
	}
	return s.followDownstream(ctx, &list[0])
}

// resource gives the free places of a resource group to the jobs which wait for one.
func (s *API) resource(ctx context.Context, groupID int64) error {
	type waiting struct{ ID, PartitionID, CommitID int64 }
	var next []waiting
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		mode, err := core.One[int](ctx, tx, `SELECT coalesce(process_mode, 0) FROM ci_resource_groups WHERE id = $1 FOR NO KEY UPDATE`, groupID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE ci_resources r SET build_id = NULL, partition_id = NULL WHERE resource_group_id = $1 AND build_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM p_ci_builds b WHERE b.id = r.build_id AND b.status NOT IN ('success', 'failed', 'canceled', 'skipped'))`, groupID); err != nil {
			return err
		}
		free, err := core.Col[int64](ctx, tx, `SELECT id FROM ci_resources WHERE resource_group_id = $1 AND build_id IS NULL ORDER BY id`, groupID)
		if err != nil || len(free) == 0 {
			return err
		}
		order := "b.id"
		status := `b.status = 'waiting_for_resource'`
		switch mode {
		case 1, 2: // the turn of a pipeline comes even before its job is ready
			order = map[int]string{1: "b.commit_id, b.id", 2: "b.commit_id DESC, b.id DESC"}[mode]
			status = `b.status IN ('created', 'scheduled', 'waiting_for_resource')`
		case 3:
			order = "b.commit_id DESC, b.id DESC"
		}
		type row struct {
			waiting
			Status string
		}
		list, err := core.Rows[row](ctx, tx, `SELECT b.id, b.partition_id, b.commit_id, b.status FROM p_ci_builds b WHERE b.resource_group_id = $1 AND NOT coalesce(b.retried, false) AND `+status+` ORDER BY `+order+` LIMIT 50`, groupID)
		if err != nil {
			return err
		}
		for i, r := range list {
			if i >= len(free) {
				break
			}
			if r.Status != "waiting_for_resource" {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE ci_resources SET build_id = $2, partition_id = $3, updated_at = now() WHERE id = $1`, free[i], r.ID, r.PartitionID); err != nil {
				return err
			}
			next = append(next, r.waiting)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, x := range next {
		if err := s.ciTx(ctx, x.CommitID, func(tx pgx.Tx, p *pipeline) error {
			b, err := buildByID(ctx, tx, x.ID)
			if err != nil || b == nil || b.Status != "waiting_for_resource" {
				return err
			}
			return s.setJob(ctx, tx, p, b, "pending")
		}); err != nil {
			return err
		}
	}
	return nil
}

func jsonText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	}
	raw, _ := json.Marshal(v)
	return strings.TrimSpace(string(raw))
}
