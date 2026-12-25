// Package bump writes a version in the files of a deployment. It knows neither git nor the database.
package bump

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// SetTags gives a value to keys of a YAML file, and leaves all the rest as it's written: the comments,
// the order, the spaces. A key is a name, or a path: image.tag. A name which is missing is added at the end.
func SetTags(data []byte, tags []string, value string) ([]byte, error) {
	docs, err := parse(data)
	if err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	type edit struct {
		line, from, to int
		text           string
	}
	var edits []edit
	var missing []string
	quoted := strconv.Quote(value)
	for _, tag := range tags {
		found := lookup(docs, tag)
		if len(found) == 0 {
			missing = append(missing, tag)
		}
		for _, x := range found {
			e := edit{line: x.value.Line - 1, text: quoted}
			if x.value.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("%s isn't a single value", tag)
			}
			node := x.value
			if empty := node.Tag == "!!null" && node.Value == ""; empty {
				node, e.line, e.text = x.key, x.key.Line-1, " "+quoted
			}
			var ok bool
			if e.from, e.to, ok = span(lines[e.line], node); !ok {
				return nil, fmt.Errorf("the value of %s can't be changed: write it on one line, without an anchor nor a type", tag)
			}
			if node == x.key { // after its colon
				colon := strings.Index(lines[e.line][e.to:], ":")
				if colon < 0 {
					return nil, fmt.Errorf("the value of %s can't be changed", tag)
				}
				e.to += colon + 1
				e.from = e.to
			}
			edits = append(edits, e)
		}
	}
	slices.SortFunc(edits, func(a, b edit) int {
		if a.line != b.line {
			return b.line - a.line
		}
		return b.from - a.from
	})
	edits = slices.Compact(edits)
	for _, e := range edits {
		l := lines[e.line]
		lines[e.line] = l[:e.from] + e.text + l[e.to:]
	}
	out := strings.Join(lines, "")
	for _, tag := range missing {
		if len(docs) > 1 || strings.Contains(tag, ".") || len(docs) == 1 && !block(docs[0]) {
			return nil, fmt.Errorf("%s isn't in the file", tag)
		}
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += tag + ": " + quoted + "\n"
	}
	// The file is read again: it must still be right, and say what was asked.
	if docs, err = parse([]byte(out)); err != nil {
		return nil, err
	}
	for _, tag := range tags {
		found := lookup(docs, tag)
		if len(found) == 0 || slices.ContainsFunc(found, func(x pair) bool { return x.value.Value != value }) {
			return nil, fmt.Errorf("the value of %s can't be changed", tag)
		}
	}
	return []byte(out), nil
}

// Values are the ones which these keys have now. The missing ones are left out.
func Values(data []byte, tags []string) ([]string, error) {
	docs, err := parse(data)
	if err != nil {
		return nil, err
	}
	values := []string{}
	for _, tag := range tags {
		for _, x := range lookup(docs, tag) {
			if x.value.Kind == yaml.ScalarNode {
				values = append(values, x.value.Value)
			}
		}
	}
	return values, nil
}

func parse(data []byte) ([]*yaml.Node, error) {
	var docs []*yaml.Node
	for d := yaml.NewDecoder(bytes.NewReader(data)); ; {
		var n yaml.Node
		if err := d.Decode(&n); errors.Is(err, io.EOF) {
			return docs, nil
		} else if err != nil {
			return nil, err
		}
		if len(n.Content) > 0 && n.Content[0].Tag != "!!null" {
			docs = append(docs, n.Content[0])
		}
	}
}

// block reports keys which begin their lines: another one may be added at the end.
func block(n *yaml.Node) bool {
	return n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle == 0 && n.Column == 1
}

type pair struct{ key, value *yaml.Node }

// lookup finds a key in all the documents of a file.
func lookup(docs []*yaml.Node, path string) (found []pair) {
	for _, d := range docs {
		if x, ok := get(d, strings.Split(path, ".")); ok {
			found = append(found, x)
		}
	}
	return found
}

// get follows a path. The names may have dots too: the longest one is tried first.
func get(n *yaml.Node, path []string) (pair, bool) {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind != yaml.MappingNode {
		return pair{}, false
	}
	for i := len(path); i > 0; i-- {
		name := strings.Join(path[:i], ".")
		for k := 0; k+1 < len(n.Content); k += 2 {
			if n.Content[k].Value != name {
				continue
			}
			x := pair{n.Content[k], n.Content[k+1]}
			if i == len(path) {
				return x, true
			}
			if x, ok := get(x.value, path[i:]); ok {
				return x, true
			}
		}
	}
	return pair{}, false
}

// span is the place of a value in its line, with its quotes.
func span(line string, n *yaml.Node) (from, to int, ok bool) {
	col := 0
	for from = range line { // the columns count characters
		if col++; col == n.Column {
			break
		}
	}
	if col != n.Column {
		return 0, 0, false
	}
	rest := line[from:]
	switch rest[0] {
	case '"':
		for i := 1; i < len(rest); i++ {
			switch rest[i] {
			case '\\':
				i++
			case '"':
				return from, from + i + 1, true
			}
		}
		return 0, 0, false
	case '\'':
		for i := 1; i < len(rest); i++ {
			if rest[i] != '\'' {
				continue
			}
			if i+1 < len(rest) && rest[i+1] == '\'' {
				i++
				continue
			}
			return from, from + i + 1, true
		}
		return 0, 0, false
	}
	if n.Value == "" || !strings.HasPrefix(rest, n.Value) {
		return 0, 0, false
	}
	return from, from + len(n.Value), true
}
