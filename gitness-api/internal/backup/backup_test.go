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
	"testing"
	"time"

	"gitness-api/internal/config"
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
		if err := write(context.Background(), file, []byte("{}"), dump, repos); err != nil {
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
