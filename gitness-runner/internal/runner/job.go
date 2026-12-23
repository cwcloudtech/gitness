package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/executor"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/telemetry"
	"gitness-runner/internal/trace"
	"gitness-runner/internal/vars"
)

// Why a job is stopped before its end.
var (
	errCanceling   = errors.New("canceled")               // after_script still runs
	errCanceled    = errors.New("canceled by the server") // nothing else runs
	errInterrupted = errors.New("the runner is stopping") // killed by the operator
)

type timeoutError struct{ after time.Duration }

func (e timeoutError) Error() string {
	return fmt.Sprintf("execution took longer than %s", e.after)
}

// run is a job being run.
type run struct {
	*Runner
	conf   config.Config // the one of the runner, or changed by the driver of the job
	slot   int
	job    *client.Job
	vars   vars.Set
	dir    string
	log    *trace.Trace
	exec   executor.Executor
	spans  []telemetry.Span
	soft   context.Context // stopped when the job is being cancelled
	hard   context.Context // stopped when the job is over for the server
	failed bool
}

func (r *Runner) runJob(abort context.Context, job *client.Job) {
	start := time.Now()
	slot, project := r.take(0), r.take(job.JobInfo.ProjectID+1)
	defer r.release(0, slot)
	defer r.release(job.JobInfo.ProjectID+1, project)
	r.metrics.JobStarted()
	log := slog.With("job", job.ID, "project", job.JobInfo.ProjectFullPath)
	log.Info("job started", "name", job.JobInfo.Name)

	j := &run{Runner: r, conf: r.conf, slot: slot, job: job}
	j.addDefaults()
	j.setVariables(project)

	hard, stopHard := context.WithCancelCause(context.Background())
	defer stopHard(nil)
	defer context.AfterFunc(abort, func() { stopHard(errInterrupted) })()
	if job.RunnerInfo.Timeout > 0 {
		limit := time.Duration(job.RunnerInfo.Timeout) * time.Second
		var cancel context.CancelFunc
		hard, cancel = context.WithTimeoutCause(hard, limit, timeoutError{limit})
		defer cancel()
	}
	soft, stopSoft := context.WithCancelCause(hard)
	defer stopSoft(nil)
	j.hard, j.soft = hard, soft

	j.log = trace.New(r.c, job, trace.NewMasker(j.secrets(), job.Features.TokenMaskPrefixes), r.conf.OutputLimit, j.vars.Bool("CI_DEBUG_TRACE"),
		func(status string) {
			switch status {
			case "canceling":
				stopSoft(errCanceling)
			case "canceled", "failed", "forbidden":
				stopHard(errCanceled)
			}
		})
	err := j.run(project)
	update := j.conclude(err)

	end, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := j.log.Finish(end, update); err != nil && !errors.Is(hard.Err(), context.Canceled) {
		log.Error("the server doesn't have the end of the job", "error", err)
	}
	r.metrics.JobFinished(update.State, update.FailureReason, time.Since(start))
	log.Info("job finished", "state", update.State, "failure_reason", update.FailureReason, "duration", time.Since(start).Round(time.Millisecond).String())
	r.tracer.Send(telemetry.Span{Name: "job", Start: start, End: time.Now(), Err: err, Attributes: map[string]string{
		"ci.job.id": strconv.FormatInt(job.ID, 10), "ci.job.name": job.JobInfo.Name, "ci.job.stage": job.JobInfo.Stage,
		"ci.project.path": job.JobInfo.ProjectFullPath, "ci.job.state": update.State,
	}}, j.spans)
}

// addDefaults adds the variables and the hook of the configuration of the runner. Those of the job win.
func (r *run) addDefaults() {
	var list []vars.Variable
	for _, k := range slices.Sorted(maps.Keys(r.conf.Environment)) {
		list = append(list, vars.Variable{Key: k, Value: r.conf.Environment[k], Public: true})
	}
	r.job.Variables = append(list, r.job.Variables...)
	if r.conf.PreSourcesScript != "" {
		r.job.Hooks = append([]client.Hook{{Name: "pre_get_sources_script", Script: []string{r.conf.PreSourcesScript}}}, r.job.Hooks...)
	}
}

// setVariables adds the variables that only the runner knows, and expands them all.
func (r *run) setVariables(project int) {
	short := shortToken(r.c.Token)
	set := vars.Set{List: r.job.Variables}
	projectPath := r.job.JobInfo.ProjectFullPath
	if projectPath == "" {
		projectPath = set.Get("CI_PROJECT_PATH")
	}
	if projectPath == "" {
		projectPath = fmt.Sprintf("project-%d", r.job.JobInfo.ProjectID)
	}
	builds := r.conf.BuildsDir
	if r.conf.SharedBuilds {
		builds = path.Join(builds, short, strconv.Itoa(project))
	}
	goos, arch := config.Platform()
	add := func(key, value string) {
		set.List = append(set.List, vars.Variable{Key: key, Value: value, Public: true, Raw: true})
	}
	add("CI_BUILDS_DIR", builds)
	add("CI_SERVER", "yes")
	add("CI_CONCURRENT_ID", strconv.Itoa(r.slot))
	add("CI_CONCURRENT_PROJECT_ID", strconv.Itoa(project))
	add("CI_RUNNER_SHORT_TOKEN", short)
	add("CI_RUNNER_VERSION", r.version)
	add("CI_RUNNER_REVISION", r.revision)
	add("CI_RUNNER_EXECUTABLE_ARCH", goos+"/"+arch)
	add("CI_JOB_TIMEOUT", strconv.Itoa(r.job.RunnerInfo.Timeout))
	if r.conf.SharedBuilds {
		add("CI_SHARED_ENVIRONMENT", "true")
	} else {
		add("CI_DISPOSABLE_ENVIRONMENT", "true")
	}
	if len(r.ca) > 0 {
		set.List = append(set.List, vars.Variable{Key: "CI_SERVER_TLS_CA_FILE", Value: string(r.ca), File: true, Raw: true})
	}
	r.dir = path.Join(builds, projectPath)
	if p := path.Clean(set.Expand(set.Get("GIT_CLONE_PATH"))); strings.HasPrefix(p, builds+"/") {
		r.dir = p
	}
	add("CI_PROJECT_DIR", r.dir)
	set.TmpDir = r.dir + ".tmp"
	r.vars = set.ExpandAll()
}

// secrets is what the log never shows.
func (r *run) secrets() []string {
	out := []string{r.c.Token, r.job.Token}
	for i, v := range r.job.Variables {
		if v.Masked {
			out = append(out, v.Value, r.vars.List[i].Value)
		}
	}
	for _, c := range r.job.Credentials {
		out = append(out, c.Password)
	}
	for _, d := range r.job.Dependencies {
		out = append(out, d.Token)
	}
	return out
}

func (r *run) section(name, title string, f func() error) error {
	start := time.Now()
	err := r.log.Section(name, title, f)
	r.spans = append(r.spans, telemetry.Span{Name: name, Start: start, End: time.Now(), Err: err})
	return err
}

// run does the job. The error is why it failed.
func (r *run) run(project int) error {
	short := shortToken(r.c.Token)
	fmt.Fprintf(r.log, "Running with gitness-runner %s (%s)\n  on %s %s, system ID: %s\n", r.version, r.revision, r.conf.Name, short, r.c.SystemID)

	var err error
	job := &executor.Job{Job: r.job, Vars: r.vars, Slot: project, RunnerID: short, SystemID: r.c.SystemID, Log: r.log}
	r.exec, err = executor.New(r.conf, job, r.pool)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		r.exec.Cleanup(ctx)
	}()
	err = r.section("prepare_executor", fmt.Sprintf("Preparing the %q executor", r.conf.Executor), func() error {
		if e, ok := r.exec.(executor.Configurer); ok {
			if r.conf, err = e.Configure(r.soft); err != nil {
				return err
			}
			r.setVariables(project)
			job.Vars = r.vars
		}
		return r.attempts("EXECUTOR_JOB_SECTION_ATTEMPTS", func() error { return r.exec.Prepare(r.soft) })
	})
	if err != nil {
		return err
	}
	for _, s := range []struct{ stage, title, attempts string }{
		{helper.Sources, "Getting source from Git repository", "GET_SOURCES_ATTEMPTS"},
		{helper.RestoreCache, "Restoring cache", "RESTORE_CACHE_ATTEMPTS"},
		{helper.Download, "Downloading artifacts", "ARTIFACT_DOWNLOAD_ATTEMPTS"},
	} {
		if err := r.stage(r.soft, s.stage, s.stage, s.title, s.attempts); err != nil {
			return err
		}
	}

	err = r.scripts()
	r.failed = err != nil
	if r.hard.Err() != nil {
		return err
	}
	r.afterScript(err)
	if errors.Is(err, errCanceling) || r.hard.Err() != nil {
		return err
	}
	suffix, title := "", " for successful job"
	if r.failed {
		suffix, title = "_on_failure", " for failed job"
	}
	if e := r.stage(r.hard, helper.SaveCache, "archive_cache"+suffix, "Saving cache"+title, ""); e != nil {
		r.log.Printf(trace.Yellow, "WARNING: the cache isn't saved: %v", e)
	}
	if suffix == "" {
		suffix = "_on_success"
	}
	if e := r.stage(r.hard, helper.Upload, "upload_artifacts"+suffix, "Uploading artifacts"+title, ""); err == nil {
		err = e
	}
	return err
}

// stage does a stage of the helper, if it has something to do.
func (r *run) stage(ctx context.Context, stage, section, title, attempts string) error {
	spec := helper.Spec{Stage: stage, URL: r.conf.URL, CloneURL: r.conf.CloneURL, CA: string(r.ca), Dir: r.dir, TmpDir: r.vars.TmpDir,
		CacheDir: r.conf.CacheDir, Failed: r.failed, Job: *r.job}
	if r.conf.CloneURL != "" {
		spec.URL = r.conf.CloneURL
	}
	spec.Job.Variables = r.vars.List
	if !spec.Needed() {
		return nil
	}
	err := r.section(section, title, func() error {
		return r.attempts(attempts, func() error { return r.exec.Helper(ctx, spec) })
	})
	if exit, ok := err.(executor.ExitError); ok { // of the runner, not of the script
		err = fmt.Errorf("%s: %s", stage, exit)
	}
	return err
}

// attempts tries f as many times as the variable says, 1 by default and 10 at most.
func (r *run) attempts(variable string, f func() error) error {
	n, _ := strconv.Atoi(r.vars.Get(variable))
	for i := 1; ; i++ {
		err := f()
		if err == nil || i >= min(n, 10) || r.soft.Err() != nil {
			return err
		}
		r.log.Printf(trace.Yellow, "WARNING: %v, trying again (%d/%d)", err, i+1, n)
	}
}

func (r *run) duration(variable string, fallback time.Duration) time.Duration {
	v := r.vars.Get(variable)
	if d, err := time.ParseDuration(strings.ReplaceAll(v, " ", "")); err == nil && d > 0 {
		return d
	}
	return fallback
}

// scripts runs the steps in turn: script, then release.
func (r *run) scripts() error {
	ctx := r.soft
	if d := r.duration("RUNNER_SCRIPT_TIMEOUT", 0); d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, d, timeoutError{d})
		defer cancel()
	}
	var failure error
	for _, s := range r.job.Steps {
		if s.Name == "after_script" || failure != nil && s.When != "always" && s.When != "on_failure" || failure == nil && s.When == "on_failure" {
			continue
		}
		title := fmt.Sprintf("Executing %q stage of the job script", "step_"+s.Name)
		err := r.section("step_"+s.Name, title, func() error {
			commands := append(append([]string{r.conf.PreBuildScript}, s.Script...), r.conf.PostBuildScript)
			return r.exec.Script(ctx, "step_"+s.Name, executor.ScriptFor(r.conf, r.vars, r.dir, nil, commands))
		})
		if ctx.Err() != nil {
			return err
		}
		if err != nil && !s.AllowFailure && failure == nil {
			failure = err
		}
	}
	return failure
}

func (r *run) afterScript(err error) {
	for _, s := range r.job.Steps {
		if s.Name != "after_script" || len(s.Script) == 0 {
			continue
		}
		status := "success"
		if errors.Is(err, errCanceling) {
			status = "canceled"
		} else if err != nil {
			status = "failed"
		}
		limit := r.duration("RUNNER_AFTER_SCRIPT_TIMEOUT", 5*time.Minute)
		ctx, cancel := context.WithTimeoutCause(r.hard, limit, timeoutError{limit})
		defer cancel()
		e := r.section("after_script", "Running after_script", func() error {
			return r.exec.Script(ctx, "after_script", executor.ScriptFor(r.conf, r.vars, r.dir, map[string]string{"CI_JOB_STATUS": status}, s.Script))
		})
		if e != nil {
			r.log.Printf(trace.Yellow, "WARNING: after_script failed, but job will continue unaffected: %v", e)
		}
	}
}

// conclude writes the last line of the log and tells the final state of the job.
func (r *run) conclude(err error) client.Update {
	if err == nil {
		r.log.Printf(trace.Green, "Job succeeded")
		return client.Update{State: "success"}
	}
	u := client.Update{State: "failed", FailureReason: "runner_system_failure"}
	var exit executor.ExitError
	var late timeoutError
	switch {
	case errors.As(err, &exit):
		u.FailureReason, u.ExitCode = "script_failure", &exit.Code
	case errors.As(err, &late):
		u.FailureReason = "job_execution_timeout"
	case errors.Is(err, errCanceling), errors.Is(err, errCanceled):
		u.FailureReason = "script_failure"
	default:
		r.log.Printf(trace.Red, "ERROR: Job failed (system failure): %v", err)
		return u
	}
	r.log.Printf(trace.Red, "ERROR: Job failed: %v", err)
	return u
}
