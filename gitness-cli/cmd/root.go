// Package cmd is the commands of the CLI.
package cmd

import (
	"fmt"
	"os"

	"gitness-cli/client"
	"gitness-cli/output"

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
	root.PersistentFlags().StringP("output", "o", "", "The format: "+output.Formats+" (default: the format setting, else pretty)")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error { // before any request
		if f, _ := cmd.Flags().GetString("output"); f != "" {
			_, err := output.Parse(f)
			return err
		}
		return nil
	}
	art := banner.Inline("gitness")
	root.SetVersionTemplate(art + "\n{{.Name}} {{.Version}}\n")
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if !cmd.HasParent() {
			fmt.Fprintln(cmd.OutOrStdout(), art)
		}
		help(cmd, args)
	})
	root.AddCommand(loginCmd(), versionCmd(version),
		projectCmd(), groupCmd(), issueCmd(), labelCmd(), boardCmd(), milestoneCmd(), epicCmd(), mrCmd(),
		branchCmd(), commitCmd(), tagCmd(), releaseCmd(), packageCmd(), registryCmd(), storeCmd(), pagesCmd(),
		pipelineCmd(), jobCmd(), variableCmd(), bumpRuleCmd(), mirrorRuleCmd(), skillCmd(), runnerCmd(), scheduleCmd(),
		webhookCmd(), chatCmd("a project", "/v1/projects/{project}/integrations", "/projects/{project}/integrations"), userCmd(), tokenCmd(), applicationCmd(), apiCmd(), adminCmd())
	root.AddCommand(machineCmds(version)...)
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
