package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gitness-cli/config"
	"gitness-cli/utils"
)

// Client calls an MCP server.
type Client struct {
	send func(ctx context.Context, body []byte) ([]byte, error)
	id   int
}

// Local calls a server of this process.
func Local(s *Server) *Client {
	return &Client{send: func(ctx context.Context, body []byte) ([]byte, error) {
		out := s.handle(ctx, body)
		if out == nil {
			return nil, nil
		}
		return json.Marshal(out)
	}}
}

// Dial calls the server of an address, with the key of the CLI.
func Dial(address string) *Client {
	http1 := &http.Client{Timeout: 10 * time.Minute}
	session := ""
	return &Client{send: func(ctx context.Context, body []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if key := config.CliAiAPIKey(); key != "" {
			req.Header.Set(utils.APIKeyHeader, key)
		}
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		res, err := http1.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		if res.StatusCode >= 300 {
			return nil, fmt.Errorf("the MCP server answered %s: %s", res.Status, strings.TrimSpace(string(b)))
		}
		if s := res.Header.Get("Mcp-Session-Id"); s != "" {
			session = s
		}
		if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			return lastEvent(b), nil
		}
		return b, nil
	}}
}

// lastEvent is the data of the last event of a stream: the answer, after the notifications.
func lastEvent(stream []byte) []byte {
	var last []byte
	for _, event := range strings.Split(strings.ReplaceAll(string(stream), "\r\n", "\n"), "\n\n") {
		var data []string
		for line := range strings.SplitSeq(event, "\n") {
			if d, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(d, " "))
			}
		}
		if len(data) > 0 {
			last = []byte(strings.Join(data, "\n"))
		}
	}
	return last
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	c.id++
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	if err != nil {
		return err
	}
	b, err := c.send(ctx, body)
	if err != nil {
		return err
	}
	var answer struct {
		Result json.RawMessage
		Error  *rpcError
	}
	if err := json.Unmarshal(b, &answer); err != nil {
		return fmt.Errorf("the MCP server doesn't speak JSON: %w", err)
	}
	if answer.Error != nil {
		return errors.New(answer.Error.Message)
	}
	return json.Unmarshal(answer.Result, out)
}

// Start opens the conversation and gives the instructions of the server.
func (c *Client) Start(ctx context.Context) (string, error) {
	var out struct{ Instructions string }
	err := c.call(ctx, "initialize", map[string]any{"protocolVersion": protocols[0], "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "gitness-agent", "version": "1"}}, &out)
	if err != nil {
		return "", err
	}
	_, err = c.send(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	return out.Instructions, err
}

// List gives the tools of the server.
func (c *Client) List(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	params := map[string]any{}
	for {
		var out struct {
			Tools      []Tool
			NextCursor string
		}
		if err := c.call(ctx, "tools/list", params, &out); err != nil {
			return nil, err
		}
		tools = append(tools, out.Tools...)
		if out.NextCursor == "" {
			return tools, nil
		}
		params["cursor"] = out.NextCursor
	}
}

// Call runs a tool. The text of a failed command starts with what it wrote, then says the error.
func (c *Client) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	var out struct{ Content []struct{ Text string } }
	if args == nil {
		args = map[string]any{}
	}
	if err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &out); err != nil {
		return "", err
	}
	var texts []string
	for _, content := range out.Content {
		texts = append(texts, content.Text)
	}
	return strings.Join(texts, "\n"), nil
}
