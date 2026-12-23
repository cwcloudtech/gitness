package runner

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitness-runner/internal/autoscale"
	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/vars"
)

// server is the few routes of GitLab that a runner needs.
type server struct {
	*httptest.Server
	t       *testing.T
	mu      sync.Mutex
	log     []byte
	lose    int    // bytes of the log to forget once, as a server that restarts
	status  string // Job-Status
	updates []client.Update
	files   map[string][]byte // the uploads, by type
	names   map[string]string
	archive []byte // of the dependency
	cancel  string // text of the log after which the job is being cancelled
	done    chan struct{}
	sha     string
	subSha  string // a commit with a submodule and a file of git LFS
}

const lfsText = "a big file\n"

func newServer(t *testing.T) *server {
	t.Helper()
	repos := t.TempDir()
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	work := t.TempDir()
	git(work, "init", "-q", "-b", "main")
	for name, text := range map[string]string{"README.md": "hello\n", ".gitignore": "vendor/\n"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(work, "add", ".")
	git(work, "commit", "-q", "-m", "first")
	git(repos, "clone", "-q", "--bare", work, "sub.git")
	s := &server{t: t, status: "running", files: map[string][]byte{}, names: map[string]string{}, done: make(chan struct{}), sha: git(work, "rev-parse", "HEAD")}
	git(work, "checkout", "-q", "-b", "sub")
	oid := fmt.Sprintf("%x", sha256.Sum256([]byte(lfsText)))
	for name, text := range map[string]string{
		".gitmodules":    "[submodule \"sub\"]\n\tpath = sub\n\turl = ../sub.git\n",
		".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		"a.bin":          fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", oid, len(lfsText)),
	} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(work, "-c", "filter.lfs.required=false", "-c", "filter.lfs.clean=", "-c", "filter.lfs.process=", "add", ".")
	git(work, "update-index", "--add", "--cacheinfo", "160000,"+s.sha+",sub")
	git(work, "commit", "-q", "-m", "sub")
	s.subSha = git(work, "rev-parse", "HEAD")
	git(work, "checkout", "-q", "main")
	git(repos, "clone", "-q", "--bare", work, "p.git")
	execPath := git(work, "--exec-path")

	mux := http.NewServeMux()
	mux.Handle("/g/", &cgi.Handler{Path: filepath.Join(execPath, "git-http-backend"), Root: "/g", Env: []string{"GIT_PROJECT_ROOT=" + repos, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}})
	mux.HandleFunc("POST /g/p.git/info/lfs/objects/batch", func(w http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password != "job-token" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.git-lfs+json")
		fmt.Fprintf(w, `{"objects":[{"oid":%q,"size":%d,"actions":{"download":{"href":"http://%s/lfs"}}}]}`, oid, len(lfsText), r.Host)
	})
	mux.HandleFunc("GET /lfs", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, lfsText) })
	mux.HandleFunc("PATCH /api/v4/jobs/1/trace", s.trace)
	mux.HandleFunc("PUT /api/v4/jobs/1", s.update)
	mux.HandleFunc("POST /api/v4/jobs/1/artifacts", s.upload)
	mux.HandleFunc("GET /api/v4/jobs/7/artifacts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Job-Token") != "dep-token" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write(s.archive)
	})
	s.Server = httptest.NewUnstartedServer(mux)
	if os.Getenv("GITNESS_RUNNER_TEST_DOCKER") != "" { // to be reached by the containers
		l, err := net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		s.Listener = l
	}
	s.Start()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	s.URL = "http://127.0.0.1:" + port
	t.Cleanup(s.Close)
	return s
}

func (s *server) trace(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	first, last, _ := strings.Cut(r.Header.Get("Content-Range"), "-")
	start, _ := strconv.Atoi(first)
	if end, _ := strconv.Atoi(last); end != start+len(body)-1 || r.Header.Get("Job-Token") != "job-token" {
		s.t.Errorf("range %s with %d bytes", r.Header.Get("Content-Range"), len(body))
	}
	if s.lose > 0 && start > s.lose {
		s.log, s.lose = s.log[:s.lose], 0
	}
	code := 202
	if start != len(s.log) {
		code = 416
	} else {
		s.log = append(s.log, body...)
	}
	if s.cancel != "" && bytes.Contains(s.log, []byte(s.cancel)) {
		s.status = "canceling"
	}
	w.Header().Set("Range", fmt.Sprintf("0-%d", len(s.log)))
	w.Header().Set("Job-Status", s.status)
	w.Header().Set("X-GitLab-Trace-Update-Interval", "1")
	w.WriteHeader(code)
}

func (s *server) update(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var u client.Update
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		s.t.Error(err)
	}
	s.updates = append(s.updates, u)
	w.Header().Set("Job-Status", s.status)
	if u.State != "running" && len(s.updates) == 1 { // the log is still being saved
		w.WriteHeader(202)
	}
}

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, head, err := r.FormFile("file")
	if err != nil {
		s.t.Error(err)
		return
	}
	kind := r.URL.Query().Get("artifact_type")
	s.files[kind], _ = io.ReadAll(f)
	s.names[kind] = head.Filename + " " + r.URL.Query().Get("artifact_format") + " " + r.URL.Query().Get("expire_in")
	w.WriteHeader(201)
}

func (s *server) job(script, after []string) *client.Job {
	return &client.Job{ID: 1, Token: "job-token", AllowGitFetch: true,
		JobInfo:    client.JobInfo{Name: "test", Stage: "test", ProjectID: 5, ProjectFullPath: "g/p"},
		GitInfo:    client.GitInfo{RepoURL: strings.Replace(s.URL, "://", "://gitlab-ci-token:job-token@", 1) + "/g/p.git", Ref: "main", Sha: s.sha, Refspecs: []string{"+" + s.sha + ":refs/pipelines/1", "+refs/heads/main:refs/remotes/origin/main"}, Depth: 20},
		RunnerInfo: client.RunnerInfo{Timeout: 60},
		Steps:      []client.Step{{Name: "script", Script: script, When: "on_success"}, {Name: "after_script", Script: after, When: "always", AllowFailure: true}},
	}
}

// configs is the executors to test. The containers need a dockerd and the image of the runner.
func configs(t *testing.T, s *server) map[string]config.Config {
	t.Setenv("GITNESS_URL", s.URL)
	t.Setenv("GITNESS_RUNNER_DATA", t.TempDir())
	t.Setenv("GITNESS_RUNNER_TOKEN", "glrt-t1_unit_test_token")
	out := map[string]config.Config{}
	t.Setenv("GITNESS_RUNNER_EXECUTOR", "shell")
	out["shell"] = config.Load("dev")
	t.Setenv("GITNESS_RUNNER_EXECUTOR", "custom")
	t.Setenv("GITNESS_RUNNER_CUSTOM_RUN_EXEC", driver(t))
	t.Setenv("GITNESS_RUNNER_CUSTOM_RUN_ARGS", "run")
	t.Setenv("GITNESS_RUNNER_CUSTOM_CONFIG_EXEC", driver(t))
	t.Setenv("GITNESS_RUNNER_CUSTOM_CONFIG_ARGS", "config")
	out["custom"] = config.Load("dev")
	if name := os.Getenv("GITNESS_RUNNER_TEST_DOCKER"); name != "" {
		_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
		host := cmp.Or(os.Getenv("GITNESS_RUNNER_TEST_HOST"), "host.docker.internal")
		t.Setenv("GITNESS_RUNNER_CLONE_URL", "http://"+net.JoinHostPort(host, port))
		t.Setenv("GITNESS_RUNNER_EXECUTOR", name)
		if name == "kubernetes" {
			t.Setenv("GITNESS_RUNNER_CACHE_DIR", "/var/tmp/gitness-runner-test-cache")
		}
		out[name] = config.Load("dev")
	}
	return out
}

// driver is a driver of the custom executor that runs the scripts here, with the gitness-runner of this directory.
func driver(t *testing.T) string {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "gitness-runner")
	if out, err := exec.Command("go", "build", "-o", bin, "../..").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	file := filepath.Join(dir, "driver")
	text := `#!/bin/sh
if [ "$1" = config ]; then
	echo '{"builds_dir": "` + dir + `/builds", "cache_dir": "` + dir + `/cache", "builds_dir_is_shared": true, "driver": {"name": "test", "version": "v1"}, "job_env": {"FROM_CONFIG": "yes"}}'
	exit
fi
[ "$FROM_CONFIG" = yes ] && [ "$CUSTOM_ENV_CI_JOB_ID$CUSTOM_ENV_CI_SERVER" = yes ] && [ -s "$JOB_RESPONSE_FILE" ] || exit $SYSTEM_FAILURE_EXIT_CODE
PATH="` + dir + `/bin:$PATH" "$2"
code=$?
[ $code = 0 ] || { echo $code > "$BUILD_EXIT_CODE_FILE"; exit $BUILD_FAILURE_EXIT_CODE; }
`
	if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

func (s *server) run(t *testing.T, conf config.Config, job *client.Job) (string, client.Update) {
	t.Helper()
	s.mu.Lock()
	s.log, s.updates, s.status = nil, nil, "running"
	s.mu.Unlock()
	r, err := New(conf, "dev", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	r.c.Token, r.c.SystemID = conf.Token, "s_unit"
	if conf.Instances() {
		if r.pool, err = autoscale.New(conf, r.c.SystemID); err != nil {
			t.Fatal(err)
		}
		defer r.pool.Close()
	}
	r.runJob(context.Background(), job)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.updates) == 0 {
		t.Fatal("the job has no final state")
	}
	return string(s.log), s.updates[len(s.updates)-1]
}

func contains(t *testing.T, log string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(log, text) {
			t.Errorf("%q isn't in the log:\n%s", text, log)
		}
	}
}

func TestJob(t *testing.T) {
	s := newServer(t)
	for name, conf := range configs(t, s) {
		t.Run(name, func(t *testing.T) {
			suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
			var archive bytes.Buffer
			z := zip.NewWriter(&archive)
			w, _ := z.Create("dep/file.txt")
			fmt.Fprint(w, "from the dependency")
			z.Close()
			s.archive, s.lose = archive.Bytes(), 100

			job := s.job([]string{
				"cat README.md dep/file.txt; echo",
				"printf 'pass:s3cr'; sleep 0.2; echo et-value",
				"cat $CERT; echo; echo $CI_PROJECT_DIR",
				"mkdir -p out/sub vendor && echo a > out/a.txt && echo b > out/sub/b.o && ln -s a.txt out/link && echo lib > vendor/lib",
				"echo '<testsuite/>' > junit.xml && echo A=1 > build.env",
				"sleep 1.5; echo end",
			}, []string{"echo after $CI_JOB_STATUS"})
			job.Variables = []vars.Variable{
				{Key: "SECRET", Value: "s3cret-value", Masked: true},
				{Key: "CERT", Value: "certificate", File: true},
				{Key: "NAME", Value: "out-$SUFFIX"}, {Key: "SUFFIX", Value: suffix},
			}
			job.Dependencies = []client.Dependency{{ID: 7, Name: "build", Token: "dep-token", ArtifactsFile: &struct {
				Filename string `json:"filename"`
				Size     int64  `json:"size"`
			}{Filename: "artifacts.zip", Size: 1}}}
			job.Cache = []client.Cache{{Key: "k-$SUFFIX", Paths: []string{"vendor"}, Policy: "pull-push", When: "on_success"}}
			job.Artifacts = []client.Artifact{
				{Name: "$NAME", Paths: []string{"out/"}, Exclude: []string{"out/**/*.o"}, ExpireIn: "1 week", Type: "archive", Format: "zip"},
				{Name: "junit.xml", Paths: []string{"junit.xml"}, When: "always", Type: "junit", Format: "gzip"},
				{Name: ".env", Paths: []string{"*.env"}, When: "always", Type: "dotenv", Format: "gzip"},
				{Name: "x", Paths: []string{"none"}, When: "on_failure", Type: "archive", Format: "zip"},
			}
			log, last := s.run(t, conf, job)
			contains(t, log, "hello\nfrom the dependency", "pass:[MASKED]\n", "certificate", "/g/p\n", "end\n", "after success", "Created cache", "Job succeeded",
				"section_start:", ":step_script\r\033[0K", "section_end:", "No cache for this key")
			if strings.Contains(log, "s3cret") || strings.Contains(log, "job-token") {
				t.Errorf("a secret is in the log:\n%s", log)
			}
			if last.State != "success" || last.Output == nil || last.Output.Bytesize != len(log) {
				t.Errorf("last update: %+v, the log has %d bytes", last, len(log))
			}
			files, err := zip.NewReader(bytes.NewReader(s.files["archive"]), int64(len(s.files["archive"])))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, f := range files.File {
				names = append(names, f.Name)
			}
			if want := []string{"out/", "out/a.txt", "out/link", "out/sub/"}; !slices.Equal(names, want) {
				t.Errorf("the archive has %q", names)
			}
			if s.names["archive"] != "out-"+suffix+".zip zip 1 week" || s.names["junit"] != "junit.xml.gz gzip " || len(s.files["dotenv"]) == 0 {
				t.Errorf("uploads: %q", s.names)
			}

			// The same directory again: the ignored files of the first job are gone, but in the cache.
			job = s.job([]string{"cat vendor/lib", "test ! -e out", "sh -c 'exit 42'", "echo never"}, []string{"echo after $CI_JOB_STATUS; exit 1"})
			job.Cache = []client.Cache{{Key: "other", FallbackKeys: []string{"k-" + suffix}, Paths: []string{"vendor"}, Policy: "pull"}}
			job.Artifacts = []client.Artifact{{Name: "x", Paths: []string{"README.md"}, When: "on_failure", Type: "archive", Format: "zip"}}
			log, last = s.run(t, conf, job)
			if name != "kubernetes" { // a pod starts empty
				contains(t, log, "Reinitialized existing")
			}
			contains(t, log, "Successfully extracted cache", "\nlib\n", "after failed", "after_script failed", "ERROR: Job failed: exit code 42")
			if last.State != "failed" || last.FailureReason != "script_failure" || last.ExitCode == nil || *last.ExitCode != 42 {
				t.Errorf("last update: %+v", last)
			}
			if s.names["archive"] != "x.zip zip " {
				t.Errorf("the artifacts of the failure aren't sent: %q", s.names)
			}
		})
	}
}

func TestSubmodulesAndLFS(t *testing.T) {
	s := newServer(t)
	for name, conf := range configs(t, s) {
		t.Run(name, func(t *testing.T) {
			for _, strategy := range []string{"none", "recursive", "normal"} { // then in the same directory
				job := s.job([]string{"cat a.bin", "cat sub/README.md 2>/dev/null || echo no submodule"}, nil)
				job.GitInfo.Sha = s.subSha
				job.GitInfo.Refspecs = []string{"+" + s.subSha + ":refs/pipelines/1", "+refs/heads/sub:refs/remotes/origin/sub"}
				job.Variables = []vars.Variable{{Key: "GIT_SUBMODULE_STRATEGY", Value: strategy}}
				log, last := s.run(t, conf, job)
				contains(t, log, map[bool]string{true: "\nno submodule\n", false: "\nhello\n"}[strategy == "none"])
				if name != "shell" && name != "custom" { // the machine of the tests may not have git-lfs
					contains(t, log, "\n"+lfsText)
				}
				if last.State != "success" || strings.Contains(log, "job-token") {
					t.Errorf("%s: %+v\n%s", strategy, last, log)
				}
			}
		})
	}
}

func TestStops(t *testing.T) {
	s := newServer(t)
	for name, conf := range configs(t, s) {
		t.Run(name, func(t *testing.T) {
			job := s.job([]string{"echo started", "sleep 50", "echo never"}, []string{"echo after $CI_JOB_STATUS"})
			job.RunnerInfo.Timeout = 8
			start := time.Now()
			log, last := s.run(t, conf, job)
			contains(t, log, "started", "execution took longer than 8s")
			if last.FailureReason != "job_execution_timeout" || time.Since(start) > 25*time.Second {
				t.Errorf("last update: %+v after %s", last, time.Since(start))
			}

			s.cancel = "started"
			defer func() { s.cancel = "" }()
			job = s.job([]string{"echo started", "sleep 50", "echo never"}, []string{"echo after $CI_JOB_STATUS"})
			start = time.Now()
			log, last = s.run(t, conf, job)
			contains(t, log, "after canceled", "ERROR: Job failed: canceled")
			if strings.Contains(log, "\nnever") || last.State != "failed" || time.Since(start) > 25*time.Second {
				t.Errorf("last update: %+v after %s", last, time.Since(start))
			}
		})
	}
}

func TestShortToken(t *testing.T) {
	for in, want := range map[string]string{"glrt-t1_abcdefghijkl": "abcdefghi", "glrt-abcdefghijkl": "abcdefghi", "abc": "abc"} {
		if got := shortToken(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

// TestContainers is what only the executors with containers do.
func TestContainers(t *testing.T) {
	name := os.Getenv("GITNESS_RUNNER_TEST_DOCKER")
	if name == "" {
		t.Skip("GITNESS_RUNNER_TEST_DOCKER is docker or kubernetes, with the image gitness-runner:latest")
	}
	s := newServer(t)
	conf := configs(t, s)[name]
	conf.ServicesTimeout = 20 * time.Second

	job := s.job([]string{`echo "select 40+2" | psql -h db -U postgres -At`, "id -un", "test \"$SECRET\" = \"$(cat $FILE)\" && echo same", "echo made > made; cat made"}, []string{"cat made"})
	job.Variables = []vars.Variable{{Key: "PGPASSWORD", Value: "pw"}, {Key: "PG", Value: "16"}, {Key: "SECRET", Value: "a'b\"c$d", Raw: true}, {Key: "FILE", Value: "a'b\"c$d", Raw: true, File: true}}
	job.Image = client.Image{Name: "postgres:$PG-alpine", Entrypoint: []string{""}}
	job.Image.ExecutorOpts.Docker.User, job.Image.ExecutorOpts.Kubernetes.User = "postgres", float64(70)
	job.Services = []client.Service{{Image: client.Image{Name: "postgres:16-alpine"}, Alias: "db", Variables: []vars.Variable{{Key: "POSTGRES_PASSWORD", Value: "$PGPASSWORD"}, {Key: "HEALTHCHECK_TCP_PORT", Value: "5432"}}}}
	log, last := s.run(t, conf, job)
	contains(t, log, "\n42\n", "\npostgres\n", "\nsame\n", "\nmade\n", "Waiting for services")
	if last.State != "success" || strings.Contains(log, "may not be ready") {
		t.Errorf("last update: %+v\n%s", last, log)
	}

	conf.ServicesTimeout = 2 * time.Second
	job = s.job([]string{"echo goes on"}, nil)
	job.Services = []client.Service{{Image: client.Image{Name: "nginx:alpine"}, Alias: "web", Variables: []vars.Variable{{Key: "HEALTHCHECK_TCP_PORT", Value: "81"}}}}
	log, last = s.run(t, conf, job)
	contains(t, log, "may not be ready", "Last lines of the service", "\ngoes on\n")
	if last.State != "success" {
		t.Errorf("last update: %+v", last)
	}

	job = s.job([]string{"echo never"}, nil)
	job.Image = client.Image{Name: "localhost:1/none:1"}
	log, last = s.run(t, conf, job)
	contains(t, log, "ERROR: Job failed (system failure)", "localhost:1/none:1")
	if last.FailureReason != "runner_system_failure" {
		t.Errorf("last update: %+v", last)
	}
}

// TestMachines keeps the virtual machines between the jobs, with fake programs that start containers.
func TestMachines(t *testing.T) {
	name := os.Getenv("GITNESS_RUNNER_TEST_DOCKER")
	image := os.Getenv("FAKE_IMAGE")
	if name != "virtualbox" && name != "parallels" || image == "" {
		t.Skip("GITNESS_RUNNER_TEST_DOCKER is virtualbox or parallels, FAKE_IMAGE an image with an SSH server")
	}
	fakes, _ := filepath.Abs("testdata/fake")
	t.Setenv("PATH", fakes+":"+os.Getenv("PATH"))
	dir := t.TempDir()
	t.Setenv("FAKE_STATE", dir)
	t.Setenv("FAKE_LABEL", "gitness-runner-test")
	t.Setenv("GITNESS_RUNNER_VM_BASE_NAME", "base")
	if err := os.WriteFile(filepath.Join(dir, "base"), []byte("state=poweroff\nsnap=\nport=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		_ = os.Remove(filepath.Join(dir, "log"))
		return string(b)
	}
	s := newServer(t)
	conf := configs(t, s)[name]
	defer exec.Command("docker", "rm", "-f", "base-runner-unit_test-concurrent-0").Run()
	for i, want := range []string{"Creating the virtual machine", "Restoring the virtual machine"} {
		text, last := s.run(t, conf, s.job([]string{"cat README.md", "exit 3"}, nil))
		contains(t, text, want, "\nhello\n", "exit code 3")
		if last.ExitCode == nil || *last.ExitCode != 3 {
			t.Errorf("%+v", last)
		}
		t.Logf("%d\n%s", i, log())
	}
	conf.VM.DisableSnapshots = true
	text, _ := s.run(t, conf, s.job([]string{"cat README.md"}, nil))
	contains(t, text, "Creating the virtual machine", "Job succeeded")
	if _, err := os.Stat(filepath.Join(dir, "base-runner-unit_test-concurrent-0")); err == nil {
		t.Error("the virtual machine is still there")
	}
	t.Log(log())
}

// TestPowerShell needs an image with pwsh.
func TestPowerShell(t *testing.T) {
	image := os.Getenv("GITNESS_RUNNER_TEST_PWSH_IMAGE")
	if image == "" {
		t.Skip("GITNESS_RUNNER_TEST_PWSH_IMAGE is an image with pwsh, with GITNESS_RUNNER_TEST_DOCKER=docker")
	}
	s := newServer(t)
	conf := configs(t, s)["docker"]
	conf.Shell, conf.Image = "pwsh", image
	set := []vars.Variable{{Key: "TEXT", Value: "it's \"q\" $HOME é ’x", Raw: true}, {Key: "CERT", Value: "line 1\nline 2 é", File: true, Raw: true}}
	for _, c := range []struct {
		name   string
		script []string
		want   string
		code   int
	}{
		{"variables", []string{"Write-Output \"<$env:TEXT>\"", "Get-Content $env:CERT", "Get-Content README.md"}, "<it's \"q\" $HOME é ’x>", 0},
		{"state and blocks", []string{"$x = 3", "if ($x -eq 3) {\n  Write-Output 'three'\n}\nelse {\n  exit 9\n}"}, "\nthree\n", 0},
		{"native failure", []string{"Write-Output one", "sh -c 'exit 42'", "Write-Output never"}, "exit code 42", 42},
		{"cmdlet failure", []string{"Get-Content /none", "Write-Output never"}, "exit code 1", 1},
		{"exit", []string{"exit 7"}, "exit code 7", 7},
	} {
		job := s.job(c.script, []string{"Write-Output \"after $env:CI_JOB_STATUS\""})
		job.Variables = set
		log, last := s.run(t, conf, job)
		contains(t, log, c.want, map[bool]string{true: "\nafter success", false: "\nafter failed"}[c.code == 0])
		code := 0
		if last.ExitCode != nil {
			code = *last.ExitCode
		}
		if code != c.code || last.State != map[bool]string{true: "success", false: "failed"}[c.code == 0] || strings.Contains(log, "\nnever") {
			t.Errorf("%s: %+v\n%s", c.name, last, log)
		}
	}
}
