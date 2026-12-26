package cmd

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gitness-cli/client"
)

// vaultSecretCmd browses and changes the secrets of the Vault. What shows or gets a value is for the terminal
// of an administrator only: these commands aren't tools of the MCP server.
func vaultSecretCmd() *cobra.Command {
	const base = "/v1/admin/vault"
	entryCols := []string{"Key:key", "Value:value"}
	at := func(route, path string) string { return client.WithQuery(base+route, url.Values{"path": {path}}) }

	list := &cobra.Command{Use: "list [path]", Short: "List a folder, such as /secrets/team/, or the KV engines", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return call(cmd, "GET", at("/tree", strings.Join(args, "")), nil, []string{"Name:name", "Folder:folder", "Path:path"}, "")
	}}

	get := &cobra.Command{Use: "get <path>", Short: "Show the entries of a secret, with their values", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		out, _, err := client.Call("GET", at("/secret", args[0]), nil)
		if err != nil {
			return err
		}
		secret, _ := out.(client.Object)
		return show(cmd, secret["entries"], entryCols)
	}}

	set := &cobra.Command{Use: "set <path> [key=value]...", Short: "Add, change or remove entries of a secret, without touching the others (key=@file reads a file)", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		entries, err := vaultEntries(args[1:])
		if err != nil {
			return err
		}
		in := client.Object{"path": args[0], "entries": entries}
		if remove, _ := cmd.Flags().GetStringSlice("remove"); len(remove) > 0 {
			in["remove"] = remove
		}
		if create, _ := cmd.Flags().GetBool("create"); create {
			in["create"] = true
		}
		if _, _, err := client.Call("PUT", base+"/secret", in); err != nil {
			return err
		}
		return show(cmd, client.Object{"path": args[0]}, []string{"Saved:path"})
	}}
	set.Flags().StringSlice("remove", nil, "The keys of the entries to remove (separated by commas)")
	set.Flags().Bool("create", false, "Make a new secret: refused if there is already one")

	remove := &cobra.Command{Use: "delete <path>", Short: "Delete a secret with ALL its versions: it can't be undone", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return call(cmd, "DELETE", at("/secret", args[0]), nil, nil, "Secret deleted")
	}}
	markWrite(remove, "DELETE")

	wrap := &cobra.Command{Use: "wrap <path> | <key=value>...", Short: "Make a one-time secret: a token which reads a secret, or these values, once", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ttl, _ := cmd.Flags().GetDuration("ttl")
		in := client.Object{"ttl": int(ttl.Seconds())}
		keys, _ := cmd.Flags().GetStringSlice("keys")
		if strings.HasPrefix(args[0], "/") {
			if len(args) > 1 {
				return fmt.Errorf("a path or values, not both")
			}
			in["path"] = args[0]
			if len(keys) > 0 {
				in["keys"] = keys
			}
		} else {
			entries, err := vaultEntries(args)
			if err != nil {
				return err
			}
			in["entries"] = entries
		}
		return call(cmd, "POST", base+"/wrap", in, []string{"Token:token", "Expires:expires_at"}, "")
	}}
	wrap.Flags().Duration("ttl", 24*time.Hour, "How long it can be read: 15m, 24h, 720h at most")
	wrap.Flags().StringSlice("keys", nil, "Only these entries of the secret (separated by commas)")

	unwrap := &cobra.Command{Use: "unwrap <token>", Short: "Read a one-time secret: nobody can read it again", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return call(cmd, "POST", base+"/unwrap", client.Object{"token": args[0]}, entryCols, "")
	}}

	for _, c := range []*cobra.Command{get, set, wrap, unwrap} {
		c.Annotations = map[string]string{localKey: ""}
	}
	return group("secret", "Browse, change and share the secrets of the Vault (administrators)", list, get, set, remove, wrap, unwrap)
}

// vaultEntries reads key=value and key=@file.
func vaultEntries(args []string) ([]any, error) {
	out := []any{}
	for _, a := range args {
		key, value, ok := strings.Cut(a, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("%q isn't key=value", a)
		}
		if file, isFile := strings.CutPrefix(value, "@"); isFile {
			raw, err := os.ReadFile(file) // #nosec G304 -- the file the user asks for
			if err != nil {
				return nil, err
			}
			value = string(raw)
		}
		out = append(out, client.Object{"key": key, "value": value})
	}
	return out, nil
}
