package ai

// litellm: the same AI gateway as litellm-oidc-pkjwt, the same OpenAI / Anthropic standard choice
// and URL building, without the OIDC authentication.

import (
	"context"
	"strings"
)

// LiteLLMHeaders are the headers a litellm connection authenticates with.
func LiteLLMHeaders(connection AIConnection) map[string]string {
	headers := map[string]string{}
	if key := strings.TrimSpace(connection.Token); key != "" {
		headers["Authorization"] = "Bearer " + key
	}
	if connection.LiteLLMStandard() == AIStandardAnthropic {
		headers["anthropic-version"] = "2023-06-01"
	}
	return headers
}

// askLiteLLM asks the gateway in the connection's standard, at the URL built
// like litellm-oidc-pkjwt's (/v1 appended once).
func (c *Client) askLiteLLM(ctx context.Context, connection AIConnection,
	model string, request Request) (Response, error) {
	gateway := connection
	gateway.BaseURL = oidcBaseURL(connection.BaseURL)
	headers := LiteLLMHeaders(connection)
	if connection.LiteLLMStandard() == AIStandardAnthropic {
		return c.askAnthropic(ctx, gateway, model, request, headers)
	}
	return c.askOpenAI(ctx, gateway, model, request, headers)
}
