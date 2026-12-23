// Package ai is the agent, its HTTP API and the MCP server.
package ai

import (
	"gitness-cli/cmd/ai/agent"
	"gitness-cli/cmd/ai/mcp"
	webagent "gitness-cli/cmd/ai/web_agent"

	"github.com/spf13/cobra"
)

// New makes `gitness ai`. root makes the tree of commands that the MCP server runs.
func New(root func() *cobra.Command, version string) *cobra.Command {
	cmd := &cobra.Command{Use: "ai", Short: "Ask an AI agent, or give the commands to one (MCP)", Annotations: map[string]string{mcp.LocalKey: ""}}
	cmd.AddCommand(agent.Command(root, version), webagent.Command(root, version), mcp.Command(root, version))
	return cmd
}
