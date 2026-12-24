package workcopy

import (
	"regexp"
	"strings"
)

// rule is a line of a .gitignore.
type rule struct {
	match     *regexp.Regexp
	keep, dir bool
}

// ignore reads a .gitignore. dir is its directory, "" for the first one.
func ignore(dir, text string) (out []rule) {
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = line[:len(line)-1]
		}
		if line == "" || line[0] == '#' {
			continue
		}
		var r rule
		if line[0] == '!' {
			r.keep, line = true, line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dir, line = true, strings.TrimRight(line, "/")
		}
		prefix := "^"
		if dir != "" {
			prefix += regexp.QuoteMeta(dir + "/")
		}
		if !strings.Contains(line, "/") {
			prefix += "(?:.*/)?"
		}
		re, err := regexp.Compile(prefix + glob(strings.TrimPrefix(line, "/")) + "$")
		if err != nil || line == "" {
			continue
		}
		r.match = re
		out = append(out, r)
	}
	return out
}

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

// ignored applies the rules: the last one which matches decides.
func ignored(rules []rule, path string, dir bool) bool {
	for i := len(rules) - 1; i >= 0; i-- {
		if r := rules[i]; (dir || !r.dir) && r.match.MatchString(path) {
			return !r.keep
		}
	}
	return false
}
