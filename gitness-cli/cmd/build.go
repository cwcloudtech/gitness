package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"gitness-cli/client"
	"gitness-cli/cmd/ai/mcp"
	"gitness-cli/config"
	"gitness-cli/output"
	"gitness-cli/workcopy"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// op is a command that calls one route. Most of the commands are nothing else.
type op struct {
	use, short string // "get <iid>", "Show an issue"
	method     string // GET by default
	// path has {project}, {group} (flags) and {name} (the arguments of use, in turn).
	path   string
	fields []string // see addField
	cols   []string // "Title:field"
	list   bool
	fixed  client.Object // sent whatever the flags are
	done   string        // printed instead of the answer
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// group makes a command with its subcommands.
func group(use, short string, children ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, RunE: func(c *cobra.Command, args []string) error {
		if len(args) > 0 {
			return fmt.Errorf("unknown command %q for %q", args[0], c.CommandPath())
		}
		return c.Help()
	}}
	cmd.AddCommand(children...)
	return cmd
}

// ops makes a command from its routes.
func ops(use, short string, list ...op) *cobra.Command {
	cmd := group(use, short)
	for _, o := range list {
		cmd.AddCommand(o.command())
	}
	return cmd
}

func (o op) command() *cobra.Command {
	if o.method == "" {
		o.method = "GET"
	}
	needed := strings.Count(o.use, "<")
	cmd := &cobra.Command{Use: o.use, Short: o.short, Args: cobra.RangeArgs(needed, needed+strings.Count(o.use, "[")),
		RunE: func(cmd *cobra.Command, args []string) error { return o.run(cmd, args) }}
	for _, f := range o.fields {
		addField(cmd, f)
	}
	if strings.Contains(o.path, "{project}") {
		projectFlag(cmd)
	}
	if strings.Contains(o.path, "{group}") {
		cmd.Flags().StringP("group", "g", "", "The id or the path of the group")
		_ = cmd.MarkFlagRequired("group")
	}
	if o.list {
		cmd.Flags().Int("page", 1, "The page to show")
		cmd.Flags().Int("per-page", 20, "How many lines a page has (100 at most)")
		cmd.Flags().BoolP("all", "a", false, "Every page")
	}
	markWrite(cmd, o.method)
	return cmd
}

const (
	// writeKey is the annotation of the commands that change something: the agent asks before running them.
	writeKey = mcp.WriteKey
	// localKey is the one of the commands about the machine of the user, which aren't tools of the MCP server.
	localKey = mcp.LocalKey
)

func markWrite(cmd *cobra.Command, method string) {
	if method != "GET" {
		if cmd.Annotations == nil {
			cmd.Annotations = map[string]string{}
		}
		cmd.Annotations[writeKey] = method
	}
}

func projectFlag(cmd *cobra.Command) {
	cmd.Flags().StringP("project", "p", "", "The id or the path of the project (default: the one of the current repository)")
}

// addField adds a flag from "flag[=parameter] [kind] help". The parameter is the flag with underscores by default,
// the kind is one of int, bool, list, users (names, sent as ids) or string by default, followed by * when it's required.
func addField(cmd *cobra.Command, field string) {
	head, help, _ := strings.Cut(field, " ")
	flag, param, ok := strings.Cut(head, "=")
	if !ok {
		param = strings.ReplaceAll(flag, "-", "_")
	}
	kind, rest, _ := strings.Cut(help, " ")
	required := strings.HasSuffix(kind, "*")
	switch strings.TrimSuffix(kind, "*") {
	case "int":
		cmd.Flags().Int(flag, 0, rest)
	case "bool":
		cmd.Flags().Bool(flag, false, rest)
	case "list", "users":
		cmd.Flags().StringSlice(flag, nil, rest+" (separated by commas)")
	case "string":
		cmd.Flags().String(flag, "", rest)
	default:
		required = false
		cmd.Flags().String(flag, "", help)
	}
	f := cmd.Flags().Lookup(flag)
	f.Annotations = map[string][]string{"param": {param}}
	if kind == "users" {
		f.Annotations["users"] = nil
	}
	if required {
		_ = cmd.MarkFlagRequired(flag)
	}
}

// params is the parameters of the flags that were given.
func params(cmd *cobra.Command) (client.Object, error) {
	out := client.Object{}
	flags := cmd.Flags()
	for _, name := range changed(cmd) {
		f := flags.Lookup(name)
		param := f.Annotations["param"]
		if param == nil {
			continue
		}
		switch f.Value.Type() {
		case "int":
			out[param[0]], _ = flags.GetInt(name)
		case "bool":
			out[param[0]], _ = flags.GetBool(name)
		case "stringSlice":
			list, _ := flags.GetStringSlice(name)
			out[param[0]] = list
			if _, users := f.Annotations["users"]; users {
				ids, err := userIDs(list)
				if err != nil {
					return nil, err
				}
				out[param[0]] = ids
			}
		default:
			out[param[0]] = f.Value.String()
		}
	}
	return out, nil
}

func changed(cmd *cobra.Command) []string {
	var names []string
	cmd.Flags().Visit(func(f *pflag.Flag) { names = append(names, f.Name) })
	return names
}

// userIDs finds the ids of users from their names.
func userIDs(names []string) ([]any, error) {
	ids := []any{}
	for _, name := range names {
		list, err := client.List("/users", url.Values{"username": {strings.TrimPrefix(name, "@")}}, false)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, fmt.Errorf("no user is called %s", name)
		}
		ids = append(ids, output.Field(list[0], "id"))
	}
	return ids, nil
}

func (o op) run(cmd *cobra.Command, args []string) error {
	path, err := resolve(cmd, o.path, args)
	if err != nil {
		return err
	}
	in, err := params(cmd)
	if err != nil {
		return err
	}
	for k, v := range o.fixed {
		in[k] = v
	}
	if o.list {
		all, _ := cmd.Flags().GetBool("all")
		page, _ := cmd.Flags().GetInt("page")
		size, _ := cmd.Flags().GetInt("per-page")
		in["page"], in["per_page"] = page, size
		list, err := client.List(path, query(in), all)
		if err != nil {
			return err
		}
		return show(cmd, list, o.cols)
	}
	if o.method == "GET" || o.method == "DELETE" {
		path, in = client.WithQuery(path, query(in)), nil
	}
	return call(cmd, o.method, path, in, o.cols, o.done)
}

// call sends a request and shows its answer.
func call(cmd *cobra.Command, method, path string, in client.Object, cols []string, done string) error {
	var body any
	if in != nil {
		body = in
	}
	out, _, err := client.Call(method, path, body)
	if err != nil {
		return err
	}
	return answer(cmd, out, cols, done)
}

// answer shows what a request gave.
func answer(cmd *cobra.Command, out any, cols []string, done string) error {
	if o, isObject := out.(client.Object); out == nil || isObject && len(o) == 0 {
		out = client.Object{}
		if done == "" {
			done = "Done"
		}
	}
	if done != "" && format(cmd) != output.JSON {
		fmt.Fprintln(cmd.OutOrStdout(), done)
		return nil
	}
	return show(cmd, out, cols)
}

func query(in client.Object) url.Values {
	q := url.Values{}
	for k, v := range in {
		if list, ok := v.([]string); ok {
			// GitLab takes labels=a,b but iids[]=1&iids[]=2
			if strings.HasSuffix(k, "[]") {
				q[k] = list
			} else {
				q.Set(k, strings.Join(list, ","))
			}
			continue
		}
		q.Set(k, fmt.Sprint(v))
	}
	return q
}

// resolve fills the placeholders of a path.
func resolve(cmd *cobra.Command, path string, args []string) (string, error) {
	next := 0
	var failure error
	path = placeholder.ReplaceAllStringFunc(path, func(name string) string {
		value := ""
		switch name {
		case "{project}":
			value, failure = projectOf(cmd)
		case "{group}":
			value, _ = cmd.Flags().GetString("group")
		default:
			if next < len(args) {
				value = args[next]
			}
			next++
		}
		return url.PathEscape(value)
	})
	return path, failure
}

// projectOf is the project of a command: --project, GITNESS_PROJECT, else the one of the current repository.
func projectOf(cmd *cobra.Command) (string, error) {
	if p, _ := cmd.Flags().GetString("project"); p != "" {
		return p, nil
	}
	if p := config.Get("project", ""); p != "" {
		return p, nil
	}
	if c, err := workcopy.Open(); err == nil { // a scion working copy
		defer c.Close()
		if c.Project != "" {
			return c.Project, nil
		}
	}
	remote, err := git("remote", "get-url", "origin")
	if err == nil {
		if path := projectPath(remote, config.URL()); path != "" {
			return path, nil
		}
	}
	return "", errors.New("which project? Give --project, or run the command in the clone of a project of " + config.URL())
}

// projectPath is the path of the project of a git address, "" when it's on another server.
func projectPath(remote, server string) string {
	base, err := url.Parse(server)
	if err != nil {
		return ""
	}
	host, path := "", ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
		if strings.HasPrefix(u.Scheme, "http") {
			path = strings.TrimPrefix(path, strings.TrimRight(base.Path, "/"))
		}
	} else if h, p, ok := strings.Cut(remote, ":"); ok { // git@host:group/project.git
		host, path = h[strings.IndexByte(h, '@')+1:], p
	}
	if host != base.Hostname() {
		return ""
	}
	return strings.TrimSuffix(strings.Trim(path, "/"), ".git")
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

func format(cmd *cobra.Command) string {
	if f, _ := cmd.Flags().GetString("output"); f != "" {
		return f
	}
	return config.Get("format", output.Pretty)
}

func show(cmd *cobra.Command, value any, cols []string) error {
	return output.Print(cmd.OutOrStdout(), value, cols, format(cmd))
}

// number reads an integer of the API.
func number(v any) int64 {
	n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64)
	return n
}

// keyValues reads KEY=value texts.
func keyValues(list []string) ([][2]string, error) {
	var out [][2]string
	for _, kv := range list {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("%q isn't KEY=value", kv)
		}
		out = append(out, [2]string{k, v})
	}
	return out, nil
}

func printJSON(cmd *cobra.Command, b []byte) error {
	var v json.RawMessage
	if json.Unmarshal(b, &v) != nil {
		_, err := cmd.OutOrStdout().Write(b)
		return err
	}
	value, err := client.Decode(b)
	if err != nil {
		return err
	}
	return output.Print(cmd.OutOrStdout(), value, nil, output.JSON)
}
