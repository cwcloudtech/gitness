package api

import (
	"encoding/json"
	"net/http"

	"gitness-api/internal/assistant"
	"gitness-api/internal/core"
)

// The MCP server (streamable HTTP, without sessions) gives another chat the assistant's own
// tool and skills. Each call runs with a temporary token of the caller, like in the chat.

var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const mcpInstructions = "gitness is a git forge compatible with GitLab: projects, repositories, issues, merge requests and CI/CD pipelines. Call " + toolSkill + " first: it gives the assistant's " +
	"instructions and the useful paths of the API (also available as resources and as the gitness_assistant prompt). Before you work on a project, list its own skills with the same tool and its project argument, then read and follow the one which describes the task. Use " + toolAPI + " to read and to change what the user may. " +
	"Every call runs with the user's own permissions: when one is forbidden, say so and don't retry. Never create, change or delete anything before describing the exact change to the user and " +
	"getting their explicit agreement. Never repeat nor keep a token, a password or any other credential."

var mcpSkills = []struct{ uri, name, title, description, text string }{
	{"gitness://skills/assistant", "assistant", "gitness assistant", "How the assistant works and answers", assistant.AssistantSkill},
	{"gitness://skills/api", "api", "gitness API", "The useful paths of the API, their parameters and bodies, for the " + toolAPI + " tool", assistant.APISkill},
	{"gitness://skills/" + skillLook, skillLook, "gitness appearance", "How to change the default theme, the logos and the CSS of the instance, for the " + toolLook + " tool", assistant.AppearanceSkill},
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func mcpFail(id json.RawMessage, code int, message string) M {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return M{"jsonrpc": "2.0", "id": id, "error": mcpError{code, message}}
}

func (s *assistantAPI) mcpRoutes() {
	const tag = "MCP"
	s.Add("POST", "/v1/ai/mcp", tag, "MCP server (JSON-RPC 2.0, streamable HTTP without session), with an access token as Bearer, X-Api-Key or Private-Token", "jsonrpc* string 2.0\nid string Identifier of the request, none for a notification\nmethod* string initialize, ping, tools/list, tools/call, resources/list, resources/read, prompts/list or prompts/get\nparams object Parameters of the method", "MCPAnswer", func(c *C) error {
		if core.AuthOf(c).User == nil {
			c.W.Header().Set("WWW-Authenticate", `Bearer realm="gitness"`)
		}
		return s.aiUser(false, s.mcp)(c)
	})
	noStream := func(c *C) error {
		c.W.Header().Set("Allow", http.MethodPost)
		return c.JSON(405, mcpFail(nil, -32000, "Use POST: this server has no stream nor session"))
	}
	s.Add("GET", "/v1/ai/mcp", tag, "No server stream: answers 405", "", "MCPAnswer", noStream)
	s.Add("DELETE", "/v1/ai/mcp", tag, "No session to close: answers 405", "", "MCPAnswer", noStream)
}

func (s *assistantAPI) mcp(c *C, u *core.User) error {
	if batch, ok := c.P["_body"].([]any); ok { // 2025-03-26
		if len(batch) == 0 || len(batch) > 20 {
			return c.JSON(400, mcpFail(nil, -32600, "Invalid batch"))
		}
		out := []M{}
		for _, v := range batch {
			if r := s.mcpAnswer(c, u, v); r != nil {
				out = append(out, r)
			}
		}
		if len(out) == 0 {
			c.W.WriteHeader(202)
			return nil
		}
		return c.OK(out)
	}
	r := s.mcpAnswer(c, u, c.P)
	if r == nil {
		c.W.WriteHeader(202)
		return nil
	}
	return c.OK(r)
}

// mcpAnswer answers a message, nil for a notification.
func (s *assistantAPI) mcpAnswer(c *C, u *core.User, message any) M {
	raw, _ := json.Marshal(message)
	var req mcpRequest
	if json.Unmarshal(raw, &req) != nil {
		return mcpFail(nil, -32600, "Invalid request")
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return mcpFail(req.ID, -32600, "Invalid request")
	}
	ok := func(result M) M { return M{"jsonrpc": "2.0", "id": req.ID, "result": result} }
	var p struct {
		ProtocolVersion, Name, URI string
		Arguments                  json.RawMessage
	}
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return mcpFail(req.ID, -32602, "Invalid params")
	}
	switch req.Method {
	case "initialize":
		version := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		return ok(M{"protocolVersion": version, "capabilities": M{"tools": M{}, "resources": M{}, "prompts": M{}},
			"serverInfo": M{"name": "gitness", "title": "gitness", "version": s.Cfg.Version}, "instructions": mcpInstructions})
	case "ping":
		return ok(M{})
	case "tools/list":
		t, k := apiTool(false), skillTool(true)
		tools := []M{
			{"name": k.Name, "title": "gitness skills", "description": k.Description, "inputSchema": k.Parameters, "annotations": M{"readOnlyHint": true, "openWorldHint": false}},
			{"name": t.Name, "title": "gitness API", "description": t.Description + " Describe a change to the user and get their agreement before making it.", "inputSchema": t.Parameters,
				"annotations": M{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false}}}
		if u.Admin {
			l := lookTool(false)
			tools = append(tools, M{"name": l.Name, "title": "gitness appearance", "description": l.Description + " Describe a change to the user and get their agreement before making it.", "inputSchema": l.Parameters,
				"annotations": M{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false}})
		}
		return ok(M{"tools": tools})
	case "tools/call":
		var text string
		switch p.Name {
		case toolSkill, toolAPI, toolLook:
			run := s.runTool
			if p.Name == toolLook {
				run = s.runLook
			}
			if p.Name == toolSkill {
				var asked map[string]any
				if _ = json.Unmarshal(p.Arguments, &asked); asked["project"] == nil && asked["group"] == nil && asked["name"] != skillLook {
					text = assistant.Skill
					break
				}
				run = s.runSkill
			}
			ctx := c.R.Context()
			s.WithAgentToken(ctx, core.AuthOf(c), func(token string) {
				text = run(ctx, toolCaller{user: u, token: token, prompt: c.CID, direct: true}, p.Arguments)
			})
		default:
			return mcpFail(req.ID, -32602, "Unknown tool: "+p.Name)
		}
		var r struct {
			Status int
			Error  string
		}
		_ = json.Unmarshal([]byte(text), &r)
		return ok(M{"content": []M{{"type": "text", "text": text}}, "isError": r.Error != "" || r.Status >= 400})
	case "resources/list":
		list := []M{}
		for _, k := range mcpSkills {
			list = append(list, M{"uri": k.uri, "name": k.name, "title": k.title, "description": k.description, "mimeType": "text/markdown"})
		}
		return ok(M{"resources": list})
	case "resources/templates/list":
		return ok(M{"resourceTemplates": []any{}})
	case "resources/read":
		for _, k := range mcpSkills {
			if k.uri == p.URI {
				return ok(M{"contents": []M{{"uri": k.uri, "mimeType": "text/markdown", "text": k.text}}})
			}
		}
		return mcpFail(req.ID, -32002, "Resource not found")
	case "prompts/list":
		return ok(M{"prompts": []M{{"name": "gitness_assistant", "title": "gitness assistant", "description": "Work as gitness's assistant: its instructions and the guide of the API"}}})
	case "prompts/get":
		if p.Name != "gitness_assistant" {
			return mcpFail(req.ID, -32602, "Unknown prompt: "+p.Name)
		}
		return ok(M{"description": "gitness's assistant", "messages": []M{{"role": "user", "content": M{"type": "text", "text": assistant.Skill}}}})
	}
	return mcpFail(req.ID, -32601, "Method not found: "+req.Method)
}
