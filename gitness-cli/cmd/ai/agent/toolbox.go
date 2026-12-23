package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gitness-cli/cmd/ai/mcp"
)

const (
	loadTools = "load_tools"
	// A model gets lost, or refuses the request, with more tools than this: it then loads the ones it needs.
	maxTools = 40
)

// toolbox runs the tools that the model calls, and keeps those that wait for the user.
type toolbox struct {
	agent   *LLMAgent
	tools   []mcp.Tool
	groups  []string
	loaded  map[string]bool
	waiting []string
}

func newToolbox(agent *LLMAgent, tools []mcp.Tool) *toolbox {
	b := &toolbox{agent: agent, tools: tools, loaded: map[string]bool{}}
	for _, t := range tools {
		if g := toolGroup(t.Name); !slices.Contains(b.groups, g) {
			b.groups = append(b.groups, g)
			b.loaded[g] = len(tools) <= maxTools
		}
	}
	return b
}

// toolGroup is issue for gitness_issue_create, and admin_user for admin_user_create.
func toolGroup(name string) string {
	if parts := strings.Split(name, "_"); len(parts) > 2 && parts[0] == "admin" {
		return "admin_" + parts[1]
	} else if len(parts) > 1 {
		return parts[1]
	}
	return name
}

func (b *toolbox) instructions() string {
	text := "Call the tools that change something directly, without asking first: the user is asked to confirm each of these calls by the program."
	if b.agent.ReadOnly {
		text = "You can only read: every change is refused here."
	}
	if len(b.tools) > maxTools {
		text += "\nThe tools come in groups: call " + loadTools + " with the groups that you need, then their tools."
	}
	return text
}

// offered is the tools that the model gets.
func (b *toolbox) offered() []mcp.Tool {
	var out []mcp.Tool
	if len(b.tools) > maxTools {
		var help strings.Builder
		help.WriteString("Load the tools of some groups. The groups and their tools:")
		for _, g := range b.groups {
			var names []string
			for _, t := range b.tools {
				if toolGroup(t.Name) == g {
					names = append(names, t.Name)
				}
			}
			help.WriteString("\n" + g + ": " + strings.Join(names, ", "))
		}
		out = append(out, mcp.Tool{Name: loadTools, Description: help.String(), InputSchema: map[string]any{
			"type": "object", "required": []string{"groups"},
			"properties": map[string]any{"groups": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": b.groups}}},
		}})
	}
	for _, t := range b.tools {
		if b.loaded[toolGroup(t.Name)] {
			out = append(out, t)
		}
	}
	return out
}

func (b *toolbox) run(ctx context.Context, c call) string {
	if c.invalid != "" {
		return "Error: the arguments aren't JSON: " + c.invalid
	}
	if c.Name == loadTools {
		groups, _ := c.Args["groups"].([]any)
		for _, g := range groups {
			name, _ := g.(string)
			if !slices.Contains(b.groups, name) {
				return "Error: the groups are " + strings.Join(b.groups, ", ")
			}
			b.loaded[name] = true
		}
		return "Loaded."
	}
	i := slices.IndexFunc(b.tools, func(t mcp.Tool) bool { return t.Name == c.Name })
	if i < 0 {
		return "Error: unknown tool " + c.Name
	}
	if b.tools[i].Writes(c.Args) {
		line := callLine(c)
		switch {
		case b.agent.ReadOnly:
			return "Refused: only reading is allowed here."
		case b.agent.Confirm == nil:
			if !slices.Contains(b.waiting, line) {
				b.waiting = append(b.waiting, line)
			}
			return "NOT DONE yet: the program asks the user to confirm this call at the end of your answer. Say what it will do, not that it's done."
		case !b.agent.Confirm(line):
			return "Refused by the user."
		}
	}
	return b.call(ctx, c)
}

func (b *toolbox) call(ctx context.Context, c call) string {
	text, err := b.agent.Tools.Call(ctx, c.Name, c.Args)
	if err != nil {
		return "Error: " + err.Error()
	}
	return text
}

// callLine shows a call: gitness_issue_create {"title":"Hello"}. A back quote would end its block.
func callLine(c call) string {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(c.Args)
	return c.Name + " " + strings.ReplaceAll(strings.TrimSpace(out.String()), "`", `\u0060`)
}

const confirmTitle = "To run this, answer `yes`:"

// pending is the end of an answer: the calls that wait for the user.
func (b *toolbox) pending() string {
	if len(b.waiting) == 0 {
		return ""
	}
	return "\n\n" + confirmTitle + "\n\n```\n" + strings.Join(b.waiting, "\n") + "\n```"
}

var (
	confirmBlock = regexp.MustCompile("(?s)" + regexp.QuoteMeta(confirmTitle) + "\n\n```\n([^`]+)\n```\\s*$")
	yes          = []string{"yes", "y", "yes please", "ok", "okay", "confirm", "confirmed", "go", "go ahead", "do it", "oui", "o", "vas-y", "sí", "si", "ja"}
)

// confirmed is the calls that the last message of the user accepts: those at the end of the previous answer.
func confirmed(turns []turn) []call {
	n := len(turns)
	if n < 2 || turns[n-2].Role != "assistant" || !slices.Contains(yes, strings.ToLower(strings.Trim(turns[n-1].Text, " \t\r\n.!`\"'"))) {
		return nil
	}
	m := confirmBlock.FindStringSubmatch(turns[n-2].Text)
	if m == nil {
		return nil
	}
	var out []call
	for line := range strings.SplitSeq(m[1], "\n") {
		name, args, _ := strings.Cut(line, " ")
		c := call{Name: name}
		if json.Unmarshal([]byte(args), &c.Args) != nil {
			return nil
		}
		out = append(out, c)
	}
	return out
}

// runConfirmed runs the calls that the user has just confirmed, and gives their results to the model.
func (b *toolbox) runConfirmed(ctx context.Context, turns []turn) {
	if b.agent.ReadOnly || b.agent.Confirm != nil {
		return
	}
	calls := confirmed(turns)
	if len(calls) == 0 {
		return
	}
	last := &turns[len(turns)-1]
	last.Text += "\n\n(The program has just run the confirmed calls. Tell the user the outcome, don't call them again.)"
	for _, c := range calls {
		last.Text += fmt.Sprintf("\n\n%s\n%s", callLine(c), b.call(ctx, c))
	}
}
