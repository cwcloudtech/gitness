// Package cmd is the commands of the CLI.
package cmd

import (
	"fmt"
	"os"

	"gitness-cli/client"
	"gitness-cli/cmd/ai"

	"github.com/spf13/cobra"
)

// New makes the whole tree of commands.
func New(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           "gitness",
		Short:         "The command line of gitness, which also works with GitLab",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringP("output", "o", "", "The format: table, json or pretty (default: the format setting, else table)")
	root.AddCommand(configureCmd(), loginCmd(), versionCmd(version),
		projectCmd(), groupCmd(), issueCmd(), labelCmd(), milestoneCmd(), mrCmd(),
		branchCmd(), tagCmd(), releaseCmd(),
		pipelineCmd(), jobCmd(), variableCmd(), runnerCmd(), scheduleCmd(),
		webhookCmd(), userCmd(), tokenCmd(), apiCmd())
	root.AddCommand(ai.New(func() *cobra.Command { return New(version) }, version))
	return root
}

// Execute runs the CLI.
func Execute(version string) {
	client.Version = version
	if err := New(version).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		if client.Code(err) == 401 {
			fmt.Fprintln(os.Stderr, "The token isn't accepted (gitness configure, or GITNESS_TOKEN), or it can't do this")
		}
		os.Exit(1)
	}
}
