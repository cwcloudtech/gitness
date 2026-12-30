package cmd

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strings"

	"gitness-cli/client"
	"gitness-cli/config"
	"gitness-cli/output"

	"github.com/spf13/cobra"
)

func shown(key, value string) string {
	if value != "" && config.Secret(key) {
		return "*******"
	}
	return value
}

func checkKey(key string) error {
	if !slices.Contains(config.Keys, key) {
		return fmt.Errorf("unknown setting %q, the settings are: %s", key, strings.Join(config.Keys, ", "))
	}
	return nil
}

// set writes a setting. A format which doesn't exist would break every command after it.
func set(key, value string) error {
	if key == "format" {
		known, err := output.Parse(value)
		if err != nil {
			return err
		}
		value = known
	}
	return config.Set(key, value)
}

func configureCmd() *cobra.Command {
	var url, token, format string
	cmd := &cobra.Command{
		Use:   "configure",
		Short: "Set the address of the server and a personal access token",
		Long: `Set the address of the server and a personal access token, in ~/.gitness/config.
Without a flag, both are asked, with the default format of the results (pretty, else raw, json or yaml). The environment variables GITNESS_URL and GITNESS_TOKEN win over the file.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if url == "" && token == "" && format == "" {
				in := bufio.NewReader(os.Stdin)
				ask := func(key, fallback, choices string) string {
					fmt.Fprintf(cmd.OutOrStdout(), "%s%s [%s]: ", key, choices, shown(key, config.Get(key, fallback)))
					line, _ := in.ReadString('\n')
					return strings.TrimSpace(line)
				}
				url, token = ask("url", "", ""), ask("token", "", "")
				format = ask("format", output.Pretty, ", "+output.Formats)
			}
			for _, kv := range [][2]string{{"url", url}, {"token", token}, {"format", format}} {
				if kv[1] != "" {
					if err := set(kv[0], kv[1]); err != nil {
						return err
					}
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Saved in", config.File())
			return nil
		},
	}
	cmd.Flags().StringVar(&url, "url", "", "The address of the server, e.g. https://git.example.com")
	cmd.Flags().StringVar(&token, "token", "", "A personal access token with the api scope")
	cmd.Flags().StringVar(&format, "format", "", "The default format of the results: "+output.Formats)
	cmd.AddCommand(&cobra.Command{
		Use: "set <key> <value>", Short: "Change a setting", Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := checkKey(args[0]); err != nil {
				return err
			}
			return set(args[0], args[1])
		},
	}, &cobra.Command{
		Use: "get <key>", Short: "Show a setting (a secret is hidden)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkKey(args[0]); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), shown(args[0], config.Get(args[0], "")))
			return nil
		},
	}, &cobra.Command{
		Use: "ls", Short: "Show the settings (the secrets are hidden)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			list := []any{}
			for _, k := range config.Keys {
				if v := config.Get(k, ""); v != "" {
					list = append(list, client.Object{"key": k, "value": shown(k, v)})
				}
			}
			return show(cmd, list, []string{"Key:key", "Value:value"})
		},
	})
	cmd.Annotations = map[string]string{localKey: ""}
	return cmd
}

func loginCmd() *cobra.Command {
	return &cobra.Command{
		Use: "login", Short: "Check the address of the server and the token", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			user, err := client.Get("/user")
			if err != nil {
				return fmt.Errorf("%s: %w", config.URL(), err)
			}
			if output.Structured(format(cmd)) {
				return show(cmd, user, nil)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s as %s (%s)\n", config.URL(), user["username"], user["name"])
			return nil
		},
	}
}

func versionCmd(version string) *cobra.Command {
	return &cobra.Command{
		Use: "version", Short: "Show the version of the CLI and of the server", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, err := client.Get("/version")
			if output.Structured(format(cmd)) {
				return show(cmd, client.Object{"version": version, "url": config.URL(), "server": server["version"]}, nil)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "gitness", version)
			if err == nil {
				fmt.Fprintf(cmd.OutOrStdout(), "server %v (%v)\n", server["version"], config.URL())
			}
			return nil
		},
	}
}
