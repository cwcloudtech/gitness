package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"gitness-cli/cmd/ai/mcp"
)

// OpenAI, and the providers with the same API.

type OpenAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type OpenAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function OpenAIFunctionCall `json:"function"`
}

type OpenAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []OpenAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type OpenAIFunctionTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters"`
}

type OpenAITool struct {
	Type     string             `json:"type"`
	Function OpenAIFunctionTool `json:"function"`
}

type OpenAIChatCompletionRequest struct {
	Model     string          `json:"model"`
	Messages  []OpenAIMessage `json:"messages"`
	Tools     []OpenAITool    `json:"tools,omitempty"`
	MaxTokens int             `json:"max_tokens,omitempty"`
}

type OpenAIChatCompletionResponse struct {
	Choices []struct {
		Message OpenAIMessage `json:"message"`
	} `json:"choices"`
	Usage struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
		Total      int `json:"total_tokens"`
	} `json:"usage"`
}

func (agent *LLMAgent) callOpenAI(ctx context.Context, req OpenAIChatCompletionRequest) (*OpenAIChatCompletionResponse, error) {
	var out OpenAIChatCompletionResponse
	return &out, agent.post(ctx, agent.providerBaseUrl+"/chat/completions", map[string]string{"Authorization": "Bearer " + agent.apiKey}, req, &out)
}

func (agent *LLMAgent) askOpenAI(ctx context.Context, system string, turns []turn, tools []mcp.Tool, maxTokens int, usage *TokenUsage) (turn, error) {
	req := OpenAIChatCompletionRequest{Model: agent.modelName, MaxTokens: maxTokens, Messages: []OpenAIMessage{{Role: "system", Content: system}}}
	for _, t := range tools {
		req.Tools = append(req.Tools, OpenAITool{"function", OpenAIFunctionTool{t.Name, t.Description, t.InputSchema}})
	}
	for _, t := range turns {
		for _, r := range t.Results {
			req.Messages = append(req.Messages, OpenAIMessage{Role: "tool", Content: r.Text, ToolCallID: r.ID})
		}
		if len(t.Results) > 0 {
			continue
		}
		m := OpenAIMessage{Role: t.Role, Content: t.Text}
		for _, c := range t.Calls {
			args, _ := json.Marshal(c.Args)
			m.ToolCalls = append(m.ToolCalls, OpenAIToolCall{c.ID, "function", OpenAIFunctionCall{c.Name, string(args)}})
		}
		req.Messages = append(req.Messages, m)
	}
	res, err := agent.callOpenAI(ctx, req)
	if err != nil {
		return turn{}, err
	}
	usage.add(res.Usage.Prompt, res.Usage.Completion, res.Usage.Total)
	if len(res.Choices) == 0 {
		return turn{}, errors.New("the model gave no answer")
	}
	m := res.Choices[0].Message
	out := turn{Text: m.Content}
	for _, tc := range m.ToolCalls {
		c := call{ID: tc.ID, Name: tc.Function.Name, Args: map[string]any{}}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &c.Args); err != nil {
				c.Args, c.invalid = map[string]any{}, err.Error()
			}
		}
		out.Calls = append(out.Calls, c)
	}
	return out, nil
}

// Anthropic.

type ContentBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text,omitempty"`
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Input     map[string]any `json:"input,omitzero"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   string         `json:"content,omitempty"`
}

type ClaudeMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type ClaudeTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema"`
}

type ClaudeRequest struct {
	Model     string          `json:"model"`
	MaxTokens int             `json:"max_tokens"`
	System    string          `json:"system,omitempty"`
	Tools     []ClaudeTool    `json:"tools,omitempty"`
	Messages  []ClaudeMessage `json:"messages"`
}

type ClaudeResponse struct {
	Content []ContentBlock `json:"content"`
	Usage   struct {
		Input  int `json:"input_tokens"`
		Output int `json:"output_tokens"`
	} `json:"usage"`
}

func (agent *LLMAgent) callClaude(ctx context.Context, req ClaudeRequest) (*ClaudeResponse, error) {
	var out ClaudeResponse
	return &out, agent.post(ctx, agent.providerBaseUrl+"/messages", map[string]string{"x-api-key": agent.apiKey, "anthropic-version": "2023-06-01"}, req, &out)
}

func (agent *LLMAgent) askClaude(ctx context.Context, system string, turns []turn, tools []mcp.Tool, maxTokens int, usage *TokenUsage) (turn, error) {
	req := ClaudeRequest{Model: agent.modelName, MaxTokens: maxTokens, System: system}
	for _, t := range tools {
		req.Tools = append(req.Tools, ClaudeTool{t.Name, t.Description, t.InputSchema})
	}
	for _, t := range turns {
		var blocks []ContentBlock
		if t.Text != "" {
			blocks = append(blocks, ContentBlock{Type: "text", Text: t.Text})
		}
		for _, c := range t.Calls {
			blocks = append(blocks, ContentBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: c.Args})
		}
		for _, r := range t.Results {
			blocks = append(blocks, ContentBlock{Type: "tool_result", ToolUseID: r.ID, Content: r.Text})
		}
		req.Messages = append(req.Messages, ClaudeMessage{t.Role, blocks})
	}
	res, err := agent.callClaude(ctx, req)
	if err != nil {
		return turn{}, err
	}
	usage.add(res.Usage.Input, res.Usage.Output, 0)
	var out turn
	for _, b := range res.Content {
		switch b.Type {
		case "text":
			out.Text += b.Text
		case "tool_use":
			if b.Input == nil {
				b.Input = map[string]any{}
			}
			out.Calls = append(out.Calls, call{ID: b.ID, Name: b.Name, Args: b.Input})
		}
	}
	return out, nil
}

// Gemini.

type GeminiFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type GeminiFunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type GeminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	FunctionCall     *GeminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *GeminiFunctionResponse `json:"functionResponse,omitempty"`
}

type GeminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiTool struct {
	FunctionDeclarations []OpenAIFunctionTool `json:"functionDeclarations"`
}

type GeminiGenerateContentRequest struct {
	SystemInstruction *GeminiContent  `json:"systemInstruction,omitempty"`
	Contents          []GeminiContent `json:"contents"`
	Tools             []GeminiTool    `json:"tools,omitempty"`
	GenerationConfig  map[string]any  `json:"generationConfig,omitempty"`
}

type GeminiGenerateContentResponse struct {
	Candidates []struct {
		Content GeminiContent `json:"content"`
	} `json:"candidates"`
	Usage struct {
		Prompt     int `json:"promptTokenCount"`
		Completion int `json:"candidatesTokenCount"`
		Total      int `json:"totalTokenCount"`
	} `json:"usageMetadata"`
}

func (agent *LLMAgent) callGemini(ctx context.Context, req GeminiGenerateContentRequest) (*GeminiGenerateContentResponse, error) {
	var out GeminiGenerateContentResponse
	return &out, agent.post(ctx, geminiEndpoint(agent.providerBaseUrl, agent.modelName, agent.apiKey), nil, req, &out)
}

// geminiSchema removes what Gemini refuses in a schema.
func geminiSchema(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if k != "additionalProperties" && k != "$schema" {
				out[k] = geminiSchema(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = geminiSchema(x)
		}
		return out
	}
	return v
}

func (agent *LLMAgent) askGemini(ctx context.Context, system string, turns []turn, tools []mcp.Tool, maxTokens int, usage *TokenUsage) (turn, error) {
	req := GeminiGenerateContentRequest{SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: system}}}, GenerationConfig: map[string]any{"maxOutputTokens": maxTokens}}
	var all GeminiTool
	for _, t := range tools {
		all.FunctionDeclarations = append(all.FunctionDeclarations, OpenAIFunctionTool{t.Name, t.Description, geminiSchema(t.InputSchema)})
	}
	req.Tools = []GeminiTool{all}
	for _, t := range turns {
		if t.gemini != nil {
			req.Contents = append(req.Contents, *t.gemini)
			continue
		}
		c := GeminiContent{Role: map[string]string{"assistant": "model", "user": "user"}[t.Role]}
		if t.Text != "" {
			c.Parts = append(c.Parts, GeminiPart{Text: t.Text})
		}
		for _, r := range t.Results {
			id := r.ID
			if strings.HasPrefix(id, "call_") { // ours: the model gave none
				id = ""
			}
			c.Parts = append(c.Parts, GeminiPart{FunctionResponse: &GeminiFunctionResponse{id, r.Name, map[string]any{"result": r.Text}}})
		}
		req.Contents = append(req.Contents, c)
	}
	res, err := agent.callGemini(ctx, req)
	if err != nil {
		return turn{}, err
	}
	usage.add(res.Usage.Prompt, res.Usage.Completion, res.Usage.Total)
	if len(res.Candidates) == 0 {
		return turn{}, errors.New("the model gave no answer")
	}
	content := res.Candidates[0].Content
	content.Role = "model"
	out := turn{gemini: &content}
	for _, p := range content.Parts {
		if p.FunctionCall != nil {
			if p.FunctionCall.Args == nil {
				p.FunctionCall.Args = map[string]any{}
			}
			out.Calls = append(out.Calls, call{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Args: p.FunctionCall.Args})
		} else if !p.Thought {
			out.Text += p.Text
		}
	}
	return out, nil
}

// cwcloud: the text of a turn is in message, the model in adapter.

type CwcloudToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type CwcloudMessage struct {
	Role       string            `json:"role"`
	Message    string            `json:"message"`
	ToolCalls  []CwcloudToolCall `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
	ToolName   string            `json:"tool_name,omitempty"`
}

type CwcloudRequest struct {
	Adapter       string               `json:"adapter"`
	System        string               `json:"system,omitempty"`
	Tools         []OpenAIFunctionTool `json:"tools"` // always sent: without it, cwcloud runs its own assistant
	Messages      []CwcloudMessage     `json:"messages"`
	Settings      map[string]any       `json:"settings"`
	EnableHistory bool                 `json:"enable_history"`
}

type CwcloudResponse struct {
	Response  json.RawMessage   `json:"response"` // a string or a list of strings
	ToolCalls []CwcloudToolCall `json:"tool_calls"`
	Usage     TokenUsage        `json:"usage"`
}

// cwcloudEndpoint accepts the address of the server, of its /v1 or of the route.
func cwcloudEndpoint(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	switch {
	case strings.HasSuffix(base, "/ai/prompt"):
		return base
	case strings.HasSuffix(base, "/v1"):
		return base + "/ai/prompt"
	}
	return base + "/v1/ai/prompt"
}

func cwcloudText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var list []string
	_ = json.Unmarshal(raw, &list)
	return strings.Join(list, "\n")
}

func (agent *LLMAgent) askCwcloud(ctx context.Context, system string, turns []turn, tools []mcp.Tool, maxTokens int, usage *TokenUsage) (turn, error) {
	req := CwcloudRequest{Adapter: agent.modelName, System: system, Tools: []OpenAIFunctionTool{}, Settings: map[string]any{"max_tokens": maxTokens}}
	for _, t := range tools {
		req.Tools = append(req.Tools, OpenAIFunctionTool{t.Name, t.Description, t.InputSchema})
	}
	for _, t := range turns {
		for _, r := range t.Results {
			req.Messages = append(req.Messages, CwcloudMessage{Role: "tool", ToolCallID: r.ID, ToolName: r.Name, Message: r.Text})
		}
		if len(t.Results) > 0 {
			continue
		}
		m := CwcloudMessage{Role: t.Role, Message: t.Text}
		for _, c := range t.Calls {
			m.ToolCalls = append(m.ToolCalls, CwcloudToolCall{c.ID, c.Name, c.Args})
		}
		req.Messages = append(req.Messages, m)
	}
	var res CwcloudResponse
	if err := agent.post(ctx, cwcloudEndpoint(agent.providerBaseUrl), map[string]string{"X-Auth-Token": agent.apiKey}, req, &res); err != nil {
		return turn{}, err
	}
	usage.add(res.Usage.Prompt, res.Usage.Completion, res.Usage.Total)
	out := turn{Text: cwcloudText(res.Response)}
	for _, c := range res.ToolCalls {
		if c.Name == "" {
			continue
		}
		if c.Args == nil {
			c.Args = map[string]any{}
		}
		out.Calls = append(out.Calls, call{ID: c.ID, Name: c.Name, Args: c.Args})
	}
	return out, nil
}
