package skills

import (
	"bytes"
	"path/filepath"
	"strings"
)

// The skills are written once. Each agent looks for them in its own place: it finds a link there.

const (
	linkMark   = "<!-- gitness: link to a skill, made automatically -->"
	blockStart = "<!-- gitness:skills, made automatically: write outside of these two lines -->"
	blockEnd   = "<!-- /gitness:skills -->"
	title      = "# Instructions for the AI agents"
)

func isLink(main []byte) bool { return bytes.Contains(main, []byte(linkMark)) }

// relative is the link from a file to another one.
func relative(from, to string) string {
	r, err := filepath.Rel(filepath.Dir(from), to)
	if err != nil {
		return to // both are relative paths: can't happen
	}
	return filepath.ToSlash(r)
}

// link is the SKILL.md of the directory of another agent.
func link(at string, k Local) []byte {
	to := relative(at, k.Path+"/"+Main)
	return Render(k.Name, k.Description, linkMark+"\n\nRead [the skill]("+to+") and follow it. The paths which it gives start from its own directory.", "")
}

// listed is what the first file of instructions tells about the skills.
func listed(at string, list []Local) string {
	var b strings.Builder
	b.WriteString("## Skills\n\nBefore a task which one of them describes, read its file and follow it.\n\n")
	for _, k := range list {
		b.WriteString("- [" + k.Name + "](" + relative(at, k.Path+"/"+Main) + "): " + strings.Join(strings.Fields(k.Description), " ") + "\n")
	}
	return b.String()
}

// pointer sends the readers of a file to the first one. Claude Code and Gemini include what
// follows an @, the others follow the link.
func pointer(at, first string) string {
	to := relative(at, first)
	text := "The instructions and the skills of this repository are in [" + first + "](" + to + "): read it first.\n"
	switch at {
	case "CLAUDE.md":
		text += "\n@" + to + "\n"
	case "GEMINI.md":
		text += "\n@./" + to + "\n"
	}
	return text
}

// withBlock puts a text in the part of a file which belongs to gitness, and leaves the rest as
// it is. Without any text, the part is taken out; an empty result means that nothing else was there.
func withBlock(file, text string) string {
	before, rest, found := strings.Cut(file, blockStart)
	after := ""
	if found {
		if _, after, found = strings.Cut(rest, blockEnd); !found {
			after = "" // the end was deleted: so was what followed, or it's the old list
		}
	}
	before, after = strings.TrimSpace(before), strings.TrimSpace(after)
	if text != "" {
		if before == "" && after == "" {
			before = title
		}
		text = blockStart + "\n" + strings.TrimSpace(text) + "\n" + blockEnd
	} else if before == title && after == "" {
		return ""
	}
	var parts []string
	for _, p := range []string{before, text, after} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n"
}
