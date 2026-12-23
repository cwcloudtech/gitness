// Package output prints the objects of the API: as a table, as JSON or as a list of fields (pretty).
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
)

// The formats.
const (
	Table  = "table"
	JSON   = "json"
	Pretty = "pretty"
)

// Print writes a list or an object. A column is "Title:field", the field being a path such as author.username.
func Print(w io.Writer, value any, columns []string, format string) error {
	if format == JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(value)
	}
	items, isList := value.([]any)
	if !isList {
		items = []any{value}
	}
	if format != Pretty && format != Table {
		return fmt.Errorf("unknown format %q: table, json or pretty is expected", format)
	}
	if isList && len(items) == 0 {
		fmt.Fprintln(w, "Nothing found")
		return nil
	}
	// A single object is read better as a list of fields: those of the columns, or all of them with pretty.
	if format == Pretty || !isList {
		for i, item := range items {
			if i > 0 {
				fmt.Fprintln(w)
			}
			pretty(w, item, columns, isList || format == Table)
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	titles := make([]string, len(columns))
	for i, c := range columns {
		titles[i], _, _ = strings.Cut(c, ":")
	}
	fmt.Fprintln(tw, strings.ToUpper(strings.Join(titles, "\t")))
	for _, item := range items {
		cells := make([]string, len(columns))
		for i, c := range columns {
			_, field, _ := strings.Cut(c, ":")
			cells[i] = cell(Field(item, field), 80)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

func pretty(w io.Writer, item any, columns []string, short bool) {
	object, ok := item.(map[string]any)
	if !ok {
		fmt.Fprintln(w, Text(item))
		return
	}
	seen := map[string]bool{}
	line := func(title, value string) {
		if value != "" {
			fmt.Fprintf(w, "➤ %s: %s\n", title, value)
		}
	}
	for _, c := range columns {
		title, field, _ := strings.Cut(c, ":")
		top, _, _ := strings.Cut(field, ".")
		seen[top] = true
		line(title, Text(Field(item, field)))
	}
	if short {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(object)) { // then the other simple fields
		if _, isObject := object[k].(map[string]any); !seen[k] && !isObject && k != "_links" {
			line(strings.ReplaceAll(k, "_", " "), Text(object[k]))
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

func cell(v any, width int) string {
	text := []rune(strings.Join(strings.Fields(Text(v)), " "))
	if len(text) > width {
		return string(text[:width-1]) + "…"
	}
	return string(text)
}
