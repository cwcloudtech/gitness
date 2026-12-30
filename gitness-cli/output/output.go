// Package output prints the objects of the API: for people (pretty), or for the scripts (raw, JSON, YAML).
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// The formats.
const (
	Pretty = "pretty" // a list is an ASCII table, an object a list of fields
	Raw    = "raw"    // a line of titles, then a line for each object, with a tab between the fields
	JSON   = "json"
	YAML   = "yaml"
	// Table is for the MCP tools, and for the scripts which used it: one short line for each object.
	Table = "table"
)

// Formats is what the commands take, for their help.
const Formats = "pretty, raw (or tabs), json or yaml"

// Parse checks the name of a format.
func Parse(name string) (string, error) {
	switch name = strings.ToLower(strings.TrimSpace(name)); name {
	case Pretty, Raw, JSON, YAML, Table:
		return name, nil
	case "tabs":
		return Raw, nil
	case "yml":
		return YAML, nil
	}
	return "", fmt.Errorf("unknown format %q: %s is expected", name, Formats)
}

// Structured tells if a format has the whole objects, for a program.
func Structured(format string) bool { return format == JSON || format == YAML }

// column is written "Title:field", the field being a path such as author.username. With ":all" after it, its
// text is never cut.
type column struct {
	title, field string
	all          bool
}

func parse(columns []string) []column {
	out := make([]column, len(columns))
	for i, c := range columns {
		title, field, _ := strings.Cut(c, ":")
		field, all := strings.CutSuffix(field, ":all")
		out[i] = column{title, field, all}
	}
	return out
}

// Print writes a list or an object. A column is "Title:field", the field being a path such as author.username.
func Print(w io.Writer, value any, columns []string, format string) error {
	format, err := Parse(format)
	if err != nil {
		return err
	}
	switch format {
	case JSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(value)
	case YAML:
		return printYAML(w, value)
	}
	cols := parse(columns)
	items, isList := value.([]any)
	if !isList {
		items = []any{value}
	}
	if format == Raw {
		return printRaw(w, items, cols)
	}
	if isList && len(items) == 0 {
		fmt.Fprintln(w, "Nothing found")
		return nil
	}
	switch {
	case !isList: // a single object is read better as a list of fields: all of them, or those of the columns
		if object, ok := value.(map[string]any); ok {
			fmt.Fprintf(w, "%s:\n", heading(object))
		}
		pretty(w, value, cols, format == Table)
		return nil
	case format == Table:
		return printCompact(w, items, cols)
	}
	rows := make([][]string, len(items))
	for i, item := range items {
		for _, c := range cols {
			rows[i] = append(rows[i], line(Field(item, c.field)))
		}
	}
	return printTable(w, cols, rows, terminalWidth(w))
}

func printYAML(w io.Writer, value any) error {
	b, err := json.Marshal(value) // the names of the fields are the ones of JSON
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return err
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(numbers(value)); err != nil {
		return err
	}
	return enc.Close()
}

// numbers keeps the numbers of JSON as they are written: YAML would take them for texts.
func numbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		tag := "!!int"
		if strings.ContainsAny(x.String(), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: x.String()}
	case []any:
		for i := range x {
			x[i] = numbers(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = numbers(x[k])
		}
	}
	return v
}

// printRaw doesn't cut anything, and has the titles even without any object.
func printRaw(w io.Writer, items []any, cols []column) error {
	titles := make([]string, len(cols))
	for i, c := range cols {
		titles[i] = c.title
	}
	if _, err := fmt.Fprintln(w, strings.Join(titles, "\t")); err != nil {
		return err
	}
	for _, item := range items {
		cells := make([]string, len(cols))
		for i, c := range cols {
			cells[i] = line(Field(item, c.field))
		}
		if _, err := fmt.Fprintln(w, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}
	return nil
}

func printCompact(w io.Writer, items []any, cols []column) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	titles := make([]string, len(cols))
	for i, c := range cols {
		titles[i] = strings.ToUpper(c.title)
	}
	fmt.Fprintln(tw, strings.Join(titles, "\t"))
	for _, item := range items {
		cells := make([]string, len(cols))
		for i, c := range cols {
			cells[i] = cell(Field(item, c.field), 80)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// heading names an object: the first of these fields that it has.
func heading(object map[string]any) string {
	for _, name := range []string{"path_with_namespace", "full_path", "title", "username", "name", "tag_name", "key", "description", "url", "id"} {
		if text := cell(object[name], 80); text != "" {
			return text
		}
	}
	return "Result"
}

func pretty(w io.Writer, item any, columns []column, short bool) {
	object, ok := item.(map[string]any)
	if !ok {
		fmt.Fprintln(w, Text(item))
		return
	}
	seen := map[string]bool{}
	show := func(title, value string) {
		if value != "" {
			fmt.Fprintf(w, "  ➤ %s: %s\n", title, value)
		}
	}
	for _, c := range columns {
		top, _, _ := strings.Cut(c.field, ".")
		seen[top] = true
		show(c.title, Text(Field(item, c.field)))
	}
	if short {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(object)) { // then the other simple fields
		if _, isObject := object[k].(map[string]any); !seen[k] && !isObject && k != "_links" {
			show(strings.ReplaceAll(k, "_", " "), Text(object[k]))
		}
	}
}

// Field reads a path such as author.username in an object, nil when it isn't there.
func Field(item any, path string) any {
	for name := range strings.SplitSeq(path, ".") {
		object, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		item = object[name]
	}
	return item
}

// Text is a value in one piece.
func Text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = Text(e)
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		for _, name := range []string{"username", "title", "name", "id"} {
			if n, ok := x[name]; ok {
				return Text(n)
			}
		}
		b, _ := json.Marshal(x)
		return string(b)
	}
	return fmt.Sprint(v)
}

// line is a value on one line, without what would move the cursor of a terminal.
func line(v any) string {
	return strings.Join(strings.FieldsFunc(Text(v), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

func cell(v any, width int) string {
	text := []rune(line(v))
	if len(text) > width {
		return string(text[:width-1]) + "…"
	}
	return string(text)
}
