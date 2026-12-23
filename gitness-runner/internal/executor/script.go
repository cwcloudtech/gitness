package executor

import (
	"path"
	"strings"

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
	for _, c := range commands {
		c = strings.TrimRight(strings.ReplaceAll(c, "\r\n", "\n"), "\n")
		if strings.TrimSpace(c) == "" {
			continue
		}
		title, _, more := strings.Cut(c, "\n")
		if more {
			title += " # collapsed multi-line command"
		}
		line("printf '%s\\n' " + quote("\033[32;1m$ "+title+"\033[0;m"))
		line(c)
	}
	// The standard input of the commands is empty: they would read the rest of the script.
	// The subshell matters: bash turns the exit code of an eval in a pipe into 1.
	return "if set -o | grep pipefail > /dev/null; then set -o pipefail; fi\nset -o errexit\nset +o noclobber\n(eval " +
		quote(b.String()) + ") < /dev/null\nexit 0\n"
}
