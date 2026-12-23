package helper

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// RepoURL is the address to fetch, on cloneURL when there's one.
func RepoURL(repo, cloneURL string) string {
	if cloneURL == "" {
		return repo
	}
	from, err1 := url.Parse(repo)
	to, err2 := url.Parse(cloneURL)
	if err1 != nil || err2 != nil {
		return repo
	}
	from.Scheme, from.Host = to.Scheme, to.Host
	from.Path = strings.TrimRight(to.Path, "/") + from.Path
	return from.String()
}

func (h *helper) git(ctx context.Context, args ...string) error {
	if err := h.command(ctx, "git", args...).Run(); err != nil {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	return nil
}

// configure sets git options for all the commands to come, without writing them in the repository.
func (h *helper) configure(pairs ...[2]string) {
	h.env = append(h.env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(pairs)))
	for i, p := range pairs {
		h.env = append(h.env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, p[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, p[1]))
	}
}

func (h *helper) sources(ctx context.Context) error {
	if err := h.makeDirs(); err != nil {
		return err
	}
	strategy := h.vars.Get("GIT_STRATEGY")
	if !slices.Contains([]string{"clone", "fetch", "none", "empty"}, strategy) {
		strategy = "clone"
		if h.Job.AllowGitFetch {
			strategy = "fetch"
		}
	}
	switch strategy {
	case "none":
		h.printf("Skipping Git repository setup")
		return nil
	case "empty":
		h.printf("Skipping Git repository setup and creating an empty build directory")
		return removeAll(h.Dir)
	case "clone":
		if err := removeAll(h.Dir); err != nil {
			return err
		}
	}
	if err := h.hook(ctx, hookPreSource); err != nil {
		return err
	}
	if err := h.fetch(ctx); err != nil {
		return err
	}
	return h.hook(ctx, hookSource)
}

func (h *helper) fetch(ctx context.Context) error {
	info := h.Job.GitInfo
	repo := RepoURL(info.RepoURL, h.CloneURL)
	config := [][2]string{{"safe.directory", "*"}, {"init.defaultBranch", "none"}, {"advice.detachedHead", "false"}, {"gc.auto", "0"}}
	if u, err := url.Parse(repo); err == nil && u.User != nil && u.Host != "" {
		// The submodules of the same server are read with the token of the job.
		origin := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}
		plain := origin.String()
		origin.User = u.User
		insteadOf := "url." + origin.String() + ".insteadOf"
		config = append(config, [2]string{insteadOf, plain})
		if h.vars.Bool("GIT_SUBMODULE_FORCE_HTTPS") {
			config = append(config, [2]string{insteadOf, "git@" + u.Hostname() + ":"}, [2]string{insteadOf, "ssh://git@" + u.Hostname() + "/"})
		}
	}
	h.configure(config...)
	if h.vars.Bool("GIT_SSL_NO_VERIFY") {
		h.env = append(h.env, "GIT_SSL_NO_VERIFY=true")
	}
	h.env = append(h.env, "GIT_LFS_SKIP_SMUDGE=1") // the files are pulled at once, after the checkout

	depth := info.Depth
	if v, err := strconv.Atoi(h.vars.Get("GIT_DEPTH")); err == nil {
		depth = v
	}
	if depth > 0 {
		h.printf("Fetching changes with git depth set to %d...", depth)
	} else {
		h.printf("Fetching changes...")
	}
	h.cleanGitDir()
	if _, err := os.Stat(filepath.Join(h.Dir, ".git", "HEAD")); err == nil {
		h.printf("Reinitialized existing Git repository in %s/.git/", h.Dir)
	} else {
		h.printf("Initialized empty Git repository in %s/.git/", h.Dir)
	}
	init := []string{"init", "--quiet"}
	if info.ObjectFormat != "" && info.ObjectFormat != "sha1" {
		init = append(init, "--object-format="+info.ObjectFormat)
	}
	if err := h.git(ctx, init...); err != nil {
		return err
	}
	if err := h.git(ctx, "config", "remote.origin.url", repo); err != nil {
		return err
	}
	args := append([]string{"fetch", "origin"}, info.Refspecs...)
	if depth > 0 {
		args = append(args, "--depth", strconv.Itoa(depth))
	} else if _, err := os.Stat(filepath.Join(h.Dir, ".git", "shallow")); err == nil {
		args = append(args, "--unshallow")
	}
	flags := "--prune --quiet"
	if v := h.vars.Get("GIT_FETCH_EXTRA_FLAGS"); v != "" {
		flags = v
	}
	if err := h.git(ctx, append(args, strings.Fields(flags)...)...); err != nil {
		return err
	}
	if v := h.vars.Get("GIT_CHECKOUT"); v != "" && !h.vars.Bool("GIT_CHECKOUT") {
		h.printf("Skipping Git checkout")
		return nil
	}
	h.printf("Checking out %.8s as detached HEAD (ref is %s)...", info.Sha, info.Ref)
	if err := h.git(ctx, "-c", "submodule.recurse=false", "checkout", "-f", "-q", info.Sha); err != nil {
		return fmt.Errorf("checkout of %s: %w", info.Sha, err)
	}
	clean := h.vars.Get("GIT_CLEAN_FLAGS")
	if clean == "" {
		clean = "-ffdx"
	}
	if clean != "none" {
		if err := h.git(ctx, append([]string{"clean"}, strings.Fields(clean)...)...); err != nil {
			return err
		}
	}
	if err := h.lfs(ctx); err != nil {
		return err
	}
	return h.submodules(ctx, clean)
}

// cleanGitDir removes what an interrupted or malicious job may have left in the repository.
func (h *helper) cleanGitDir() {
	dir := filepath.Join(h.Dir, ".git")
	for _, name := range []string{"index.lock", "shallow.lock", "HEAD.lock", "config.lock", "config", "hooks", "info/attributes"} {
		os.RemoveAll(filepath.Join(dir, name))
	}
	_ = filepath.WalkDir(filepath.Join(dir, "refs"), func(p string, _ os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".lock") {
			_ = os.Remove(p) // #nosec G122 -- at worst another lock of the same job
		}
		return nil
	})
}

func (h *helper) lfs(ctx context.Context) error {
	if h.vars.Bool("GIT_LFS_SKIP_SMUDGE") || exec.CommandContext(ctx, "git", "lfs", "version").Run() != nil {
		return nil
	}
	return h.git(ctx, "lfs", "pull")
}

func (h *helper) submodules(ctx context.Context, clean string) error {
	strategy := h.vars.Get("GIT_SUBMODULE_STRATEGY")
	if strategy != "normal" && strategy != "recursive" {
		h.printf("\nSkipping Git submodules setup")
		return nil
	}
	h.printf("\nUpdating/initializing submodules (%s)...", strategy)
	recursive := []string{}
	if strategy == "recursive" {
		recursive = append(recursive, "--recursive")
	}
	paths := strings.Fields(h.vars.Get("GIT_SUBMODULE_PATHS"))
	if len(paths) > 0 {
		paths = append([]string{"--"}, paths...)
	}
	update := append([]string{"submodule", "update", "--init", "--force"}, recursive...)
	if d := h.vars.Get("GIT_SUBMODULE_DEPTH"); d != "" && d != "0" {
		update = append(update, "--depth", d)
	} else if d = h.vars.Get("GIT_DEPTH"); d != "" && d != "0" {
		update = append(update, "--depth", d)
	}
	update = append(update, strings.Fields(h.vars.Get("GIT_SUBMODULE_UPDATE_FLAGS"))...)
	each := append(append([]string{"submodule", "foreach", "--quiet"}, recursive...), "git")
	steps := [][]string{
		append([]string{"submodule", "init"}, paths...),
		append(append([]string{"submodule", "sync"}, recursive...), paths...),
		append(update, paths...),
	}
	if clean != "none" {
		steps = append(steps, append(append(slices.Clone(each), "clean"), strings.Fields(clean)...))
	}
	if !h.vars.Bool("GIT_LFS_SKIP_SMUDGE") && exec.CommandContext(ctx, "git", "lfs", "version").Run() == nil {
		steps = append(steps, append(slices.Clone(each), "lfs", "pull"))
	}
	for _, args := range steps {
		if err := h.git(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}
