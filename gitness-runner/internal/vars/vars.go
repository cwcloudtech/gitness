// Package vars holds the variables of a job, expanded the way gitlab-runner does.
package vars

import (
	"os"
	"path"
	"strings"
)

// Variable is a variable of a job, as the server sends it.
type Variable struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Public bool   `json:"public"`
	Masked bool   `json:"masked"`
	File   bool   `json:"file"`
	Raw    bool   `json:"raw"`
}

// Set is the variables of a job. The value of a file variable is its content, and it's seen as a path in TmpDir.
type Set struct {
	List   []Variable
	TmpDir string
}

// Get is the value of a variable, the last one when it's defined several times, or "".
func (s Set) Get(key string) string {
	for i := len(s.List) - 1; i >= 0; i-- {
		if v := s.List[i]; v.Key == key {
			if v.File {
				return path.Join(s.TmpDir, v.Key)
			}
			return v.Value
		}
	}
	return ""
}

// Bool tells if a variable is true or 1.
func (s Set) Bool(key string) bool {
	v := strings.ToLower(s.Get(key))
	return v == "true" || v == "1"
}

// Expand replaces $NAME and ${NAME}. $$ is a dollar and an unknown variable is empty.
func (s Set) Expand(text string) string {
	return os.Expand(text, func(key string) string {
		if key == "$" {
			return "$"
		}
		return s.Get(key)
	})
}

// ExpandAll expands the variables that aren't raw, one level deep as gitlab-runner: the server did the others.
func (s Set) ExpandAll() Set {
	out := Set{TmpDir: s.TmpDir, List: make([]Variable, len(s.List))}
	for i, v := range s.List {
		if !v.Raw {
			v.Value = s.Expand(v.Value)
		}
		out.List[i] = v
	}
	return out
}

// ExpandList expands each text of a list.
func (s Set) ExpandList(list []string) []string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = s.Expand(v)
	}
	return out
}

// Env is the environment of a process, each variable once. It has no name that a process can't have.
func (s Set) Env() []string {
	seen, out := map[string]bool{}, []string{}
	for _, v := range s.List {
		if !seen[v.Key] && v.Key != "" && !strings.ContainsAny(v.Key, "=\x00") {
			seen[v.Key] = true
			out = append(out, v.Key+"="+strings.ReplaceAll(s.Get(v.Key), "\x00", ""))
		}
	}
	return out
}

// Files is the file variables, each one once with its last value.
func (s Set) Files() []Variable {
	last, out := map[string]int{}, []Variable{}
	for i, v := range s.List {
		last[v.Key] = i
	}
	for i, v := range s.List {
		if v.File && last[v.Key] == i {
			out = append(out, v)
		}
	}
	return out
}
