package core

import "testing"

func TestAgentMayCall(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v4/projects": true, "/api/v4/projects/a%2Fb/issues": true, "/api/v4/projects/a%2Fvariables/issues": true,
		"/api/v4/projects/keys": true, "/api/v4/projects/1/repository/files/ci%2Fvariables/raw": true, "/api/v4/projects/1/repository/tags/password": true,
		"/api/v4/user": true, "/api/v4/groups/3/members": true, "/v1/user": true, "/v1/appearance": true, "/v1/admin/metrics": true,
		"/api/v4/projects/1/variables": false, "/api/v4/projects/1/variables/A": false, "/api/v4/groups/1/access_tokens": false,
		"/api/v4/user/personal_access_tokens": false, "/api/v4/personal_access_tokens/self": false, "/api/v4/users/1/impersonation_tokens": false,
		"/api/v4/application/settings": false, "/api/v4/user/keys": false, "/api/v4/user/runners": false, "/api/v4/runners/3/reset_authentication_token": false,
		"/api/v4/projects/1/pipelines/2/variables": false, "/api/v4/admin/ci/variables": false, "/api/v4/projects/1/hooks/2": false, "/api/v4/projects/1/integrations/slack": false, "/v1/admin/integrations/discord": false, "/v1/admin/infrastructure/providers/cwcloud": false, "/v1/projects/1/artifacts/registry": false, "/v1/groups/a%2Fb/artifacts/packages/key": false, "/api/v4/projects/1/packages": true, "/api/v4/projects/1/artifacts": true, "/api/v4/projects/1/%76ariables": false,
		"/v1/ai/chat": false, "/v1/%61i/chat": false, "/v1/AI/chat": false, "/v1/mfa": false, "/v1/session": false, "/v1/user/password": false,
		"/v1/admin/users/2/mfa": false, "/v1/oidc/google/login": false, "/v1/x/../ai/chat": false, "/v1//ai/chat": false, "/v1/x/%2e%2e/ai": false,
		"/metrics": false, "/a/b.git/info/refs": false, "/v1": false, "/": false,
	} {
		if got := AgentMayCall(path); got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
}

func TestReservedToken(t *testing.T) {
	for name, want := range map[string]bool{"ai-agent-abc123": true, " AI-Agent-x": true, "gitness-mcp-prompt": true, "web-ide-abc123": true, "web-cli-abc123": true, "deploy": false, "my ai-agent-": false} {
		if got := ReservedToken(name); got != want {
			t.Errorf("%q = %v", name, got)
		}
	}
	// The user types in the terminal: they can call an assistant.
	if AssistantToken("web-ide-abc123") || !AssistantToken("ai-agent-abc123") {
		t.Error("the terminal isn't an assistant")
	}
}
