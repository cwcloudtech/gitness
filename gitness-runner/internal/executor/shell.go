package executor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
)

// shell runs the scripts on the host, as the user of the runner.
type shell struct {
	conf config.Config
	job  *Job
}

func (s *shell) Prepare(context.Context) error {
	if s.job.Image.Name != "" || len(s.job.Services) > 0 {
		_, _ = s.job.Log.Write([]byte("WARNING: the shell executor ignores image and services\n"))
	}
	return nil
}

func (s *shell) Helper(ctx context.Context, spec helper.Spec) error {
	return helper.Run(ctx, spec, s.job.Log)
}

func (s *shell) Script(ctx context.Context, _, script string) error {
	name := s.conf.Shell
	var args []string
	if s.conf.PowerShell() {
		args = powerShellArgs
	} else if _, err := exec.LookPath(name); err != nil {
		name = "sh"
	}
	cmd := exec.CommandContext(ctx, name, args...)
	for _, kv := range os.Environ() { // the jobs don't have to know the token of the runner
		if !strings.HasPrefix(kv, "GITNESS_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, s.job.Vars.Env()...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), s.job.Log, s.job.Log
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		killGroup(cmd) // what the script left in the background
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return ExitError{exit.ExitCode()}
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

func (s *shell) Cleanup(context.Context) { _ = os.RemoveAll(s.job.Vars.TmpDir) }
