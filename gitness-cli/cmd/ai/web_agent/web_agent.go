// Package webagent is the HTTP API of the agent.
package webagent

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"gitness-cli/client"
	"gitness-cli/cmd/ai/agent"
	"gitness-cli/config"
	"gitness-cli/utils"

	"github.com/spf13/cobra"
)

type object = map[string]any

const maxBody = 10 << 20

// processor answers a conversation: the agent, or a fake one in the tests.
type processor interface {
	ProcessConversationWithUsage([]agent.AgentConversationMessage, agent.AgentSettings) (*agent.ConversationResult, error)
}

// Command is `gitness ai web-agent`.
func Command(root func() *cobra.Command, version string) *cobra.Command {
	var address string
	var port int
	cmd := &cobra.Command{Use: "web-agent", Short: "Start the HTTP API of the agent", Args: cobra.NoArgs,
		Long: `Start the HTTP API of the agent:
  POST /        {"message": "..."} or {"messages": [{"role": "user", "message": "..."}]}
  POST /gitlab  the webhook of the comments: "!gitness <question>" in an issue or in a merge request, answered without changing anything else
  GET  /health
A change waits for the user: the answer shows it, and the next message has to be "yes".
With GITNESS_CLI_AI_API_KEY, the clients need this key in the X-Api-Key header (or as a Bearer).`}
	newAgent := agent.Flags(cmd, root, version)
	cmd.Flags().StringVarP(&address, "address", "a", "127.0.0.1", "The address to listen on")
	cmd.Flags().IntVarP(&port, "port", "p", 8081, "The port")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		chat, comments := newAgent(), newAgent()
		comments.ReadOnly = true // anyone who can comment would write with the token of the agent
		addr := fmt.Sprintf("%s:%d", address, port)
		fmt.Fprintf(cmd.OutOrStdout(), "Model: %s\nWeb agent on http://%s\n", chat.Name(), addr)
		if config.CliAiAPIKey() != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "API key required (%s header)\n", utils.APIKeyHeader)
		}
		return http.ListenAndServe(addr, handler(chat, comments))
	}
	return cmd
}

func handler(chat, comments processor) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		utils.WriteJSON(w, http.StatusOK, object{"status": "ok"})
	})
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) { answer(w, r, chat) })
	mux.HandleFunc("/gitlab", func(w http.ResponseWriter, r *http.Request) { comment(w, r, comments) })
	open := []string{"/health"}
	if config.Get("webhook_secret", "") != "" { // the webhook then has its own authentication
		open = append(open, "/gitlab")
	}
	out := utils.APIKeyMiddleware(mux, config.CliAiAPIKey(), open...)
	if origins := config.CorsOrigins(); origins != nil {
		out = utils.CorsMiddleware(out, origins)
	}
	return out
}

func fail(w http.ResponseWriter, code int, message string) {
	utils.WriteJSON(w, code, object{"status": "error", "message": message, "usage": object{}})
}

func readJSON(w http.ResponseWriter, r *http.Request, in any) bool {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	// A web page can only send another type after a preflight, which CORS answers.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fail(w, http.StatusUnsupportedMediaType, "the Content-Type must be application/json")
		return false
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(in) != nil {
		fail(w, http.StatusBadRequest, "invalid JSON payload")
		return false
	}
	return true
}

func answer(w http.ResponseWriter, r *http.Request, p processor) {
	var in struct {
		Settings struct {
			MaxTokens int `json:"max_tokens"`
		}
		Message  string
		Messages []agent.AgentConversationMessage
	}
	if !readJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Message) != "" {
		in.Messages = append(in.Messages, agent.AgentConversationMessage{Role: "user", Message: in.Message})
	}
	if len(in.Messages) == 0 {
		fail(w, http.StatusBadRequest, "either message or messages is required")
		return
	}
	result, err := p.ProcessConversationWithUsage(in.Messages, agent.AgentSettings{MaxTokens: in.Settings.MaxTokens})
	if err != nil {
		writeError(w, err)
		return
	}
	usage := object{}
	if u := result.Usage; u != nil {
		usage = object{"total": u.Total, "prompt": u.Prompt, "completion": u.Completion}
	}
	utils.WriteJSON(w, http.StatusOK, object{"status": "ok", "message": result.Response, "usage": usage})
}

// writeError answers 502 with what's needed to reproduce the failure of a provider, without the secrets, else 500.
func writeError(w http.ResponseWriter, err error) {
	var failure *agent.ProviderError
	if !errors.As(err, &failure) {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	upstream := object{"endpoint": failure.Endpoint, "step": failure.Step, "body": failure.Body}
	if failure.HTTPCode != 0 {
		upstream["http_code"] = failure.HTTPCode
	}
	out := object{"status": "ko", "message": err.Error(), "usage": object{}, "upstream": upstream}
	if failure.Request != nil {
		out["request"] = failure.Request
	}
	if failure.TokenRequest != nil {
		out["token_request"] = failure.TokenRequest
	}
	utils.WriteJSON(w, http.StatusBadGateway, out)
}

type thread struct {
	IID   int
	Title string
}

type noteEvent struct {
	Kind         string `json:"object_kind"`
	Project      struct{ ID int }
	Issue        *thread
	MergeRequest *thread `json:"merge_request"`
	User         struct{ Username string }
	Attributes   struct{ Note string } `json:"object_attributes"`
}

const signature = "_Answered by "

// question is the text after the name of the agent, in a comment that starts with it.
func (e noteEvent) question(name string) (string, bool) {
	text, ok := strings.CutPrefix(strings.TrimSpace(e.Attributes.Note), "!"+name)
	if !ok || e.Kind != "note" || e.Project.ID == 0 || strings.Contains(text, signature) || text != "" && !strings.ContainsAny(text[:1], " \t\r\n") {
		return "", false
	}
	return strings.TrimSpace(text), true
}

func comment(w http.ResponseWriter, r *http.Request, p processor) {
	secret := config.Get("webhook_secret", "")
	if secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gitlab-Token")), []byte(secret)) != 1 {
		fail(w, http.StatusUnauthorized, "invalid webhook token")
		return
	}
	var e noteEvent
	if !readJSON(w, r, &e) {
		return
	}
	name := config.AgentName()
	question, ok := e.question(name)
	kind, on := "issues", e.Issue
	if e.MergeRequest != nil {
		kind, on = "merge_requests", e.MergeRequest
	}
	if !ok || on == nil || on.IID == 0 {
		utils.WriteJSON(w, http.StatusOK, object{"status": "ignored", "reason": "not a question for !" + name + " in an issue or in a merge request"})
		return
	}
	reply := "Usage: `!" + name + " <question>`"
	if question != "" {
		prompt := fmt.Sprintf("Answer a comment of @%s on %s %d (%q) of project %d. Write only the answer, which is posted as a comment.\n\nThe comment:\n%s",
			e.User.Username, strings.TrimSuffix(strings.ReplaceAll(kind, "_", " "), "s"), on.IID, on.Title, e.Project.ID, question)
		result, err := p.ProcessConversationWithUsage([]agent.AgentConversationMessage{{Role: "user", Message: prompt}}, agent.AgentSettings{})
		if err != nil {
			writeError(w, err)
			return
		}
		reply = result.Response
	}
	path := fmt.Sprintf("/projects/%d/%s/%d/notes", e.Project.ID, kind, on.IID)
	if _, _, err := client.Call("POST", path, object{"body": reply + "\n\n" + signature + name + "_"}); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	utils.WriteJSON(w, http.StatusOK, object{"status": "ok"})
}
