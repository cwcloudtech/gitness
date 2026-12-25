// Package config reads the settings: GITNESS_<KEY> in the environment, else ~/.gitness/config.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Keys is the settings that `gitness configure set` takes.
var Keys = []string{
	"url", "token", "format", "project",
	"scion_local_cache_path", "scion_local_cache_mb",
	"default_ai_provider", "default_ai_model", "cli_ai_api_key",
	"openai_base_url", "openai_api_key", "openrouter_base_url", "openrouter_api_key", "anthropic_base_url", "anthropic_api_key",
	"gemini_base_url", "gemini_api_key", "deepseek_base_url", "deepseek_api_key", "mistral_base_url", "mistral_api_key",
	"cwcloud_base_url", "cwcloud_api_key",
	"litellm_standard", "litellm_base_url", "litellm_api_key", "litellm_model",
	"litellm_oidc_pkjwt_standard", "litellm_oidc_pkjwt_base_url", "litellm_oidc_pkjwt_token_url", "litellm_oidc_pkjwt_credentials_b64",
	"litellm_oidc_pkjwt_client_id", "litellm_oidc_pkjwt_key_id", "litellm_oidc_pkjwt_p12_password", "litellm_oidc_pkjwt_scopes",
	"web_agent_name", "webhook_secret", "cors_enabled", "cors_allowed_origins",
}

// Secret tells if the value of a key is never printed.
func Secret(key string) bool {
	return key == "token" || strings.HasSuffix(key, "_api_key") || strings.HasSuffix(key, "_password") || strings.HasSuffix(key, "_secret") || strings.HasSuffix(key, "_credentials_b64")
}

// File is the path of the configuration file.
func File() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gitness", "config")
}

func read() map[string]string {
	b, _ := os.ReadFile(File())
	out := map[string]string{}
	for line := range strings.SplitSeq(string(b), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return out
}

// Get is a setting, or fallback.
func Get(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv("GITNESS_" + strings.ToUpper(key))); v != "" {
		return v
	}
	if v := read()[key]; v != "" {
		return v
	}
	return fallback
}

// Set writes a setting in the file, which only its owner can read.
func Set(key, value string) error {
	settings := read()
	settings[key] = value
	var b strings.Builder
	for _, k := range Keys {
		if v := settings[k]; v != "" {
			fmt.Fprintf(&b, "%s = %s\n", k, v)
		}
	}
	if err := os.MkdirAll(filepath.Dir(File()), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(File(), []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Chmod(File(), 0o600)
}

// URL is the address of the server.
func URL() string {
	return strings.TrimSuffix(strings.TrimRight(Get("url", "http://localhost:8080"), "/"), "/api/v4")
}

// CliAiAPIKey is the optional key of the web agent and of the MCP server (X-Api-Key); the agent sends it to its MCP
// server too. Blank: no authentication.
func CliAiAPIKey() string { return Get("cli_ai_api_key", "") }

// AgentName is the name that calls the web agent in a comment: !gitness.
func AgentName() string { return Get("web_agent_name", "gitness") }

// CorsOrigins is the origins allowed to call the web agent, none when CORS is off.
func CorsOrigins() []string {
	if v := strings.ToLower(Get("cors_enabled", "false")); v != "true" && v != "1" && v != "yes" && v != "on" {
		return nil
	}
	var origins []string
	if json.Unmarshal([]byte(Get("cors_allowed_origins", `["*"]`)), &origins) != nil {
		return []string{"*"}
	}
	return origins
}
