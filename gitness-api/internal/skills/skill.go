// Package skills reads the skills of the AI agents (https://agentskills.io) where they are: in a
// git repository or behind a well-known address. It also reads the configuration which names them.
package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	// Main is the file which makes a directory a skill.
	Main = "SKILL.md"

	maxName        = 64
	maxDescription = 1024
	maxMain        = 1 << 20
	maxSkillSize   = 10 << 20
	maxSkillFiles  = 200
	maxSkills      = 100
)

// Error is a refusal whose message is for the user.
type Error string

func (e Error) Error() string { return string(e) }

func refuse(format string, args ...any) error { return Error(fmt.Sprintf(format, args...)) }

// File is a file of a skill, its path is relative to the skill.
type File struct {
	Path       string
	Content    []byte
	Executable bool
}

// Skill is a directory with a SKILL.md.
type Skill struct {
	Name, Description string
	Files             []File
}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckName refuses what the agents wouldn't accept as a name.
func CheckName(name string) error {
	if len(name) > maxName || !nameRe.MatchString(name) {
		return refuse("%q can't be the name of a skill: lowercase letters, digits and single hyphens, %d characters at most", name, maxName)
	}
	return nil
}

// CheckDescription refuses an empty or a too long description.
func CheckDescription(text string) error {
	if strings.TrimSpace(text) == "" {
		return refuse("a skill needs a description: the agents choose it from there")
	}
	if utf8.RuneCountInString(text) > maxDescription {
		return refuse("the description of a skill has %d characters at most", maxDescription)
	}
	return nil
}

// hidden are the characters which change what a reader sees: an instruction could hide behind
// them. The joiner and the variation selectors stay, the emojis need them.
func hidden(r rune) bool {
	return r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 || r == 0x200B || r == 0x2060 || r >= 0xE0000 && r <= 0xE007F
}

// CheckText refuses the hidden characters.
func CheckText(text string) error {
	if i := strings.IndexFunc(text, hidden); i >= 0 {
		return refuse("there is an invisible character on line %d: it could hide an instruction", 1+strings.Count(text[:i], "\n"))
	}
	return nil
}

// Meta is what the head of a SKILL.md tells.
type Meta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// Split reads the head of a SKILL.md, and gives its text apart. ok is false without a head.
func Split(text string) (m Meta, body string, ok bool, err error) {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	rest, found := strings.CutPrefix(text, "---\n")
	if !found {
		return m, text, false, nil
	}
	head, body, found := strings.Cut("\n"+rest, "\n---")
	if !found || body != "" && body[0] != '\n' {
		return m, text, false, nil
	}
	if err := yaml.Unmarshal([]byte(head), &m); err != nil {
		return m, text, true, refuse("the head of %s isn't valid YAML", Main)
	}
	return m, strings.TrimLeft(body, "\n"), true, nil
}

// Render writes a SKILL.md. The other fields of the head of old, its last version, are kept.
func Render(name, description, body, old string) []byte {
	var head yaml.Node
	rest, _ := strings.CutPrefix(strings.ReplaceAll(old, "\r\n", "\n"), "---\n")
	rest, _, _ = strings.Cut("\n"+rest, "\n---")
	if _, _, ok, err := Split(old); !ok || err != nil || yaml.Unmarshal([]byte(rest), &head) != nil || len(head.Content) != 1 || head.Content[0].Kind != yaml.MappingNode {
		head = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	fields := head.Content[0]
	for _, kv := range [][2]string{{"name", name}, {"description", description}} {
		var value yaml.Node
		value.SetString(kv[1])
		i := 0
		for i < len(fields.Content) && fields.Content[i].Value != kv[0] {
			i += 2
		}
		if i < len(fields.Content) {
			fields.Content[i+1] = &value
		} else {
			fields.Content = append(fields.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: kv[0]}, &value)
		}
	}
	text, _ := yaml.Marshal(&head) // it was read, or made here
	return []byte("---\n" + string(text) + "---\n\n" + strings.TrimSpace(body) + "\n")
}

// New checks the files of a skill.
func New(files []File) (Skill, error) {
	var s Skill
	i := slices.IndexFunc(files, func(f File) bool { return f.Path == Main })
	if i < 0 {
		return s, refuse("there is no %s", Main)
	}
	main := files[i].Content
	if len(main) > maxMain || !utf8.Valid(main) {
		return s, refuse("%s isn't a text of %d KiB at most", Main, maxMain>>10)
	}
	m, _, ok, err := Split(string(main))
	if err != nil {
		return s, err
	}
	if !ok {
		return s, refuse("%s has no head with a name and a description", Main)
	}
	if err := CheckName(m.Name); err != nil {
		return s, err
	}
	if err := CheckDescription(m.Description); err != nil {
		return s, err
	}
	if len(files) > maxSkillFiles {
		return s, refuse("%s has more than %d files", m.Name, maxSkillFiles)
	}
	size := 0
	for _, f := range files {
		if !safePath(f.Path) {
			return s, refuse("%s has a file with an invalid path: %q", m.Name, f.Path)
		}
		if size += len(f.Content); size > maxSkillSize {
			return s, refuse("%s is larger than %d MiB", m.Name, maxSkillSize>>20)
		}
		if strings.EqualFold(path.Ext(f.Path), ".md") {
			if err := CheckText(string(f.Content)); err != nil {
				return s, refuse("%s, %s: %v", m.Name, f.Path, err)
			}
		}
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return Skill{m.Name, strings.TrimSpace(m.Description), files}, nil
}

// safePath reports a relative path which stays where it is, and out of git's own directory.
func safePath(p string) bool {
	if p == "" || p != path.Clean(p) || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\n\r\t\\") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." || strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
			return false
		}
	}
	return true
}

// Digest identifies the content of a skill, whatever the source.
func (s Skill) Digest() string {
	var b bytes.Buffer
	for _, f := range s.Files {
		sum := sha256.Sum256(f.Content)
		fmt.Fprintf(&b, "%x %t %s\n", sum, f.Executable, f.Path)
	}
	sum := sha256.Sum256(b.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:])
}
