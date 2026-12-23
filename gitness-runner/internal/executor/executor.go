// Package executor runs the scripts of a job: in containers, in pods or on the host.
package executor

import (
	"context"
	"fmt"
	"io"

	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/vars"
)

// Job is a job being run. The directories are those seen by its scripts.
type Job struct {
	*client.Job
	Vars     vars.Set
	Slot     int    // among the jobs of the same project running now
	RunnerID string // the public part of the runner's token
	SystemID string
	Log      io.Writer
}

// Executor runs a job. When the context of a method is done, what it runs is stopped.
type Executor interface {
	// Prepare pulls the images, and starts the services.
	Prepare(ctx context.Context) error
	// Helper does a stage of the runner.
	Helper(ctx context.Context, spec helper.Spec) error
	// Script runs a script of the user.
	Script(ctx context.Context, script string) error
	// Cleanup removes everything that was created.
	Cleanup(ctx context.Context)
}

// ExitError is a script that failed.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return fmt.Sprintf("exit code %d", e.Code) }

// New makes the executor of the configuration.
func New(c config.Config, job *Job) (Executor, error) {
	switch c.Executor {
	case "docker":
		return newDocker(c, job)
	case "shell":
		return &shell{conf: c, job: job}, nil
	case "kubernetes":
		return newKube(c, job)
	}
	return nil, fmt.Errorf("GITNESS_RUNNER_EXECUTOR: docker, shell or kubernetes is expected, got %q", c.Executor)
}
