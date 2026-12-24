package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/files"
	"gitness-api/internal/files/s3test"
)

func TestName(t *testing.T) {
	at := time.Date(2026, 12, 24, 4, 5, 6, 0, time.FixedZone("", 3600))
	if n := Name(at); !regexp.MustCompile(`^gitness-[a-z0-9]{8}-20261224T030506Z\.tar\.gz$`).MatchString(n) || n == Name(at) {
		t.Error(n)
	}
}

func TestSecrets(t *testing.T) {
	cfg := config.Config{DBKeyBase: "db"}
	for _, otp := range []string{"", "otp"} {
		cfg.OTPKeyBase = otp
		raw, err := Secrets(cfg)
		var got map[string]map[string]string
		if err != nil || json.Unmarshal(raw, &got) != nil || got["gitlab_rails"]["db_key_base"] != "db" || got["gitlab_rails"]["otp_key_base"] != otp {
			t.Errorf("%s %v", raw, err)
		}
	}
}

// A repository which changes while it's read: whatever git does, the archive has every object
// its references need.
func TestLiveRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repos := t.TempDir()
	repo := filepath.Join(repos, "@hashed", "a.git")
	git := func(dir string, args ...string) error {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return errors.New(string(out))
		}
		return nil
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := git(repo, "init", "-q", "--bare", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "w")
	if err := git(repos, "clone", "-q", repo, work); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	first, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ctx.Err() == nil; i++ {
			err := errors.Join(git(work, "commit", "-q", "--allow-empty", "-m", "x"), git(work, "push", "-q", "origin", "HEAD:main"))
			if i%3 == 2 {
				err = errors.Join(err, git(repo, "gc", "-q", "--prune=now"))
			}
			if err != nil {
				done <- err
				return
			}
			if i == 3 {
				close(first)
			}
		}
		done <- nil
	}()
	select {
	case <-first:
	case err := <-done:
		t.Fatal(err)
	}
	dump := filepath.Join(t.TempDir(), "dump")
	if err := os.WriteFile(dump, []byte("dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 15 {
		out := t.TempDir()
		file := filepath.Join(out, "x.tar.gz")
		if err := write(context.Background(), file, []byte("{}"), dump, []tree{{repos, reposName}}); err != nil {
			t.Fatal(err)
		}
		extract(t, file, out)
		if err := git(filepath.Join(out, reposName, "@hashed", "a.git"), "fsck", "--full", "--connectivity-only"); err != nil {
			t.Fatalf("backup %d: %v", i, err)
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The names git uses for its temporary files are also ones the users may choose.
func TestNames(t *testing.T) {
	root := t.TempDir()
	const repo = "git-data/repositories/tmp_group/a.git/"
	kept := []string{repo + "refs/heads/tmp_x", repo + "refs/heads/incoming-mail", repo + "objects/pack/pack-1.pack", "git-data/repositories/x.lock/b.git/HEAD",
		"gitlab-rails/uploads/@hashed/1/yarn.lock", "gitlab-rails/uploads/-/system/user/avatar/1/tmp_me.png", "gitlab-rails/shared/lfs-objects/ab/cd/ef"}
	left := []string{repo + "refs/heads/main.lock", repo + "packed-refs.lock", repo + "objects/pack/tmp_pack_1", repo + "objects/incoming-1/ab"}
	for _, name := range append(slices.Clone(kept), left...) {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dump, out := filepath.Join(t.TempDir(), "dump"), t.TempDir()
	if err := os.WriteFile(dump, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var trees []tree
	for _, name := range []string{reposName, uploadsName, lfsName} {
		trees = append(trees, tree{filepath.Join(root, name), name})
	}
	file := filepath.Join(out, "x.tar.gz")
	if err := write(context.Background(), file, nil, dump, trees); err != nil {
		t.Fatal(err)
	}
	extract(t, file, out)
	for _, name := range kept {
		if raw, _ := os.ReadFile(filepath.Join(out, name)); string(raw) != name {
			t.Errorf("%s is missing", name)
		}
	}
	for _, name := range left {
		if _, err := os.Stat(filepath.Join(out, name)); err == nil {
			t.Errorf("%s is there", name)
		}
	}
}

func extract(t *testing.T, file, to string) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(to, h.Name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeDir {
			err = os.MkdirAll(name, 0o755)
		} else {
			var data []byte
			if data, err = io.ReadAll(r); err == nil {
				err = os.WriteFile(name, data, 0o600)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// What is in a bucket is in the archive where the disk would have it.
func TestBucket(t *testing.T) {
	s, dir := s3test.New(t), t.TempDir()
	cfg := config.Config{UploadsPath: filepath.Join(dir, "uploads"), LFSPath: filepath.Join(dir, "lfs"), S3: s.Config()}
	f, err := files.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{cfg.UploadsPath, cfg.LFSPath} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg.UploadsPath, "old"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Set("test/uploads/user/avatar/1/me.png", []byte("avatar"))
	s.Set("test/uploads/@hashed/6b/86/x/secret/a.txt", []byte("attached"))
	s.Set("test/lfs/ab/cd/ef", []byte("lfs"))
	s.Set("test/artifacts/x", []byte("artifact"))
	dump, out := filepath.Join(dir, "dump"), t.TempDir()
	if err := os.WriteFile(dump, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "x.tar.gz")
	if err := write(context.Background(), file, nil, dump, []tree{{cfg.UploadsPath, uploadsName}, {cfg.LFSPath, lfsName}},
		objects{&f.Uploads, cfg.UploadsPath, uploadsName, files.OnDisk}, objects{&f.LFS, cfg.LFSPath, lfsName, nil}); err != nil {
		t.Fatal(err)
	}
	extract(t, file, out)
	for name, want := range map[string]string{"gitlab-rails/uploads/old": "disk", "gitlab-rails/uploads/-/system/user/avatar/1/me.png": "avatar",
		"gitlab-rails/uploads/@hashed/6b/86/x/secret/a.txt": "attached", "gitlab-rails/shared/lfs-objects/ab/cd/ef": "lfs"} {
		if raw, _ := os.ReadFile(filepath.Join(out, name)); string(raw) != want {
			t.Errorf("%s: %q", name, raw)
		}
	}
}
