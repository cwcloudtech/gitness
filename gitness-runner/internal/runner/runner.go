// Package runner asks the server for jobs and runs them.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gitness-runner/internal/autoscale"
	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/executor"
	"gitness-runner/internal/telemetry"
)

// Runner is the whole program.
type Runner struct {
	conf     config.Config
	version  string
	revision string
	c        *client.Client
	ca       []byte
	metrics  *telemetry.Metrics
	tracer   telemetry.Tracer
	pool     *autoscale.Pool

	mu    sync.Mutex
	slots map[int64]map[int]bool // the used ones, by project; project 0 is all of them
}

// state is what the runner keeps in its data directory.
type state struct {
	SystemID string `json:"system_id"`
	URL      string `json:"url,omitempty"`
	Token    string `json:"token,omitempty"`
}

// New prepares a runner.
func New(conf config.Config, version, revision string) (*Runner, error) {
	if err := conf.Err(); err != nil {
		return nil, err
	}
	if !slices.Contains(executor.Names, conf.Executor) {
		return nil, fmt.Errorf("GITNESS_RUNNER_EXECUTOR: %s is expected, got %q", strings.Join(executor.Names, ", "), conf.Executor)
	}
	r := &Runner{conf: conf, version: version, revision: revision, slots: map[int64]map[int]bool{},
		metrics: telemetry.NewMetrics(version, conf.Concurrency), tracer: telemetry.Tracer{Endpoint: conf.OTELEndpoint, Version: version}}
	if conf.CAFile != "" {
		var err error
		if r.ca, err = os.ReadFile(conf.CAFile); err != nil {
			return nil, err
		}
	}
	containers := conf.Containers()
	goos, arch := config.Platform()
	r.c = client.New(conf.URL, r.ca)
	r.c.Info = client.Info{Name: "gitness-runner", Version: version, Revision: revision, Platform: goos, Architecture: arch, Executor: conf.Executor,
		Features: map[string]bool{
			"variables": true, "image": containers, "services": containers, "artifacts": true, "cache": true, "fallback_cache_keys": true,
			"upload_multiple_artifacts": true, "upload_raw_artifacts": true, "artifacts_exclude": true, "refspecs": true, "masking": true,
			"raw_variables": true, "multi_build_steps": true, "trace_checksum": true, "trace_size": true, "trace_reset": true, "cancelable": true,
			"cancel_gracefully": true, "return_exit_code": true, "service_variables": containers, "service_multiple_aliases": containers,
			"image_executor_opts": containers, "service_executor_opts": containers, "shared": conf.SharedBuilds,
		}}
	return r, nil
}

func (r *Runner) stateFile() string { return filepath.Join(r.conf.DataDir, "runner.json") }

// identify finds the token of the runner, registering it the first time with a registration token.
func (r *Runner) identify(ctx context.Context) error {
	var st state
	if b, err := os.ReadFile(r.stateFile()); err == nil {
		if err := json.Unmarshal(b, &st); err != nil {
			return fmt.Errorf("%s: %w", r.stateFile(), err)
		}
	}
	save := func() error {
		if err := os.MkdirAll(r.conf.DataDir, 0o700); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(st, "", "  ")
		return os.WriteFile(r.stateFile(), append(b, '\n'), 0o600)
	}
	if st.SystemID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		st.SystemID = "s_" + hex.EncodeToString(b)
		if err := save(); err != nil {
			slog.Warn("the identity of the runner isn't kept", "error", err)
			st.SystemID = "r_" + st.SystemID[2:]
		}
	}
	r.c.SystemID, r.c.Token = st.SystemID, r.conf.Token
	if r.c.Token == "" && st.URL == r.conf.URL {
		r.c.Token = st.Token
	}
	if r.c.Token != "" {
		err := retry(ctx, func() error { return r.c.Verify(ctx) })
		if client.Code(err) != http.StatusForbidden || r.conf.Token != "" || r.conf.RegistrationToken == "" {
			if err != nil {
				return fmt.Errorf("the token of the runner isn't accepted: %w", err)
			}
			return nil
		}
		slog.Warn("the server doesn't know this runner any more, registering it again")
	}
	if r.conf.RegistrationToken == "" {
		return errors.New("GITNESS_RUNNER_TOKEN or GITNESS_RUNNER_REGISTRATION_TOKEN is needed")
	}
	err := retry(ctx, func() (err error) {
		st.Token, err = r.c.Register(ctx, client.Registration{Token: r.conf.RegistrationToken, Description: r.conf.Name, TagList: r.conf.Tags,
			RunUntagged: r.conf.RunUntagged, Locked: r.conf.Locked, MaximumTimeout: r.conf.MaxTimeout})
		return err
	})
	if err != nil {
		return fmt.Errorf("registration: %w", err)
	}
	r.c.Token, st.URL = st.Token, r.conf.URL
	if err := save(); err != nil {
		return fmt.Errorf("the token of the runner can't be kept: %w", err)
	}
	slog.Info("runner registered", "name", r.conf.Name)
	return nil
}

// retry waits for a server that doesn't answer yet. A 4xx is final.
func retry(ctx context.Context, f func() error) error {
	for wait := time.Second; ; wait = min(2*wait, time.Minute) {
		err := f()
		if code := client.Code(err); err == nil || code >= 400 && code < 500 && code != 429 {
			return err
		}
		slog.Warn("the server isn't available, trying again", "error", err, "wait", wait.String())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

var tokenKind = regexp.MustCompile(`^(gl[a-z]+-)?(t\d_)?`)

// shortToken is the public part of the token, which names the containers.
func shortToken(token string) string {
	t := strings.TrimPrefix(token, tokenKind.FindString(token))
	return strings.Trim(t[:min(9, len(t))], "-_.")
}

// Run takes jobs until ctx is done, then waits for those that run. When abort is done, they're stopped.
func (r *Runner) Run(ctx, abort context.Context) error {
	r.serveMetrics()
	if err := r.identify(ctx); err != nil {
		return err
	}
	if r.conf.Instances() {
		var err error
		if r.pool, err = autoscale.New(r.conf, r.c.SystemID); err != nil {
			return err
		}
		scaling, stop := context.WithCancel(context.WithoutCancel(ctx))
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			r.pool.Run(scaling)
		}()
		defer func() {
			stop()
			<-ended
			r.pool.Close()
		}()
	}
	if r.conf.Executor == "docker" || r.conf.Executor == "docker-windows" {
		if err := executor.RemoveLeftovers(ctx, r.conf, r.c.SystemID); err != nil {
			return fmt.Errorf("docker (%s): %w", r.conf.DockerHost, err)
		}
	}
	slog.Info("waiting for jobs", "url", r.conf.URL, "executor", r.conf.Executor, "concurrency", r.conf.Concurrency, "system_id", r.c.SystemID, "version", r.version)

	free := make(chan struct{}, r.conf.Concurrency)
	var jobs sync.WaitGroup
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			continue
		case free <- struct{}{}:
		}
		job, wait := r.ask(ctx)
		if job != nil {
			jobs.Go(func() {
				defer func() { <-free }()
				r.runJob(abort, job)
			})
			continue
		}
		<-free
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	slog.Info("no more jobs are taken, waiting for the running ones")
	jobs.Wait()
	return nil
}

// ask asks for a job. Without one, it tells how long to wait.
func (r *Runner) ask(ctx context.Context) (*client.Job, time.Duration) {
	// Not cancelled by a shutdown: the server could give a job that nobody would run.
	ask, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	job, err := r.c.RequestJob(ask)
	switch code := client.Code(err); {
	case job != nil:
		r.metrics.Request("job")
		return job, 0
	case err == nil:
		r.metrics.Request("none")
	case code == http.StatusConflict: // another runner took it
		r.metrics.Request("conflict")
		return nil, 0
	default:
		r.metrics.Request("error")
		slog.Warn("no answer to the request for a job", "error", err)
		wait := 10 * r.conf.CheckInterval
		var s *client.StatusError
		if errors.As(err, &s) {
			wait = max(wait, s.RetryAfter)
		}
		return nil, min(wait, 5*time.Minute)
	}
	return nil, r.conf.CheckInterval
}

// take reserves the smallest free number among the jobs of a project.
func (r *Runner) take(project int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	used := r.slots[project]
	if used == nil {
		used = map[int]bool{}
		r.slots[project] = used
	}
	n := 0
	for used[n] {
		n++
	}
	used[n] = true
	return n
}

func (r *Runner) release(project int64, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.slots[project], n)
}

func (r *Runner) serveMetrics() {
	if r.conf.MetricsAddr == "off" {
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", r.metrics)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"ok","version":%q}`+"\n", r.version)
	})
	srv := &http.Server{Addr: r.conf.MetricsAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			slog.Warn("the metrics aren't served", "address", r.conf.MetricsAddr, "error", err)
		}
	}()
}
