package cmd

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"gitness-cli/client"
	"gitness-cli/output"

	"github.com/spf13/cobra"
)

var noteCols = []string{"ID:id", "Author:author.username", "Date:created_at", "Comment:body:all"}

// notes is the comments of an issue or of a merge request.
func notes(base, what string) []op {
	return []op{
		{use: "notes <iid>", short: "List the comments of " + what, path: base + "/{iid}/notes", list: true, cols: noteCols, fields: []string{"sort asc or desc"}},
		{use: "note <iid>", short: "Comment " + what, method: "POST", path: base + "/{iid}/notes", cols: noteCols, fields: []string{"message=body string* The text, in Markdown"}},
	}
}

func issueCmd() *cobra.Command {
	const base = "/projects/{project}/issues"
	cols := []string{"IID:iid", "Title:title", "State:state", "Labels:labels", "Assignees:assignees", "Milestone:milestone.title", "Author:author.username", "URL:web_url", "Description:description"}
	filters := []string{"state opened or closed", "search The text to find", "labels list Only with these labels", "milestone The title of the milestone", "assignee=assignee_username The assignee", "author=author_username The author", "order-by created_at, updated_at, due_date...", "sort asc or desc"}
	fields := []string{"description The description, in Markdown", "labels list The labels", "assignees=assignee_ids users The assignees", "milestone-id int The id of the milestone", "due-date The due date, as 2030-01-31", "confidential bool Only for the members", "weight int The weight", "epic-id int The id of its epic, 0 to take it out"}
	all := []op{
		{use: "ls", short: "List the issues of a project", path: base, list: true, cols: cols[:7], fields: filters},
		{use: "mine", short: "List the issues assigned to you", path: "/issues", list: true, cols: append([]string{"Reference:references.full"}, cols[1:7]...), fixed: client.Object{"scope": "assigned_to_me"}, fields: filters[:4]},
		{use: "group", short: "List the issues of a group", path: "/groups/{group}/issues", list: true, cols: append([]string{"Reference:references.full"}, cols[1:7]...), fields: filters},
		{use: "get <iid>", short: "Show an issue", path: base + "/{iid}", cols: cols},
		{use: "create", short: "Create an issue", method: "POST", path: base, cols: cols, fields: append([]string{"title string* The title"}, fields...)},
		{use: "update <iid>", short: "Change an issue", method: "PUT", path: base + "/{iid}", cols: cols, fields: append([]string{"title The title", "add-labels list Labels to add", "remove-labels list Labels to remove"}, fields...)},
		{use: "close <iid>", short: "Close an issue", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "close"}},
		{use: "reopen <iid>", short: "Reopen an issue", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "reopen"}},
		{use: "delete <iid>", short: "Delete an issue", method: "DELETE", path: base + "/{iid}", done: "Issue deleted"},
	}
	return ops("issue", "Manage the issues", append(all, notes(base, "an issue")...)...)
}

func epicCmd() *cobra.Command {
	const base = "/groups/{group}/epics"
	cols := []string{"ID:id", "IID:iid", "Title:title", "State:state", "Start:start_date", "Due:due_date", "Labels:labels", "Parent:parent.reference", "URL:web_url", "Description:description"}
	fields := []string{"description The description, in Markdown", "labels list The labels", "parent-id int The id of the parent epic", "start-date=start_date_fixed The first day, as 2030-01-31", "due-date=due_date_fixed The last day, as 2030-01-31", "confidential bool Only for the members"}
	return ops("epic", "Manage the epics of a group",
		op{use: "ls", short: "List the epics of a group and of its subgroups", path: base, list: true, cols: cols[:8], fields: []string{"state opened, closed or all", "search The text to find", "labels list Only with these labels", "parent-id The id of the parent epic, or None for the first level", "order-by created_at, updated_at or title", "sort asc or desc"}},
		op{use: "get <iid>", short: "Show an epic", path: base + "/{iid}", cols: cols},
		op{use: "epics <iid>", short: "List the epics directly in an epic", path: base + "/{iid}/epics", list: true, cols: cols[:7]},
		op{use: "issues <iid>", short: "List the issues directly in an epic", path: base + "/{iid}/issues", list: true, cols: []string{"ID:id", "Epic issue:epic_issue_id", "Reference:references.full", "Title:title", "State:state", "Assignees:assignees"}},
		op{use: "create", short: "Create an epic", method: "POST", path: base, cols: cols, fields: append([]string{"title string* The title"}, fields...)},
		op{use: "update <iid>", short: "Change an epic", method: "PUT", path: base + "/{iid}", cols: cols, fields: append([]string{"title The title", "add-labels list Labels to add", "remove-labels list Labels to remove", "start-date-is-fixed bool Without it, the first day is the one of the children", "due-date-is-fixed bool Without it, the last day is the one of the children"}, fields...)},
		op{use: "add-issue <iid> <issue_id>", short: "Put an issue in an epic, by its id", method: "POST", path: base + "/{iid}/issues/{issue_id}", done: "Issue added"},
		op{use: "remove-issue <iid> <epic_issue_id>", short: "Take an issue out of an epic, by the id of \"epic issues\"", method: "DELETE", path: base + "/{iid}/issues/{epic_issue_id}", done: "Issue removed"},
		op{use: "add-epic <iid> <epic_id>", short: "Put an epic in an epic, by its id", method: "POST", path: base + "/{iid}/epics/{epic_id}", done: "Epic added"},
		op{use: "remove-epic <iid> <epic_id>", short: "Take an epic out of an epic, by its id", method: "DELETE", path: base + "/{iid}/epics/{epic_id}", done: "Epic removed"},
		op{use: "close <iid>", short: "Close an epic, its children stay open", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "close"}},
		op{use: "close-all <iid>", short: "Close an epic with all the epics and the issues inside: each one is reopened on its own", method: "POST", path: "/v1" + base + "/{iid}/close", cols: []string{"Closed epics:closed_epics", "Closed issues:closed_issues", "Still open:still_open"}},
		op{use: "reopen <iid>", short: "Reopen an epic alone", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "reopen"}},
		op{use: "delete <iid>", short: "Delete an epic, its children stay", method: "DELETE", path: base + "/{iid}", done: "Epic deleted"},
	)
}

func labelCmd() *cobra.Command {
	const base = "/projects/{project}/labels"
	cols := []string{"ID:id", "Name:name", "Color:color", "Priority:priority", "Description:description"}
	cmd := ops("label", "Manage the labels of a project",
		op{use: "ls", short: "List the labels", path: base, list: true, cols: cols, fields: []string{"search The text to find"}},
		op{use: "get <label>", short: "Show a label", path: base + "/{label}", cols: cols},
		op{use: "create", short: "Create a label", method: "POST", path: base, cols: cols, fields: []string{"name string* The name", "color string* The color, as #ff0000 or red", "description The description", "priority int The priority, 0 is the highest"}},
		op{use: "update <label>", short: "Change a label", method: "PUT", path: base + "/{label}", cols: cols, fields: []string{"name=new_name The new name", "color The color, as #ff0000 or red", "description The description", "priority int The priority, 0 is the highest"}},
		op{use: "delete <label>", short: "Delete a label", method: "DELETE", path: base + "/{label}", done: "Label deleted"},
	)
	jsonFiles(cmd, "/v1"+base, "labels", "labels", "name", ", to import them in another project")
	return cmd
}

func boardCmd() *cobra.Command {
	const base = "/projects/{project}/boards"
	cols := []string{"ID:id", "Name:name"}
	cmd := ops("board", "Manage the issue boards of a project",
		op{use: "ls", short: "List the boards", path: base, list: true, cols: cols},
		op{use: "create", short: "Create a board", method: "POST", path: base, cols: cols, fields: []string{"name string* The name"}},
		op{use: "delete <board>", short: "Delete a board, by its ID", method: "DELETE", path: base + "/{board}", done: "Board deleted"},
	)
	jsonFiles(cmd, "/v1"+base, "boards", "boards", "name", ", to import them in another project")
	return cmd
}

func milestoneCmd() *cobra.Command {
	const base = "/projects/{project}/milestones"
	cols := []string{"ID:id", "Title:title", "State:state", "Start:start_date", "Due:due_date", "URL:web_url", "Description:description"}
	fields := []string{"description The description", "start-date The first day, as 2030-01-31", "due-date The last day, as 2030-01-31"}
	return ops("milestone", "Manage the milestones of a project",
		op{use: "ls", short: "List the milestones", path: base, list: true, cols: cols[:6], fields: []string{"state active or closed", "search The text to find"}},
		op{use: "get <id>", short: "Show a milestone", path: base + "/{id}", cols: cols},
		op{use: "create", short: "Create a milestone", method: "POST", path: base, cols: cols, fields: append([]string{"title string* The title"}, fields...)},
		op{use: "update <id>", short: "Change a milestone", method: "PUT", path: base + "/{id}", cols: cols, fields: append([]string{"title The title", "state=state_event close or activate"}, fields...)},
		op{use: "close <id>", short: "Close a milestone", method: "PUT", path: base + "/{id}", cols: cols, fixed: client.Object{"state_event": "close"}},
		op{use: "delete <id>", short: "Delete a milestone", method: "DELETE", path: base + "/{id}", done: "Milestone deleted"},
	)
}

func mrCmd() *cobra.Command {
	const base = "/projects/{project}/merge_requests"
	cols := []string{"IID:iid", "Title:title", "State:state", "Source:source_branch", "Target:target_branch", "Author:author.username", "Merge status:detailed_merge_status", "Labels:labels", "Assignees:assignees", "Reviewers:reviewers", "URL:web_url", "Description:description"}
	filters := []string{"state opened, closed, merged or locked", "search The text to find", "labels list Only with these labels", "milestone The title of the milestone", "source-branch The source branch", "target-branch The target branch",
		"author=author_username The author", "assignee=assignee_username The assignee", "reviewer=reviewer_username The reviewer", "draft=wip yes or no", "order-by created_at, updated_at or merged_at", "sort asc or desc"}
	fields := []string{"description The description, in Markdown", "labels list The labels", "assignees=assignee_ids users The assignees", "reviewers=reviewer_ids users The reviewers", "milestone-id int The id of the milestone",
		"remove-source-branch bool Delete the source branch when it's merged", "squash bool Make one commit of all"}
	all := []op{
		{use: "ls", short: "List the merge requests of a project", path: base, list: true, cols: cols[:7], fields: filters},
		{use: "mine", short: "List the merge requests assigned to you", path: "/merge_requests", list: true, cols: append([]string{"Reference:references.full"}, cols[1:7]...), fixed: client.Object{"scope": "assigned_to_me"}, fields: filters[:4]},
		{use: "group", short: "List the merge requests of a group", path: "/groups/{group}/merge_requests", list: true, cols: append([]string{"Reference:references.full"}, cols[1:7]...), fields: filters},
		{use: "get <iid>", short: "Show a merge request", path: base + "/{iid}", cols: cols},
		{use: "update <iid>", short: "Change a merge request", method: "PUT", path: base + "/{iid}", cols: cols, fields: append([]string{"title The title", "target-branch The target branch", "add-labels list Labels to add", "remove-labels list Labels to remove"}, fields...)},
		{use: "merge <iid>", short: "Merge a merge request", method: "PUT", path: base + "/{iid}/merge", cols: cols,
			fields: []string{"squash bool Make one commit of all", "remove-source-branch=should_remove_source_branch bool Delete the source branch", "when-pipeline-succeeds=merge_when_pipeline_succeeds bool Wait for the pipeline", "message=merge_commit_message The message of the merge commit", "sha The last commit it must have"}},
		{use: "approve <iid>", short: "Approve a merge request", method: "POST", path: base + "/{iid}/approve", done: "Merge request approved", fields: []string{"sha The last commit it must have"}},
		{use: "unapprove <iid>", short: "Take back an approval", method: "POST", path: base + "/{iid}/unapprove", done: "Approval taken back"},
		{use: "rebase <iid>", short: "Rebase the source branch", method: "PUT", path: base + "/{iid}/rebase", done: "Rebase started"},
		{use: "close <iid>", short: "Close a merge request", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "close"}},
		{use: "reopen <iid>", short: "Reopen a merge request", method: "PUT", path: base + "/{iid}", cols: cols, fixed: client.Object{"state_event": "reopen"}},
		{use: "delete <iid>", short: "Delete a merge request", method: "DELETE", path: base + "/{iid}", done: "Merge request deleted"},
		{use: "commits <iid>", short: "List the commits of a merge request", path: base + "/{iid}/commits", list: true, cols: commitCols},
	}
	cmd := ops("mr", "Manage the merge requests", append(all, notes(base, "a merge request")...)...)

	create := &cobra.Command{Use: "create", Short: "Create a merge request (default: from the current branch to the default one)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := projectOf(cmd)
			if err != nil {
				return err
			}
			in, err := params(cmd)
			if err != nil {
				return err
			}
			if in["source_branch"] == nil {
				branch, err := git("symbolic-ref", "--short", "HEAD")
				if err != nil {
					return errors.New("which branch? Give --source-branch")
				}
				in["source_branch"] = branch
			}
			if in["target_branch"] == nil {
				p, err := client.Get("/projects/" + url.PathEscape(project))
				if err != nil {
					return err
				}
				in["target_branch"] = p["default_branch"]
			}
			if in["title"] == nil {
				b, err := client.Get("/projects/" + url.PathEscape(project) + "/repository/branches/" + url.PathEscape(fmt.Sprint(in["source_branch"])))
				if err != nil {
					return fmt.Errorf("branch %s: %w", in["source_branch"], err)
				}
				in["title"] = output.Field(b, "commit.title")
			}
			if draft, _ := cmd.Flags().GetBool("draft"); draft {
				in["title"] = fmt.Sprintf("Draft: %v", in["title"])
			}
			return call(cmd, "POST", "/projects/"+url.PathEscape(project)+"/merge_requests", in, cols, "")
		}}
	projectFlag(create)
	for _, f := range append([]string{"title The title (default: the one of the last commit)", "source-branch The source branch", "target-branch The target branch"}, fields...) {
		addField(create, f)
	}
	create.Flags().Bool("draft", false, "Not ready to be merged")
	markWrite(create, "POST")

	diff := &cobra.Command{Use: "diff <iid>", Short: "Show the changes of a merge request", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolve(cmd, base+"/{iid}/diffs", args)
			if err != nil {
				return err
			}
			list, err := client.List(path, url.Values{}, true)
			if err != nil || output.Structured(format(cmd)) {
				return errors.Join(err, showIf(err == nil, cmd, list))
			}
			for _, d := range list {
				fmt.Fprintf(cmd.OutOrStdout(), "--- a/%v\n+++ b/%v\n%s\n", output.Field(d, "old_path"), output.Field(d, "new_path"), strings.TrimRight(output.Text(output.Field(d, "diff")), "\n"))
			}
			return nil
		}}
	projectFlag(diff)

	checkout := &cobra.Command{Use: "checkout <iid>", Short: "Check out the branch of a merge request", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolve(cmd, base+"/{iid}", args)
			if err != nil {
				return err
			}
			mr, err := client.Get(path)
			if err != nil {
				return err
			}
			branch := fmt.Sprint(mr["source_branch"])
			if fmt.Sprint(mr["source_project_id"]) != fmt.Sprint(mr["target_project_id"]) { // of a fork
				branch = fmt.Sprintf("mr-%v-%s", mr["iid"], branch)
				if err := gitRun("fetch", "origin", fmt.Sprintf("+refs/merge-requests/%v/head:refs/remotes/origin/%s", mr["iid"], branch)); err != nil {
					return err
				}
				return gitRun("checkout", "-B", branch, "--no-track", "refs/remotes/origin/"+branch)
			}
			if err := gitRun("fetch", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch); err != nil {
				return err
			}
			if _, err := git("rev-parse", "--verify", "-q", "refs/heads/"+branch); err == nil {
				if err := gitRun("checkout", branch, "--"); err != nil {
					return err
				}
				return gitRun("merge", "--ff-only", "refs/remotes/origin/"+branch)
			}
			return gitRun("checkout", "-b", branch, "--track", "origin/"+branch)
		}}
	projectFlag(checkout)
	checkout.Annotations = map[string]string{localKey: ""}
	cmd.AddCommand(create, diff, checkout)
	return cmd
}

func showIf(ok bool, cmd *cobra.Command, value any) error {
	if !ok {
		return nil
	}
	return show(cmd, value, nil)
}
