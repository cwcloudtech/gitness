package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitness-cli/cmd/ai/mcp"

	"github.com/spf13/cobra"
)

// fakeTools serves `issue ls`, which reads, and `issue create`, which writes.
func fakeTools(ran *[]string) *mcp.Client {
	return mcp.Local(mcp.NewServer(func() *cobra.Command {
		root := &cobra.Command{Use: "gitness"}
		root.PersistentFlags().String("output", "", "")
		issue := &cobra.Command{Use: "issue"}
		ls := &cobra.Command{Use: "ls", RunE: func(cmd *cobra.Command, _ []string) error {
			*ran = append(*ran, "ls")
			cmd.Println("1 First")
			return nil
		}}
		create := &cobra.Command{Use: "create", Annotations: map[string]string{mcp.WriteKey: "POST"}, RunE: func(cmd *cobra.Command, _ []string) error {
			title, _ := cmd.Flags().GetString("title")
			*ran = append(*ran, "create "+title)
			cmd.Println("created")
			return nil
		}}
		create.Flags().String("title", "", "")
		issue.AddCommand(ls, create)
		root.AddCommand(issue)
		return root
	}, "test"))
}

// model answers with the replies in turn, and keeps the requests.
func model(t *testing.T, replies ...string) (*httptest.Server, *[]map[string]any) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		got = append(got, body)
		_, _ = w.Write([]byte(replies[len(got)-1]))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// Each API gets the result of the tool that it asked for, in its own format, and the tokens are summed.
func TestToolLoop(t *testing.T) {
	resetAdditionalHeaders(t, "")
	for _, c := range []struct{ provider, ask, end, sent string }{
		{"openai",
			`{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"gitness_issue_ls","arguments":"{}"}}]}}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`,
			`{"choices":[{"message":{"role":"assistant","content":"One issue"}}],"usage":{"prompt_tokens":4,"completion_tokens":5,"total_tokens":9}}`,
			`{"content":"1 First\n","role":"tool","tool_call_id":"c1"}`},
		{"anthropic",
			`{"content":[{"type":"text","text":"Let me see"},{"type":"tool_use","id":"c1","name":"gitness_issue_ls","input":{}}],"usage":{"input_tokens":1,"output_tokens":2}}`,
			`{"content":[{"type":"text","text":"One issue"}],"usage":{"input_tokens":4,"output_tokens":5}}`,
			`{"content":[{"content":"1 First\n","tool_use_id":"c1","type":"tool_result"}],"role":"user"}`},
		{"google",
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"gitness_issue_ls"},"thoughtSignature":"sig"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"totalTokenCount":3}}`,
			`{"candidates":[{"content":{"parts":[{"text":"One issue"}]}}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5,"totalTokenCount":9}}`,
			`{"parts":[{"functionResponse":{"name":"gitness_issue_ls","response":{"result":"1 First\n"}}}],"role":"user"}`},
		{"cwcloud",
			`{"status":"ok","response":"","tool_calls":[{"id":"c1","name":"gitness_issue_ls","args":{}}],"usage":{"prompt":1,"completion":2,"total":3}}`,
			`{"status":"ok","response":["One issue"],"usage":{"prompt":4,"completion":5,"total":9}}`,
			`{"message":"1 First\n","role":"tool","tool_call_id":"c1","tool_name":"gitness_issue_ls"}`},
	} {
		srv, got := model(t, c.ask, c.end)
		var ran []string
		a := &LLMAgent{Tools: fakeTools(&ran), modelName: "m", provider: c.provider, httpClient: srv.Client(), apiKey: "k", providerBaseUrl: srv.URL}
		res, err := a.ProcessConversationWithUsage([]AgentConversationMessage{{"system", "be brief"}, {"user", "my issues?"}}, AgentSettings{MaxTokens: 512})
		if err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		if res.Response != "One issue" || *res.Usage != (TokenUsage{5, 7, 12}) || len(ran) != 1 {
			t.Errorf("%s: %q %+v %v", c.provider, res.Response, *res.Usage, ran)
		}
		second := (*got)[1]
		messages, _ := second["messages"].([]any)
		if c.provider == "google" {
			messages = second["contents"].([]any)
			if b, _ := json.Marshal(messages[1]); !strings.Contains(string(b), `"thoughtSignature":"sig"`) {
				t.Errorf("the signature isn't sent back: %s", b)
			}
		}
		if b, _ := json.Marshal(messages[len(messages)-1]); string(b) != c.sent {
			t.Errorf("%s: sent %s", c.provider, b)
		}
		if b, _ := json.Marshal(second); !strings.Contains(string(b), "be brief") {
			t.Errorf("%s: the system message is lost", c.provider)
		}
	}
}

const askCreate = `{"choices":[{"message":{"tool_calls":[{"id":"c1","type":"function","function":{"name":"gitness_issue_create","arguments":"{\"title\":\"A ` + "`b` <c>" + `\"}"}}]}}]}`

func say(text string) string {
	b, _ := json.Marshal(text)
	return `{"choices":[{"message":{"content":` + string(b) + `}}]}`
}

// A change only runs once the user has said yes to the very call that the previous answer shows.
func TestConfirmation(t *testing.T) {
	resetAdditionalHeaders(t, "")
	var ran []string
	run := func(readOnly bool, confirm func(string) bool, messages []AgentConversationMessage, replies ...string) string {
		srv, _ := model(t, replies...)
		a := &LLMAgent{Tools: fakeTools(&ran), Confirm: confirm, ReadOnly: readOnly, modelName: "m", provider: "openai", httpClient: srv.Client(), apiKey: "k", providerBaseUrl: srv.URL}
		res, err := a.ProcessConversationWithUsage(messages, AgentSettings{})
		if err != nil {
			t.Fatal(err)
		}
		return res.Response
	}
	question := AgentConversationMessage{"user", "create it"}
	first := run(false, nil, []AgentConversationMessage{question}, askCreate, say("It will be created"))
	if len(ran) != 0 || !strings.Contains(first, "```\ngitness_issue_create {\"title\":\"A \\u0060b\\u0060 <c>\"}\n```") {
		t.Fatalf("ran %v, answer %s", ran, first)
	}
	shown := AgentConversationMessage{"assistant", first}
	run(false, nil, []AgentConversationMessage{question, shown, {"user", "no, wait"}}, say("ok"))
	run(false, nil, []AgentConversationMessage{question, {"assistant", first + "\nand more"}, {"user", "yes"}}, say("ok"))
	run(false, nil, []AgentConversationMessage{question, shown, {"user", "and then?"}, {"assistant", "nothing"}, {"user", "yes"}}, say("ok"))
	run(true, nil, []AgentConversationMessage{question, shown, {"user", "yes"}}, say("ok"))
	if last := run(true, nil, []AgentConversationMessage{question}, askCreate, say("I can't")); last != "I can't" || len(ran) != 0 {
		t.Fatalf("ran %v, answer %s", ran, last)
	}
	run(false, nil, []AgentConversationMessage{question, shown, {"user", " Yes. "}}, say("done"))
	if len(ran) != 1 || ran[0] != "create A `b` <c>" {
		t.Fatalf("ran %v", ran)
	}
	run(false, func(string) bool { return false }, []AgentConversationMessage{question}, askCreate, say("ok"))
	if len(ran) != 1 {
		t.Fatalf("ran although refused: %v", ran)
	}
	run(false, func(string) bool { return true }, []AgentConversationMessage{question}, askCreate, say("ok"))
	if len(ran) != 2 {
		t.Fatalf("not run although accepted: %v", ran)
	}
}

// With many tools, the model starts with one that loads the others.
func TestLoadTools(t *testing.T) {
	var tools []mcp.Tool
	for _, g := range []string{"issue", "mr", "job"} {
		for i := range 20 {
			tools = append(tools, mcp.Tool{Name: "gitness_" + g + "_" + string(rune('a'+i))})
		}
	}
	b := newToolbox(&LLMAgent{}, tools)
	if n := len(b.offered()); n != 1 {
		t.Fatalf("%d tools at first", n)
	}
	if out := b.run(t.Context(), call{Name: loadTools, Args: map[string]any{"groups": []any{"mr"}}}); out != "Loaded." || len(b.offered()) != 21 {
		t.Fatalf("%s, %d tools", out, len(b.offered()))
	}
	if n := len(newToolbox(&LLMAgent{}, tools[:20]).offered()); n != 20 {
		t.Fatalf("%d tools of 20", n)
	}
}
