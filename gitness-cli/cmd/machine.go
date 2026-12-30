//go:build !js

package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"gitness-cli/cmd/ai"
	"gitness-cli/workcopy"

	"github.com/spf13/cobra"
)

// machineCmds is the commands which need the machine of the user. Of these, the terminals of the interface only have tui.
func machineCmds(version string) []*cobra.Command {
	return []*cobra.Command{tuiCmd(version), configureCmd(), scionCmd(), ai.New(func() *cobra.Command { return New(version) }, version)}
}

// executable is this program.
func executable() (string, error) { return os.Executable() }

// copyProject is the project of the current scion working copy.
func copyProject() string {
	c, err := workcopy.Open()
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.Project
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// gitRun runs git with its output shown.
func gitRun(args ...string) error {
	c := exec.Command("git", args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	return nil
}
