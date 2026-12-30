// Package mcp serves the commands of the CLI as MCP tools.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	// WriteKey is the annotation of a command that changes something: its method.
	WriteKey = "write"
	// LocalKey is the annotation of the commands and of the flags about the machine of the user: they aren't served.
	LocalKey = "local"

	maxOutput = 100_000
)

// Annotations is the hints of a tool, for the clients that ask before running it.
type Annotations struct {
	ReadOnly    bool `json:"readOnlyHint"`
	Destructive bool `json:"destructiveHint"`
	OpenWorld   bool `json:"openWorldHint"`
}

// Tool is a tool as MCP lists it.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations Annotations    `json:"annotations"`

	path  []string          // the command, without the name of the program
	args  []string          // the names of the arguments, in turn
	flags map[string]string // the flag of each parameter
}

var placeholder = regexp.MustCompile(`<(\w+)>|\[(\w+)\]`)

// Tools makes a tool of each command that calls the API.
func Tools(root *cobra.Command) []Tool {
	var out []Tool
	var walk func(cmd *cobra.Command, path []string)
	walk = func(cmd *cobra.Command, path []string) {
		if _, local := cmd.Annotations[LocalKey]; local || cmd.Name() == "help" || cmd.Name() == "completion" {
			return
		}
		if len(path) > 0 && !cmd.HasSubCommands() {
			out = append(out, tool(cmd, path))
		}
		for _, child := range cmd.Commands() {
			walk(child, append(path[:len(path):len(path)], child.Name()))
		}
	}
	walk(root, nil)
	return out
}

func tool(cmd *cobra.Command, path []string) Tool {
	method, writes := cmd.Annotations[WriteKey]
	prefix := "gitness_"
	if path[0] == "admin" {
		prefix = "" // the names of these tools start with admin_
	}
	t := Tool{
		Name:        strings.ReplaceAll(prefix+strings.Join(path, "_"), "-", "_"),
		Description: cmd.Short,
		Annotations: Annotations{ReadOnly: !writes, Destructive: method == "DELETE" || method == "ANY"},
		path:        path, flags: map[string]string{},
	}
	if cmd.Long != "" {
		t.Description = cmd.Long
	}
	properties := map[string]any{
		"output": map[string]any{"type": "string", "enum": []string{"table", "json", "yaml", "raw", "pretty"}, "description": "table (the main fields, by default), json or yaml (everything), raw (the main fields, never cut, with tabs) or pretty (for people)"},
	}
	required := []string{}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if _, local := f.Annotations[LocalKey]; local || f.Name == "help" {
			return
		}
		name := strings.ReplaceAll(f.Name, "-", "_")
		p := map[string]any{"type": "string", "description": f.Usage}
		switch f.Value.Type() {
		case "int":
			p["type"] = "integer"
		case "bool":
			p["type"] = "boolean"
		case "stringSlice", "stringArray":
			p["type"], p["items"] = "array", map[string]any{"type": "string"}
		}
		if f.Annotations[cobra.BashCompOneRequiredFlag] != nil {
			required = append(required, name)
		}
		properties[name], t.flags[name] = p, f.Name
	})
	for _, m := range placeholder.FindAllStringSubmatch(cmd.Use, -1) {
		name := m[1] + m[2]
		if t.flags[name] != "" { // project get [project] has a flag for it too
			continue
		}
		properties[name] = map[string]any{"type": "string", "description": "The " + name}
		t.args = append(t.args, name)
		if m[1] != "" {
			required = append(required, name)
		}
	}
	t.InputSchema = map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	return t
}

// Admin tells if a tool needs an administrator.
func (t Tool) Admin() bool { return t.path[0] == "admin" }

// text is a JSON value as a flag takes it.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// commandLine is the arguments of the CLI for a call.
func (t Tool) commandLine(in map[string]any) ([]string, error) {
	out := append([]string{}, t.path...)
	format := "table"
	positional := map[string]string{}
	for name, v := range in {
		properties := t.InputSchema["properties"].(map[string]any)
		switch flag := t.flags[name]; {
		case v == nil:
		case name == "output":
			format = text(v)
		case flag != "":
			list, isList := v.([]any)
			if !isList {
				list = []any{v}
			}
			for _, item := range list {
				value := text(item)
				if p := properties[name].(map[string]any); p["type"] == "array" && t.path[0] != "api" {
					value = `"` + strings.ReplaceAll(value, `"`, `""`) + `"` // a comma would split it
				}
				out = append(out, "--"+flag+"="+value)
			}
		case properties[name] != nil:
			positional[name] = text(v)
		default:
			return nil, fmt.Errorf("%s has no parameter %q", t.Name, name)
		}
	}
	out = append(out, "--output="+format, "--")
	for _, name := range t.args {
		if v, ok := positional[name]; ok {
			out = append(out, v)
		}
	}
	return out, nil
}

// run runs the command of a tool in a new tree of commands, and gives what it writes.
func (t Tool) run(ctx context.Context, root *cobra.Command, in map[string]any) (string, error) {
	args, err := t.commandLine(in)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&out)
	err = root.ExecuteContext(ctx)
	s := out.String()
	if len(s) > maxOutput {
		s = strings.ToValidUTF8(s[:maxOutput], "") + "\n[cut: ask for less, with a filter or a page]"
	}
	return s, err
}

// APIMethod is the method that `gitness api` uses.
func APIMethod(asked string, hasBody bool) string {
	if asked != "" {
		return strings.ToUpper(asked)
	}
	if hasBody {
		return "POST"
	}
	return "GET"
}

// Writes tells if a call changes something.
func (t Tool) Writes(in map[string]any) bool {
	if t.Annotations.ReadOnly {
		return false
	}
	if t.Name != "gitness_api" {
		return true
	}
	method, isText := in["method"].(string)
	if in["method"] != nil && !isText {
		return true
	}
	all := in["all"] == true
	return APIMethod(method, in["field"] != nil && !all) != "GET"
}
