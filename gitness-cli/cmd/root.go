// Package cmd is the commands of the CLI.
package cmd

import (
	"fmt"
	"os"

	"gitness-cli/client"
	"gitness-cli/cmd/ai"

	"github.com/spf13/cobra"
	"moul.io/banner"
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
	root.PersistentFlags().StringP("output", "o", "", "The format: pretty, json or table (default: the format setting, else pretty)")
	art := banner.Inline("gitness")
	root.SetVersionTemplate(art + "\n{{.Name}} {{.Version}}\n")
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if !cmd.HasParent() {
			fmt.Fprintln(cmd.OutOrStdout(), art)
		}
		help(cmd, args)
	})
	root.AddCommand(configureCmd(), loginCmd(), versionCmd(version),
		projectCmd(), groupCmd(), issueCmd(), labelCmd(), milestoneCmd(), epicCmd(), mrCmd(),
		scionCmd(), branchCmd(), commitCmd(), tagCmd(), releaseCmd(),
		pipelineCmd(), jobCmd(), variableCmd(), bumpRuleCmd(), mirrorRuleCmd(), skillCmd(), runnerCmd(), scheduleCmd(),
		webhookCmd(), chatCmd("a project", "/v1/projects/{project}/integrations", "/projects/{project}/integrations"), userCmd(), tokenCmd(), applicationCmd(), apiCmd(), adminCmd())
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
