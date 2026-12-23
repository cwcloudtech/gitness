package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gitness-cli/cmd/ai/mcp"
	"gitness-cli/config"

	"github.com/spf13/cobra"
)

// Flags adds --server, --model and --provider, and gives what makes the agent from them.
func Flags(cmd *cobra.Command, root func() *cobra.Command, version string) func() *LLMAgent {
	server := cmd.Flags().StringP("server", "s", "", "The address of an MCP server, e.g. http://127.0.0.1:8080/mcp (default: the commands of this CLI, without any server)")
	model := cmd.Flags().StringP("model", "m", "", "The model (default: default_ai_model, else the one of the provider)")
	provider := cmd.Flags().String("provider", "", "The provider: "+ProviderNames+" (default: default_ai_provider, else openai)")
	return func() *LLMAgent {
		if *model == "" {
			*model = config.Get("default_ai_model", "")
		}
		if *provider == "" {
			*provider = config.Get("default_ai_provider", "openai")
		}
		a := NewLLMAgent(*server, *model, *provider)
		if a.Tools == nil {
			a.Tools = mcp.Local(mcp.NewServer(root, version))
		}
		return a
	}
}

// Name is the model and its provider.
func (agent *LLMAgent) Name() string { return agent.modelName + " (" + agent.provider + ")" }

// Command is `gitness ai agent`.
func Command(root func() *cobra.Command, version string) *cobra.Command {
	var prompt string
	var interactive, accept bool
	cmd := &cobra.Command{Use: "agent", Short: "Ask an AI agent that uses the commands of this CLI",
		Long: `Ask an AI agent that uses the commands of this CLI.
It asks before each change. When nobody can answer (a script), the changes are refused without --yes.`,
		Args: cobra.NoArgs}
	newAgent := Flags(cmd, root, version)
	cmd.Flags().StringVarP(&prompt, "prompt", "p", "", "What to ask")
	cmd.Flags().BoolVarP(&interactive, "interactive", "i", false, "Keep talking")
	cmd.Flags().BoolVarP(&accept, "yes", "y", false, "Accept every change without asking")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if strings.TrimSpace(prompt) == "" && !interactive {
			return errors.New("what to ask? Give --prompt or --interactive")
		}
		agent := newAgent()
		in := bufio.NewReader(cmd.InOrStdin())
		agent.Confirm = confirmation(in, cmd.ErrOrStderr(), accept, terminal(cmd.InOrStdin()))
		fmt.Fprintln(cmd.ErrOrStderr(), "Model:", agent.Name())
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		var history []AgentConversationMessage
		ask := func(text string) error {
			history = append(history, AgentConversationMessage{"user", text})
			result, err := agent.Process(ctx, history, AgentSettings{})
			if err != nil {
				history = history[:len(history)-1]
				return err
			}
			history = append(history, AgentConversationMessage{"assistant", result.Response})
			fmt.Fprintln(cmd.OutOrStdout(), result.Response)
			return nil
		}
		if strings.TrimSpace(prompt) != "" {
			if err := ask(prompt); err != nil {
				printProviderErrorDetails(cmd.ErrOrStderr(), err)
				if !interactive {
					return err
				}
				fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
			}
		}
		for interactive {
			fmt.Fprint(cmd.ErrOrStderr(), "> ")
			line, err := in.ReadString('\n')
			switch text := strings.TrimSpace(line); {
			case text == "exit" || text == "quit" || text == "" && err != nil:
				return nil
			case text != "":
				if err := ask(text); err != nil {
					printProviderErrorDetails(cmd.ErrOrStderr(), err)
					fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
				}
			}
		}
		return nil
	}
	return cmd
}

func terminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// confirmation asks before a change. Nobody can answer without a terminal: it's then refused.
func confirmation(in *bufio.Reader, out io.Writer, accept, terminal bool) func(string) bool {
	return func(call string) bool {
		if accept {
			fmt.Fprintln(out, "Running", call)
			return true
		}
		if !terminal {
			fmt.Fprintln(out, "Refused, without --yes:", call)
			return false
		}
		fmt.Fprintf(out, "Run %s? [y/N] ", call)
		line, err := in.ReadString('\n')
		if err != nil {
			fmt.Fprintln(out, "refused, nobody answered (--yes accepts every change)")
			return false
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes"
	}
}

// printProviderErrorDetails shows how to reproduce the failure of a provider, without the secrets.
func printProviderErrorDetails(w io.Writer, err error) {
	var failure *ProviderError
	if errors.As(err, &failure) {
		fmt.Fprint(w, FormatProviderErrorDetails(failure))
	}
}
