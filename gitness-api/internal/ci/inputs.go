package ci

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The inputs of a file: spec:inputs in its header, and $[[ inputs.x | function ]] in it.

var (
	blockRe    = regexp.MustCompile(`\$\[\[(.*?)\]\]`)
	functionRe = regexp.MustCompile(`^(\w+)(?:\((.*)\))?$`)
	arrayRe    = regexp.MustCompile(`^inputs\.([\w-]+)((?:\[\d+\]|\.\w[\w-]*)*)$`)
	stepRe     = regexp.MustCompile(`\[(\d+)\]|\.([\w-]+)`)
)

const (
	maxFunctions = 3
	maxInputText = 1 << 20
)

// inputValues checks the values given to a file.
func inputValues(spec *Map, given *Map) (*Map, []string) {
	out, errs := NewMap(), []string{}
	defs, _ := spec.Get("inputs").(*Map)
	fail := func(name, format string, args ...any) {
		errs = append(errs, fmt.Sprintf("`%s` input: %s", name, fmt.Sprintf(format, args...)))
	}
	if given != nil {
		var unknown []string
		for _, k := range given.Keys {
			if !defs.Has(k) {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			errs = append(errs, "unknown input arguments: "+strings.Join(unknown, ", "))
		}
	}
	if defs == nil {
		return out, errs
	}
	for _, name := range defs.Keys {
		def, _ := defs.Get(name).(*Map)
		v := given.Get(name)
		if !given.Has(name) {
			if def, v = inputRules(def, out); !def.Has("default") && v == nil {
				fail(name, "required value has not been provided")
				continue
			}
		}
		typ := text(def.Get("type"))
		ok := true
		switch typ {
		case "", "string":
			typ = "string"
			if s, scalar := v.(string); scalar {
				v = s
			} else if v == nil && given.Has(name) || !given.Has(name) && v == nil {
				v = nil
			} else {
				ok = false
			}
		case "number":
			switch x := v.(type) {
			case int64, float64:
			case string:
				if n, err := strconv.ParseInt(x, 10, 64); err == nil {
					v = n
				} else if f, err := strconv.ParseFloat(x, 64); err == nil {
					v = f
				} else {
					ok = false
				}
			default:
				ok = false
			}
		case "boolean":
			switch v {
			case true, "true":
				v = true
			case false, "false":
				v = false
			default:
				ok = false
			}
		case "array":
			if s, str := v.(string); str {
				if docs, err := parseDocs(s); err == nil && len(docs) == 1 {
					v = docs[0]
				}
			}
			_, ok = v.([]any)
		default:
			fail(name, "unknown input type: %s", typ)
			continue
		}
		if !ok {
			fail(name, "provided value is not %s %s", map[bool]string{true: "an", false: "a"}[typ == "array"], typ)
			continue
		}
		if list, has := def.Get("options").([]any); has && v != nil {
			found := false
			var names []string
			for _, o := range list {
				found = found || text(o) == text(v)
				names = append(names, text(o))
			}
			if !found {
				fail(name, "`%s` cannot be used because it is not in the list of allowed options", text(v))
				continue
			}
		}
		if p := text(def.Get("regex")); p != "" && v != nil {
			re, err := regexp.Compile(p)
			if full, ferr := rubyRegexp(p); ferr == nil {
				re, err = full, nil
			}
			if err != nil || !re.MatchString(text(v)) {
				fail(name, "provided value does not match required RegEx pattern")
				continue
			}
		}
		out.Set(name, v)
	}
	return out, errs
}

// inputRules takes the options and the default of the first rule which applies.
func inputRules(def, known *Map) (*Map, any) {
	rules, _ := def.Get("rules").([]any)
	for _, r := range rules {
		rule, _ := r.(*Map)
		if cond := text(rule.Get("if")); cond != "" {
			vars := map[string]string{}
			cond = blockRe.ReplaceAllStringFunc(cond, func(b string) string {
				name := strings.TrimPrefix(strings.TrimSpace(b[3:len(b)-2]), "inputs.")
				id := "input_" + strings.ReplaceAll(name, "-", "_")
				if known.Has(name) {
					vars[id] = text(known.Get(name))
				}
				return "$" + id
			})
			if !Truthful(cond, vars) {
				continue
			}
		}
		out := def.Clone()
		for _, k := range rule.Keys {
			if k != "if" {
				out.Set(k, rule.Get(k))
			}
		}
		return out, out.Get("default")
	}
	return def, def.Get("default")
}

// interpolator replaces the blocks of a file.
type interpolator struct {
	inputs    *Map
	component *Map
	vars      map[string]string
	errs      []string
}

func (p *interpolator) walk(v any) any {
	switch x := v.(type) {
	case string:
		return p.text(x)
	case reference:
		out := make(reference, len(x))
		for i, s := range x {
			out[i] = text(p.text(s))
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, c := range x {
			n := p.walk(c)
			// An array put in an array adds its elements.
			if s, ok := c.(string); ok && alone(s) {
				if list, ok := n.([]any); ok {
					out = append(out, list...)
					continue
				}
			}
			out = append(out, n)
		}
		return out
	case *Map:
		out := NewMap()
		for _, k := range x.Keys {
			out.Set(text(p.text(k)), p.walk(x.m[k]))
		}
		return out
	}
	return v
}

func alone(s string) bool {
	loc := blockRe.FindStringIndex(strings.TrimSpace(s))
	return loc != nil && loc[0] == 0 && loc[1] == len(strings.TrimSpace(s))
}

func (p *interpolator) text(s string) any {
	if !strings.Contains(s, "$[[") {
		return s
	}
	if len(s) > maxInputText {
		p.errs = append(p.errs, "maximum interpolation block size exceeded")
		return s
	}
	if alone(s) {
		s = strings.TrimSpace(s)
		return p.block(s[3:len(s)-2], s)
	}
	return blockRe.ReplaceAllStringFunc(s, func(b string) string { return text(p.block(b[3:len(b)-2], b)) })
}

func (p *interpolator) block(content, whole string) any {
	parts := splitPipes(content)
	access := strings.TrimSpace(parts[0])
	if strings.HasPrefix(access, "matrix.") || strings.HasPrefix(access, "job.") {
		return whole
	}
	var v any
	if m := arrayRe.FindStringSubmatch(access); m != nil {
		if !p.inputs.Has(m[1]) {
			p.errs = append(p.errs, fmt.Sprintf("unknown interpolation key: `%s`", m[1]))
			return whole
		}
		v = p.inputs.Get(m[1])
		for _, st := range stepRe.FindAllStringSubmatch(m[2], -1) {
			switch x := v.(type) {
			case []any:
				n, err := strconv.Atoi(st[1])
				if err != nil || n >= len(x) {
					p.errs = append(p.errs, fmt.Sprintf("array index `%s` is out of range", access))
					return whole
				}
				v = x[n]
			case *Map:
				v = x.Get(st[2])
			default:
				v = nil
			}
		}
	} else if name, ok := strings.CutPrefix(access, "component."); ok && p.component.Has(name) {
		v = p.component.Get(name)
	} else {
		p.errs = append(p.errs, fmt.Sprintf("unknown interpolation key: `%s`", strings.TrimPrefix(access, "inputs.")))
		return whole
	}
	if len(parts)-1 > maxFunctions {
		p.errs = append(p.errs, "too many functions in interpolation block")
		return whole
	}
	for i, f := range parts[1:] {
		var err string
		if v, err = p.apply(strings.TrimSpace(f), v, i == len(parts)-2); err != "" {
			p.errs = append(p.errs, err)
			return whole
		}
	}
	return v
}

// splitPipes splits on | outside of the quotes.
func splitPipes(s string) []string {
	var out []string
	quote, start := byte(0), 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '|':
			out, start = append(out, s[start:i]), i+1
		}
	}
	return append(out, s[start:])
}

var slugOut = regexp.MustCompile(`[^a-z0-9]`)

func (p *interpolator) apply(f string, v any, last bool) (any, string) {
	m := functionRe.FindStringSubmatch(f)
	if m == nil {
		return nil, fmt.Sprintf("no function matching `%s`: check that the function name, arguments, and types are correct", f)
	}
	arg := strings.TrimSpace(m[2])
	if m[1] == "default" {
		if v != nil && v != "" {
			return v, ""
		}
		if name, ok := strings.CutPrefix(arg, "inputs."); ok {
			return p.inputs.Get(name), ""
		}
		return strings.Trim(arg, `'"`), ""
	}
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Sprintf("invalid input type: %s can only be used with string inputs", m[1])
	}
	switch m[1] {
	case "expand_vars":
		return Expand(s, p.vars, false), ""
	case "truncate":
		a := strings.Split(arg, ",")
		if len(a) == 2 {
			from, e1 := strconv.Atoi(strings.TrimSpace(a[0]))
			n, e2 := strconv.Atoi(strings.TrimSpace(a[1]))
			if r := []rune(s); e1 == nil && e2 == nil {
				from = min(from, len(r))
				return string(r[from:min(from+n, len(r))]), ""
			}
		}
	case "posix_escape":
		return ShellQuote(s), ""
	case "slugify":
		return Slug(s), ""
	case "split":
		if !last {
			return nil, "split must be the last function"
		}
		var out []any
		for _, x := range strings.Split(s, strings.Trim(arg, `'"`)) {
			out = append(out, x)
		}
		return out, ""
	}
	return nil, fmt.Sprintf("no function matching `%s`: check that the function name, arguments, and types are correct", f)
}

// Slug is Gitlab::Utils.slugify.
func Slug(s string) string {
	s = strings.ToLower(s)
	if len(s) > 63 {
		s = s[:63]
	}
	return strings.Trim(slugOut.ReplaceAllString(s, "-"), "-")
}

var unsafeShell = regexp.MustCompile(`[^A-Za-z0-9_\-.,:+/@\n]`)

// ShellQuote is Ruby's Shellwords.escape.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return strings.ReplaceAll(unsafeShell.ReplaceAllStringFunc(s, func(c string) string { return `\` + c }), "\n", "'\n'")
}

var expandRe = regexp.MustCompile(`\$([a-zA-Z_]\w*)|\$\{([a-zA-Z_]\w*)\}|%([a-zA-Z_]\w*)%`)

// Expand replaces $x, ${x} and %x%. keep leaves the unknown ones, else they are removed.
func Expand(s string, vars map[string]string, keep bool) string {
	if !strings.ContainsAny(s, "$%") {
		return s
	}
	return expandRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[strings.Trim(m, "${}%")]; ok {
			return v
		}
		if keep {
			return m
		}
		return ""
	})
}

// ParseValue reads the value of an input given as a text: JSON or YAML for a list, a number
// or a boolean, else the text itself.
func ParseValue(s string) any {
	docs, err := parseDocs(s)
	if err != nil || len(docs) != 1 || docs[0] == nil {
		return s
	}
	if _, ok := docs[0].(*Map); ok {
		return s
	}
	return docs[0]
}

// FromJSON turns what encoding/json reads into the values of a configuration.
func FromJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := NewMap()
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			m.Set(k, FromJSON(x[k]))
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = FromJSON(x[i])
		}
		return out
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	case float64:
		if x == float64(int64(x)) {
			return int64(x)
		}
	}
	return v
}
