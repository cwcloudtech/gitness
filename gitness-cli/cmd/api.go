package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"gitness-cli/client"
	"gitness-cli/cmd/ai/mcp"
	"gitness-cli/output"

	"github.com/spf13/cobra"
)

func apiCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "api <path>",
		Short: "Send a request to any route of the API",
		Long: `Send a request to any route of the REST API. The path starts after /api/v4, or is a route of gitness starting with /v1/.
{project} is replaced by the project of the command.`,
		Example: `  gitness api /projects/{project}/languages
  gitness api -X POST /projects/42/issues -f title=Hello -f labels=bug
  gitness api --all /projects`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			method, _ := flags.GetString("method")
			fields, _ := flags.GetStringArray("field")
			input, _ := flags.GetString("input")
			all, _ := flags.GetBool("all")
			method = mcp.APIMethod(method, (len(fields) > 0 || input != "") && !all)
			path := args[0]
			if strings.Contains(path, "{project}") {
				p, err := projectOf(cmd)
				if err != nil {
					return err
				}
				path = strings.ReplaceAll(path, "{project}", url.PathEscape(p))
			}
			pairs, err := keyValues(fields)
			if err != nil {
				return err
			}
			if method == "GET" {
				q := url.Values{}
				for _, kv := range pairs {
					q.Add(kv[0], kv[1])
				}
				if all {
					list, err := client.List(path, q, true)
					if err != nil {
						return err
					}
					return output.Print(cmd.OutOrStdout(), list, nil, structured(cmd))
				}
				return raw(cmd, method, client.WithQuery(path, q), nil)
			}
			if input != "" {
				in := io.Reader(os.Stdin)
				if input != "-" {
					f, err := os.Open(input)
					if err != nil {
						return err
					}
					defer f.Close()
					in = f
				}
				return raw(cmd, method, path, in)
			}
			body := client.Object{}
			for _, kv := range pairs {
				body[kv[0]] = fieldValue(kv[1])
			}
			b, _ := json.Marshal(body)
			return raw(cmd, method, path, strings.NewReader(string(b)))
		},
	}
	projectFlag(cmd)
	cmd.Flags().StringP("method", "X", "", "The method (default: GET, or POST with fields)")
	cmd.Flags().StringArrayP("field", "f", nil, "name=value, a parameter (can be repeated). A JSON value is sent as it is")
	cmd.Flags().String("input", "", "The file of the JSON body, - for the standard input")
	_ = cmd.Flags().SetAnnotation("input", localKey, nil)
	cmd.Flags().BoolP("all", "a", false, "Every page of a list")
	markWrite(cmd, "ANY")
	return cmd
}

// fieldValue is a JSON value when the text is one that isn't a string: true, 12, ["a"].
func fieldValue(text string) any {
	var v any
	if json.Unmarshal([]byte(text), &v) == nil {
		if _, isText := v.(string); !isText && v != nil {
			return json.RawMessage(text)
		}
	}
	return text
}

func raw(cmd *cobra.Command, method, path string, body io.Reader) error {
	headers := map[string]string{}
	if body != nil {
		headers["Content-Type"] = "application/json"
	}
	res, err := client.Do(method, path, body, headers)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if !strings.Contains(res.Header.Get("Content-Type"), "json") {
		_, err = io.Copy(cmd.OutOrStdout(), res.Body)
		return err
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), res.Status)
		return nil
	}
	return printJSON(cmd, b)
}
