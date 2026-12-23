package ai

import "strings"

// The wire formats. OpenAI's is also spoken by Mistral, DeepSeek, OpenRouter and most gateways.
const (
	AIFormatOpenAI    = "openai"
	AIFormatAnthropic = "anthropic"
	AIFormatGemini    = "gemini"
	AIFormatCWCloud   = "cwcloud"
	// AIFormatLiteLLM is a gateway asked in OpenAI's or Anthropic's format, with an optional key.
	AIFormatLiteLLM = "litellm"
	// AIFormatLiteLLMOIDC is the same gateway behind an OIDC server: the client signs a JWT
	// with its own private key (private_key_jwt, RFC 7523).
	AIFormatLiteLLMOIDC = "litellm-oidc-pkjwt"
)

// The API flavours of a LiteLLM gateway.
const (
	AIStandardOpenAI    = "openai"
	AIStandardAnthropic = "anthropic"
)

// The roles of a conversation.
const (
	AIChatRoleUser      = "user"
	AIChatRoleAssistant = "assistant"
	AIChatRoleSystem    = "system"
)

// AIToolKeyPrefix starts the name of the temporary token of a prompt.
const AIToolKeyPrefix = "ai-agent-"

// The length of an answer: by default, and the most a connection may ask for.
const (
	DefaultMaxTokens = 4096
	MaxMaxTokens     = 32000
)

// Provider is a line of the catalogue. The address and the model are only proposals.
type Provider struct {
	Name         string   `json:"name"`
	Label        string   `json:"label"`
	Format       string   `json:"-"`
	BaseURL      string   `json:"default_url"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models"`
	KeyHint      string   `json:"key_hint"`
}

// Providers is the catalogue, in the order of the form.
var Providers = []Provider{
	{"cwcloud", "CWCloud (CWAI)", AIFormatCWCloud, "https://api.cwcloud.tech/v1/ai/prompt", "claude-sonnet",
		[]string{"mistral-medium", "claude-sonnet", "claude-haiku", "gemini-flash"}, "the CWCloud API token"},
	{"openai", "OpenAI", AIFormatOpenAI, "https://api.openai.com/v1", "gpt-4o-mini",
		[]string{"gpt-4.1", "gpt-4.1-mini", "gpt-4o", "gpt-4o-mini", "o4-mini", "o3"}, "sk-..."},
	{"mistral", "Mistral", AIFormatOpenAI, "https://api.mistral.ai/v1", "mistral-small-latest",
		[]string{"mistral-large-latest", "mistral-medium-latest", "mistral-small-latest", "magistral-medium-latest", "open-mistral-nemo", "codestral-latest"}, ""},
	{"anthropic", "Anthropic (Claude)", AIFormatAnthropic, "https://api.anthropic.com/v1", "claude-sonnet-5-5",
		[]string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-sonnet-4-5", "claude-haiku-4-5"}, "sk-ant-..."},
	{"gemini", "Google Gemini", AIFormatGemini, "https://generativelanguage.googleapis.com/v1beta", "gemini-2.5-flash",
		[]string{"gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.0-flash"}, "AIza..."},
	{"openrouter", "OpenRouter", AIFormatOpenAI, "https://openrouter.ai/api/v1", "meta-llama/llama-3.3-70b-instruct",
		[]string{"meta-llama/llama-3.3-70b-instruct", "anthropic/claude-sonnet-4.5", "openai/gpt-4o-mini", "google/gemini-2.5-flash", "deepseek/deepseek-chat", "qwen/qwen-2.5-72b-instruct"}, "sk-or-..."},
	{"deepseek", "DeepSeek", AIFormatOpenAI, "https://api.deepseek.com/v1", "deepseek-chat", []string{"deepseek-chat", "deepseek-reasoner"}, ""},
	{"litellm", "LiteLLM", AIFormatLiteLLM, "", "", []string{}, ""},
	{"litellm-oidc-pkjwt", "LiteLLM + OIDC + PKJWT", AIFormatLiteLLMOIDC, "", "", []string{}, ""},
}

// FindProvider is a line of the catalogue, nil when the name is unknown.
func FindProvider(name string) *Provider {
	for i := range Providers {
		if Providers[i].Name == strings.ToLower(strings.TrimSpace(name)) {
			return &Providers[i]
		}
	}
	return nil
}

// AIConnectionLiteLLM is the settings of a litellm connection.
type AIConnectionLiteLLM struct {
	Standard string `json:"standard"`
}

// AIConnectionOIDC is the settings of a litellm-oidc-pkjwt connection. Without a token URL,
// the signed JWT is the Bearer itself.
type AIConnectionOIDC struct {
	Standard        string `json:"standard"`
	TokenURL        string `json:"token_url"`
	ClientID        string `json:"client_id"`
	KeyID           string `json:"key_id"`
	Scopes          string `json:"scopes"`
	CredentialsKind string `json:"credentials_kind"`
}

// AIHeader is an extra HTTP header sent to the model.
type AIHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AIConnection is an access to a model, with its secrets: it's never sent as it is.
type AIConnection struct {
	Name      string
	Provider  string
	Format    string
	BaseURL   string
	Model     string
	MaxTokens int
	OIDC      *AIConnectionOIDC
	LiteLLM   *AIConnectionLiteLLM

	Token       string
	Credentials string
	P12Password string
	Headers     []AIHeader
}

// Configured reports a connection with enough to attempt a call.
func (c AIConnection) Configured() bool {
	if strings.TrimSpace(c.BaseURL) == "" {
		return false
	}
	switch {
	case c.IsOIDC():
		return c.OIDC != nil && strings.TrimSpace(c.Credentials) != ""
	case c.IsLiteLLM():
		return strings.TrimSpace(c.Model) != "" // the key is optional
	}
	return strings.TrimSpace(c.Token) != ""
}

func (c AIConnection) IsOIDC() bool {
	return c.Format == AIFormatLiteLLMOIDC || c.Provider == AIFormatLiteLLMOIDC
}

func (c AIConnection) IsLiteLLM() bool {
	return c.Format == AIFormatLiteLLM || c.Provider == AIFormatLiteLLM
}

// LiteLLMStandard is the format a litellm connection is asked in.
func (c AIConnection) LiteLLMStandard() string {
	if c.LiteLLM != nil && c.LiteLLM.Standard == AIStandardAnthropic {
		return AIStandardAnthropic
	}
	return AIStandardOpenAI
}

// AIMessage is a turn of a conversation, as the clients send it.
type AIMessage struct {
	Role    string `json:"role"`
	Message string `json:"message"`
}
