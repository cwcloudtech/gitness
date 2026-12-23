package executor

import (
	"iter"
	"path"
	"regexp"
	"strings"

	"gitness-runner/internal/config"
	"gitness-runner/internal/vars"
)

// detectShell starts the best shell of an image. The script is read on the standard input.
const detectShell = `for s in /usr/local/bin/bash /usr/bin/bash /bin/bash /usr/local/bin/sh /usr/bin/sh /bin/sh /busybox/sh; do if [ -x "$s" ]; then exec "$s"; fi; done; echo "shell not found" >&2; exit 1`

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Script is the shell script of commands: it stops at the first one that fails and shows each one before it runs.
func Script(set vars.Set, dir string, extra map[string]string, commands []string) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	files := set.Files()
	if len(files) > 0 {
		line("mkdir -p " + quote(set.TmpDir))
	}
	for _, v := range files {
		p := path.Join(set.TmpDir, v.Key)
		line("rm -f " + quote(p))
		line("printf '%s' " + quote(v.Value) + " > " + quote(p))
		line("export " + v.Key + "=" + quote(p))
	}
	for k, v := range extra {
		line("export " + k + "=" + quote(v))
	}
	line("cd " + quote(dir))
	if set.Bool("CI_DEBUG_TRACE") {
		line("set -o xtrace")
	}
	for title, c := range titles(commands) {
		line("printf '%s\\n' " + quote("\033[32;1m$ "+title+"\033[0;m"))
		line(c)
	}
	// The standard input of the commands is empty: they would read the rest of the script.
	// The subshell matters: bash turns the exit code of an eval in a pipe into 1.
	return "if set -o | grep pipefail > /dev/null; then set -o pipefail; fi\nset -o errexit\nset +o noclobber\n(eval " +
		quote(b.String()) + ") < /dev/null\nexit 0\n"
}

// powerShellArgs makes PowerShell read the whole script on its standard input before running it.
var powerShellArgs = []string{"-NoProfile", "-NoLogo", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
	"[Console]::InputEncoding=New-Object Text.UTF8Encoding $false; & ([scriptblock]::Create([Console]::In.ReadToEnd()))"}

// shellCommand is what runs the script given on the standard input.
func shellCommand(conf config.Config) []string {
	if conf.PowerShell() {
		return append([]string{conf.Shell}, powerShellArgs...)
	}
	return []string{"sh", "-c", detectShell}
}

func quotePS(s string) string {
	// PowerShell takes the typographic quotes for quotes too.
	return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(s) + "'"
}

// PowerShell is Script for PowerShell.
func PowerShell(set vars.Set, dir string, extra map[string]string, commands []string) string {
	b := &strings.Builder{}
	line := func(s string) { b.WriteString(s + "\n") }
	line("$ErrorActionPreference = 'Stop'\n$ProgressPreference = 'SilentlyContinue'\n[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false\n$OutputEncoding = [Console]::OutputEncoding")
	files := set.Files()
	if len(files) > 0 {
		line("New-Item -ItemType Directory -Force -Path " + quotePS(set.TmpDir) + " | Out-Null")
	}
	for _, v := range files {
		p := quotePS(path.Join(set.TmpDir, v.Key))
		line("[IO.File]::WriteAllText(" + p + ", " + quotePS(v.Value) + ")")
		line("${env:" + v.Key + "} = " + p)
	}
	for k, v := range extra {
		line("${env:" + k + "} = " + quotePS(v))
	}
	line("Set-Location -LiteralPath " + quotePS(dir))
	for title, c := range titles(commands) {
		line("Write-Output ([char]27 + '[32;1m' + " + quotePS("$ "+title) + " + [char]27 + '[0;m')")
		line("$global:LASTEXITCODE = 0")
		line(c)
		line("if (!$?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }")
	}
	line("exit 0")
	return b.String()
}

// ScriptFor is the script of commands for the shell of the configuration.
func ScriptFor(conf config.Config, set vars.Set, dir string, extra map[string]string, commands []string) string {
	if conf.PowerShell() {
		return PowerShell(set, dir, extra, commands)
	}
	return Script(set, dir, extra, commands)
}

// titles gives each command with the line to show before it.
func titles(commands []string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, c := range commands {
			c = strings.TrimRight(strings.ReplaceAll(c, "\r\n", "\n"), "\n")
			if strings.TrimSpace(c) == "" {
				continue
			}
			title, _, more := strings.Cut(c, "\n")
			if more {
				title += " # collapsed multi-line command"
			}
			if !yield(title, c) {
				return
			}
		}
	}
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// withVariables adds the variables to a script that runs without them in its environment.
func withVariables(conf config.Config, set vars.Set, script string) string {
	b := &strings.Builder{}
	for _, kv := range set.Env() {
		switch k, v, _ := strings.Cut(kv, "="); {
		case conf.PowerShell():
			b.WriteString("${env:" + k + "} = " + quotePS(v) + "\n")
		case identifier.MatchString(k):
			b.WriteString("export " + k + "=" + quote(v) + "\n")
		}
	}
	return b.String() + script
}
