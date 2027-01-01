package cmd

import (
	"fmt"
	"net/url"

	"gitness-cli/client"
	"gitness-cli/output"

	"github.com/spf13/cobra"
)

var projectCols = []string{"ID:id", "Path:path_with_namespace", "Visibility:visibility", "Default branch:default_branch", "URL:web_url", "Description:description", "Repository:repository_type"}

func projectCmd() *cobra.Command {
	cmd := ops("project", "Manage the projects",
		op{use: "ls", short: "List the projects", path: "/projects", list: true, cols: projectCols[:5],
			fields: []string{"search The text to find", "owned bool Only yours", "membership bool Only those you're a member of", "starred bool Only your stars",
				"archived bool Only the archived ones", "visibility public, internal or private", "order-by id, name, path, created_at or last_activity_at", "sort asc or desc"}},
		op{use: "import <project>", short: "Show how far the copy of an import or of a fork is", path: "/projects/{id}/import", cols: []string{"Status:import_status", "Converted:done", "Commits:total", "Started:started_at", "Finished:finished_at", "Error:import_error"}},
		op{use: "delete <project>", short: "Delete a project", method: "DELETE", path: "/projects/{id}", done: "Project deleted"},
		op{use: "archive <project>", short: "Archive a project", method: "POST", path: "/projects/{id}/archive", cols: projectCols},
		op{use: "unarchive <project>", short: "Take a project out of the archives", method: "POST", path: "/projects/{id}/unarchive", cols: projectCols},
		op{use: "fork <project>", short: "Fork a project, in the background (see project import)", method: "POST", path: "/projects/{id}/fork", cols: projectCols,
			fields: []string{"group=namespace_path The group or the user that gets it (default: you)", "name The name of the fork", "path The path of the fork", "visibility public, internal or private"}},
	)
	get := &cobra.Command{Use: "get [project]", Short: "Show a project (default: the one of the current git repository)", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				_ = cmd.Flags().Set("project", args[0])
			}
			p, err := projectOf(cmd)
			if err != nil {
				return err
			}
			return call(cmd, "GET", "/projects/"+url.PathEscape(p), nil, projectCols, "")
		}}
	projectFlag(get)

	create := &cobra.Command{Use: "create <name>", Short: "Create a project", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := params(cmd)
			if err != nil {
				return err
			}
			in["name"] = args[0]
			if g, _ := cmd.Flags().GetString("group"); g != "" {
				if in["namespace_id"], err = groupID(g); err != nil {
					return err
				}
			}
			return call(cmd, "POST", "/projects", in, projectCols, "")
		}}
	for _, f := range []string{"path The path (default: made from the name)", "description The description", "visibility public, internal or private",
		"default-branch The default branch", "topics list The topics", "readme=initialize_with_readme bool Start with a README", "repository-type git or scion (default: git)", "import-url The repository to copy, in the background (see project import)", "skills bool Write the skills of the group (default: with a README)"} {
		addField(create, f)
	}
	create.Flags().StringP("group", "g", "", "The id or the path of the group (default: your own space)")
	markWrite(create, "POST")

	clone := &cobra.Command{Use: "clone <project> [directory]", Short: "Clone a project", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := client.Get("/projects/" + url.PathEscape(args[0]))
			if err != nil {
				return err
			}
			address := p["http_url_to_repo"]
			if ssh, _ := cmd.Flags().GetBool("ssh"); ssh {
				address = p["ssh_url_to_repo"]
			}
			return gitRun(append([]string{"clone", fmt.Sprint(address)}, args[1:]...)...)
		}}
	clone.Flags().Bool("ssh", false, "Clone with SSH")
	clone.Annotations = map[string]string{localKey: ""}
	cmd.AddCommand(get, create, clone, withLogo(op{use: "update <project>", short: "Change a project", method: "PUT", path: "/projects/{id}", cols: projectCols,
		fields: []string{"name The name", "path The path", "description The description", "visibility public, internal or private", "default-branch The default branch",
			"topics list The topics", "remove-source-branch=remove_source_branch_after_merge bool Delete the branches when they're merged", "merge-method merge, rebase_merge or ff"}}))
	return cmd
}

func groupID(path string) (any, error) {
	g, err := client.Get("/groups/" + url.PathEscape(path) + "?with_projects=false")
	if err != nil {
		return nil, fmt.Errorf("group %s: %w", path, err)
	}
	return output.Field(g, "id"), nil
}

// withLogo adds --logo to the change of a project or of a group.
func withLogo(o op) *cobra.Command {
	cmd := o.command()
	cmd.Flags().String("logo", "", `The picture to show, 200 KiB at most, or "" to remove the current one`)
	_ = cmd.Flags().SetAnnotation("logo", localKey, nil)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("logo") {
			return o.run(cmd, args)
		}
		file, _ := cmd.Flags().GetString("logo")
		if file == "" {
			o.fixed = client.Object{"avatar": ""}
			return o.run(cmd, args)
		}
		path, err := resolve(cmd, o.path, args)
		if err != nil {
			return err
		}
		in, err := params(cmd)
		if err != nil {
			return err
		}
		out, _, err := client.CallWithFile(o.method, path, in, "avatar", file)
		if err != nil {
			return err
		}
		return answer(cmd, out, o.cols, o.done)
	}
	return cmd
}

func groupCmd() *cobra.Command {
	cols := []string{"ID:id", "Path:full_path", "Name:name", "Visibility:visibility", "URL:web_url", "Description:description"}
	cmd := ops("group", "Manage the groups",
		op{use: "ls", short: "List the groups", path: "/groups", list: true, cols: cols[:5],
			fields: []string{"search The text to find", "owned bool Only yours", "top-level=top_level_only bool Without the subgroups"}},
		op{use: "get <group>", short: "Show a group", path: "/groups/{id}?with_projects=false", cols: cols},
		op{use: "projects <group>", short: "List the projects of a group", path: "/groups/{id}/projects", list: true, cols: projectCols[:5],
			fields: []string{"search The text to find", "include-subgroups bool With those of the subgroups"}},
		op{use: "delete <group>", short: "Delete a group and its projects", method: "DELETE", path: "/groups/{id}", done: "Group deleted"},
	)
	cmd.AddCommand(withLogo(op{use: "update <group>", short: "Change a group", method: "PUT", path: "/groups/{id}", cols: cols,
		fields: []string{"name The name", "path The path", "description The description", "visibility public, internal or private"}}))
	create := &cobra.Command{Use: "create <path>", Short: "Create a group", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := params(cmd)
			if err != nil {
				return err
			}
			in["path"] = args[0]
			if in["name"] == nil {
				in["name"] = args[0]
			}
			if parent, _ := cmd.Flags().GetString("parent"); parent != "" {
				if in["parent_id"], err = groupID(parent); err != nil {
					return err
				}
			}
			return call(cmd, "POST", "/groups", in, cols, "")
		}}
	addField(create, "name The name (default: the path)")
	addField(create, "description The description")
	addField(create, "visibility public, internal or private")
	create.Flags().String("parent", "", "The id or the path of the parent group")
	markWrite(create, "POST")
	cmd.AddCommand(create)
	return cmd
}

func webhookCmd() *cobra.Command {
	const base = "/projects/{project}/hooks"
	cols := []string{"ID:id", "URL:url", "Push:push_events", "Tags:tag_push_events", "Issues:issues_events", "MRs:merge_requests_events", "Pipelines:pipeline_events", "Releases:releases_events"}
	fields := []string{"push=push_events bool Pushes", "push-branches=push_events_branch_filter The branches of the pushes", "tag=tag_push_events bool Tags", "issues=issues_events bool Issues",
		"merge-requests=merge_requests_events bool Merge requests", "notes=note_events bool Comments", "pipelines=pipeline_events bool Pipelines", "jobs=job_events bool Jobs",
		"releases=releases_events bool Releases", "wiki=wiki_page_events bool Wiki pages", "deployments=deployment_events bool Deployments",
		"secret-token=token The secret sent in X-Gitlab-Token", "ssl-verification=enable_ssl_verification bool Check the certificate"}
	return ops("webhook", "Manage the webhooks of a project",
		op{use: "ls", short: "List the webhooks", path: base, list: true, cols: cols},
		op{use: "get <id>", short: "Show a webhook", path: base + "/{id}", cols: cols},
		op{use: "create", short: "Create a webhook", method: "POST", path: base, cols: cols, fields: append([]string{"url string* The address to call"}, fields...)},
		op{use: "update <id>", short: "Change a webhook", method: "PUT", path: base + "/{id}", cols: cols, fields: append([]string{"url string* The address to call"}, fields...)},
		op{use: "test <id> <event>", short: "Try a webhook (event: push_events, issues_events...)", method: "POST", path: base + "/{id}/test/{event}", done: "Webhook called"},
		op{use: "delete <id>", short: "Delete a webhook", method: "DELETE", path: base + "/{id}", done: "Webhook deleted"},
	)
}

// chatCmd sets the notifications in Discord, Slack...: list has all the chats, write has the changes.
func chatCmd(of, list, write string) *cobra.Command {
	cols := []string{"Chat:slug", "Title:title", "Active:active", "Inherited:inherited", "Push:push_events", "Tags:tag_push_events", "Issues:issues_events", "MRs:merge_requests_events", "Pipelines:pipeline_events", "Bumps:bump_events", "Mirrors:mirror_events"}
	fields := []string{"webhook The address of the webhook, required the first time", "push=push_events bool Pushes", "tag=tag_push_events bool Tags", "issues=issues_events bool Issues", "confidential-issues=confidential_issues_events bool Confidential issues",
		"merge-requests=merge_requests_events bool Merge requests", "notes=note_events bool Comments", "confidential-notes=confidential_note_events bool Internal notes", "pipelines=pipeline_events bool Pipelines", "bumps=bump_events bool Start and result of the bump rules", "mirrors=mirror_events bool Start and result of the mirror rules"}
	return ops("integration", "Manage the notifications of "+of+" in the chats: discord, slack, mattermost, microsoft-teams, hangouts-chat, webex-teams, pumble",
		op{use: "ls", short: "List the chats", path: list, list: true, cols: cols},
		op{use: "set <chat>", short: "Turn on a chat, or change its events", method: "PUT", path: write + "/{chat}", cols: cols, fields: fields},
		op{use: "test <chat>", short: "Send a test message", method: "POST", path: list + "/{chat}/test", done: "Message sent"},
		op{use: "delete <chat>", short: "Turn off a chat, and forget its webhook", method: "DELETE", path: write + "/{chat}", done: "Notifications turned off"},
	)
}

var userCols = []string{"ID:id", "Username:username", "Name:name", "State:state", "Admin:is_admin", "Email:email", "URL:web_url"}

func userCmd() *cobra.Command {
	return ops("user", "Find the users",
		op{use: "ls", short: "List the users", path: "/users", list: true, cols: userCols[:4],
			fields: []string{"search The text to find", "username The exact name", "active bool Only the active ones"}},
		op{use: "me", short: "Show who you are", path: "/user", cols: userCols},
		op{use: "get <id>", short: "Show a user", path: "/users/{id}", cols: userCols},
	)
}

var (
	tokenCols   = []string{"ID:id", "Name:name", "Scopes:scopes", "Active:active", "Revoked:revoked", "Expires:expires_at", "Last used:last_used_at", "Token:token"}
	tokenFields = []string{"name string* The name", "scopes list* The scopes: api, read_api, read_repository, write_repository, admin_backup...", "expires-at The last day, as 2030-01-31 (gitness: never by default)"}
)

func tokenCmd() *cobra.Command {
	cols, create := tokenCols, tokenFields
	access := append(create[:len(create):len(create)], "access-level int The role: 10 guest, 20 reporter, 30 developer, 40 maintainer, 50 owner")
	cmd := ops("token", "Manage your personal access tokens",
		op{use: "ls", short: "List your tokens", path: "/personal_access_tokens", list: true, cols: cols[:7],
			fields: []string{"search The text to find", "revoked bool The revoked ones or not", "state active or inactive"}},
		op{use: "get <id>", short: "Show a token (self: the one in use)", path: "/personal_access_tokens/{id}", cols: cols},
		op{use: "create", short: "Create a token: its value is only shown once (GitLab only allows the k8s_proxy scope)", method: "POST", path: "/user/personal_access_tokens", cols: cols, fields: create},
		op{use: "rotate <id>", short: "Replace a token by a new one", method: "POST", path: "/personal_access_tokens/{id}/rotate", cols: cols, fields: create[2:]},
		op{use: "revoke <id>", short: "Revoke a token", method: "DELETE", path: "/personal_access_tokens/{id}", done: "Token revoked"},
	)
	for _, kind := range []string{"project", "group"} {
		base := "/" + kind + "s/{" + kind + "}/access_tokens"
		cmd.AddCommand(ops(kind, "Manage the access tokens of a "+kind,
			op{use: "ls", short: "List the tokens", path: base, list: true, cols: cols[:7]},
			op{use: "create", short: "Create a token: its value is only shown once", method: "POST", path: base, cols: cols, fields: access},
			op{use: "rotate <id>", short: "Replace a token by a new one", method: "POST", path: base + "/{id}/rotate", cols: cols, fields: create[2:]},
			op{use: "revoke <id>", short: "Revoke a token", method: "DELETE", path: base + "/{id}", done: "Token revoked"},
		))
	}
	return cmd
}
