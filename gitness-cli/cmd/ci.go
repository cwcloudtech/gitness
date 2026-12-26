package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitness-cli/client"
	"gitness-cli/output"

	"github.com/spf13/cobra"
)

var (
	pipelineCols = []string{"ID:id", "Status:status", "Ref:ref", "SHA:sha", "Source:source", "Created:created_at", "Duration:duration", "URL:web_url"}
	jobCols      = []string{"ID:id", "Name:name", "Stage:stage", "Status:status", "Ref:ref", "Duration:duration", "Failure:failure_reason", "Runner:runner.description", "URL:web_url"}
	// pollEvery is the time between two looks at a pipeline or a log. A test shortens it.
	pollEvery = 3 * time.Second
)

// finished tells if a pipeline or a job won't change by itself.
func finished(status string) bool {
	return slices.Contains([]string{"success", "failed", "canceled", "skipped", "manual"}, status)
}

// pause waits before the next look, or returns an error when the user stops the command.
func pause(cmd *cobra.Command) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	select {
	case <-ctx.Done():
		return errors.New("interrupted")
	case <-time.After(pollEvery):
		return nil
	}
}

func pipelineCmd() *cobra.Command {
	const base = "/projects/{project}/pipelines"
	cmd := ops("pipeline", "Manage the pipelines",
		op{use: "ls", short: "List the pipelines", path: base, list: true, cols: pipelineCols[:6],
			fields: []string{"status running, pending, success, failed, canceled, skipped, manual...", "ref The branch or the tag", "sha The commit", "source push, web, schedule, merge_request_event...", "username Who started it"}},
		op{use: "get <id>", short: "Show a pipeline", path: base + "/{id}", cols: pipelineCols},
		op{use: "jobs <id>", short: "List the jobs of a pipeline", path: base + "/{id}/jobs", list: true, cols: jobCols[:7], fields: []string{"scope=scope[] list Only with these statuses"}},
		op{use: "cancel <id>", short: "Cancel a pipeline", method: "POST", path: base + "/{id}/cancel", cols: pipelineCols},
		op{use: "retry <id>", short: "Run the failed jobs of a pipeline again", method: "POST", path: base + "/{id}/retry", cols: pipelineCols},
		op{use: "delete <id>", short: "Delete a pipeline, its logs and its artifacts", method: "DELETE", path: base + "/{id}", done: "Pipeline deleted"},
	)
	run := &cobra.Command{Use: "run", Short: "Run a pipeline (default: on the current branch)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := resolve(cmd, "/projects/{project}/pipeline", nil)
			if err != nil {
				return err
			}
			ref, _ := cmd.Flags().GetString("ref")
			if ref == "" {
				if ref, err = git("symbolic-ref", "--short", "HEAD"); err != nil {
					return errors.New("which branch? Give --ref")
				}
			}
			list, _ := cmd.Flags().GetStringArray("variable")
			pairs, err := keyValues(list)
			if err != nil {
				return err
			}
			variables := []client.Object{}
			for _, kv := range pairs {
				variables = append(variables, client.Object{"key": kv[0], "value": kv[1]})
			}
			return call(cmd, "POST", path, client.Object{"ref": ref, "variables": variables}, pipelineCols, "")
		}}
	projectFlag(run)
	run.Flags().String("ref", "", "The branch or the tag")
	run.Flags().StringArrayP("variable", "V", nil, "KEY=value, a variable of the jobs (can be repeated)")
	markWrite(run, "POST")

	watch := &cobra.Command{Use: "watch [id]", Short: "Follow a pipeline until its end (default: the last one). It fails if the pipeline does", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				path, err := resolve(cmd, base, nil)
				if err != nil {
					return err
				}
				ref, _ := cmd.Flags().GetString("ref")
				q := url.Values{"per_page": {"1"}}
				if ref != "" {
					q.Set("ref", ref)
				}
				list, err := client.List(path, q, false)
				if err != nil {
					return err
				}
				if len(list) == 0 {
					return errors.New("there's no pipeline")
				}
				args = []string{output.Text(output.Field(list[0], "id"))}
			}
			path, err := resolve(cmd, base+"/{id}", args)
			if err != nil {
				return err
			}
			return watchPipeline(cmd, path)
		}}
	projectFlag(watch)
	watch.Flags().String("ref", "", "The last pipeline of this branch or this tag")
	watch.Annotations = map[string]string{localKey: ""}
	cmd.AddCommand(run, watch)
	return cmd
}

// watchPipeline writes the changes of the jobs of a pipeline until it ends.
func watchPipeline(cmd *cobra.Command, path string) error {
	seen := map[string]string{}
	for {
		p, err := client.Get(path) // before the jobs: their last change is then always shown
		if err != nil {
			return err
		}
		jobs, err := client.List(path+"/jobs", url.Values{}, true)
		if err != nil {
			return err
		}
		slices.SortFunc(jobs, func(a, b any) int { return int(number(output.Field(a, "id")) - number(output.Field(b, "id"))) })
		for _, j := range jobs {
			id, status := output.Text(output.Field(j, "id")), output.Text(output.Field(j, "status"))
			if seen[id] != status {
				seen[id] = status
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %-10s %s (%v, %v)\n", time.Now().Format("15:04:05"), status, output.Text(output.Field(j, "name")), output.Field(j, "stage"), id)
			}
		}
		if status := fmt.Sprint(p["status"]); finished(status) {
			fmt.Fprintf(cmd.OutOrStdout(), "Pipeline %v: %s  %v\n", p["id"], status, p["web_url"])
			if status == "failed" || status == "canceled" {
				return fmt.Errorf("the pipeline is %s", status)
			}
			return nil
		}
		if err := pause(cmd); err != nil {
			return err
		}
	}
}

func jobCmd() *cobra.Command {
	const base = "/projects/{project}/jobs"
	cmd := ops("job", "Manage the jobs",
		op{use: "ls", short: "List the jobs of a project", path: base, list: true, cols: jobCols[:7], fields: []string{"scope=scope[] list Only with these statuses"}},
		op{use: "get <id>", short: "Show a job", path: base + "/{id}", cols: jobCols},
		op{use: "retry <id>", short: "Run a job again", method: "POST", path: base + "/{id}/retry", cols: jobCols},
		op{use: "play <id>", short: "Start a manual job", method: "POST", path: base + "/{id}/play", cols: jobCols},
		op{use: "cancel <id>", short: "Cancel a job", method: "POST", path: base + "/{id}/cancel", cols: jobCols},
		op{use: "erase <id>", short: "Delete the log and the artifacts of a job", method: "POST", path: base + "/{id}/erase", cols: jobCols},
	)
	log := &cobra.Command{Use: "log <id>", Short: "Show the log of a job", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolve(cmd, base+"/{id}", args)
			if err != nil {
				return err
			}
			follow, _ := cmd.Flags().GetBool("follow")
			return showLog(cmd, path, follow)
		}}
	projectFlag(log)
	log.Flags().BoolP("follow", "f", false, "Until the end of the job. It fails if the job does")
	_ = log.Flags().SetAnnotation("follow", localKey, nil)

	artifacts := &cobra.Command{Use: "artifacts <id>", Short: "Download the artifacts of a job", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolve(cmd, base+"/{id}/artifacts", args)
			if err != nil {
				return err
			}
			file, _ := cmd.Flags().GetString("file")
			if inside, _ := cmd.Flags().GetString("path"); inside != "" {
				path += "/" + (&url.URL{Path: inside}).EscapedPath()
				if file == "" {
					file = filepath.Base(inside)
				}
			}
			if file == "" {
				file = "artifacts-" + filepath.Base(args[0]) + ".zip"
			}
			res, err := client.Do("GET", path, nil, nil)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if file == "-" {
				_, err = io.Copy(cmd.OutOrStdout(), res.Body)
				return err
			}
			f, err := os.Create(file)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, res.Body)
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %d bytes\n", file, n)
			return nil
		}}
	projectFlag(artifacts)
	artifacts.Flags().StringP("file", "f", "", "The file to write, - for the standard output (default: artifacts-<id>.zip)")
	artifacts.Flags().String("path", "", "Only this file of the archive")
	artifacts.Annotations = map[string]string{localKey: ""}
	cmd.AddCommand(log, artifacts)
	return cmd
}

// sections is the marks of the parts of a log that a web page can fold.
var sections = regexp.MustCompile(`section_(start|end):\d+:[^\r\n]*\r(\x1b\[0K)?`)

// logCut is where the text of a log can be shown: before a section mark that isn't whole.
func logCut(text string) int {
	i := strings.LastIndex(text, "section_")
	if i >= 0 && !strings.ContainsAny(text[i:], "\r\n") {
		return i
	}
	return len(text)
}

func showLog(cmd *cobra.Command, path string, follow bool) error {
	shown := 0
	for {
		job, err := client.Get(path) // before the log: its end is then always shown
		if err != nil {
			return err
		}
		res, err := client.Do("GET", path+"/trace", nil, nil)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return err
		}
		status := fmt.Sprint(job["status"])
		text := string(b[min(shown, len(b)):])
		if follow && !finished(status) {
			text = text[:logCut(text)]
		}
		shown += len(text)
		fmt.Fprint(cmd.OutOrStdout(), sections.ReplaceAllString(text, ""))
		if !follow {
			return nil
		}
		if finished(status) {
			if status == "failed" || status == "canceled" {
				return fmt.Errorf("the job is %s", status)
			}
			return nil
		}
		if err := pause(cmd); err != nil {
			return err
		}
	}
}

// variableOps is the commands of the variables of a route.
func variableOps(base string) []op {
	cols := []string{"Key:key", "Type:variable_type", "Environment:environment_scope", "Protected:protected", "Masked:masked", "Raw:raw", "Vault:vault", "Description:description", "Value:value"}
	fields := []string{"type=variable_type env_var or file", "environment=environment_scope The environments, * by default", "protected bool Only for the protected branches and tags", "masked bool Hidden in the logs", "raw bool Without replacing the $NAME in it", "vault bool The value is a path in Vault, such as /secrets/team/shop:access_key", "description The description"}
	const only = "environment=filter[environment_scope] The environment, when a name has several values"
	return []op{
		{use: "ls", short: "List the variables, without their values", path: base, list: true, cols: cols[:8]},
		{use: "get <key>", short: "Show a variable and its value", path: base + "/{key}", cols: cols, fields: []string{only}},
		{use: "create", short: "Create a variable", method: "POST", path: base, cols: cols[:8], fields: append([]string{"key string* The name", "value string* The value"}, fields...)},
		{use: "update <key>", short: "Change a variable", method: "PUT", path: base + "/{key}", cols: cols[:8], fields: append([]string{"new-key The new name", "value The value, unchanged by default", "only-environment=filter[environment_scope] The environment, when a name has several values"}, fields...)},
		{use: "delete <key>", short: "Delete a variable", method: "DELETE", path: base + "/{key}", done: "Variable deleted", fields: []string{only}},
	}
}

func variableCmd() *cobra.Command {
	cmd := ops("variable", "Manage the CI/CD variables of a project", variableOps("/projects/{project}/variables")...)
	cmd.AddCommand(ops("group", "Manage the CI/CD variables of a group", variableOps("/groups/{group}/variables")...))
	return cmd
}

func skillCmd() *cobra.Command {
	const (
		base    = "/v1/projects/{project}/skills"
		groups  = "/v1/groups/{group}/skills"
		name    = "name The name: lowercase letters, digits and hyphens"
		about   = "description When the agents should use it"
		content = "content The text, in Markdown. A whole SKILL.md gives the name and the description too"
		config  = "config A new pollen.yaml, the one of the repository by default"
	)
	commit := []string{"branch The branch of the commit (default: the default one). A new one starts from there", "message=commit_message The message of the commit"}
	cols := []string{"Name:name", "Description:description", "Path:path", "Source:source", "Error:error"}
	groupCols := []string{"Name:name", "Description:description", "Group:group", "Updated:updated_at"}
	cmd := ops("skill", "Manage the skills which a project gives to the AI agents",
		op{use: "ls", short: "List the skills of the repository", path: base, list: true, cols: cols, fields: []string{"ref The branch, the tag or the commit"}},
		op{use: "get <name>", short: "Show a skill and its text", path: base + "/{name}", cols: append(cols[:5:5], "Text:content"), fields: []string{"ref The branch, the tag or the commit"}},
		op{use: "create", short: "Write a skill in the repository, with the links to it for every agent", method: "POST", path: base, cols: cols, fields: append([]string{name, about, content}, commit...)},
		op{use: "update <name>", short: "Change a skill", method: "PUT", path: base + "/{name}", cols: cols, fields: append([]string{"new-name=name The new name", about, content}, commit...)},
		op{use: "delete <name>", short: "Delete a skill and the links to it", method: "DELETE", path: base + "/{name}", done: "Skill deleted", fields: commit},
		op{use: "sync", short: "Install or update the skills of pollen.yaml and of the groups of the project", method: "POST", path: "/v1/projects/{project}/skills-sync", cols: []string{"Commit:commit_id", "Skills:skills"}, fields: append([]string{config}, commit...)},
		op{use: "config", short: "Show the pollen.yaml of the repository", path: "/v1/projects/{project}/skills-config", cols: []string{"Path:path", "Text:content"}, fields: []string{"ref The branch, the tag or the commit"}},
	)
	cmd.AddCommand(ops("group", "Manage the skills which a group gives to its new projects",
		op{use: "ls", short: "List the skills of the group and of those above", path: groups, list: true, cols: groupCols},
		op{use: "get <name>", short: "Show a skill and its text", path: groups + "/{name}", cols: append(groupCols[:4:4], "Text:content")},
		op{use: "create", short: "Create a skill", method: "POST", path: groups, cols: groupCols, fields: []string{name, about, content}},
		op{use: "update <name>", short: "Change a skill", method: "PUT", path: groups + "/{name}", cols: groupCols, fields: []string{"new-name=name The new name", about, content}},
		op{use: "delete <name>", short: "Delete a skill", method: "DELETE", path: groups + "/{name}", done: "Skill deleted"},
		op{use: "config", short: "Show the pollen.yaml of the new projects", path: "/v1/groups/{group}/skills-config", cols: []string{"Group:group", "Text:content"}},
		op{use: "configure", short: "Change the pollen.yaml of the new projects", method: "PUT", path: "/v1/groups/{group}/skills-config", cols: []string{"Group:group", "Text:content"}, fields: []string{"content string* The text"}},
	))
	return cmd
}

var (
	runnerCols    = []string{"ID:id", "Description:description", "Type:runner_type", "Status:status", "Paused:paused", "Online:online", "Tags:tag_list", "Untagged:run_untagged", "Token:token"}
	runnerFilters = []string{"type instance_type, group_type or project_type", "status online, offline, stale or never_contacted", "paused bool The paused ones or not", "tags=tag_list list Only with all these tags", "version-prefix The beginning of their version", "creator-username Who created them", "search Part of the description or of the name"}
	runnerFields  = []string{"description The description", "tags=tag_list list The tags of the jobs it takes", "run-untagged bool Takes the jobs without a tag too", "locked bool Only for its projects", "access-level not_protected or ref_protected", "maximum-timeout int The longest job, in seconds"}
	runnerNew     = append([]string{"paused bool Takes no job for now"}, runnerFields...)
)

// runnerOps is the commands of a runner known by its id.
func runnerOps() []op {
	return []op{
		{use: "get <id>", short: "Show a runner", path: "/runners/{id}", cols: runnerCols[:8]},
		{use: "jobs <id>", short: "List the jobs of a runner", path: "/runners/{id}/jobs", list: true, cols: jobCols[:7], fields: []string{"status running, success, failed or canceled"}},
		{use: "update <id>", short: "Change a runner", method: "PUT", path: "/runners/{id}", cols: runnerCols[:8], fields: runnerFields},
		{use: "pause <id>", short: "Stop giving jobs to a runner", method: "PUT", path: "/runners/{id}", cols: runnerCols[:8], fixed: client.Object{"paused": true}},
		{use: "resume <id>", short: "Give jobs to a runner again", method: "PUT", path: "/runners/{id}", cols: runnerCols[:8], fixed: client.Object{"paused": false}},
		{use: "delete <id>", short: "Delete a runner", method: "DELETE", path: "/runners/{id}", done: "Runner deleted"},
	}
}

func runnerCmd() *cobra.Command {
	cols := runnerCols[:6]
	return ops("runner", "Manage the runners of your projects and of your groups", append([]op{
		{use: "ls", short: "List the runners you own", path: "/runners", list: true, cols: cols, fields: runnerFilters},
		{use: "project", short: "List the runners of a project", path: "/projects/{project}/runners", list: true, cols: cols, fields: runnerFilters},
		{use: "group", short: "List the runners of a group", path: "/groups/{group}/runners", list: true, cols: cols, fields: runnerFilters},
		{use: "create", short: "Create a runner: its token (glrt-...) is only shown once", method: "POST", path: "/user/runners", cols: []string{"ID:id", "Token:token"},
			fields: append([]string{"type=runner_type string* group_type or project_type", "group-id int The id of the group", "project-id int The id of the project"}, runnerNew...)},
		{use: "assign", short: "Give a project runner to one more project", method: "POST", path: "/projects/{project}/runners", cols: runnerCols[:2], fields: []string{"runner-id int* The id of the runner"}},
		{use: "unassign <id>", short: "Take a runner from a project", method: "DELETE", path: "/projects/{project}/runners/{id}", done: "Runner taken from the project"},
		{use: "assign-group", short: "Give a group runner to one more group", method: "POST", path: "/v1/groups/{group}/runners", cols: runnerCols[:2], fields: []string{"runner-id int* The id of the runner"}},
		{use: "unassign-group <id>", short: "Take a runner from a group", method: "DELETE", path: "/v1/groups/{group}/runners/{id}", done: "Runner taken from the group"},
	}, runnerOps()...)...)
}

func scheduleCmd() *cobra.Command {
	const base = "/projects/{project}/pipeline_schedules"
	cols := []string{"ID:id", "Description:description", "Ref:ref", "Cron:cron", "Timezone:cron_timezone", "Active:active", "Next run:next_run_at", "Owner:owner.username"}
	return ops("schedule", "Manage the scheduled pipelines",
		op{use: "ls", short: "List the schedules", path: base, list: true, cols: cols, fields: []string{"scope active or inactive"}},
		op{use: "get <id>", short: "Show a schedule", path: base + "/{id}", cols: cols},
		op{use: "create", short: "Create a schedule", method: "POST", path: base, cols: cols,
			fields: []string{"description string* The description", "ref string* The branch or the tag", "cron string* When, as 0 1 * * *", "timezone=cron_timezone The time zone, UTC by default", "active bool Enabled, which is the default"}},
		op{use: "update <id>", short: "Change a schedule", method: "PUT", path: base + "/{id}", cols: cols,
			fields: []string{"description The description", "ref The branch or the tag", "cron When, as 0 1 * * *", "timezone=cron_timezone The time zone", "active bool Enabled"}},
		op{use: "run <id>", short: "Run a schedule now", method: "POST", path: base + "/{id}/play", done: "Pipeline started"},
		op{use: "take-ownership <id>", short: "Become the owner of a schedule", method: "POST", path: base + "/{id}/take_ownership", cols: cols},
		op{use: "delete <id>", short: "Delete a schedule", method: "DELETE", path: base + "/{id}", done: "Schedule deleted"},
	)
}
