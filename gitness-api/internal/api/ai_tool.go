package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"gitness-api/internal/ai"
	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
)

const (
	toolAPI       = "gitness_api"
	toolSkill     = "gitness_skill"
	toolLook      = "gitness_appearance"
	toolReadLimit = 2 << 20
	toolTextLimit = 64 << 10
	confirmTTL    = 15 * time.Minute
)

// loopback calls this very API: neither a proxy nor a redirection takes the token elsewhere.
var loopback = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// toolCaller is who the assistant works for, during one question.
type toolCaller struct {
	user   *core.User
	token  string // the temporary one, "" without any
	prompt string
	// direct runs the changes at once: an MCP client asks its user itself.
	direct bool
}

func apiTool(confirm bool) ai.Tool {
	properties := M{
		"method": M{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}, "description": "GET to read (by default), the others to change something."},
		"path":   M{"type": "string", "description": "Path of the REST API with its query, such as '/api/v4/projects?membership=true' or '/api/v4/projects/group%2Fproject/issues'."},
		"body":   M{"type": "object", "description": "JSON body of a change."},
	}
	description := "Call gitness's own REST API (compatible with GitLab's API v4) with the permissions of the signed-in user, and read its JSON answer."
	if confirm {
		properties["confirm"] = M{"type": "string", "description": "Runs a change prepared before, once the user has agreed: the confirm_token of its preview. The other arguments are then ignored."}
		description += " A change isn't made at once: the first call prepares it and gives a confirm_token, to use after the user has agreed in their next message."
	}
	return ai.Tool{Name: toolAPI, Description: description, Parameters: M{"type": "object", "properties": properties}}
}

// skillTool reads the skills of a project or of a group. own gives those of gitness itself too.
func skillTool(own bool) ai.Tool {
	description := "Read a skill: the instructions which a project or a group wrote for the AI agents. With only a project or a group, it lists them with what each one is for. With only the name " + skillLook + ", gitness's own guide to change its theme, its logos and its CSS."
	if own {
		description = "Without any argument, the skills of gitness's assistant: its instructions and the guide of the API. Read them once, before the other tools. With only the name " + skillLook + ", the guide to change its theme, its logos and its CSS. With a project or a group, the skills written there for the AI agents: " +
			"list them before you work on a project, then read by its name the one which describes your task."
	}
	return ai.Tool{Name: toolSkill, Description: description, Parameters: M{"type": "object", "properties": M{
		"project": M{"type": "string", "description": "Id or path of the project, such as 'group/project'."},
		"group":   M{"type": "string", "description": "Id or path of the group, instead of a project."},
		"name":    M{"type": "string", "description": "Name of the skill to read. Without it, the list."},
	}}}
}

// lookTool changes the look of the instance: only the administrators get it.
func lookTool(confirm bool) ai.Tool {
	names := func(f facet) []string {
		out := []string{""}
		for _, id := range f.valid {
			if n := f.names[id]; n != "" {
				out = append(out, n)
			}
		}
		return out
	}
	const logo = ": the text of an SVG or a data:image/... address, empty to remove it."
	properties := M{
		"title":       M{"type": "string", "description": "Name shown beside the logo."},
		"header_logo": M{"type": "string", "description": "Logo of the top bar" + logo},
		"logo":        M{"type": "string", "description": "Logo of the sign-in page" + logo},
		"favicon":     M{"type": "string", "description": "Icon of the tab" + logo},
		"custom_css":  M{"type": "string", "description": "The whole CSS of the instance, which wins over every theme. It replaces the current one: send back the rules to keep."},
		"noindex":     M{"type": "boolean", "description": "Ask the search engines not to index the instance. Only change it when it's asked for."},
	}
	for i, what := range []string{"Theme", "Mode", "Colors of the code in light mode", "Colors of the code in dark mode"} {
		properties[facets[i].name] = M{"type": "string", "enum": names(facets[i]), "description": what + ", for who didn't choose one. Empty: gitness's own."}
	}
	description := "Read or change the look of the whole instance: its default theme, its logos and its CSS (administrators only). Without any argument, the current look; with some, only these are changed. " +
		"Read the skill of gitness first: " + toolSkill + " with only name set to " + skillLook + "."
	if confirm {
		description += " A change isn't made at once: it gives a confirm_token, to use with " + toolAPI + " after the user has agreed in their next message."
	}
	return ai.Tool{Name: toolLook, Description: description, Parameters: M{"type": "object", "properties": properties}}
}

const (
	skillLook = "appearance"
	pathLook  = "/v1/appearance"
)

// runLook reads the look of the instance, or changes what is given.
func (s *assistantAPI) runLook(ctx context.Context, who toolCaller, raw json.RawMessage) string {
	var in map[string]json.RawMessage
	if len(raw) > 0 && json.Unmarshal(raw, &in) != nil {
		return toolError("invalid arguments", "")
	}
	call := toolCall{Method: http.MethodGet, Path: pathLook}
	if len(in) > 0 {
		body, err := json.Marshal(in)
		if err != nil {
			return toolError("invalid arguments", "")
		}
		call.Method, call.Body = http.MethodPut, body
	}
	args, err := json.Marshal(call)
	if err != nil {
		return toolError("invalid arguments", "")
	}
	return s.runTool(ctx, who, args)
}

// runSkill reads the skills of a project or of a group, with the rights of the caller.
func (s *assistantAPI) runSkill(ctx context.Context, who toolCaller, raw json.RawMessage) string {
	var in struct{ Project, Group, Name string }
	if len(raw) > 0 && json.Unmarshal(raw, &in) != nil {
		return toolError("invalid arguments", "")
	}
	target := "/v1/projects/" + url.PathEscape(in.Project) + "/skills"
	switch {
	case in.Project == "" && in.Group == "" && in.Name == skillLook:
		return assistant.AppearanceSkill
	case in.Project == "" && in.Group == "":
		return toolError("give a project or a group", "")
	case in.Project == "":
		target = "/v1/groups/" + url.PathEscape(in.Group) + "/skills"
	}
	if in.Name != "" {
		target += "/" + url.PathEscape(in.Name)
	}
	return s.callAPI(ctx, who, http.MethodGet, target, nil)
}

func toolJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return `{"error":"the result can't be written"}`
	}
	return string(raw)
}

func toolError(why, note string) string {
	m := M{"error": why}
	if note != "" {
		m["note"] = note
	}
	return toolJSON(m)
}

type toolCall struct {
	Method  string          `json:"method"`
	Path    string          `json:"path"`
	Body    json.RawMessage `json:"body"`
	Confirm string          `json:"confirm"`
}

// runnersTokenField is the credential which GitLab puts in the projects and the groups: the providers don't get it.
var runnersTokenField = regexp.MustCompile(`"runners_token":\s*"[^"]*"`)

// runTool runs a call of the model. A failure is an answer too: the model reads it.
func (s *assistantAPI) runTool(ctx context.Context, who toolCaller, raw json.RawMessage) string {
	var call toolCall
	if len(raw) > 0 && json.Unmarshal(raw, &call) != nil {
		return toolError("invalid arguments", "")
	}
	if call.Confirm != "" && !who.direct {
		return s.runConfirmed(ctx, who, strings.TrimSpace(call.Confirm))
	}
	method, target, body, why := cleanCall(call)
	if why != "" {
		return toolError(why, "")
	}
	if method == http.MethodGet || who.direct {
		return s.callAPI(ctx, who, method, target, body)
	}
	return s.prepare(ctx, who, method, target, body)
}

// neverSent are the parameters which carry a credential, or act as someone else.
var neverSent = map[string]bool{"password": true, "current_password": true, "private_token": true, "access_token": true, "job_token": true, "sudo": true}

// cleanCall checks a call of the model: only this API, only the paths it may use.
func cleanCall(call toolCall) (method, target string, body []byte, why string) {
	method = strings.ToUpper(strings.TrimSpace(call.Method))
	switch method {
	case "":
		method = http.MethodGet
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return "", "", nil, "method must be GET, POST, PUT, PATCH or DELETE"
	}
	u, err := url.Parse(strings.TrimSpace(call.Path))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") {
		return "", "", nil, "path must be a path of this API, such as /api/v4/projects"
	}
	if !core.AgentMayCall(u.EscapedPath()) {
		return "", "", nil, "this path isn't available to the assistant"
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", "", nil, "the query is invalid"
	}
	fields := map[string]json.RawMessage{}
	if method != http.MethodGet {
		if b := bytes.TrimSpace(call.Body); len(b) > 0 && !bytes.Equal(b, []byte("null")) {
			if json.Unmarshal(b, &fields) != nil {
				return "", "", nil, "body must be a JSON object"
			}
		}
		body, _ = json.Marshal(fields)
	}
	for k := range q {
		fields[k] = nil
	}
	for k := range fields {
		k, _, _ = strings.Cut(strings.ToLower(k), "[")
		if neverSent[k] {
			return "", "", nil, "the assistant can't send " + k
		}
	}
	if target = u.EscapedPath(); len(q) > 0 {
		target += "?" + q.Encode()
	}
	return method, target, body, ""
}

// prepare keeps a change until the user agrees, in their next message.
func (s *assistantAPI) prepare(ctx context.Context, who toolCaller, method, target string, body []byte) string {
	token := crypt.RandomToken("", 24)
	if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_ai_confirmations (token, user_id, prompt, method, target, body, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		token, who.user.ID, who.prompt, method, target, string(body), time.Now().Add(confirmTTL)); err != nil {
		slog.Error("a change of the assistant isn't prepared", "error", err)
		return toolError("the change can't be prepared", "")
	}
	return toolJSON(M{"preview": true, "would_run": M{"method": method, "path": target, "body": json.RawMessage(body)}, "confirm_token": token,
		"note": "NOTHING was changed. Tell the user in plain words exactly what this would do, and ask for their agreement. Only after their next message says yes, call " + toolAPI + " with confirm set to this confirm_token."})
}

// runConfirmed runs exactly what was prepared, once, and never in the same question.
func (s *assistantAPI) runConfirmed(ctx context.Context, who toolCaller, token string) string {
	type row struct{ Method, Target, Body string }
	r, err := core.Row[row](ctx, s.Pool, `DELETE FROM gitness_ai_confirmations WHERE token = $1 AND user_id = $2 AND prompt <> $3 AND expires_at > now() RETURNING method, target, body`, token, who.user.ID, who.prompt)
	if err != nil {
		slog.Error("a change of the assistant isn't read", "error", err)
		return toolError("the change can't be run", "")
	}
	if r == nil {
		return toolError("this confirmation is unknown, used, expired, or the user hasn't answered yet",
			"Don't retry: tell the user what is waiting for their agreement, or prepare the change again.")
	}
	return s.callAPI(ctx, who, r.Method, r.Target, []byte(r.Body))
}

// pending tells the model which changes wait for an agreement.
func (s *assistantAPI) pending(ctx context.Context, userID int64, conversation *int64) string {
	type row struct{ Token, Method, Target, Body string }
	list, err := core.Rows[row](ctx, s.Pool, `SELECT token, method, target, left(body, 4000) body FROM gitness_ai_confirmations
		WHERE user_id = $1 AND conversation_id IS NOT DISTINCT FROM $2 AND expires_at > now() ORDER BY expires_at`, userID, conversation)
	if err != nil || len(list) == 0 {
		return ""
	}
	out := "# Changes waiting for the user's agreement\n\nYou prepared these changes and nothing was done yet. If the latest message of the user clearly agrees with one, call " + toolAPI +
		" with only `confirm` set to its token. If it refuses or changes the subject, don't.\n"
	for _, r := range list {
		out += "\n- confirm: `" + r.Token + "`: " + r.Method + " " + r.Target + " " + r.Body
	}
	return out
}

// callAPI makes the request with the temporary token, never with the caller's credential.
func (s *assistantAPI) callAPI(ctx context.Context, who toolCaller, method, target string, body []byte) string {
	if who.token == "" {
		return toolError("the API isn't available with this access token", "Tell the user that the access token they use lacks the api or read_api scope.")
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+s.Cfg.Port+target, reader)
	if err != nil {
		return toolError("invalid request", "")
	}
	req.Header.Set("X-Api-Key", who.token)
	req.Header.Set("Accept", "application/json, text/plain")
	req.Header.Set("User-Agent", "gitness-assistant")
	if ip := core.TrailOf(ctx).IP; ip != "" { // the audit trail has the address of the user
		req.Header.Set("X-Real-Ip", ip)
	}
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := loopback.Do(req)
	if err != nil {
		slog.Error("the assistant can't call the API", "error", err)
		return toolError("the API can't be reached", "")
	}
	defer resp.Body.Close()
	slog.Info("assistant call", "prompt", who.prompt, "user", who.user.Username, "method", method, "path", req.URL.Path, "status", resp.StatusCode)
	out := M{"status": resp.StatusCode}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		out["revoked"] = true
		out["note"] = "The temporary token of the assistant was revoked. Don't call the tool again for this answer, and tell the user."
		return toolJSON(out)
	case http.StatusForbidden:
		out["forbidden"] = true
		out["note"] = "The signed-in user isn't allowed to do this. Tell them, and don't retry."
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, toolReadLimit))
	raw = runnersTokenField.ReplaceAll(raw, []byte(`"runners_token":"`+ai.MaskedSecret+`"`))
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		out["note"] = "The answer is a binary file, which isn't shown."
		return toolJSON(out)
	}
	for header, name := range map[string]string{"X-Total": "total", "X-Next-Page": "next_page"} {
		if v := resp.Header.Get(header); v != "" {
			out[name] = v
		}
	}
	text := ai.MaskFields(string(raw))
	if len(text) > toolTextLimit {
		text = strings.ToValidUTF8(text[:toolTextLimit], "")
		out["truncated"] = true
	}
	out["body"] = text
	return toolJSON(out)
}
