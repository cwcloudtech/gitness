package gitn

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
)

// glob makes a regular expression from a pattern of git.
func glob(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case strings.HasPrefix(s[i:], "**/") && (i == 0 || s[i-1] == '/'):
			b.WriteString("(?:.*/)?")
			i += 2
		case s[i:] == "**" && (i == 0 || s[i-1] == '/'):
			b.WriteString(".+")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			end := strings.IndexByte(s[min(i+2, len(s)):], ']')
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			set := s[i+1 : i+2+end]
			if set[0] == '!' || set[0] == '^' {
				b.WriteString("[^/" + strings.ReplaceAll(set[1:], "[", `\[`) + "]")
			} else {
				b.WriteString("[" + strings.ReplaceAll(set, "[", `\[`) + "]")
			}
			i += 2 + end
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		default:
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		}
	}
	return b.String()
}

type attribute struct{ name, value string }

type attributeRule struct {
	match *regexp.Regexp
	set   []attribute
}

func attributeRules(dir, text string, macros map[string][]attribute) (out []attributeRule) {
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		pattern, rest := line, ""
		if line[0] == '"' {
			if end := strings.IndexByte(line[1:], '"'); end >= 0 {
				pattern, rest = line[1:end+1], line[end+2:]
			}
		} else if i := strings.IndexAny(line, " \t"); i >= 0 {
			pattern, rest = line[:i], line[i:]
		}
		var set []attribute
		for _, f := range strings.Fields(rest) {
			a := attribute{f, "set"}
			if name, value, ok := strings.Cut(f, "="); ok {
				a = attribute{name, value}
			} else if strings.HasPrefix(f, "-") {
				a = attribute{f[1:], "unset"}
			} else if strings.HasPrefix(f, "!") {
				a = attribute{f[1:], "unspecified"}
			}
			set = append(set, a)
			if a.value == "set" {
				set = append(set, macros[a.name]...)
			}
		}
		if name, ok := strings.CutPrefix(pattern, "[attr]"); ok {
			if dir == "" {
				macros[name] = set
			}
			continue
		}
		if strings.HasPrefix(pattern, "!") || strings.HasSuffix(pattern, "/") { // git takes none of them
			continue
		}
		prefix := "^"
		if dir != "" {
			prefix += regexp.QuoteMeta(dir + "/")
		}
		if !strings.Contains(pattern, "/") {
			prefix += "(?:.*/)?"
		}
		if re, err := regexp.Compile(prefix + glob(strings.TrimPrefix(pattern, "/")) + "$"); err == nil {
			out = append(out, attributeRule{re, set})
		}
	}
	return out
}

// Attributes reads the .gitattributes of a directory: path → name → value, without what isn't specified.
func (r Repo) Attributes(ctx context.Context, root string, paths []string, names ...string) (map[string]map[string]string, error) {
	dirs := map[string]bool{"": true}
	for _, p := range paths {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	all, err := r.Walk(ctx, root, "", false)
	if err != nil {
		return nil, err
	}
	where, ask := map[string]string{}, []string{}
	for _, i := range all {
		if i.Name == ".gitattributes" && i.Mode != Symlink {
			if d := strings.TrimPrefix(path.Dir(i.Path), "."); dirs[d] {
				where[d] = i.SHA
				ask = append(ask, i.SHA)
			}
		}
	}
	out := map[string]map[string]string{}
	if len(ask) == 0 {
		return out, nil
	}
	texts, err := r.blobs(ctx, ask, 100<<20)
	if err != nil {
		return nil, err
	}
	macros := map[string][]attribute{"binary": {{"diff", "unset"}, {"merge", "unset"}, {"text", "unset"}}}
	rules := map[string][]attributeRule{}
	order := make([]string, 0, len(where))
	for d := range where {
		order = append(order, d)
	}
	slices.Sort(order)
	for _, d := range order {
		rules[d] = attributeRules(d, string(texts[where[d]]), macros)
	}
	for _, p := range paths {
		chain := []string{}
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			chain = append(chain, d)
		}
		chain = append(chain, "")
		slices.Reverse(chain)
		got := map[string]string{}
		for _, d := range chain {
			for _, x := range rules[d] {
				if x.match.MatchString(p) {
					for _, a := range x.set {
						got[a.name] = a.value
					}
				}
			}
		}
		for _, n := range names {
			if v := got[n]; v != "" && v != "unspecified" {
				if out[p] == nil {
					out[p] = map[string]string{}
				}
				out[p][n] = v
			}
		}
	}
	return out, nil
}

// Mailmap gives the proper name and address of the people.
type Mailmap map[string][2]string

// ReadMailmap reads the .mailmap of a directory.
func (r Repo) ReadMailmap(ctx context.Context, root string) (Mailmap, error) {
	out := Mailmap{}
	l, err := r.At(ctx, []string{root}, ".mailmap")
	if err != nil || kindOf(l[0].Mode) != File {
		return out, err
	}
	o, err := r.One(ctx, Blob, l[0].SHA)
	if err != nil {
		return out, err
	}
	for line := range strings.Lines(string(o.Data)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		name, rest, ok := strings.Cut(line, "<")
		email, rest, ok2 := strings.Cut(rest, ">")
		if !ok || !ok2 {
			continue
		}
		name, email = strings.TrimSpace(name), strings.TrimSpace(email)
		oldName, more, ok := strings.Cut(rest, "<")
		oldEmail, _, ok2 := strings.Cut(more, ">")
		if !ok || !ok2 {
			out[strings.ToLower(email)+"\x00"] = [2]string{name, ""}
			continue
		}
		out[strings.ToLower(strings.TrimSpace(oldEmail))+"\x00"+strings.ToLower(strings.TrimSpace(oldName))] = [2]string{name, email}
	}
	return out, nil
}

// Of is the proper identity of a person.
func (m Mailmap) Of(p Person) (name, email string) {
	key := strings.ToLower(p.Email) + "\x00"
	x, ok := m[key+strings.ToLower(p.Name)]
	if !ok {
		x = m[key]
	}
	name, email = p.Name, p.Email
	if x[0] != "" {
		name = x[0]
	}
	if x[1] != "" {
		email = x[1]
	}
	return name, email
}
