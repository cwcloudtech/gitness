// Package agent is an AI agent whose tools are the ones of an MCP server.
package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gitness-cli/cmd/ai/mcp"
	"gitness-cli/config"
)

const (
	defaultMaxTokens = 4096
	maxRounds        = 25
)

// LLMAgent is a model that can call the tools of an MCP server.
type LLMAgent struct {
	// Tools is the MCP server.
	Tools *mcp.Client
	// Confirm asks the user before a call that changes something. Without it, such a call isn't run: the answer
	// ends with it, and the user confirms with the next message.
	Confirm func(call string) bool
	// ReadOnly refuses every change.
	ReadOnly bool

	modelName       string
	provider        string
	httpClient      *http.Client
	apiKey          string
	providerBaseUrl string
	standard        string // litellm and litellm-oidc-pkjwt: openai or anthropic
	oidc            *oidcAuth
	settingsErr     error
	secrets         []string // masked in the details of a failure
}

type providerDefaults struct{ key, url, model string }

var providers = map[string]providerDefaults{
	"openai":     {"openai", "https://api.openai.com/v1", "gpt-4o-mini"},
	"openrouter": {"openrouter", "https://openrouter.ai/api/v1", "meta-llama/llama-3.3-70b-instruct"},
	"google":     {"gemini", "https://generativelanguage.googleapis.com/v1beta", "gemini-2.5-flash"},
	"deepseek":   {"deepseek", "https://api.deepseek.com/v1", "deepseek-chat"},
	"anthropic":  {"anthropic", "https://api.anthropic.com/v1", "claude-haiku-4-5"},
	"mistral":    {"mistral", "https://api.mistral.ai/v1", "mistral-small-latest"},
	"cwcloud":    {"cwcloud", "https://api.cwcloud.tech/v1/ai/prompt", "claude-sonnet"},
}

// ProviderNames is the help of --provider.
const ProviderNames = "openai, openrouter, google, deepseek, anthropic, mistral, cwcloud, litellm or litellm-oidc-pkjwt"

// NewLLMAgent makes the agent of a provider. A blank serverURL leaves Tools to the caller.
func NewLLMAgent(serverURL, modelName, provider string) *LLMAgent {
	a := &LLMAgent{modelName: strings.TrimSpace(modelName), provider: normalizeProviderName(provider), httpClient: &http.Client{Timeout: 10 * time.Minute}}
	if serverURL != "" {
		a.Tools = mcp.Dial(serverURL)
	}
	switch a.provider {
	case "gemini":
		a.provider = "google"
	case "claude":
		a.provider = "anthropic"
	case "cwai":
		a.provider = "cwcloud"
	}
	switch a.provider {
	case litellmProvider:
		standard, base := config.Get("litellm_standard", ""), config.Get("litellm_base_url", "")
		a.modelName = cmp.Or(a.modelName, config.Get("litellm_model", ""))
		a.standard, _ = parseLitellmStandard(standard)
		a.settingsErr = litellmSettingsError(standard, base, a.modelName)
		a.providerBaseUrl = litellmV1BaseURL(base)
		a.apiKey = config.Get("litellm_api_key", "")
	case LiteLLMOIDCProvider:
		get := func(key string) string { return config.Get("litellm_oidc_pkjwt_"+key, "") }
		a.standard, a.settingsErr = normalizeOIDCStandard(get("standard"))
		if a.settingsErr == nil && get("base_url") == "" {
			a.settingsErr = errors.New("litellm_oidc_pkjwt_base_url isn't set")
		}
		a.providerBaseUrl = oidcV1Root(get("base_url"))
		if a.settingsErr == nil {
			a.oidc, a.settingsErr = newOIDCAuth(oidcSettings{
				Standard: a.standard, BaseURL: get("base_url"), TokenURL: get("token_url"), Credentials: get("credentials_b64"),
				ClientID: get("client_id"), KeyID: get("key_id"), P12Password: get("p12_password"), Scopes: get("scopes"),
			}, a.httpClient)
		}
		a.secrets = []string{get("credentials_b64"), get("p12_password")}
		a.modelName = cmp.Or(a.modelName, map[string]string{"anthropic": "claude-haiku-4-5"}[a.standard], "gpt-4o-mini")
	default:
		p, ok := providers[a.provider]
		if !ok {
			a.settingsErr = fmt.Errorf("unknown provider, expected %s", ProviderNames)
			break
		}
		a.providerBaseUrl = strings.TrimRight(config.Get(p.key+"_base_url", p.url), "/")
		a.apiKey = config.Get(p.key+"_api_key", "")
		a.modelName = cmp.Or(a.modelName, p.model)
		if a.apiKey == "" {
			a.settingsErr = fmt.Errorf("%s_api_key isn't set (GITNESS_%s_API_KEY, or gitness configure set)", p.key, strings.ToUpper(p.key))
		}
	}
	a.secrets = append(a.secrets, a.apiKey)
	return a
}

// normalizeProviderName reads "_" as "-": litellm_oidc_pkjwt, written as its environment variables, is a provider too.
func normalizeProviderName(provider string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(provider)), "_", "-")
}

// AgentConversationMessage is a message of the user or of the agent.
type AgentConversationMessage struct {
	Role    string
	Message string
}

// AgentSettings is the options of a conversation.
type AgentSettings struct{ MaxTokens int }

// TokenUsage is the sum of the tokens of every call.
type TokenUsage struct{ Prompt, Completion, Total int }

func (u *TokenUsage) add(prompt, completion, total int) {
	u.Prompt += prompt
	u.Completion += completion
	u.Total += cmp.Or(total, prompt+completion)
}

// ConversationResult is the answer of the agent.
type ConversationResult struct {
	Response string
	Usage    *TokenUsage
}

// call is a tool that the model asks to run, result is its output.
type call struct {
	ID, Name string
	Args     map[string]any
	invalid  string // why the arguments can't be read
}

type result struct{ ID, Name, Text string }

// turn is a message in no provider's format.
type turn struct {
	Role, Text string // user or assistant
	Calls      []call
	Results    []result
	gemini     *GeminiContent // the message as the model wrote it: its signatures must be sent back
}

// ProcessConversationWithUsage answers the last message, calling the tools as many times as the model asks.
func (agent *LLMAgent) ProcessConversationWithUsage(messages []AgentConversationMessage, settings AgentSettings) (*ConversationResult, error) {
	return agent.Process(context.Background(), messages, settings)
}

// Process is ProcessConversationWithUsage that can be stopped.
func (agent *LLMAgent) Process(ctx context.Context, messages []AgentConversationMessage, settings AgentSettings) (*ConversationResult, error) {
	if agent.settingsErr != nil {
		return nil, fmt.Errorf("%s: %w", agent.provider, agent.settingsErr)
	}
	system := []string{"You are the assistant of a software forge. Answer in the language of the user, in Markdown, with what the tools say and nothing invented."}
	var turns []turn
	for _, m := range messages {
		switch role := strings.ToLower(strings.TrimSpace(m.Role)); {
		case strings.TrimSpace(m.Message) == "":
		case role == "system":
			system = append(system, m.Message)
		case role == "assistant" || role == "model":
			turns = append(turns, turn{Role: "assistant", Text: m.Message})
		default:
			turns = append(turns, turn{Role: "user", Text: m.Message})
		}
	}
	if len(turns) == 0 || turns[len(turns)-1].Role != "user" {
		return nil, errors.New("the conversation must end with a message of the user")
	}
	if agent.Tools == nil {
		return nil, errors.New("no tools available")
	}
	instructions, err := agent.Tools.Start(ctx)
	if err != nil {
		return nil, fmt.Errorf("MCP server: %w", err)
	}
	tools, err := agent.Tools.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("MCP server: %w", err)
	}
	if len(tools) == 0 {
		return nil, errors.New("no tools available from the MCP server")
	}
	box := newToolbox(agent, tools)
	system = append(system, instructions, box.instructions())
	box.runConfirmed(ctx, turns)

	usage := &TokenUsage{}
	maxTokens := settings.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	for range maxRounds {
		answer, err := agent.ask(ctx, strings.Join(system, "\n\n"), turns, box.offered(), maxTokens, usage)
		if err != nil {
			return nil, err
		}
		if len(answer.Calls) == 0 {
			return &ConversationResult{Response: answer.Text + box.pending(), Usage: usage}, nil
		}
		results := turn{Role: "user"}
		for _, c := range answer.Calls {
			results.Results = append(results.Results, result{c.ID, c.Name, box.run(ctx, c)})
		}
		turns = append(turns, answer, results)
	}
	return &ConversationResult{Response: fmt.Sprintf("I stopped after %d steps without an answer.", maxRounds) + box.pending(), Usage: usage}, nil
}

// ask sends the conversation in the format of the provider.
func (agent *LLMAgent) ask(ctx context.Context, system string, turns []turn, tools []mcp.Tool, maxTokens int, usage *TokenUsage) (turn, error) {
	var answer turn
	var err error
	switch {
	case agent.provider == "google":
		answer, err = agent.askGemini(ctx, system, turns, tools, maxTokens, usage)
	case agent.provider == "cwcloud":
		answer, err = agent.askCwcloud(ctx, system, turns, tools, maxTokens, usage)
	case agent.provider == "anthropic" || agent.standard == "anthropic":
		answer, err = agent.askClaude(ctx, system, turns, tools, maxTokens, usage)
	default:
		answer, err = agent.askOpenAI(ctx, system, turns, tools, maxTokens, usage)
	}
	answer.Role = "assistant"
	for i := range answer.Calls {
		answer.Calls[i].ID = cmp.Or(answer.Calls[i].ID, fmt.Sprintf("call_%d_%d", len(turns), i))
	}
	return answer, err
}

// post sends a request to the provider and reads its answer. auth sets its authentication.
func (agent *LLMAgent) post(ctx context.Context, endpoint string, auth map[string]string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the address of the provider is invalid")
	}
	if err := applyAdditionalHeaders(req); err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if agent.provider == litellmProvider {
		for k := range auth {
			if k == "Authorization" || k == "x-api-key" {
				delete(auth, k)
			}
		}
		for k, v := range litellmAuthHeaders(agent.apiKey) {
			auth[k] = v
		}
	}
	for k, v := range auth {
		req.Header.Set(k, v)
	}
	res, sent, err := agent.doLLM(req, body)
	if err != nil {
		var known *ProviderError
		if errors.As(err, &known) || sent == nil {
			return fmt.Errorf("%s: %w", agent.provider, err)
		}
		return agent.modelFailure(fmt.Sprintf("%s: %v", agent.provider, err), sent, body, 0, err.Error())
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		return agent.modelFailure(fmt.Sprintf("%s: %v", agent.provider, err), sent, body, 0, err.Error())
	}
	var status struct {
		Status string
		Error  json.RawMessage
	}
	_ = json.Unmarshal(answer, &status)
	// cwcloud can say "ko", and a gateway give an error, in a success.
	if res.StatusCode >= 300 || status.Status == "ko" || len(status.Error) > 0 && string(status.Error) != "null" && string(status.Error) != `""` {
		return agent.modelFailure(fmt.Sprintf("%s: %s: %s", agent.provider, res.Status, answer), sent, body, res.StatusCode, string(answer))
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return agent.modelFailure(fmt.Sprintf("%s: the answer isn't JSON: %v", agent.provider, err), sent, body, res.StatusCode, string(answer))
	}
	return nil
}

// modelFailure is the details of a failed call, without any secret.
func (agent *LLMAgent) modelFailure(message string, sent *http.Request, body []byte, code int, answer string) *ProviderError {
	extra := map[string]bool{}
	secrets := append([]string{}, agent.secrets...)
	if headers, err := loadAdditionalHeaders(); err == nil {
		for _, h := range headers {
			extra[strings.ToLower(h.Name)] = true
			secrets = append(secrets, h.Value)
		}
	}
	secrets = collectSecrets(sent.Header, secrets...)
	return &ProviderError{
		Message:  MaskBody(message, secrets),
		HTTPCode: code,
		Endpoint: maskText(maskURL(sent.URL.String()), secrets),
		Step:     StepModel,
		Body:     MaskBody(answer, secrets),
		Request:  MaskRequest(sent.Method, sent.URL.String(), sent.Header, body, extra, secrets),
	}
}

func geminiEndpoint(base, model, key string) string {
	return strings.TrimRight(base, "/") + "/models/" + url.PathEscape(model) + ":generateContent?key=" + url.QueryEscape(key)
}
