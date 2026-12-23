package executor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/remote"
)

// machine runs the scripts of a job on another machine, over SSH. It copies the runner there, to do the other stages.
type machine struct {
	conf   config.Config
	job    *Job
	c      *remote.Client
	helper string // the command of the helper, empty when there's no runner for this machine
}

// sshExec is a machine that is always there.
type sshExec struct{ machine }

func (s *sshExec) Prepare(ctx context.Context) error {
	if s.conf.SSH.Host == "" {
		return errors.New("GITNESS_RUNNER_SSH_HOST is needed")
	}
	return s.connect(ctx, s.conf.SSH.Host, s.conf.SSH.Port)
}

func (s *sshExec) Cleanup(ctx context.Context) { s.leave(ctx) }

func (m *machine) connect(ctx context.Context, host, port string) error {
	m.leave(ctx)
	if m.job.Image.Name != "" || len(m.job.Services) > 0 {
		m.job.printf("WARNING: the %s executor ignores image and services", m.conf.Executor)
	}
	var err error
	if m.c, err = remote.Dial(ctx, m.conf.SSH, host, port, false); err != nil {
		return err
	}
	if err := m.findHelper(ctx); err != nil {
		return err
	}
	name, _ := m.c.Output(ctx, "hostname")
	m.job.printf("Running on %s...", name)
	return nil
}

// leave ends the connection.
func (m *machine) leave(ctx context.Context) {
	if m.c == nil {
		return
	}
	_, _ = m.c.Output(ctx, remoteShell("rm -rf "+quote(m.job.Vars.TmpDir)+" "+m.pidFile()))
	m.c.Close()
	m.c = nil
}

// remoteShell runs a line with sh, whatever the shell of the user is.
func remoteShell(line string) string { return "exec sh -c " + quote(line) }

// findHelper looks for the runner on the machine, or copies it.
func (m *machine) findHelper(ctx context.Context) error {
	version := m.job.Vars.Get("CI_RUNNER_VERSION")
	if v, err := m.c.Output(ctx, remoteShell("gitness-runner version")); err == nil && v == version && v != "dev" {
		m.helper = "gitness-runner helper"
		return nil
	}
	platform, err := m.c.Output(ctx, "uname -sm")
	if err != nil {
		return fmt.Errorf("the machine isn't a Unix: %w", err)
	}
	path := m.binary(platform)
	if path == "" {
		m.job.printf("WARNING: no gitness-runner for %s in %s: the machine only gets the sources, without LFS, caches nor artifacts", platform, m.conf.HelperDir)
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return err
	}
	target := fmt.Sprintf(`"$HOME"/.gitness-runner/bin/gitness-runner-%.12x`, sum.Sum(nil))
	m.helper = target + " helper"
	if _, err := m.c.Output(ctx, remoteShell("test -x "+target)); err == nil {
		return nil
	}
	m.job.printf("Copying gitness-runner to the machine (%s)...", platform)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var out strings.Builder
	copying := fmt.Sprintf(`umask 077; mkdir -p "$HOME"/.gitness-runner/bin && cat > %s.$$ && chmod 700 %s.$$ && mv %s.$$ %s`, target, target, target, target)
	code, err := m.c.Run(ctx, remoteShell(copying), f, &out)
	if err == nil && code != 0 {
		err = errors.New(strings.TrimSpace(out.String()))
	}
	if err != nil {
		return fmt.Errorf("gitness-runner can't be copied to the machine: %w", err)
	}
	return nil
}

// binary is the path of the runner for the answer of `uname -sm`: this one, or a file such as gitness-runner-linux-arm64.
func (m *machine) binary(platform string) string {
	system, arch, _ := strings.Cut(strings.ToLower(platform), " ")
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	case "i386", "i686":
		arch = "386"
	case "armv6l", "armv7l":
		arch = "arm"
	}
	if system == runtime.GOOS && arch == runtime.GOARCH {
		if p, err := os.Executable(); err == nil {
			return p
		}
	}
	p := filepath.Join(m.conf.HelperDir, "gitness-runner-"+system+"-"+arch)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// pidFile has the process of the running command, to stop it.
func (m *machine) pidFile() string {
	return quote(fmt.Sprintf("/tmp/.gitness-runner-%s-%d", m.job.RunnerID, m.job.ID))
}

func (m *machine) run(ctx context.Context, command, stdin string) error {
	if m.c == nil {
		return errors.New("the machine isn't connected")
	}
	// sshd starts each command in its own session: its process is also the group of all those it starts.
	code, err := m.c.Run(ctx, remoteShell("umask 022; echo $$ > "+m.pidFile()+"; "+command), strings.NewReader(stdin), m.job.Log)
	if ctx.Err() != nil {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_, _ = m.c.Output(stop, remoteShell("p=$(cat "+m.pidFile()+"); kill -TERM -$p; sleep 2; kill -KILL -$p"))
		return context.Cause(ctx)
	}
	if err == nil && code != 0 {
		return ExitError{code}
	}
	return err
}

func (m *machine) Helper(ctx context.Context, spec helper.Spec) error {
	if m.helper == "" {
		script, err := helperScript(m.conf, spec)
		if err != nil {
			return err
		}
		return m.run(ctx, detectShell, script)
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return m.run(ctx, "exec "+m.helper, string(b))
}

func (m *machine) Script(ctx context.Context, _, script string) error {
	command := detectShell
	if m.conf.PowerShell() {
		command = "exec"
		for _, a := range shellCommand(m.conf) {
			command += " " + quote(a)
		}
	}
	return m.run(ctx, command, withVariables(m.conf, m.job.Vars, script))
}
