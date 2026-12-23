// Package glob matches the paths of the artifacts and of the caches: *, ?, [a-z], {a,b} and ** (any directories).
package glob

import (
	"path"
	"strings"
)

// Match tells if name (separated by slashes) matches the pattern.
func Match(pattern, name string) bool {
	for _, p := range braces(pattern) {
		if match(strings.Split(p, "/"), strings.Split(name, "/")) {
			return true
		}
	}
	return false
}

func match(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if match(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(pattern[0], name[0]); !ok || err != nil {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

// braces expands the {a,b} alternatives, nested ones too.
func braces(p string) []string {
	start := strings.IndexByte(p, '{')
	if start < 0 {
		return []string{p}
	}
	depth, from, parts := 0, start+1, []string{}
	for i := start; i < len(p); i++ {
		switch {
		case p[i] == '{':
			depth++
		case p[i] == ',' && depth == 1:
			parts, from = append(parts, p[from:i]), i+1
		case p[i] == '}':
			if depth--; depth == 0 {
				var out []string
				for _, part := range append(parts, p[from:i]) {
					out = append(out, braces(p[:start]+part+p[i+1:])...)
				}
				return out
			}
		}
	}
	return []string{p}
}

// Base is the directory without any special character a pattern starts with, where a search can begin.
func Base(pattern string) string {
	var base []string
	for part := range strings.SplitSeq(pattern, "/") {
		if strings.ContainsAny(part, `*?[{\`) {
			break
		}
		base = append(base, part)
	}
	if len(base) == 0 {
		return "."
	}
	return path.Clean(strings.Join(base, "/"))
}
