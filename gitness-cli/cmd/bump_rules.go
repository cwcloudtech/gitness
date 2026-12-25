package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"gitness-cli/client"

	"github.com/spf13/cobra"
)

func bumpRuleCmd() *cobra.Command {
	const base = "/v1/projects/{project}/bump-rules"
	cols := []string{"Id:id", "Name:name", "Branch:branch", "Tag:protected_tag", "Enabled:enabled", "Protocol:protocol", "Repository:git", "Tags:tags", "Last:last_status", "Version:last_version", "Variable:variable", "File:file", "Version file:version_file", "Prefix:prefix", "Branches there:target_branches", "Error:last_error"}
	fields := []string{"protected-tag The protected tag to follow in place of a branch, or a pattern with *: its name is the version, 1.2.3 or v1.2.3", "protocol The one of the repository to change: git, by default, or scion", "target-branch=target_branches list The branches to change there, the default one without any", "file The YAML file which has the tags", "tags list The keys which get the version", "version-file The file which has the version, for a branch: VERSION by default", "prefix Written before the version", "enabled bool Bumps, true by default"}
	cmd := ops("bump-rule", "Manage the GitOps bump rules: the version of a project, written in the repositories of its deployments",
		op{use: "ls", short: "List the bump rules, with their last bump", path: base, list: true, cols: cols[:10]},
		op{use: "get <id>", short: "Show a bump rule", path: base + "/{id}", cols: cols},
		op{use: "create", short: "Create a bump rule. The folders to copy are set in the interface, or with an import", method: "POST", path: base, cols: cols[:9], fields: append([]string{"name string* The name", "branch The protected branch, or a pattern with *. This or --protected-tag is required", "git string* The address of the repository to change, over HTTPS", "variable string* The CI/CD variable whose value is USERNAME:PASSWORD"}, fields...)},
		op{use: "update <id>", short: "Change a bump rule", method: "PUT", path: base + "/{id}", cols: cols[:9], fields: append([]string{"name The name", "branch The protected branch, or a pattern with *", "git The address of the repository to change, over HTTPS", "variable The CI/CD variable whose value is USERNAME:PASSWORD"}, fields...)},
		op{use: "run <id>", short: "Bump now, from the last commit of the branch or from the latest version of the tags", method: "POST", path: base + "/{id}/run", cols: cols[:9], fields: []string{"force bool Bump even when the pipeline of this commit isn't all green", "ref The branch or the tag, when the one of the rule is a pattern"}},
		op{use: "delete <id>", short: "Delete a bump rule", method: "DELETE", path: base + "/{id}", done: "Bump rule deleted"},
	)
	export := &cobra.Command{Use: "export", Short: "Print the bump rules in JSON, without any credentials", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		path, err := resolve(cmd, base+"-export", nil)
		if err != nil {
			return err
		}
		in, err := params(cmd)
		if err != nil {
			return err
		}
		return raw(cmd, "GET", client.WithQuery(path, query(in)), nil)
	}}
	addField(export, "ids list Only these rules")
	projectFlag(export)
	load := &cobra.Command{Use: "import <file>", Short: "Add the bump rules of an export (- is the standard input). The ones with the same name are replaced", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		path, err := resolve(cmd, base+"-import", nil)
		if err != nil {
			return err
		}
		in := io.Reader(cmd.InOrStdin())
		if args[0] != "-" {
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
			in = f
		}
		var file struct {
			Rules []any `json:"bump_rules"`
		}
		if err := json.NewDecoder(in).Decode(&file); err != nil || file.Rules == nil {
			return errors.New("this isn't an export of bump rules")
		}
		out, _, err := client.Call("POST", path, client.Object{"bump_rules": file.Rules})
		if err != nil {
			return err
		}
		done, _ := out.(client.Object)
		count := func(k string) []any { list, _ := done[k].([]any); return list }
		fmt.Fprintf(cmd.OutOrStdout(), "Added: %d, replaced: %d\n", len(count("created")), len(count("replaced")))
		refused := count("errors")
		for _, x := range refused {
			if e, ok := x.(client.Object); ok {
				fmt.Fprintf(cmd.ErrOrStderr(), "%v: %v\n", e["name"], e["error"])
			}
		}
		if len(refused) > 0 {
			return fmt.Errorf("%d rules were refused", len(refused))
		}
		return nil
	}}
	projectFlag(load)
	markWrite(load, "POST")
	load.Annotations[localKey] = ""
	cmd.AddCommand(export, load)
	return cmd
}
