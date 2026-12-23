// Package executor runs the scripts of a job: in containers, in pods or on the host.
package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"gitness-runner/internal/autoscale"
	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/glob"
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
	// Script runs a script of the user. The stage is step_script, step_release or after_script.
	Script(ctx context.Context, stage, script string) error
	// Cleanup removes everything that was created.
	Cleanup(ctx context.Context)
}

// ExitError is a script that failed.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return fmt.Sprintf("exit code %d", e.Code) }

// Configurer is an executor that changes the configuration for each job, before Prepare.
type Configurer interface {
	Configure(ctx context.Context) (config.Config, error)
}

// New makes the executor of the configuration. The pool is only needed when the machines are created on demand.
func New(c config.Config, job *Job, pool *autoscale.Pool) (Executor, error) {
	switch c.Executor {
	case "docker", "docker-windows":
		return newDocker(c, job)
	case "docker-autoscaler":
		return &dockerInstance{conf: c, job: job, pool: pool}, nil
	case "shell":
		return &shell{conf: c, job: job}, nil
	case "ssh":
		return &sshExec{machine{conf: c, job: job}}, nil
	case "instance":
		return &instance{machine: machine{conf: c, job: job}, pool: pool}, nil
	case "virtualbox":
		return &vm{machine: machine{conf: c, job: job}, driver: virtualbox{c.VM}}, nil
	case "parallels":
		return &vm{machine: machine{conf: c, job: job}, driver: parallels{c.VM}}, nil
	case "custom":
		return &custom{conf: c, job: job}, nil
	case "kubernetes":
		return newKube(c, job)
	}
	return nil, fmt.Errorf("GITNESS_RUNNER_EXECUTOR: %s is expected, got %q", strings.Join(Names, ", "), c.Executor)
}

// Names is the executors.
var Names = []string{"docker", "docker-windows", "docker-autoscaler", "kubernetes", "shell", "ssh", "instance", "virtualbox", "parallels", "custom"}

func (j *Job) printf(format string, args ...any) { fmt.Fprintf(j.Log, format+"\n", args...) }

// allowed refuses an image that no pattern of the runner matches. Its default image always is allowed.
func allowed(what, image, standard string, patterns []string) error {
	if len(patterns) == 0 || image == standard || slices.ContainsFunc(patterns, func(p string) bool { return glob.Match(p, image) }) {
		return nil
	}
	return fmt.Errorf("the runner doesn't allow the %s %s, only %s", what, image, strings.Join(patterns, ", "))
}

// merge adds the options of the operator to a JSON object: the objects are merged, the elements of a list with the same
// name too, and the others are added.
func merge(base, extra map[string]any) map[string]any {
	if len(extra) == 0 {
		return base
	}
	b, _ := json.Marshal(base) // a copy where the lists and the objects have the types of JSON
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	mergeInto(out, extra)
	return out
}

func mergeInto(out, extra map[string]any) {
	for k, v := range extra {
		switch v := v.(type) {
		case map[string]any:
			if old, ok := out[k].(map[string]any); ok {
				mergeInto(old, v)
				continue
			}
		case []any:
			if old, ok := out[k].([]any); ok {
				out[k] = mergeLists(old, v)
				continue
			}
		}
		out[k] = v
	}
}

func mergeLists(old, extra []any) []any {
	for _, e := range extra {
		item, _ := e.(map[string]any)
		i := slices.IndexFunc(old, func(o any) bool {
			other, _ := o.(map[string]any)
			return item["name"] != nil && other["name"] == item["name"]
		})
		if i < 0 {
			old = append(old, e)
		} else {
			mergeInto(old[i].(map[string]any), item)
		}
	}
	return old
}
