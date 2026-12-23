package helper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/client"
)

// cacheFile is the archive of a key. The caches of a project are never those of another one.
func (h *helper) cacheFile(key string) string {
	name := url.PathEscape(key)
	if name == "." || name == ".." || len(name) > 200 {
		sum := sha256.Sum256([]byte(key))
		name = "sha256-" + hex.EncodeToString(sum[:])
	}
	return filepath.Join(h.CacheDir, "project-"+strconv.FormatInt(h.Job.JobInfo.ProjectID, 10), name, "cache.zip")
}

func (h *helper) restoreCache() error {
	root, err := os.OpenRoot(h.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, c := range h.Job.Cache {
		if !hasPolicy(h.vars, c, "pull") {
			h.printf("Not downloading cache %s due to policy", h.vars.Expand(c.Key))
			continue
		}
		keys := append([]string{c.Key}, c.FallbackKeys...)
		if v := h.vars.Get("CACHE_FALLBACK_KEY"); v != "" {
			keys = append(keys, v)
		}
		done := false
		for _, key := range h.vars.ExpandList(keys) {
			if key == "" || done {
				continue
			}
			h.printf("Checking cache for %s...", key)
			switch err := unzip(h.cacheFile(key), root); {
			case err == nil:
				h.printf("Successfully extracted cache")
				done = true
			case errors.Is(err, fs.ErrNotExist):
				h.printf("No cache for this key")
			default:
				h.warn("Failed to extract cache: %v", err)
			}
		}
	}
	return nil
}

func (h *helper) saveCache(ctx context.Context) error {
	root, err := os.OpenRoot(h.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, c := range h.Job.Cache {
		key := h.vars.Expand(c.Key)
		if !hasPolicy(h.vars, c, "push") {
			h.printf("Not uploading cache %s due to policy", key)
			continue
		}
		if !due(c.When, h.Failed) || len(c.Paths) == 0 && !c.Untracked {
			continue
		}
		if key == "" {
			h.warn("Skipping cache archiving due to empty cache key")
			continue
		}
		h.printf("Creating cache %s...", key)
		names := h.collect(root, h.vars.ExpandList(c.Paths), nil, h.untracked(ctx, c.Untracked))
		if len(names) == 0 {
			continue
		}
		if err := h.writeCache(root, names, h.cacheFile(key)); err != nil {
			h.warn("Failed to create cache: %v", err)
			continue
		}
		h.printf("Created cache")
	}
	return nil
}

func (h *helper) writeCache(root *os.Root, names []string, file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = errors.Join(zipFiles(root, names, f), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), file) // another job may be reading the old one
}

// untracked is the files that git doesn't follow, the ignored ones included.
func (h *helper) untracked(ctx context.Context, wanted bool) []string {
	if !wanted {
		return nil
	}
	cmd := h.command(ctx, "git", "-c", "safe.directory=*", "ls-files", "--others", "-z")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		h.warn("untracked files: %v", err)
	}
	return strings.FieldsFunc(out.String(), func(r rune) bool { return r == 0 })
}

func (h *helper) upload(ctx context.Context) error {
	root, err := os.OpenRoot(h.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, a := range h.Job.Artifacts {
		if !due(a.When, h.Failed) {
			continue
		}
		if err := h.uploadOne(ctx, root, a); err != nil {
			return err
		}
	}
	return nil
}

func (h *helper) uploadOne(ctx context.Context, root *os.Root, a client.Artifact) error {
	h.printf("Uploading artifacts...")
	if a.Type == "" {
		a.Type = "archive"
	}
	if a.Format == "" {
		a.Format = "zip"
	}
	names := h.collect(root, h.vars.ExpandList(a.Paths), h.vars.ExpandList(a.Exclude), h.untracked(ctx, a.Untracked))
	f, closeFile, err := tempFile()
	if err != nil {
		return err
	}
	defer closeFile()
	name, count := filepath.Base(h.vars.Expand(a.Name)), len(names)
	if name == "." || name == "/" {
		name = "artifacts"
	}
	if count > 0 {
		switch a.Format {
		case "zip":
			name += ".zip"
			err = zipFiles(root, names, f)
		case "gzip":
			name += ".gz"
			count, err = gzipFiles(root, names, f)
		case "raw":
			if count > 1 {
				return fmt.Errorf("%s: only one file can be sent, %d were found", a.Type, count)
			}
			err = copyFile(root, names[0], f)
		default:
			return fmt.Errorf("unknown artifact format %q", a.Format)
		}
	}
	if err != nil {
		return err
	}
	if count == 0 {
		h.printf("ERROR: No files to upload")
		return nil
	}
	err = h.retry(ctx, func() error {
		return h.api.UploadArtifact(ctx, h.Job.ID, h.Job.Token, a, name, f.Name())
	})
	if err != nil {
		return fmt.Errorf("uploading artifacts as %q: %w", a.Type, err)
	}
	h.printf("Uploading artifacts as %q to coordinator... 201 Created  id=%d", a.Type, h.Job.ID)
	return nil
}

// retry tries three times what fails because of the network or of the server.
func (h *helper) retry(ctx context.Context, f func() error) error {
	for i := 1; ; i++ {
		err := f()
		code := client.Code(err)
		if err == nil || i == 3 || code >= 400 && code < 500 && code != 429 {
			return err
		}
		h.warn("%v, trying again", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i) * 3 * time.Second):
		}
	}
}

func (h *helper) download(ctx context.Context) error {
	root, err := os.OpenRoot(h.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, d := range h.Job.Dependencies {
		if d.ArtifactsFile == nil || d.ArtifactsFile.Filename == "" {
			continue
		}
		h.printf("Downloading artifacts for %s (%d)...", d.Name, d.ID)
		if err := h.downloadOne(ctx, root, d); err != nil {
			return fmt.Errorf("artifacts of %s (%d): %w", d.Name, d.ID, err)
		}
		h.printf("Downloading artifacts from coordinator... ok  id=%d", d.ID)
	}
	return nil
}

func (h *helper) downloadOne(ctx context.Context, root *os.Root, d client.Dependency) error {
	f, closeFile, err := tempFile()
	if err != nil {
		return err
	}
	defer closeFile()
	token := d.Token
	if token == "" {
		token = h.Job.Token
	}
	err = h.retry(ctx, func() error {
		if _, err := f.Seek(0, 0); err != nil {
			return err
		}
		if err := f.Truncate(0); err != nil {
			return err
		}
		return h.api.DownloadArtifacts(ctx, d.ID, token, f)
	})
	if err != nil {
		return err
	}
	return unzip(f.Name(), root)
}
