//go:build js

package cmd

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
)

// The CLI in the terminals of the interface, compiled to WebAssembly: the page gives the project and the branch, and the
// requests have a token which ends with the terminal.

func machineCmds(version string) []*cobra.Command { return []*cobra.Command{tuiCmd(version)} }

func executable() (string, error) { return "gitness", nil } // the page runs it

func copyProject() string { return "" }

func git(args ...string) (string, error) {
	if branch := os.Getenv("GITNESS_BRANCH"); args[0] == "symbolic-ref" && branch != "" {
		return branch, nil
	}
	return "", gitRun(args...)
}

func gitRun(...string) error {
	return errors.New("this command needs git on your machine: it isn't in the browser")
}
