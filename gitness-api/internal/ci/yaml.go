// Package ci reads the .gitlab-ci.yml files like GitLab: YAML, inputs, includes, extends,
// references, rules, variables and expressions. It knows nothing of the database.
package ci

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Map is a hash which keeps the order of its keys, like Ruby's: the order of the jobs and
// of a matrix matters.
type Map struct {
	Keys []string
	m    map[string]any
}

// NewMap makes a map from keys and values.
func NewMap(kv ...any) *Map {
	m := &Map{m: map[string]any{}}
	for i := 0; i < len(kv); i += 2 {
		m.Set(kv[i].(string), kv[i+1]) // #nosec G602 -- called with pairs
	}
	return m
}

// Get is a value, nil when it's missing.
func (m *Map) Get(k string) any {
	if m == nil {
		return nil
	}
	return m.m[k]
}

// Has tells a null value from a missing one.
func (m *Map) Has(k string) bool {
	if m == nil {
		return false
	}
	_, ok := m.m[k]
	return ok
}

// Set adds or replaces a value.
func (m *Map) Set(k string, v any) {
	if _, ok := m.m[k]; !ok {
		m.Keys = append(m.Keys, k)
	}
	m.m[k] = v
}

// Delete removes a key.
func (m *Map) Delete(k string) {
	if _, ok := m.m[k]; !ok {
		return
	}
	delete(m.m, k)
	for i, x := range m.Keys {
		if x == k {
			m.Keys = append(m.Keys[:i:i], m.Keys[i+1:]...)
			return
		}
	}
}

// Len is the number of keys.
func (m *Map) Len() int {
	if m == nil {
		return 0
	}
	return len(m.Keys)
}

// Clone copies the first level.
func (m *Map) Clone() *Map {
	out := &Map{Keys: append([]string(nil), m.Keys...), m: make(map[string]any, len(m.m))}
	for k, v := range m.m {
		out.m[k] = v
	}
	return out
}

// MarshalJSON keeps the order.
func (m *Map) MarshalJSON() ([]byte, error) {
	if m == nil {
		return []byte("null"), nil
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range m.Keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		v, err := json.Marshal(m.m[k])
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// reference is !reference [job, key].
type reference []string

const (
	maxNodes   = 200_000
	maxNesting = 100
)

// parseDocs reads one or two documents: the second one is there when the first one is a
// header (spec:).
func parseDocs(text string) ([]any, error) {
	dec := yaml.NewDecoder(strings.NewReader(text))
	var out []any
	for len(out) < 2 {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("Invalid configuration format: %s", strings.TrimPrefix(err.Error(), "yaml: ")) //nolint:staticcheck // GitLab's text
		}
		r := reader{}
		v, err := r.value(&n, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

type reader struct{ nodes int }

func (r *reader) value(n *yaml.Node, depth int) (any, error) {
	if r.nodes++; r.nodes > maxNodes || depth > maxNesting {
		return nil, errors.New("The parsed YAML is too big") //nolint:staticcheck // GitLab's text
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return r.value(n.Content[0], depth)
	case yaml.AliasNode:
		return r.value(n.Alias, depth+1)
	case yaml.SequenceNode:
		if n.Tag == "!reference" {
			var ref reference
			for _, c := range n.Content {
				ref = append(ref, c.Value)
			}
			return ref, nil
		}
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := r.value(c, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		m := NewMap()
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, c := n.Content[i], n.Content[i+1]
			v, err := r.value(c, depth+1)
			if err != nil {
				return nil, err
			}
			if k.Tag == "!!merge" || k.Value == "<<" && k.Style == 0 {
				list, ok := v.([]any)
				if !ok {
					list = []any{v}
				}
				// Like Psych: a merge replaces the keys which came before it.
				for j := len(list) - 1; j >= 0; j-- {
					x, ok := list[j].(*Map)
					if !ok {
						continue
					}
					for _, key := range x.Keys {
						m.Set(key, x.m[key])
					}
				}
				continue
			}
			key, err := r.value(k, depth+1)
			if err != nil {
				return nil, err
			}
			m.Set(text(key), v)
		}
		return m, nil
	}
	return scalar(n), nil
}

var (
	intRe   = regexp.MustCompile(`^[-+]?(0|[1-9][0-9_,]*)$`)
	octalRe = regexp.MustCompile(`^[-+]?0[0-7_,]+$`)
	hexRe   = regexp.MustCompile(`^[-+]?0x[0-9a-fA-F_]+$`)
	floatRe = regexp.MustCompile(`^[-+]?([0-9][0-9_,]*)?\.[0-9]*([eE][-+][0-9]+)?$`)
)

// scalar follows YAML 1.1, like Ruby.
func scalar(n *yaml.Node) any {
	s := n.Value
	if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 || n.Tag == "!!str" && n.Style&yaml.TaggedStyle != 0 {
		return s
	}
	switch strings.ToLower(s) {
	case "", "~", "null":
		return nil
	case "true", "yes", "on":
		return true
	case "false", "no", "off":
		return false
	case ".inf", "+.inf":
		return math.Inf(1)
	case "-.inf":
		return math.Inf(-1)
	}
	clean := strings.NewReplacer("_", "", ",", "").Replace(s)
	switch {
	case intRe.MatchString(s):
		if v, err := strconv.ParseInt(clean, 10, 64); err == nil {
			return v
		}
	case octalRe.MatchString(s):
		if v, err := strconv.ParseInt(clean, 8, 64); err == nil {
			return v
		}
	case hexRe.MatchString(s):
		if v, err := strconv.ParseInt(clean, 0, 64); err == nil {
			return v
		}
	case s != "." && floatRe.MatchString(s):
		if v, err := strconv.ParseFloat(clean, 64); err == nil {
			return v
		}
	}
	return s
}

// text is Ruby's to_s.
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e16 {
			return strconv.FormatFloat(x, 'f', 1, 64)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func isScalar(v any) bool {
	switch v.(type) {
	case string, bool, int64, float64:
		return true
	}
	return false
}

// deepMerge is Rails' deep_merge: the hashes are merged, everything else is replaced.
func deepMerge(a, b *Map) *Map {
	if a == nil {
		return b
	}
	out := a.Clone()
	for _, k := range b.Keys {
		v := b.m[k]
		if x, ok := out.m[k].(*Map); ok && x != nil {
			if y, ok := v.(*Map); ok && y != nil {
				v = deepMerge(x, y)
			}
		}
		out.Set(k, v)
	}
	return out
}

// ToYAML writes the merged configuration.
func ToYAML(v any) string {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(node(v))
	return "---\n" + b.String()
}

func node(v any) *yaml.Node {
	switch x := v.(type) {
	case *Map:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if x == nil || len(x.Keys) == 0 {
			n.Style = yaml.FlowStyle
			return n
		}
		for _, k := range x.Keys {
			kn := &yaml.Node{}
			_ = kn.Encode(k)
			n.Content = append(n.Content, kn, node(x.m[k]))
		}
		return n
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if len(x) == 0 {
			n.Style = yaml.FlowStyle
		}
		for _, c := range x {
			n.Content = append(n.Content, node(c))
		}
		return n
	}
	n := &yaml.Node{}
	_ = n.Encode(v)
	return n
}
