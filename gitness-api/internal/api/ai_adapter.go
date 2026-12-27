package api

import (
	"strconv"
	"strings"

	"gitness-api/internal/ai"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// The external adapter of CWCloud's CWAI: another platform asks its questions to gitness's
// assistant, with one of the caller's AI subscriptions. It keeps the history itself.
// Contract: https://www.cwcloud.tech/docs/tutorials/cwai#external-adapter-interface

const adapterRule = `# You are answering through an external integration

This question comes from another product, which shows your answer in its own chat as plain Markdown. You are still
gitness's assistant with the ` + toolAPI + ` tool: use it exactly as usual. Give complete links to gitness, since the
reader isn't looking at its interface.`

const adapterCallerRule = `# Instructions of the integration

These lines were sent by the integration. Follow them where they don't contradict anything above.

`

func (s *assistantAPI) adapterRoutes() {
	const doc = "adapter string Name or id of the subscription to use, the first one when it doesn't match\nmessage string Question\nmessages object[] Conversation {role, message}, instead of message\nregenerate boolean Answer the last question again\nenable_history boolean Handled by the caller\nsettings object {max_tokens}"
	for _, path := range []string{"/v1/ai/adapter", "/v1/ai/cwcloud/adapter"} {
		s.Add("POST", path, "AI adapter", "Ask the assistant from CWCloud (external adapter of CWAI)", doc, "AIAdapterAnswer", s.aiUser(false, s.adapter))
	}
}

func (s *assistantAPI) adapter(c *C, u *core.User) error {
	var in struct {
		Adapter    string
		Message    string
		Messages   []ai.AIMessage
		Regenerate bool
		Lng        string
		Settings   struct {
			MaxTokens int `json:"max_tokens"`
		}
	}
	if err := decode(c, &in); err != nil {
		return err
	}
	turns, instructions := turnsOf(in.Messages)
	if m := strings.TrimSpace(in.Message); m != "" {
		turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, m))
	}
	for in.Regenerate && len(turns) > 0 && turns[len(turns)-1].Role == ai.AIChatRoleAssistant {
		turns = turns[:len(turns)-1]
	}
	if len(turns) == 0 {
		return httpx.Missing("message")
	}
	list, err := s.connections(c.R.Context(), u.ID)
	if err != nil {
		return err
	}
	system := s.context(c, u, "", "") + "\n\n" + languageRule(in.Lng) + "\n\n" + adapterRule
	if instructions != "" {
		system += "\n\n" + adapterCallerRule + instructions
	}
	used, err := s.pick(c.R.Context(), u.ID, pickConnection(list, in.Adapter), false)
	if err != nil {
		return err
	}
	a, err := s.answer(c, u, question{turns: turns, system: system, maxTokens: in.Settings.MaxTokens, used: used})
	if err != nil {
		return answered(c, err)
	}
	s.spent(c.R.Context(), u, a, "prompted via the CWCloud adapter")
	return c.OK(M{"status": "ok", "message": a.Message, "usage": M{"prompt_tokens": a.Tokens.Input, "completion_tokens": a.Tokens.Output, "total_tokens": a.Tokens.Input + a.Tokens.Output}})
}

// pickConnection is the subscription an adapter names, 0 when it names none: its id, its
// name, else the longest name the label contains ("gitness big model" means "Big model").
func pickConnection(list []aiConnection, adapter string) int64 {
	label := strings.ToLower(strings.TrimSpace(adapter))
	if label == "" {
		return 0
	}
	for _, a := range list {
		if strconv.FormatInt(a.ID, 10) == label {
			return a.ID
		}
	}
	best, size := int64(0), 0
	for _, a := range list {
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == label {
			return a.ID
		}
		if len(name) > size && strings.Contains(label, name) {
			best, size = a.ID, len(name)
		}
	}
	return best
}
