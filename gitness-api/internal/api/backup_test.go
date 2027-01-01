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
	works := "for a; do case $a in --file=*) echo dump > ${a#--file=};; esac; done"
	ended := `^\[BACKUP\] :white_check_mark: ended, result = success, id = \d+, file = \S+\.tar\.gz, size = \d+\.\d MB, duration = \d+s`
	// a disk which only has the room of one backup
	small := "n=0; for f in '" + cfg.BackupPath + "'/*.tar.gz; do n=$((n+1)); done; if [ $n -gt 1 ]; then echo no more space >&2; exit 1; fi; " + works
	failed := `^\[ERROR\] :fire: backup failed, id = \d+, cid = c1d, error = dump of the database: .*no more space`
	other := filepath.Join(cfg.BackupPath, "gitness-of-someone-20200101T000000Z.tar.gz")
	for i, x := range []struct {
		dump, end string
		purge     bool
		kept      int
	}{
		{works, ended + "$", false, 1},
		{works, ended + "$", false, 2},
		{small, failed + "$", false, 2}, // nobody asked for the deletion
		{small, ended + ", old backups deleted = 2$", true, 1},
		{small, ended + ", old backups deleted = 1$", true, 1},
		{"echo no more space >&2; exit 1", failed + ", old backups deleted = 1$", true, 0},
	} {
		if err := os.WriteFile(filepath.Join(dir, "pg_dump"), []byte("#!/bin/sh\n"+x.dump+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := app.StartBackup(context.Background(), &core.User{ID: 1}, x.purge, "c1d"); err != nil {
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
		if i == 0 {
			if err := os.WriteFile(other, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if there := namesIn(t, cfg.BackupPath); len(there) != x.kept+1 {
			t.Errorf("%d: %v", i, there)
		}
		if left, err := core.One[int](context.Background(), s.Pool, `SELECT count(*) FROM gitness_backups WHERE status = 'success' AND deleted_at IS NULL`); err != nil || left != x.kept {
			t.Errorf("%d: %d backups in the list, %v", i, left, err)
		}
	}
}

func namesIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	l, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l {
		names = append(names, x.Name())
	}
	return names
}
