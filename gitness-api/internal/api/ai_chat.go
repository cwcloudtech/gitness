package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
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
	ProjectID            *int64  // of the code assistant
	IssueID              *int64  // where it began, in a comment
	MergeRequestID       *int64  // the same
	Project              *string // its path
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

const conversationFrom = `SELECT c.*, r.path AS project FROM gitness_ai_conversations c LEFT JOIN routes r ON r.source_type = 'Project' AND r.source_id = c.project_id `

func (v conversation) view() M {
	return M{"id": v.ID, "title": v.Title, "project": v.Project, "created_at": httpx.Time(&v.CreatedAt), "updated_at": httpx.Time(&v.UpdatedAt)}
}

func (s *assistantAPI) conversation(ctx context.Context, userID, id int64) (*conversation, []exchange, error) {
	v, err := core.Row[conversation](ctx, s.Pool, conversationFrom+`WHERE c.id = $1 AND c.user_id = $2`, id, userID)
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
		"message* string Question\nconversation_id integer Conversation to continue, a new one by default\nconnection_id integer Subscription to use, the first one by default\nmessages object[] History {role, message} kept by the client, without conversation_id\nproject string Project (id or path) the user is looking at\ngroup string Group (id or path) the user is looking at\ncode boolean Work on the code of the project with my subscription of a code harness. The usual assistant answers without one. A shared one has to be named by connection_id\npage string Page of the project the user is looking at, for the code harness\nstream boolean Answer as server-sent events, for the long answers: {type: answer} or {type: error, status}, with the same fields\nlng en|fr|es|it|de|ar|zh|ru Language of the interface\nsettings object {max_tokens}",
		"AIAnswer", s.aiUser(false, s.chat))
	s.Add("GET", "/v1/ai/conversations", tag, "List my conversations, the latest first", "", "AIConversation[]", s.aiUser(false, func(c *C, u *core.User) error {
		p := c.Page()
		total, err := core.One[int](c.R.Context(), s.Pool, `SELECT count(*) FROM gitness_ai_conversations WHERE user_id = $1`, u.ID)
		if err != nil {
			return err
		}
		list, err := core.Rows[conversation](c.R.Context(), s.Pool, conversationFrom+`WHERE c.user_id = $1 ORDER BY c.updated_at DESC, c.id DESC LIMIT $2 OFFSET $3`, u.ID, p.PerPage, p.Offset())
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
	used      *aiConnection
	// conversation has the changes which wait for an agreement.
	conversation *int64
	// code is what a code harness is told, with its token. Nil for the usual assistant.
	code func(token string) string
	// about is the description of its token.
	about string
	// issue is the one which it works on.
	issue *int64
	// fixer: it corrects a failed pipeline.
	fixer bool
}

type answer struct {
	ai.Response
	used *aiConnection
}

type chatInput struct {
	Message        string
	ConversationID *int64 `json:"conversation_id"`
	ConnectionID   int64  `json:"connection_id"`
	Messages       []ai.AIMessage
	Lng, Page      string
	Code, Stream   bool
	Settings       struct {
		MaxTokens int `json:"max_tokens"`
	}
	ticket *ticket
}

func (s *assistantAPI) chat(c *C, u *core.User) error {
	var in chatInput
	project, group := c.P.Str("project"), c.P.Str("group")
	delete(c.P, "project")
	delete(c.P, "group")
	if err := decode(c, &in); err != nil {
		return err
	}
	if in.Stream {
		return s.stream(c, func() (M, error) { return s.reply(c, u, in, project, group) })
	}
	m, err := s.reply(c, u, in, project, group)
	if err != nil {
		return answered(c, err)
	}
	return c.OK(m)
}

func (s *assistantAPI) reply(c *C, u *core.User, in chatInput, project, group string) (M, error) {
	ctx := c.R.Context()
	message := strings.TrimSpace(in.Message)
	if message == "" {
		return nil, httpx.Missing("message")
	}
	var turns []ai.Turn
	v := conversation{Title: title(message)}
	if in.ConversationID != nil {
		found, list, err := s.conversation(ctx, u.ID, *in.ConversationID)
		if err != nil {
			return nil, err
		}
		v = *found
		for _, e := range list {
			turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, e.Question), ai.TurnOf(ai.AIChatRoleAssistant, e.Answer))
		}
		if in.Code = v.ProjectID != nil; in.Code { // it stays on its project
			project, group = strconv.FormatInt(*v.ProjectID, 10), ""
		}
	} else {
		turns, _ = turnsOf(in.Messages)
	}
	turns = append(turns, ai.TurnOf(ai.AIChatRoleUser, message))
	used, err := s.pick(ctx, u.ID, in.ConnectionID, in.Code && project != "")
	if err != nil {
		return nil, err
	}
	q := question{turns: turns, maxTokens: in.Settings.MaxTokens, used: used, conversation: in.ConversationID}
	if in.Code && project != "" && used.Settings.CodeHarness && (!used.Shared || in.ConnectionID == used.ID) {
		p, err := s.load(c, project)
		if err != nil {
			return nil, err
		}
		if p.Can(ReadCode) {
			m, err := s.pageMerge(ctx, p, in.Page)
			if err != nil {
				return nil, err
			}
			q.code, q.about, v.ProjectID = s.codeContext(c, p, in.Page, m), p.FullPath, &p.ID
		}
		if used.Shared { // the user named it: their comments may use it from now on
			if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_ai_accepted (user_id, connection_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, u.ID, used.ID); err != nil {
				return nil, err
			}
		}
	}
	q.system = s.context(c, u, project, group) + "\n\n" + languageRule(in.Lng)
	if in.ticket != nil {
		q.system += "\n\n" + in.ticket.text
		v.IssueID, v.MergeRequestID, q.about = in.ticket.issue, in.ticket.merge, in.ticket.about
		q.fixer, q.issue = in.ticket.fixer, in.ticket.issue
	}
	a, err := s.answer(c, u, q)
	if err != nil {
		return nil, err
	}
	if in.ConversationID == nil {
		if v.ID, err = core.One[int64](ctx, s.Pool, `INSERT INTO gitness_ai_conversations (user_id, title, project_id, issue_id, merge_request_id) VALUES ($1, $2, $3, $4, $5) RETURNING id`, u.ID, v.Title, v.ProjectID, v.IssueID, v.MergeRequestID); err != nil {
			return nil, err
		}
	}
	if v.Title, err = core.One[string](ctx, s.Pool, `WITH e AS (INSERT INTO gitness_ai_exchanges (conversation_id, question, answer, provider, model, connection, usage) VALUES ($1::bigint, $2, $3, $4, $5, $6, $7))
		UPDATE gitness_ai_conversations SET updated_at = now() WHERE id = $1 RETURNING title`, v.ID, message, a.Message, a.used.Provider, a.Model, a.used.Name, a.Tokens); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE gitness_ai_confirmations SET conversation_id = $1, expires_at = CASE WHEN $4 THEN now() + $5::interval ELSE expires_at END WHERE user_id = $2 AND prompt = $3`, v.ID, u.ID, c.CID, in.ticket != nil, ticketConfirmTTL); err != nil {
		return nil, err
	}
	s.spent(ctx, u, a, "prompted the assistant")
	return M{"message": a.Message, "usage": a.Tokens, "model": a.Model, "provider": a.used.Provider, "connection": a.used.Name, "conversation_id": v.ID, "title": v.Title, "code": q.code != nil}, nil
}

// pick is the subscription which answers. By default, the first one of the kind which is asked for,
// else the first of all. The harness of someone else gets a token of the user: they have to name it.
func (s *assistantAPI) pick(ctx context.Context, userID, id int64, code bool) (*aiConnection, error) {
	list, err := s.connections(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		a := &list[i]
		if id == a.ID || id == 0 && a.Settings.CodeHarness == code && !(code && a.Shared) {
			return a, nil
		}
	}
	switch {
	case id != 0:
		return nil, httpx.NotFound("AI connection")
	case len(list) == 0:
		return nil, &httpx.Error{Status: 428, Body: M{"message": "Add an AI subscription first", "code": "ai_not_configured"}}
	case code:
		return s.pick(ctx, userID, 0, false)
	}
	return &list[0], nil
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

// answer asks the model, and runs the tools it wants with a temporary token. A code harness gets
// the token itself, and does its work on its side.
func (s *assistantAPI) answer(c *C, u *core.User, q question) (*answer, error) {
	ctx, used := c.R.Context(), q.used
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
	skill := assistant.Skill
	if q.code != nil {
		skill = assistant.CodeSkill
	}
	system := strings.TrimSpace(skill) + "\n\n" + q.system + "\n\n" + signatureRule(used.Name)
	if p := s.pending(ctx, u.ID, q.conversation); p != "" {
		system += "\n\n" + p
	}
	request := ai.Request{System: system, Messages: q.turns, MaxTokens: q.maxTokens}
	with := s.WithAgentToken
	if q.code != nil {
		ctx = ai.Patient(ctx)
		prefix := core.CodeTokenPrefix
		if q.fixer {
			prefix = core.FixerTokenPrefix
		}
		with = func(ctx context.Context, x *core.Auth, f func(token string)) {
			f(s.CodeToken(ctx, x, prefix, q.about, q.issue))
		}
	} else if request.Tools = []ai.Tool{apiTool(true), skillTool(false)}; u.Admin {
		request.Tools = append(request.Tools, lookTool(true))
	}
	var out *answer
	var failure error
	with(ctx, core.AuthOf(c), func(token string) {
		if q.code != nil {
			request.System += "\n\n" + q.code(token)
		}
		who := toolCaller{user: u, token: token, prompt: c.CID}
		traced, trace := ai.WithTrace(ctx)
		var total ai.Usage
		for round := 0; ; round++ {
			if round == maxToolRounds {
				request.Tools = nil // now it has to answer
			}
			r, err := s.client.Ask(traced, model, request)
			if err != nil {
				failure = s.providerError(c, used, model, trace, token, err)
				return
			}
			total = ai.Usage{Input: total.Input + r.Tokens.Input, Output: total.Output + r.Tokens.Output, Cached: total.Cached + r.Tokens.Cached}
			if len(r.ToolCalls) == 0 || request.Tools == nil {
				r.Tokens = total
				if r.Message == "" {
					failure = s.providerError(c, used, model, trace, token, ai.ErrNoAnswer)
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
	return out, failure
}

// providerError answers a failure of the provider. The owner of the subscription also gets the
// provider's answer and the request to reproduce, without any secret.
func (s *assistantAPI) providerError(c *C, used *aiConnection, model ai.AIConnection, trace *ai.Trace, token string, err error) error {
	if c.R.Context().Err() != nil {
		return refusal{499, M{"message": "499 Client Closed Request"}}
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
	return refusal{502, body}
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

// aiSignature is the last line of what an assistant writes for others: the name of its subscription, in italics.
func aiSignature(name string) string {
	return "*" + markdownMarks.Replace(strings.Join(strings.Fields(name), " ")) + "*"
}

var markdownMarks = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`)

func signatureRule(name string) string {
	return "# Your signature\n\nThe last line of the comments and of the descriptions which you write, as told above:\n\n" + aiSignature(name)
}

// signed is an answer which gitness publishes as a comment. The model may have signed it already.
func signed(text, name string) string {
	text, end := strings.TrimSpace(text), aiSignature(name)
	if text == end || strings.HasSuffix(text, "\n"+end) {
		return text
	}
	return text + "\n\n" + end
}

func languageRule(lng string) string {
	return "Answer in the language of the user's latest message. If that is unclear, answer in " + languageName(lng) + "."
}

func languageName(lng string) string {
	code, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(lng, "_", "-")), "-")
	name := map[string]string{"fr": "French", "es": "Spanish", "it": "Italian", "de": "German", "ar": "Arabic", "zh": "Mandarin Chinese (simplified characters)", "ru": "Russian"}[code]
	if name == "" {
		name = "English"
	}
	return name
}
