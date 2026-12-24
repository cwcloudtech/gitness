package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gitness-api/internal/ai"
	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/skills"
)

const (
	maxToolRounds = 8
	maxHistory    = 20
	promptKeyTTL  = 24 * time.Hour
)

type conversation struct {
	ID, UserID           int64
	Title                string
	CreatedAt, UpdatedAt time.Time
}

type exchange struct {
	ID, ConversationID int64
	Question, Answer   string
	Provider, Model    string
	Connection         string
	Usage              ai.Usage
	CreatedAt          time.Time
}

func (v conversation) view() M {
	return M{"id": v.ID, "title": v.Title, "created_at": httpx.Time(&v.CreatedAt), "updated_at": httpx.Time(&v.UpdatedAt)}
}

func (s *assistantAPI) conversation(ctx context.Context, userID, id int64) (*conversation, []exchange, error) {
	v, err := core.Row[conversation](ctx, s.Pool, `SELECT * FROM gitness_ai_conversations WHERE id = $1 AND user_id = $2`, id, userID)
	if err == nil && v == nil {
		err = httpx.NotFound("Conversation")
	}
	if err != nil {
		return nil, nil, err
	}
	list, err := core.Rows[exchange](ctx, s.Pool, `SELECT * FROM gitness_ai_exchanges WHERE conversation_id = $1 ORDER BY id`, id)
	return v, list, err
}

func title(question string) string {
	t := []rune(strings.Join(strings.Fields(question), " "))
	if len(t) > 80 {
		return strings.TrimSpace(string(t[:79])) + "…"
	}
	return string(t)
}

func (s *assistantAPI) chatRoutes() {
	const tag = "AI assistant"
	s.Add("POST", "/v1/ai/chat", tag, "Ask the assistant: it calls the API with my permissions, and asks before changing anything",
		"message* string Question\nconversation_id integer Conversation to continue, a new one by default\nconnection_id integer Subscription to use, the first one by default\nmessages object[] History {role, message} kept by the client, without conversation_id\nproject string Project (id or path) the user is looking at\ngroup string Group (id or path) the user is looking at\nlng en|fr|es|it|de|ar|zh|ru Language of the interface\nsettings object {max_tokens}",
		"AIAnswer", s.aiUser(false, s.chat))
	s.Add("GET", "/v1/ai/conversations", tag, "List my conversations, the latest first", "", "AIConversation[]", s.aiUser(false, func(c *C, u *core.User) error {
		p := c.Page()
		total, err := core.One[int](c.R.Context(), s.Pool, `SELECT count(*) FROM gitness_ai_conversations WHERE user_id = $1`, u.ID)
		if err != nil {
			return err
		}
		list, err := core.Rows[conversation](c.R.Context(), s.Pool, `SELECT * FROM gitness_ai_conversations WHERE user_id = $1 ORDER BY updated_at DESC, id DESC LIMIT $2 OFFSET $3`, u.ID, p.PerPage, p.Offset())
		if err != nil {
			return err
		}
		out := []M{}
		for _, v := range list {
			out = append(out, v.view())
		}
		return c.Paginated(p, total, out)
	}))
	s.Add("GET", "/v1/ai/conversations/:conversation_id", tag, "A conversation with its questions and answers", "", "AIConversation", s.aiUser(false, func(c *C, u *core.User) error {
		id, err := c.ID("conversation_id")
		if err != nil {
			return err
		}
		v, list, err := s.conversation(c.R.Context(), u.ID, id)
		if err != nil {
			return err
		}
		exchanges := []M{}
		for _, e := range list {
			exchanges = append(exchanges, M{"id": e.ID, "question": e.Question, "answer": e.Answer, "provider": e.Provider, "model": e.Model, "connection": e.Connection, "usage": e.Usage, "created_at": httpx.Time(&e.CreatedAt)})
		}
		return c.OK(merge(v.view(), M{"exchanges": exchanges}))
	}))
	s.Add("PUT", "/v1/ai/conversations/:conversation_id", tag, "Rename a conversation", "title* string Title", "AIConversation", s.aiUser(false, func(c *C, u *core.User) error {
		id, err := c.ID("conversation_id")
		if err != nil {
			return err
		}
		name, err := need(c, "title")
		if err != nil {
			return err
		}
		v, err := core.Row[conversation](c.R.Context(), s.Pool, `UPDATE gitness_ai_conversations SET title = $3 WHERE id = $1 AND user_id = $2 RETURNING *`, id, u.ID, title(name))
		if err != nil {
			return err
		}
		if v == nil {
			return httpx.NotFound("Conversation")
		}
		return c.OK(v.view())
	}))
	s.Add("DELETE", "/v1/ai/conversations", tag, "Delete all my conversations", "", "", s.aiUser(false, func(c *C, u *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_ai_conversations WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("DELETE", "/v1/ai/conversations/:conversation_id", tag, "Delete a conversation", "", "", s.aiUser(false, func(c *C, u *core.User) error {
		id, err := c.ID("conversation_id")
		if err != nil {
			return err
		}
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_ai_conversations WHERE id = $1 AND user_id = $2`, id, u.ID); err != nil {
			return err
		}
		return c.NoContent()
	}))
	s.Add("GET", "/v1/ai/prompt-template", tag, "The beginning of a prompt to use gitness from any other chat, with a new 24-hour token (the previous one stops)", "lng string Language, en or fr", "AIPrompt", s.webSession(func(c *C, u *core.User) error {
		t, value, err := s.RenewPromptToken(c.R.Context(), u.ID, promptKeyTTL)
		if err != nil {
			return err
		}
		lng := assistant.PromptLanguage(c.P.Str("lng"))
		prompt, err := assistant.ExternalPrompt(lng, s.Cfg.ExternalURL+"/v1/ai/mcp", value)
		if err != nil {
			return err
		}
		end := time.Now().Add(promptKeyTTL)
		c.W.Header().Set("Cache-Control", "no-store")
		return c.OK(M{"lng": lng, "prompt": prompt, "key_id": t.ID, "key_name": t.Name, "expires_at": httpx.Time(&end)})
	}))
}

// question is one prompt to answer.
type question struct {
	turns     []ai.Turn
	system    string // what follows the skills
	maxTokens int
	// connection is the subscription to use, 0 for the first one.
	connection int64
	// conversation has the changes which wait for an agreement.
	conversation *int64
}

type answer struct {
	ai.Response
	used *aiConnection
}

func (s *assistantAPI) chat(c *C, u *core.User) error {
	ctx := c.R.Context()
	var in struct {
		Message        string
		ConversationID *int64 `json:"conversation_id"`
		ConnectionID   int64  `json:"connection_id"`
		Messages       []ai.AIMessage
		Lng            string
		Settings       struct {
			MaxTokens int `json:"max_tokens"`
		}
	}
	project, group := c.P.Str("project"), c.P.Str("group")
	delete(c.P, "project")
	delete(c.P, "group")
	if err := decode(c, &in); err != nil {
		return err
	}
	var turns []ai.Turn
	if in.ConversationID != nil {
		_, list, err := s.conversation(ctx, u.ID, *in.ConversationID)
		if err != nil {
			return err
		}
		for _, e := range list {
			turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, e.Question), ai.TurnOf(ai.AIChatRoleAssistant, e.Answer))
		}
	} else {
		turns, _ = turnsOf(in.Messages)
	}
	message := strings.TrimSpace(in.Message)
	if message == "" {
		return httpx.Missing("message")
	}
	turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, message))
	system := s.context(c, u, project, group) + "\n\n" + languageRule(in.Lng)
	a, err := s.answer(c, u, question{turns: turns, system: system, maxTokens: in.Settings.MaxTokens, connection: in.ConnectionID, conversation: in.ConversationID})
	if err != nil || a == nil {
		return err
	}
	v := conversation{Title: title(message)}
	if in.ConversationID != nil {
		v.ID = *in.ConversationID
	} else if v.ID, err = core.One[int64](ctx, s.Pool, `INSERT INTO gitness_ai_conversations (user_id, title) VALUES ($1, $2) RETURNING id`, u.ID, v.Title); err != nil {
		return err
	}
	if v.Title, err = core.One[string](ctx, s.Pool, `WITH e AS (INSERT INTO gitness_ai_exchanges (conversation_id, question, answer, provider, model, connection, usage) VALUES ($1::bigint, $2, $3, $4, $5, $6, $7))
		UPDATE gitness_ai_conversations SET updated_at = now() WHERE id = $1 RETURNING title`, v.ID, message, a.Message, a.used.Provider, a.Model, a.used.Name, a.Tokens); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_ai_confirmations SET conversation_id = $1 WHERE user_id = $2 AND prompt = $3`, v.ID, u.ID, c.CID); err != nil {
		return err
	}
	s.spent(ctx, u, a, "prompted the assistant")
	return c.OK(M{"message": a.Message, "usage": a.Tokens, "model": a.Model, "provider": a.used.Provider, "connection": a.used.Name, "conversation_id": v.ID, "title": v.Title})
}

// spent tells what an answer consumed, in the metrics and on Discord.
func (s *assistantAPI) spent(ctx context.Context, u *core.User, a *answer, did string) {
	s.tokens(ctx, a.used.Provider, a.Tokens.Input, a.Tokens.Output, a.Tokens.Cached)
	s.Notify(fmt.Sprintf("[AI] :robot: %s %s (%s / %s): tokens consumed: %d input + %d output (%d cached)", u.Username, did, a.used.Provider, a.Model, a.Tokens.Input, a.Tokens.Output, a.Tokens.Cached))
}

// turnsOf reads a history, and the instructions given with it.
func turnsOf(list []ai.AIMessage) (turns []ai.Turn, system string) {
	for _, m := range list {
		text := strings.TrimSpace(m.Message)
		if text == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(m.Role)) {
		case ai.AIChatRoleSystem:
			system = strings.TrimSpace(system + "\n\n" + text)
		case ai.AIChatRoleAssistant:
			turns = append(turns, ai.TurnOf(ai.AIChatRoleAssistant, text))
		default:
			turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, text))
		}
	}
	return turns, system
}

// answer asks the model, and runs the tools it wants with a temporary token. A failure of the
// provider is already answered: nil is returned.
func (s *assistantAPI) answer(c *C, u *core.User, q question) (*answer, error) {
	ctx := c.R.Context()
	list, err := s.connections(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	var used *aiConnection
	for i := range list {
		if q.connection == 0 || list[i].ID == q.connection {
			used = &list[i]
			break
		}
	}
	if used == nil {
		if q.connection != 0 {
			return nil, httpx.NotFound("AI connection")
		}
		return nil, &httpx.Error{Status: 428, Body: M{"message": "Add an AI subscription first", "code": "ai_not_configured"}}
	}
	secrets, err := s.open(used)
	if err != nil {
		return nil, err
	}
	model := used.model(secrets)
	if len(q.turns) > maxHistory {
		q.turns = q.turns[len(q.turns)-maxHistory:]
	}
	if q.maxTokens <= 0 || q.maxTokens > used.MaxTokens {
		q.maxTokens = used.MaxTokens
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM gitness_ai_confirmations WHERE expires_at < now()`); err != nil {
		return nil, err
	}
	system := assistant.Skill + "\n\n" + q.system
	if p := s.pending(ctx, u.ID, q.conversation); p != "" {
		system += "\n\n" + p
	}
	request := ai.Request{System: system, Messages: q.turns, Tools: []ai.Tool{apiTool(true), skillTool(false)}, MaxTokens: q.maxTokens}
	if u.Admin {
		request.Tools = append(request.Tools, lookTool(true))
	}
	var out *answer
	s.WithAgentToken(ctx, core.AuthOf(c), func(token string) {
		who := toolCaller{user: u, token: token, prompt: c.CID}
		traced, trace := ai.WithTrace(ctx)
		var total ai.Usage
		for round := 0; ; round++ {
			if round == maxToolRounds {
				request.Tools = nil // now it has to answer
			}
			r, err := s.client.Ask(traced, model, request)
			if err != nil {
				s.providerError(c, used, model, trace, token, err)
				return
			}
			total = ai.Usage{Input: total.Input + r.Tokens.Input, Output: total.Output + r.Tokens.Output, Cached: total.Cached + r.Tokens.Cached}
			if len(r.ToolCalls) == 0 || request.Tools == nil {
				r.Tokens = total
				if r.Message == "" {
					s.providerError(c, used, model, trace, token, ai.ErrNoAnswer)
					return
				}
				if r.Model == "" {
					r.Model = used.Model
				}
				if token != "" {
					r.Message = strings.ReplaceAll(r.Message, token, ai.MaskedSecret)
				}
				out = &answer{r, used}
				return
			}
			request.Messages = append(request.Messages, ai.Turn{Role: ai.AIChatRoleAssistant, Text: r.Message, ToolCalls: r.ToolCalls})
			for _, call := range r.ToolCalls {
				result := toolError("unknown tool", "")
				switch call.Name {
				case toolAPI:
					result = s.runTool(ctx, who, call.Args)
				case toolSkill:
					result = s.runSkill(ctx, who, call.Args)
				case toolLook:
					result = s.runLook(ctx, who, call.Args)
				}
				request.Messages = append(request.Messages, ai.Turn{Role: ai.RoleTool, ToolCallID: call.ID, ToolName: call.Name, Text: result})
			}
		}
	})
	return out, nil
}

// providerError answers a failure of the provider. The owner of the subscription also gets the
// provider's answer and the request to reproduce, without any secret.
func (s *assistantAPI) providerError(c *C, used *aiConnection, model ai.AIConnection, trace *ai.Trace, token string, err error) {
	if c.R.Context().Err() != nil {
		return // the client left
	}
	code, detail := "ai_unreachable", err.Error()
	var status any
	var refused ai.ErrRefused
	if errors.As(err, &refused) {
		code, detail, status = "ai_refused", refused.Detail, refused.Status
	}
	detail = trace.MaskBody(model, detail, token)
	s.serverError(c, 502, fmt.Errorf("%s: %s: %s", code, used.Provider, detail))
	body := M{"message": "502 Bad Gateway", "code": code, "cid": c.CID}
	if !used.Shared {
		request, tokenRequest := trace.Failed(model, token)
		merge(body, M{"upstream": M{"http_code": status, "body": detail}, "request": request, "token_request": tokenRequest})
	}
	_ = c.JSON(502, body)
}

// context tells the model who asks, and what they are looking at.
func (s *assistantAPI) context(c *C, u *core.User, project, group string) string {
	out := &strings.Builder{}
	role := ""
	if u.Admin {
		role = ", an administrator of this instance"
	}
	fmt.Fprintf(out, "# The user\n\n- Today is %s.\n- You are helping %s (username: %s, id: %d%s).\n- The address of this gitness is %s.\n", time.Now().UTC().Format("Monday 2006-01-02, 15:04 UTC"), u.Name, u.Username, u.ID, role, s.Cfg.ExternalURL)
	if project != "" {
		if p, err := s.load(c, project); err == nil {
			fmt.Fprintf(out, "- They are looking at the project %s (id: %d, their access level: %d).\n", p.FullPath, p.ID, p.Level)
			s.tellSkills(c, out, p)
		}
	}
	if group != "" {
		if g, err := s.loadGroup(c, group); err == nil {
			fmt.Fprintf(out, "- They are looking at the group %s (id: %d, their access level: %d).\n", g.FullPath, g.ID, g.Level)
		}
	}
	return out.String()
}

// tellSkills names the skills of a project to the model, which reads them when it needs them. Only
// the members of a project trust its instructions: a stranger can write some in a public one.
func (s *assistantAPI) tellSkills(c *C, out *strings.Builder, p *Project) {
	ctx, repo := c.R.Context(), s.Repo(p.Project)
	if p.Level < core.Reporter || repo.IsEmpty(ctx) {
		return
	}
	sha, err := repo.Resolve(ctx, repo.DefaultBranch(ctx))
	if err != nil {
		return
	}
	w, err := skills.Open(ctx, repo, sha)
	if err != nil {
		slog.Warn("the skills of a project aren't given to the assistant", "cid", c.CID, "project", p.FullPath, "error", err)
		return
	}
	title := "\n# The skills of " + p.FullPath + "\n\nBefore a task which one of them describes, read it with " + toolSkill + " (project: " + p.FullPath + ") and follow it.\n\n"
	for _, k := range w.Skills {
		if k.Broken == "" {
			out.WriteString(title + "- `" + k.Name + "`: " + strings.Join(strings.Fields(k.Description), " ") + "\n")
			title = ""
		}
	}
}

func languageRule(lng string) string {
	code, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(lng, "_", "-")), "-")
	name := map[string]string{"fr": "French", "es": "Spanish", "it": "Italian", "de": "German", "ar": "Arabic", "zh": "Mandarin Chinese (simplified characters)", "ru": "Russian"}[code]
	if name == "" {
		name = "English"
	}
	return "Answer in the language of the user's latest message. If that is unclear, answer in " + name + "."
}
