// Package helper is the work of the runner around the scripts of a job: sources, cache and artifacts.
// With docker and kubernetes it runs in its own container ("gitness-runner helper"), next to the job's.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gitness-runner/internal/client"
	"gitness-runner/internal/trace"
	"gitness-runner/internal/vars"
)

// The stages of a job that the helper does.
const (
	Sources       = "get_sources"
	RestoreCache  = "restore_cache"
	Download      = "download_artifacts"
	SaveCache     = "archive_cache"
	Upload        = "upload_artifacts"
	WaitServices  = "wait_services"
	hookPreSource = "pre_get_sources_script"
	hookSource    = "post_get_sources_script"
)

// Spec is what a stage needs.
type Spec struct {
	Stage    string
	URL      string // of the server
	CloneURL string
	CA       string // certificates of the server, in PEM
	Dir      string // of the project
	TmpDir   string // of the file variables
	CacheDir string
	Failed   bool // the scripts failed
	Job      client.Job
	// WaitServices
	Addresses []string
	Timeout   time.Duration
}

type helper struct {
	Spec
	vars vars.Set
	out  io.Writer
	api  *client.Client
	env  []string
}

// Main reads a Spec on in, does it and returns the exit code of the process.
func Main(in io.Reader, out io.Writer) int {
	var s Spec
	if err := json.NewDecoder(in).Decode(&s); err != nil {
		fmt.Fprintln(out, "invalid job:", err)
		return 2
	}
	if err := Run(context.Background(), s, out); err != nil {
		fmt.Fprintf(out, "%sERROR: %v%s\n", trace.Red, err, trace.Reset)
		return 1
	}
	return 0
}

// Run does a stage.
func Run(ctx context.Context, s Spec, out io.Writer) error {
	h := &helper{Spec: s, out: out, vars: vars.Set{List: s.Job.Variables, TmpDir: s.TmpDir}, api: client.New(s.URL, []byte(s.CA))}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GITNESS_") && !strings.HasPrefix(kv, "GIT_") {
			h.env = append(h.env, kv)
		}
	}
	h.env = append(h.env, "GIT_TERMINAL_PROMPT=0")
	if s.CA != "" {
		f, err := os.CreateTemp("", "ca-*.pem")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err = f.WriteString(s.CA); err != nil {
			return err
		}
		f.Close()
		h.env = append(h.env, "GIT_SSL_CAINFO="+f.Name())
	}
	switch s.Stage {
	case Sources:
		return h.sources(ctx)
	case RestoreCache:
		return h.restoreCache()
	case Download:
		return h.download(ctx)
	case SaveCache:
		return h.saveCache(ctx)
	case Upload:
		return h.upload(ctx)
	case WaitServices:
		return h.wait(ctx)
	}
	return fmt.Errorf("unknown stage %q", s.Stage)
}

// Needed tells if a stage has something to do.
func (s Spec) Needed() bool {
	switch s.Stage {
	case RestoreCache:
		return s.cached("pull")
	case SaveCache:
		return s.cached("push")
	case Download:
		for _, d := range s.Job.Dependencies {
			if d.ArtifactsFile != nil && d.ArtifactsFile.Filename != "" {
				return true
			}
		}
		return false
	case Upload:
		for _, a := range s.Job.Artifacts {
			if due(a.When, s.Failed) {
				return true
			}
		}
		return false
	}
	return true
}

func (s Spec) cached(policy string) bool {
	set := vars.Set{List: s.Job.Variables, TmpDir: s.TmpDir}
	for _, c := range s.Job.Cache {
		if hasPolicy(set, c, policy) && (len(c.Paths) > 0 || c.Untracked) && (policy == "pull" || due(c.When, s.Failed)) {
			return true
		}
	}
	return false
}

func hasPolicy(set vars.Set, c client.Cache, policy string) bool {
	p := set.Expand(c.Policy)
	return p == "" || p == "pull-push" || p == policy
}

// due tells if something with this "when" is done after a job that failed or not.
func due(when string, failed bool) bool {
	switch when {
	case "always":
		return true
	case "on_failure":
		return failed
	}
	return !failed
}

func (h *helper) printf(format string, args ...any) { fmt.Fprintf(h.out, format+"\n", args...) }

func (h *helper) warn(format string, args ...any) {
	fmt.Fprintf(h.out, "%sWARNING: %s%s\n", trace.Yellow, fmt.Sprintf(format, args...), trace.Reset)
}

func (h *helper) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = h.Dir, h.env
	cmd.Stdout, cmd.Stderr = h.out, h.out
	return cmd
}

// wait waits for the port of each service. A service that doesn't answer is told and doesn't stop the job.
func (h *helper) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	var wg sync.WaitGroup
	failed := make([]bool, len(h.Addresses))
	for i, addr := range h.Addresses {
		wg.Go(func() {
			for {
				conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
				if err == nil {
					conn.Close()
					return
				}
				select {
				case <-ctx.Done():
					failed[i] = true
					return
				case <-time.After(300 * time.Millisecond):
				}
			}
		})
	}
	wg.Wait()
	var late []string
	for i, f := range failed {
		if f {
			late = append(late, h.Addresses[i])
		}
	}
	if len(late) > 0 {
		return fmt.Errorf("no answer after %s from %s", h.Timeout, strings.Join(late, ", "))
	}
	return nil
}

// makeDirs creates the directories of the job, open to an image which isn't root.
func (h *helper) makeDirs() error {
	for _, d := range []string{h.Dir, h.TmpDir} {
		if err := os.MkdirAll(d, 0o777); err != nil {
			return err
		}
	}
	return nil
}

func (h *helper) hook(ctx context.Context, name string) error {
	for _, k := range h.Job.Hooks {
		if k.Name != name || len(k.Script) == 0 {
			continue
		}
		cmd := h.command(ctx, "sh")
		cmd.Env = append(append([]string{}, h.env...), h.vars.Env()...)
		cmd.Stdin = strings.NewReader("set -e\n" + strings.Join(k.Script, "\n") + "\n")
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("hook %s: %w", name, err)
		}
	}
	return nil
}

// tempFile is a file deleted by its closing function.
func tempFile() (*os.File, func(), error) {
	f, err := os.CreateTemp("", "gitness-*")
	if err != nil {
		return nil, nil, err
	}
	return f, func() { f.Close(); os.Remove(f.Name()) }, nil
}

func removeAll(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		if err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name()))); err != nil {
			return err
		}
	}
	return err
}
