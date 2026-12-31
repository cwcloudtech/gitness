package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/scionserver"
)

// The chats are told when a backup starts and how it ends.
func TestBackupNotices(t *testing.T) {
	s := withTables(t, "gitness_backups", "gitness_scion_repositories", "gitness_scion_storages", "gitness_scion_buckets", "gitness_scion_stores")
	dir := t.TempDir()
	cfg := config.Config{DBKeyBase: strings.Repeat("0123456789abcdef", 4), DatabaseURL: "postgres://gitness@db/gitness", ReposPath: dir + "/r",
		ArtifactsPath: dir + "/a", UploadsPath: dir + "/u", LFSPath: dir + "/l", BackupPath: dir + "/b"}
	for _, d := range []string{cfg.ReposPath, cfg.UploadsPath, cfg.LFSPath} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := files.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := core.New(cfg, s.Pool, stored)
	app.Scion = &scionserver.Store{App: app}
	said := make(chan string, 9)
	app.Notify = func(text string) { said <- text }
	t.Setenv("PATH", dir)
	for i, x := range []struct{ dump, end string }{
		{"for a; do case $a in --file=*) echo dump > ${a#--file=};; esac; done", `^\[BACKUP\] :white_check_mark: ended, result = success, id = \d+, file = \S+\.tar\.gz, size = \d+\.\d MB, duration = \d+s$`},
		{"echo no more space >&2; exit 1", `^\[ERROR\] :fire: backup failed, id = \d+, cid = c1d, error = dump of the database: .*no more space$`},
	} {
		if err := os.WriteFile(filepath.Join(dir, "pg_dump"), []byte("#!/bin/sh\n"+x.dump+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := app.StartBackup(context.Background(), &core.User{ID: 1}, "c1d"); err != nil {
			t.Fatal(i, err)
		}
		for _, want := range []string{`^\[BACKUP\] :rocket: started, id = \d+, file = \S+\.tar\.gz, cid = c1d$`, x.end} {
			select {
			case text := <-said:
				if !regexp.MustCompile(want).MatchString(text) {
					t.Errorf("%d: %s, not %s", i, text, want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal(i, "no notice like ", want)
			}
		}
		for running := int64(1); running > 0; time.Sleep(10 * time.Millisecond) {
			if running, err = core.One[int64](context.Background(), s.Pool, `SELECT count(*) FROM gitness_backups WHERE status = 'running'`); err != nil {
				t.Fatal(err)
			}
		}
	}
}
