package executor

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"gitness-runner/internal/vars"
)

func run(t *testing.T, shell, script string) (string, int) {
	t.Helper()
	cmd := exec.Command(shell)
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String(), cmd.ProcessState.ExitCode()
}

func TestScript(t *testing.T) {
	dir := t.TempDir()
	set := vars.Set{TmpDir: dir + "/tmp", List: []vars.Variable{{Key: "KEY", Value: "it's\n100% $HOME\n", File: true}}}
	for _, shell := range []string{"sh", "bash"} {
		for _, c := range []struct {
			name     string
			commands []string
			want     string
			code     int
		}{
			{"the state is kept", []string{"X='a b'", `echo "$X"`}, "\na b\n", 0},
			{"stops at the first failure", []string{"(exit 3)", "echo never"}, "", 3},
			{"stops in a pipe", []string{"false | cat", "echo never"}, "", 1},
			{"a file variable", []string{`cat "$KEY"`}, "it's\n100% $HOME\n", 0},
			{"several lines", []string{"if true; then\n  echo 'quo\"te'\nfi"}, "quo\"te\n", 0},
			{"an empty stdin", []string{"cat", "echo after"}, "after\n", 0},
			{"a comment", []string{"echo a # b", "# c", "echo d"}, "d\n", 0},
			{"an extra variable", []string{"echo $CI_JOB_STATUS"}, "failed\n", 0},
		} {
			out, code := run(t, shell, Script(set, dir, map[string]string{"CI_JOB_STATUS": "failed"}, c.commands))
			if code != c.code || !strings.Contains(out, c.want) || strings.Contains(out, "\nnever") {
				t.Errorf("%s, %s: code %d, output %q", shell, c.name, code, out)
			}
		}
	}
	if s := Script(set, dir, nil, []string{"a\nb"}); !strings.Contains(s, "$ a # collapsed multi-line command") {
		t.Error("the title of a long command has more than its first line")
	}
}
