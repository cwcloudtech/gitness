package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/vars"
)

// custom gives the scripts to the programs of the operator, the way gitlab-runner does.
type custom struct {
	conf   config.Config
	job    *Job
	dir    string
	jobEnv map[string]string
}

// driverConfig is what the config program prints.
type driverConfig struct {
	Driver struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"driver"`
	Hostname          string            `json:"hostname"`
	BuildsDir         string            `json:"builds_dir"`
	CacheDir          string            `json:"cache_dir"`
	BuildsDirIsShared *bool             `json:"builds_dir_is_shared"`
	JobEnv            map[string]string `json:"job_env"`
	Shell             string            `json:"shell"`
}

// The exit codes that the programs return.
const (
	scriptFailure = 1
	systemFailure = 2
)

func (c *custom) Configure(ctx context.Context) (config.Config, error) {
	if c.conf.Custom.Run.Exec == "" {
		return c.conf, errors.New("GITNESS_RUNNER_CUSTOM_RUN_EXEC is needed")
	}
	var err error
	if c.dir, err = os.MkdirTemp("", "gitness-runner-custom-"); err != nil {
		return c.conf, err
	}
	b, _ := json.Marshal(c.job.Job)
	if err := os.WriteFile(c.file("response.json"), b, 0o600); err != nil {
		return c.conf, err
	}
	var out driverConfig
	if c.conf.Custom.Config.Exec != "" {
		var stdout bytes.Buffer
		if err := c.run(ctx, c.conf.Custom.Config, nil, &stdout, c.job.Log); err != nil {
			return c.conf, fmt.Errorf("the config program: %w", system(err))
		}
		if len(bytes.TrimSpace(stdout.Bytes())) > 0 {
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				return c.conf, fmt.Errorf("the config program doesn't print JSON: %w", err)
			}
		}
	}
	name := strings.TrimSpace(out.Driver.Name + " " + out.Driver.Version)
	if name != "" {
		name = " with driver " + name
	}
	c.job.printf("Using Custom executor%s...", name)
	for to, v := range map[*string]string{&c.conf.BuildsDir: out.BuildsDir, &c.conf.CacheDir: out.CacheDir, &c.conf.Shell: out.Shell} {
		if v != "" {
			*to = v
		}
	}
	if out.BuildsDirIsShared != nil {
		c.conf.SharedBuilds = *out.BuildsDirIsShared
	}
	c.jobEnv = out.JobEnv
	return c.conf, nil
}

func (c *custom) file(name string) string { return filepath.Join(c.dir, name) }

func (c *custom) Prepare(ctx context.Context) error {
	if c.conf.Custom.Prepare.Exec != "" {
		if err := c.run(ctx, c.conf.Custom.Prepare, nil, c.job.Log, c.job.Log); err != nil {
			return system(err)
		}
	}
	hello := `echo "Running on $(hostname)..."`
	if c.conf.PowerShell() {
		hello = `Write-Output "Running on $([Environment]::MachineName)..."`
	}
	return system(c.script(ctx, "prepare_script", hello+"\n"))
}

// system hides that a script failed: it's not one of the user.
func system(err error) error {
	if exit, ok := err.(ExitError); ok {
		return errors.New(exit.Error())
	}
	return err
}

func (c *custom) environment() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GITNESS_") {
			env = append(env, kv)
		}
	}
	for k, v := range c.jobEnv {
		env = append(env, k+"="+v)
	}
	content := vars.Set{} // of the file variables, instead of their path
	for _, v := range c.job.Vars.List {
		v.File = false
		content.List = append(content.List, v)
	}
	for _, kv := range content.Env() {
		env = append(env, "CUSTOM_ENV_"+kv)
	}
	return append(env, "CUSTOM_ENV_CI_JOB_SERVICES="+c.services(), "TMPDIR="+c.dir,
		"BUILD_FAILURE_EXIT_CODE="+strconv.Itoa(scriptFailure), "SYSTEM_FAILURE_EXIT_CODE="+strconv.Itoa(systemFailure),
		"BUILD_EXIT_CODE_FILE="+c.file("build_exit_code"), "JOB_RESPONSE_FILE="+c.file("response.json"))
}

func (c *custom) services() string {
	type service struct {
		Name       string            `json:"name"`
		Alias      string            `json:"alias"`
		Entrypoint []string          `json:"entrypoint"`
		Command    []string          `json:"command"`
		Variables  map[string]string `json:"variables,omitempty"`
	}
	var list []service
	for _, s := range c.job.Services {
		names := strings.FieldsFunc(s.Alias, func(r rune) bool { return r == ',' || r == ' ' })
		out := service{Name: s.Name, Alias: append(names, "")[0], Entrypoint: s.Entrypoint, Command: s.Command, Variables: map[string]string{}}
		all := vars.Set{List: append(append([]vars.Variable{}, c.job.Vars.List...), s.Variables...), TmpDir: c.job.Vars.TmpDir}.ExpandAll()
		for _, v := range s.Variables {
			out.Variables[v.Key] = all.Get(v.Key)
		}
		list = append(list, out)
	}
	if list == nil {
		return ""
	}
	b, _ := json.Marshal(list)
	return string(b)
}

func (c *custom) run(ctx context.Context, program config.Command, args []string, stdout, stderr io.Writer) error {
	if program.Timeout > 0 && args == nil { // the scripts have the timeout of the job
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, program.Timeout, fmt.Errorf("%s took longer than %s", program.Exec, program.Timeout))
		defer cancel()
	}
	_ = os.Remove(c.file("build_exit_code"))
	cmd := exec.CommandContext(ctx, program.Exec, append(append([]string{}, program.Args...), args...)...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.dir, c.environment(), stdout, stderr
	ownGroup(cmd)
	cmd.WaitDelay = max(time.Second, c.conf.Custom.KillTimeout)
	err := cmd.Run()
	if ctx.Err() != nil {
		if cmd.Process != nil {
			killGroup(cmd)
		}
		return context.Cause(ctx)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch exit.ExitCode() {
	case scriptFailure:
		b, err := os.ReadFile(c.file("build_exit_code"))
		if err != nil {
			return ExitError{scriptFailure}
		}
		first, _, _ := strings.Cut(string(b), "\n")
		code, err := strconv.Atoi(strings.TrimSpace(first))
		if err != nil {
			return fmt.Errorf("BUILD_EXIT_CODE_FILE has no exit code: %w", err)
		}
		return ExitError{code}
	case systemFailure:
		return fmt.Errorf("%s: system failure", program.Exec)
	}
	return fmt.Errorf("%s: unknown exit code %d, %d (the script failed) or %d (something else did) is expected", program.Exec, exit.ExitCode(), scriptFailure, systemFailure)
}

// script gives a script to the run program: a file, then the name of the stage.
func (c *custom) script(ctx context.Context, stage, text string) error {
	dir, err := os.MkdirTemp(c.dir, "script")
	if err != nil {
		return err
	}
	name, head := "script."+c.conf.Shell, "#!/usr/bin/env "+c.conf.Shell+"\n\n"
	switch c.conf.Shell {
	case "sh", "bash":
		name = "script.sh"
	case "pwsh", "powershell":
		name = "script.ps1"
	}
	if c.conf.Shell == "powershell" {
		head = "\ufeff" // Windows PowerShell reads the file in the encoding of the system without it
	}
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte(head+text), 0o700); err != nil {
		return err
	}
	return c.run(ctx, c.conf.Custom.Run, []string{file, stage}, c.job.Log, c.job.Log)
}

func (c *custom) Helper(ctx context.Context, spec helper.Spec) error {
	stage := spec.Stage
	switch {
	case stage == helper.SaveCache && spec.Failed:
		stage += "_on_failure"
	case stage == helper.Upload && spec.Failed:
		stage += "_on_failure"
	case stage == helper.Upload:
		stage += "_on_success"
	}
	text, err := helperScript(c.conf, spec)
	if err != nil {
		return err
	}
	return c.script(ctx, stage, text)
}

func (c *custom) Script(ctx context.Context, stage, script string) error {
	if stage == "step_script" {
		stage = "build_script" // the name that the drivers know
	}
	return c.script(ctx, stage, withVariables(c.conf, c.job.Vars, script))
}

func (c *custom) Cleanup(ctx context.Context) {
	if c.dir == "" {
		return
	}
	defer os.RemoveAll(c.dir)
	ctx = context.WithoutCancel(ctx) // it has its own timeout
	remove := "rm -rf " + quote(c.job.Vars.TmpDir) + "\n"
	if c.conf.PowerShell() {
		remove = "Remove-Item -Recurse -Force -ErrorAction SilentlyContinue " + quotePS(c.job.Vars.TmpDir) + "\n"
	}
	limit, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_ = c.script(limit, "cleanup_file_variables", remove)
	if c.conf.Custom.Cleanup.Exec == "" {
		return
	}
	var out bytes.Buffer
	if err := c.run(ctx, c.conf.Custom.Cleanup, nil, io.Discard, &out); err != nil {
		c.job.printf("%sWARNING: the cleanup program failed: %v", out.String(), err)
	}
}
