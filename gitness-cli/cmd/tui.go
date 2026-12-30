package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"gitness-cli/client"
	"gitness-cli/config"
	"gitness-cli/output"
	"gitness-cli/tui"

	"github.com/spf13/cobra"
)

// tuiCmd opens the interface: the groups and the projects, then all that a project has.
func tuiCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tui [project]",
		Short: "Open the interface in the terminal: groups, projects, files, commits, merge requests, pipelines...",
		Long: `Open the interface in the terminal, to go through the groups and the projects as in k9s.
It begins in the project given, else in the one of the current git repository, else with the list of the projects.
? shows the keys, and : runs any other command. e changes a file in $VISUAL or $EDITOR (in an editor of the page in the browser), then commits it.
With the token of an administrator, it shows all the groups, the projects, the runners and the users.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := tuiConfig(version)
			if err != nil {
				return err
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			} else {
				name, _ = projectOf(cmd)
			}
			if name != "" {
				p, err := client.Get(projectPathOf(name))
				if err != nil && len(args) > 0 {
					return fmt.Errorf("project %s: %w", name, err)
				}
				if err == nil {
					cfg.Scope, cfg.Start = projectScope(tui.Scope{}, p), "project"
				}
			}
			return tui.Run(cfg)
		},
	}
	cmd.Annotations = map[string]string{localKey: ""}
	return cmd
}

func tuiConfig(version string) (tui.Config, error) {
	user, err := client.Get("/user")
	if err != nil {
		return tui.Config{}, fmt.Errorf("%s: %w", config.URL(), err)
	}
	program, err := executable()
	if err != nil {
		return tui.Config{}, err
	}
	admin, _ := user["is_admin"].(bool)
	skip := func(name string) bool {
		top, _, _ := strings.Cut(name, " ")
		return top == "tui" || name == "ai mcp" || name == "ai web-agent" || top == "admin" && !admin
	}
	terminal := func(name string) bool {
		top, _, _ := strings.Cut(name, " ")
		return top == "configure" || top == "scion" || top == "ai" || name == "pipeline watch"
	}
	return tui.Config{
		Name: "gitness", Version: version, Server: config.URL(), User: output.Text(user["username"]), Admin: admin,
		Views: tuiViews(admin), Home: "projects", Scope: tui.Scope{},
		Space: "group", SpaceOf: path.Base,
		Spaces: func() ([]string, error) {
			page, err := groupPage(admin)(tui.Query{Scope: tui.Scope{"top": "yes"}, Page: 1})
			var names []string
			for _, r := range page.Rows {
				names = append(names, r.ID)
			}
			return names, err
		},
		Commands: tui.Commands(New(version), skip, terminal), Prefill: tuiPrefill, Program: program,
	}, nil
}

// tuiPrefill fills a command with where one is: the project, the group, and the line for the commands about it.
func tuiPrefill(c tui.Command, view string, scope tui.Scope, row *tui.Row) map[string]string {
	out := map[string]string{"project": scope["project"], "group": scope["group"]}
	if c.Path[len(c.Path)-1] == "create" { // the line isn't what is created
		row = nil
	}
	if row != nil && c.Path[0] == strings.TrimSuffix(strings.TrimSuffix(view, "s"), "e") || row != nil && c.Path[0] == strings.TrimSuffix(view, "s") {
		for _, f := range c.Fields {
			if f.Required {
				out[f.Name] = row.ID // the first argument
				break
			}
		}
	}
	switch c.Name() {
	case "branch create", "tag create", "pipeline run", "commit ls", "commit contributors", "commit count":
		out["ref"] = scope["ref"]
	}
	return out
}

func projectPathOf(project string) string { return "/projects/" + url.PathEscape(project) }

func inProject(scope tui.Scope, rest string) string { return projectPathOf(scope["project"]) + rest }

// projectScope goes in a project, on its default branch.
func projectScope(scope tui.Scope, p client.Object) tui.Scope {
	return scope.With("project", output.Text(p["path_with_namespace"]), "ref", output.Text(p["default_branch"]), "path", "", "author", "", "pipeline", "")
}

// loader reads a list of the API. id is the field which names a line, columns the fields of the cells.
func loader(address func(tui.Query) (string, url.Values), id string, columns ...string) func(tui.Query) (tui.Page, error) {
	return func(q tui.Query) (tui.Page, error) {
		where, values := address(q)
		if values == nil {
			values = url.Values{}
		}
		values.Set("page", fmt.Sprint(q.Page))
		values.Set("per_page", "100")
		if q.Search != "" {
			values.Set("search", q.Search)
		}
		out, header, err := client.Call("GET", client.WithQuery(where, values), nil)
		if err != nil {
			return tui.Page{}, err
		}
		list, _ := out.([]any)
		page := tui.Page{More: header.Get("X-Next-Page") != "" && len(list) > 0}
		for _, item := range list {
			r := tui.Row{ID: output.Text(output.Field(item, id)), Object: item}
			for _, c := range columns {
				r.Cells = append(r.Cells, cellText(output.Text(output.Field(item, c))))
			}
			page.Rows = append(page.Rows, r)
		}
		return page, nil
	}
}

// cellText shortens the dates, in the time of the user.
func cellText(s string) string {
	if len(s) >= 20 && s[4] == '-' && s[10] == 'T' {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Local().Format("2006-01-02 15:04")
		}
	}
	return s
}

func at(rest string, pairs ...string) func(tui.Query) (string, url.Values) {
	return func(q tui.Query) (string, url.Values) {
		values := url.Values{}
		for i := 0; i+1 < len(pairs); i += 2 {
			values.Set(pairs[i], pairs[i+1])
		}
		return inProject(q.Scope, rest), values
	}
}

func groupPage(admin bool) func(tui.Query) (tui.Page, error) {
	return loader(func(q tui.Query) (string, url.Values) {
		values := url.Values{"order_by": {"path"}, "sort": {"asc"}}
		if q.Scope["top"] != "" {
			values.Set("top_level_only", "true")
		}
		if !admin && q.Scope["all"] == "" {
			values.Set("min_access_level", "10")
		}
		return "/groups", values
	}, "full_path", "full_path", "name", "visibility", "description")
}

func projectPage(admin bool) func(tui.Query) (tui.Page, error) {
	return loader(func(q tui.Query) (string, url.Values) {
		values := url.Values{"order_by": {"last_activity_at"}, "sort": {"desc"}}
		if g := q.Scope["group"]; g != "" {
			values.Set("include_subgroups", "true")
			return "/groups/" + url.PathEscape(g) + "/projects", values
		}
		if !admin && q.Scope["all"] == "" {
			values.Set("membership", "true")
		}
		return "/projects", values
	}, "path_with_namespace", "path_with_namespace", "visibility", "default_branch", "last_activity_at", "description")
}

// goTo opens a view of the project under the cursor.
func goTo(key, label, view string) tui.Action {
	return tui.Action{Key: key, Label: label, Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
		return tui.Step{View: view, Scope: projectScope(s, r.Object.(client.Object))}, nil
	}}
}

// runCommand asks a command of the CLI.
func runCommand(key string, f int, label, name string, always bool) tui.Action {
	return tui.Action{Key: key, F: f, Label: label, Always: always, Run: func(tui.Scope, tui.Row, map[string]string) (tui.Step, error) {
		return tui.Step{Command: name}, nil
	}}
}

// request sends a request about a line: %s is its id.
func request(key string, f int, label, method, address, done, ask string, body client.Object) tui.Action {
	a := tui.Action{Key: key, F: f, Label: label, Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
		where := fmt.Sprintf(address, url.PathEscape(r.ID))
		if !strings.HasPrefix(address, "/projects/") && !strings.HasPrefix(address, "/groups/") {
			where = inProject(s, where)
		}
		var in any
		if method != "DELETE" {
			in = client.Object{}
			if body != nil {
				in = body
			}
		}
		_, _, err := client.Call(method, where, in)
		return tui.Step{Message: done, Reload: true}, err
	}}
	if ask != "" {
		a.Ask = func(_ tui.Scope, r tui.Row) string { return fmt.Sprintf(ask, r.ID) }
	}
	return a
}

// typed makes an action ask the name of what it destroys.
func typed(a tui.Action) tui.Action {
	a.Word = func(_ tui.Scope, r tui.Row) string { return r.ID }
	return a
}

func tuiViews(admin bool) []tui.View {
	everything := func(view string) tui.Action {
		return tui.Action{Key: "a", Label: "Mine / all visible", Always: true, Run: func(s tui.Scope, _ tui.Row, _ map[string]string) (tui.Step, error) {
			all := "yes"
			if s["all"] != "" {
				all = ""
			}
			return tui.Step{View: view, Scope: s.With("all", all), Replace: true}, nil
		}}
	}
	groups := tui.View{Name: "groups", Aliases: []string{"group", "g", "ns"}, Short: "The groups", Columns: []string{"Path", "Name", "Visibility", "Description"},
		Gives: "group", Search: true, Load: groupPage(admin),
		Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
			return tui.Step{View: "projects", Scope: s.With("group", r.ID)}, nil
		},
		Actions: []tui.Action{
			runCommand("n", 7, "New group", "group create", true),
			typed(request("D", 8, "Delete", "DELETE", "/groups/%s", "Group deleted", "Delete the group %s and all its projects?", nil)),
		}}
	projects := tui.View{Name: "projects", Aliases: []string{"project-list", "p"}, Short: "The projects, of all the groups or of one", Columns: []string{"Path", "Visibility", "Branch", "Last activity", "Description"},
		Gives: "project", Spaced: true, Search: true, Load: projectPage(admin),
		Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
			return tui.Step{View: "project", Scope: projectScope(s, r.Object.(client.Object))}, nil
		},
		Actions: []tui.Action{
			goTo("f", "Files", "files"), goTo("c", "Commits", "commits"), goTo("u", "Contributors", "contributors"), goTo("b", "Branches", "branches"),
			goTo("m", "Merge requests", "mrs"), goTo("i", "Issues", "issues"), goTo("l", "Pipelines", "pipelines"),
			runCommand("n", 7, "New project", "project create", true),
			typed(request("D", 8, "Delete", "DELETE", "/projects/%s", "Project deleted", "Delete the project %s?", nil)),
		}}
	if !admin { // an administrator sees everything
		groups.Actions = append(groups.Actions, everything("groups"))
		projects.Actions = append(projects.Actions, everything("projects"))
	}
	needs := []string{"project"}
	views := []tui.View{groups, projects, {Name: "project", Short: "What a project has", Columns: []string{"Name", "What"}, Needs: needs}}

	views = append(views, repositoryViews(needs)...)
	views = append(views, workViews(needs, admin)...)
	if admin {
		views = append(views, tui.View{Name: "users", Aliases: []string{"user"}, Short: "The users (administrators)", Columns: []string{"ID", "Username", "Name", "State", "Admin", "Email", "Last activity"}, Search: true,
			Load: loader(func(tui.Query) (string, url.Values) { return "/users", nil }, "id", "id", "username", "name", "state", "is_admin", "email", "last_activity_on")})
	}
	views[2].Load = func(tui.Query) (tui.Page, error) {
		var page tui.Page
		for _, v := range views {
			if slices.Equal(v.Needs, needs) && v.Name != "project" {
				page.Rows = append(page.Rows, tui.Row{ID: v.Name, Cells: []string{v.Name, v.Short}})
			}
		}
		return page, nil
	}
	views[2].Open = func(s tui.Scope, r tui.Row) (tui.Step, error) { return tui.Step{View: r.ID, Scope: s}, nil }
	return views
}

// repositoryViews is the files, the commits and those who wrote them.
func repositoryViews(needs []string) []tui.View {
	atRef := func(view string) func(tui.Scope, tui.Row) (tui.Step, error) {
		return func(s tui.Scope, r tui.Row) (tui.Step, error) {
			return tui.Step{View: view, Scope: s.With("ref", r.ID, "path", "", "author", "")}, nil
		}
	}
	filesAt := tui.Action{Key: "f", Label: "Files", Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) { return atRef("files")(s, r) }}
	commitsAt := tui.Action{Key: "c", Label: "Commits", Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) { return atRef("commits")(s, r) }}
	return []tui.View{
		{Name: "files", Aliases: []string{"file", "f"}, Short: "The files: read, change, add, delete", Columns: []string{"Name", "Type"}, Needs: needs, Load: filePage, Open: openFile,
			Actions: []tui.Action{
				{Key: "e", F: 4, Label: "Edit", Run: editFile},
				{Key: "c", Label: "History", Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
					return tui.Step{View: "commits", Scope: s.With("path", path.Join(s["path"], r.ID))}, nil
				}},
				{Key: "n", F: 7, Label: "New file", Always: true, Fields: func(tui.Scope, tui.Row) []tui.Field {
					return []tui.Field{{Name: "name", Required: true, Help: "The name of the file, with its folders"}}
				}, Run: newFile},
				{Key: "D", F: 8, Label: "Delete", Fields: func(s tui.Scope, r tui.Row) []tui.Field { return commitFields(s, "Delete "+r.ID) },
					Ask: func(s tui.Scope, r tui.Row) string {
						return fmt.Sprintf("Delete the file %s?", path.Join(s["path"], r.ID))
					}, Run: deleteFile},
				{Key: "b", Label: "Branches", Always: true, Run: func(s tui.Scope, _ tui.Row, _ map[string]string) (tui.Step, error) {
					return tui.Step{View: "branches", Scope: s}, nil
				}},
			}},
		{Name: "commits", Aliases: []string{"commit", "c", "log"}, Short: "The history: of the branch, of a file or of someone", Columns: []string{"SHA", "Date", "Author", "Title"}, Needs: needs,
			Load: loader(func(q tui.Query) (string, url.Values) {
				values := url.Values{}
				for param, key := range map[string]string{"ref_name": "ref", "path": "path", "author": "author"} {
					if v := q.Scope[key]; v != "" {
						values.Set(param, v)
					}
				}
				return inProject(q.Scope, "/repository/commits"), values
			}, "id", "short_id", "created_at", "author_name", "title"),
			Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
				return tui.Step{Text: &tui.Text{Title: "commit " + r.ID, Load: func(context.Context) (string, error) { return commitText(s, r) }}}, nil
			},
			Actions: []tui.Action{filesAt}},
		{Name: "contributors", Aliases: []string{"contributor", "authors"}, Short: "Those who wrote the project, and their commits", Columns: []string{"Commits", "Name", "Email"}, Needs: needs,
			Load: loader(func(q tui.Query) (string, url.Values) {
				values := url.Values{"order_by": {"commits"}, "sort": {"desc"}}
				if ref := q.Scope["ref"]; ref != "" {
					values.Set("ref", ref)
				}
				return inProject(q.Scope, "/repository/contributors"), values
			}, "email", "commits", "name", "email"),
			Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
				return tui.Step{View: "commits", Scope: s.With("author", r.ID, "path", "")}, nil
			}},
		{Name: "branches", Aliases: []string{"branch", "b"}, Short: "The branches", Columns: []string{"Name", "Default", "Protected", "Merged", "Commit", "Date", "Title"}, Needs: needs, Search: true,
			Load: loader(at("/repository/branches"), "name", "name", "default", "protected", "merged", "commit.short_id", "commit.created_at", "commit.title"), Open: atRef("files"),
			Actions: []tui.Action{filesAt, commitsAt, runCommand("n", 7, "New branch", "branch create", true),
				request("D", 8, "Delete", "DELETE", "/repository/branches/%s", "Branch deleted", "Delete the branch %s?", nil)}},
		{Name: "tags", Aliases: []string{"tag"}, Short: "The tags", Columns: []string{"Name", "Commit", "Date", "Title"}, Needs: needs, Search: true,
			Load: loader(at("/repository/tags"), "name", "name", "commit.short_id", "commit.created_at", "commit.title"), Open: atRef("files"),
			Actions: []tui.Action{filesAt, commitsAt, runCommand("n", 7, "New tag", "tag create", true),
				request("D", 8, "Delete", "DELETE", "/repository/tags/%s", "Tag deleted", "Delete the tag %s?", nil)}},
	}
}

// workViews is what happens around the code.
func workViews(needs []string, admin bool) []tui.View {
	comments := func(kind string) tui.Action {
		return tui.Action{Key: "c", Label: "Comments", Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
			return tui.Step{Text: &tui.Text{Title: "comments of " + r.ID, Load: func(context.Context) (string, error) {
				list, err := client.List(inProject(s, "/"+kind+"/"+r.ID+"/notes"), url.Values{"sort": {"asc"}}, true)
				var b strings.Builder
				for _, n := range list {
					fmt.Fprintf(&b, "%s, %s\n%s\n\n", output.Text(output.Field(n, "author.username")), cellText(output.Text(output.Field(n, "created_at"))), output.Text(output.Field(n, "body")))
				}
				if err == nil && len(list) == 0 {
					return "No comment", nil
				}
				return b.String(), err
			}}}, nil
		}}
	}
	jobs := func(name string) func(tui.Query) (string, url.Values) {
		return func(q tui.Query) (string, url.Values) {
			if p := q.Scope["pipeline"]; p != "" {
				return inProject(q.Scope, "/pipelines/"+p+"/jobs"), nil
			}
			return inProject(q.Scope, name), nil
		}
	}
	runners := "/runners"
	if admin {
		runners = "/runners/all"
	}
	return []tui.View{
		{Name: "mrs", Aliases: []string{"mr", "merge-requests"}, Short: "The merge requests", Columns: []string{"IID", "State", "Title", "Source", "Target", "Author", "Updated"}, Needs: needs, Search: true,
			Load: loader(at("/merge_requests", "order_by", "updated_at"), "iid", "iid", "state", "title", "source_branch", "target_branch", "author.username", "updated_at"),
			Actions: []tui.Action{
				{Key: "x", Label: "Changes", Run: func(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
					return tui.Step{Text: &tui.Text{Title: "changes of !" + r.ID, Load: func(context.Context) (string, error) {
						return diffText(inProject(s, "/merge_requests/"+r.ID+"/diffs"))
					}}}, nil
				}},
				comments("merge_requests"), runCommand("n", 7, "New", "mr create", true), runCommand("e", 4, "Edit", "mr update", false),
				request("a", 0, "Approve", "POST", "/merge_requests/%s/approve", "Merge request approved", "Approve the merge request !%s?", nil),
				runCommand("M", 0, "Merge", "mr merge", false),
				request("D", 8, "Close", "PUT", "/merge_requests/%s", "Merge request closed", "Close the merge request !%s?", client.Object{"state_event": "close"}),
			}},
		{Name: "issues", Aliases: []string{"issue", "i"}, Short: "The issues", Columns: []string{"IID", "State", "Title", "Labels", "Assignees", "Author", "Updated"}, Needs: needs, Search: true,
			Load: loader(at("/issues", "order_by", "updated_at"), "iid", "iid", "state", "title", "labels", "assignees", "author.username", "updated_at"),
			Actions: []tui.Action{
				comments("issues"), runCommand("n", 7, "New", "issue create", true), runCommand("e", 4, "Edit", "issue update", false), runCommand("w", 0, "Comment it", "issue note", false),
				request("D", 8, "Close", "PUT", "/issues/%s", "Issue closed", "Close the issue #%s?", client.Object{"state_event": "close"}),
			}},
		{Name: "pipelines", Aliases: []string{"pipeline", "ci"}, Short: "The pipelines", Columns: []string{"ID", "Status", "Ref", "SHA", "Source", "Created"}, Needs: needs, Every: 5 * time.Second,
			Load: loader(at("/pipelines"), "id", "id", "status", "ref", "sha", "source", "created_at"),
			Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
				return tui.Step{View: "jobs", Scope: s.With("pipeline", r.ID)}, nil
			},
			Actions: []tui.Action{runCommand("n", 7, "Run one", "pipeline run", true),
				request("r", 0, "Retry", "POST", "/pipelines/%s/retry", "Pipeline started again", "Run the failed jobs of the pipeline %s again?", nil),
				request("s", 0, "Cancel", "POST", "/pipelines/%s/cancel", "Pipeline canceled", "Cancel the pipeline %s?", nil),
				request("D", 8, "Delete", "DELETE", "/pipelines/%s", "Pipeline deleted", "Delete the pipeline %s, its logs and its artifacts?", nil)}},
		{Name: "jobs", Aliases: []string{"job", "j"}, Short: "The jobs, and their logs", Columns: []string{"ID", "Status", "Name", "Stage", "Ref", "Duration", "Created"}, Needs: needs, Every: 5 * time.Second,
			Load: loader(jobs("/jobs"), "id", "id", "status", "name", "stage", "ref", "duration", "created_at"),
			Open: func(s tui.Scope, r tui.Row) (tui.Step, error) {
				text := &tui.Text{Title: "log of the job " + r.ID, End: true, Load: func(context.Context) (string, error) { return rawText(inProject(s, "/jobs/"+r.ID+"/trace")) }}
				if !finished(output.Text(output.Field(r.Object, "status"))) {
					text.Every = 3 * time.Second
				}
				return tui.Step{Text: text}, nil
			},
			Actions: []tui.Action{request("r", 0, "Retry", "POST", "/jobs/%s/retry", "Job started again", "Run the job %s again?", nil),
				request("s", 0, "Cancel", "POST", "/jobs/%s/cancel", "Job canceled", "Cancel the job %s?", nil),
				request("p", 0, "Play", "POST", "/jobs/%s/play", "Job started", "Start the job %s?", nil)}},
		{Name: "releases", Aliases: []string{"release"}, Short: "The releases", Columns: []string{"Tag", "Name", "Date", "Author"}, Needs: needs,
			Load:    loader(at("/releases"), "tag_name", "tag_name", "name", "released_at", "author.username"),
			Actions: []tui.Action{runCommand("n", 7, "New", "release create", true)}},
		{Name: "members", Aliases: []string{"member"}, Short: "The members, with those of the groups", Columns: []string{"Username", "Name", "Role", "Expires"}, Needs: needs,
			Load: loader(at("/members/all"), "username", "username", "name", "access_level", "expires_at")},
		{Name: "runners", Aliases: []string{"runner"}, Short: map[bool]string{true: "All the runners (administrators)", false: "The runners you manage"}[admin], Columns: []string{"ID", "Status", "Description", "Type", "Paused"}, Every: 10 * time.Second,
			Load: loader(func(tui.Query) (string, url.Values) { return runners, nil }, "id", "id", "status", "description", "runner_type", "paused")},
	}
}

// rawText reads what isn't JSON: a file or a log.
func rawText(address string) (string, error) {
	res, err := client.Do("GET", address, nil, nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 10<<20))
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "This file isn't a text", nil
	}
	return string(b), nil
}

func diffText(address string) (string, error) {
	list, err := client.List(address, url.Values{}, true)
	var b strings.Builder
	for _, d := range list {
		fmt.Fprintf(&b, "--- %s\n+++ %s\n%s\n", output.Text(output.Field(d, "old_path")), output.Text(output.Field(d, "new_path")), strings.TrimSuffix(output.Text(output.Field(d, "diff")), "\n"))
	}
	return b.String(), err
}

func commitText(s tui.Scope, r tui.Row) (string, error) {
	diff, err := diffText(inProject(s, "/repository/commits/"+url.PathEscape(r.ID)+"/diff"))
	if err != nil {
		return "", err
	}
	field := func(name string) string { return output.Text(output.Field(r.Object, name)) }
	message := strings.ReplaceAll(strings.TrimSpace(field("message")), "\n", "\n    ")
	return fmt.Sprintf("commit %s\nAuthor: %s <%s>\nDate:   %s\n\n    %s\n\n%s", r.ID, field("author_name"), field("author_email"), cellText(field("created_at")), message, diff), nil
}

func filePage(q tui.Query) (tui.Page, error) {
	folder := q.Scope["path"]
	page, err := loader(func(q tui.Query) (string, url.Values) {
		values := url.Values{}
		for param, key := range map[string]string{"ref": "ref", "path": "path"} {
			if v := q.Scope[key]; v != "" {
				values.Set(param, v)
			}
		}
		return inProject(q.Scope, "/repository/tree"), values
	}, "name", "name", "type")(q)
	if client.Code(err) == 404 && folder == "" { // a project without any commit
		return tui.Page{}, nil
	}
	for i, r := range page.Rows {
		if r.Cells[1] == "tree" {
			page.Rows[i].Cells = []string{r.Cells[0] + "/", "folder"}
		} else if r.Cells[1] == "blob" {
			page.Rows[i].Cells[1] = "file"
		}
	}
	if folder != "" && q.Page == 1 && err == nil {
		page.Rows = append([]tui.Row{{ID: "..", Cells: []string{"../", ""}}}, page.Rows...)
	}
	return page, err
}

func openFile(s tui.Scope, r tui.Row) (tui.Step, error) {
	if r.ID == ".." {
		parent := path.Dir(s["path"])
		if parent == "." {
			parent = ""
		}
		return tui.Step{View: "files", Scope: s.With("path", parent), Replace: true}, nil
	}
	name := path.Join(s["path"], r.ID)
	if output.Text(output.Field(r.Object, "type")) == "tree" {
		return tui.Step{View: "files", Scope: s.With("path", name)}, nil
	}
	return tui.Step{Text: &tui.Text{Title: name, Load: func(context.Context) (string, error) {
		return rawText(client.WithQuery(fileAddress(s, name)+"/raw", refQuery(s)))
	}}}, nil
}

func fileAddress(s tui.Scope, name string) string {
	return inProject(s, "/repository/files/"+url.PathEscape(name))
}

func refQuery(s tui.Scope) url.Values {
	ref := s["ref"]
	if ref == "" {
		ref = "HEAD"
	}
	return url.Values{"ref": {ref}}
}

// commitFields asks the message and the branch of a change.
func commitFields(s tui.Scope, message string) []tui.Field {
	return []tui.Field{{Name: "message", Value: message, Required: true, Help: "The message of the commit"},
		{Name: "branch", Value: s["ref"], Required: true, Help: "A name which doesn't exist makes a new branch from " + s["ref"]}}
}

// commitFile sends one change. A new branch starts from the one being read.
func commitFile(s tui.Scope, values map[string]string, change client.Object) (tui.Step, error) {
	in := client.Object{"branch": values["branch"], "commit_message": values["message"], "actions": []client.Object{change}}
	if values["branch"] != s["ref"] && s["ref"] != "" {
		_, err := client.Get(inProject(s, "/repository/branches/"+url.PathEscape(values["branch"])))
		if client.Code(err) == 404 {
			in["start_branch"] = s["ref"]
		} else if err != nil {
			return tui.Step{}, err
		}
	}
	out, _, err := client.Call("POST", inProject(s, "/repository/commits"), in)
	if err != nil {
		return tui.Step{}, err
	}
	return tui.Step{Message: fmt.Sprintf("Commit %s on %s", output.Text(output.Field(out, "short_id")), values["branch"]), Reload: true}, nil
}

func isFile(r tui.Row) error {
	if output.Text(output.Field(r.Object, "type")) != "blob" {
		return errors.New("choose a file")
	}
	return nil
}

// editFile opens a file in the editor. The server refuses the change when someone else changed the file in between.
func editFile(s tui.Scope, r tui.Row, _ map[string]string) (tui.Step, error) {
	if err := isFile(r); err != nil {
		return tui.Step{}, err
	}
	name := path.Join(s["path"], r.ID)
	f, err := client.Get(client.WithQuery(fileAddress(s, name), refQuery(s)))
	if err != nil {
		return tui.Step{}, err
	}
	content, err := base64.StdEncoding.DecodeString(output.Text(f["content"]))
	if err != nil {
		return tui.Step{}, err
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return tui.Step{}, errors.New("this file isn't a text")
	}
	return tui.Step{Edit: &tui.Edit{Name: name, Content: content, Fields: commitFields(s, "Update "+name),
		Done: func(b []byte, values map[string]string) (tui.Step, error) {
			return commitFile(s, values, client.Object{"action": "update", "file_path": name, "content": base64.StdEncoding.EncodeToString(b), "encoding": "base64", "last_commit_id": f["last_commit_id"]})
		}}}, nil
}

func newFile(s tui.Scope, _ tui.Row, values map[string]string) (tui.Step, error) {
	name := path.Join(s["path"], strings.Trim(values["name"], "/ "))
	fields := commitFields(s, "Add "+name)
	if s["ref"] == "" {
		fields[1].Value, fields[1].Help = "main", "The first branch of the project"
	}
	return tui.Step{Edit: &tui.Edit{Name: name, Fields: fields,
		Done: func(b []byte, values map[string]string) (tui.Step, error) {
			return commitFile(s, values, client.Object{"action": "create", "file_path": name, "content": base64.StdEncoding.EncodeToString(b), "encoding": "base64"})
		}}}, nil
}

func deleteFile(s tui.Scope, r tui.Row, values map[string]string) (tui.Step, error) {
	if err := isFile(r); err != nil {
		return tui.Step{}, err
	}
	return commitFile(s, values, client.Object{"action": "delete", "file_path": path.Join(s["path"], r.ID)})
}
