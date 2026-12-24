// Package storage makes gitness at ease with the directories of an existing GitLab, mounted
// as they are: it takes the identity of their owner, and never changes the owner or the
// permissions of what is already there.
package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"gitness-api/internal/config"
)

// The account "git" of GitLab's own packages, for a new installation.
const defaultID = 998

// Prepare creates the missing directories, reads the SSH host keys and, when the process is
// root, becomes the owner of the repositories for good.
func Prepare(cfg *config.Config) error {
	dirs := []string{cfg.ReposPath, cfg.ArtifactsPath, cfg.BuildsPath, cfg.UploadsPath, cfg.LFSPath}
	root := os.Geteuid() == 0
	uid, gid := os.Geteuid(), os.Getegid()
	if root {
		uid, gid = owner(dirs)
		uid, gid = config.EnvInt("GITNESS_UID", uid), config.EnvInt("GITNESS_GID", gid)
	}
	for _, d := range dirs {
		if err := mkdir(d, 0o2770, uid, gid); err != nil {
			return fmt.Errorf("storage: %w", err)
		}
	}
	if err := backups(cfg.BackupPath, uid, gid); err != nil {
		slog.Warn("the directory of the backups can't be used", "error", err) // the rest works without it
	}
	if err := mkdir(cfg.SSHHostKeyDir, 0o700, uid, gid); err != nil && !errors.Is(err, syscall.EROFS) {
		return fmt.Errorf("SSH host keys: %w", err)
	}
	// The keys of a machine (/etc/ssh) can only be read by root.
	files, _ := filepath.Glob(filepath.Join(cfg.SSHHostKeyDir, "ssh_host_*_key"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("SSH host keys: %w", err)
		}
		cfg.SSHHostKeys = append(cfg.SSHHostKeys, raw)
	}
	home := filepath.Join(os.TempDir(), "gitness")
	if err := mkdir(home, 0o700, uid, gid); err != nil {
		return err
	}
	// git reads its settings in the home directory, which has to be readable.
	if err := os.Setenv("HOME", home); err != nil {
		return err
	}
	if root && uid != 0 {
		if err := syscall.Setgroups([]int{gid}); err != nil {
			return fmt.Errorf("storage: groups: %w", err)
		}
		if err := syscall.Setgid(gid); err != nil {
			return fmt.Errorf("storage: group %d: %w", gid, err)
		}
		if err := syscall.Setuid(uid); err != nil {
			return fmt.Errorf("storage: user %d: %w", uid, err)
		}
	}
	if uid == 0 {
		slog.Warn("the repositories belong to root: gitness runs as root. GITNESS_UID and GITNESS_GID choose another account")
	}
	for _, d := range dirs {
		if err := syscall.Access(d, 7); err != nil {
			return fmt.Errorf("storage: the account %d:%d can't write in %s: %w (GITNESS_UID and GITNESS_GID choose another account)", uid, gid, d, err)
		}
	}
	slog.Info("storage", "uid", uid, "gid", gid, "repositories", cfg.ReposPath, "ssh_host_keys", len(cfg.SSHHostKeys))
	return nil
}

// backups prepares the directory of the backups. Docker and Ansible create a missing one as root:
// then it's given to the account which writes in it.
func backups(dir string, uid, gid int) error {
	if err := mkdir(dir, 0o700, uid, gid); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 && st.Uid == 0 && uid != 0 {
		return os.Chown(dir, uid, gid)
	}
	return nil
}

// owner is the account of the first directory which exists.
func owner(dirs []string) (uid, gid int) {
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				return int(st.Uid), int(st.Gid)
			}
		}
	}
	return defaultID, defaultID
}

// mkdir creates a directory and its missing parents, and gives the created ones only.
func mkdir(dir string, mode fs.FileMode, uid, gid int) error {
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", dir)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdir(parent, 0o755, uid, gid); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, mode.Perm()); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, uid, gid); err != nil {
			return err
		}
	}
	if mode&0o2000 != 0 {
		return os.Chmod(dir, mode.Perm()|fs.ModeSetgid)
	}
	return nil
}
