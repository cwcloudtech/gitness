package executor

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/vars"
)

// helperScript does a stage of the runner in a script: with gitness-runner when the machine has it, else only with git.
func helperScript(conf config.Config, spec helper.Spec) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	missing := fmt.Sprintf("WARNING: gitness-runner isn't installed on the machine of the job: %s is skipped", spec.Stage)
	if conf.PowerShell() {
		script := "if (Get-Command gitness-runner -ErrorAction SilentlyContinue) { $OutputEncoding = New-Object Text.UTF8Encoding $false; " +
			quotePS(string(b)) + " | gitness-runner helper; exit $LASTEXITCODE }\n"
		if spec.Stage == helper.Sources {
			return script + "Write-Output \"gitness-runner is needed on the machine of the job\"; exit 1\n", nil
		}
		return script + "Write-Output " + quotePS(missing) + "\nexit 0\n", nil
	}
	script := "if command -v gitness-runner > /dev/null 2>&1; then printf '%s' " + quote(string(b)) + " | gitness-runner helper; exit $?; fi\n"
	if spec.Stage == helper.Sources {
		return script + plainSources(spec), nil
	}
	return script + "echo " + quote(missing) + "\n", nil
}

// plainSources gets the sources without LFS, the submodules being optional.
func plainSources(spec helper.Spec) string {
	set := vars.Set{List: spec.Job.Variables, TmpDir: spec.TmpDir}
	info, dir := spec.Job.GitInfo, quote(spec.Dir)
	lines := []string{"set -e", "export GIT_TERMINAL_PROMPT=0", "mkdir -p " + dir + " " + quote(spec.TmpDir)}
	switch strategy := set.Get("GIT_STRATEGY"); {
	case strategy == "none":
		return strings.Join(append(lines, "echo 'Skipping Git repository setup'", ""), "\n")
	case strategy == "empty":
		return strings.Join(append(lines, "rm -rf "+dir, "mkdir -p "+dir, ""), "\n")
	case strategy == "clone" || strategy != "fetch" && !spec.Job.AllowGitFetch:
		lines = append(lines, "rm -rf "+dir, "mkdir -p "+dir)
	}
	if spec.CA != "" {
		ca := quote(spec.TmpDir + "/server-ca.pem")
		lines = append(lines, "printf '%s' "+quote(spec.CA)+" > "+ca, "export GIT_SSL_CAINFO="+ca)
	}
	fetch := "git fetch origin --prune --quiet"
	depth := info.Depth
	if v, err := strconv.Atoi(set.Get("GIT_DEPTH")); err == nil {
		depth = v
	}
	if depth > 0 {
		fetch += " --depth " + strconv.Itoa(depth)
	}
	for _, r := range info.Refspecs {
		fetch += " " + quote(r)
	}
	repo := helper.RepoURL(info.RepoURL, spec.CloneURL)
	lines = append(lines, "cd "+dir, "echo 'Fetching changes...'", "git init --quiet", "rm -f .git/*.lock", "git config remote.origin.url "+quote(repo), fetch,
		fmt.Sprintf("echo 'Checking out %.8s as detached HEAD...'", info.Sha), "git -c advice.detachedHead=false checkout --force --quiet "+quote(info.Sha))
	if flags := set.Get("GIT_CLEAN_FLAGS"); flags != "none" {
		if flags == "" {
			flags = "-ffdx"
		}
		lines = append(lines, "git clean "+flags)
	}
	switch set.Get("GIT_SUBMODULE_STRATEGY") {
	case "normal":
		lines = append(lines, "git submodule sync", "git submodule update --init --force")
	case "recursive":
		lines = append(lines, "git submodule sync --recursive", "git submodule update --init --recursive --force")
	}
	return strings.Join(append(lines, ""), "\n")
}
