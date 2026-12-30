package cmd

import (
	"github.com/spf13/cobra"
)

// adminRemoteCmd copies other instances.
func adminRemoteCmd() *cobra.Command {
	cols := []string{"ID:id", "Name:name", "Address:url", "Group:group", "Last import:last_import.status", "Copying:last_import.current", "Conflicts:conflicts"}
	fields := []string{"group Only this group, with its subgroups", "name The name", "verify-tls bool Check the certificate", "send-mails bool Send the new accounts a link to choose their password"}
	cmd := ops("remote", "Copy other GitLab or gitness instances: their groups, projects, issues and accounts",
		op{use: "ls", short: "List the other instances, with their last import", path: "/v1/admin/remotes", list: true, cols: cols},
		op{use: "get <id>", short: "Show an instance, and how far its import is (-o json or yaml for the whole of it)", path: "/v1/admin/remotes/{id}", cols: cols},
		op{use: "create", short: "Add an instance: its address and its token are checked", method: "POST", path: "/v1/admin/remotes", cols: cols,
			fields: append([]string{"url string* The address", "token string* A personal access token, with the scopes read_api and read_repository"}, fields...)},
		op{use: "update <id>", short: "Change an instance", method: "PUT", path: "/v1/admin/remotes/{id}", cols: cols,
			fields: append([]string{"url The address: the token is needed again", "token A new token"}, fields...)},
		op{use: "delete <id>", short: "Forget an instance: what was copied stays", method: "DELETE", path: "/v1/admin/remotes/{id}", done: "Instance removed"},
		op{use: "import <id>", short: "Copy an instance, or bring its changes, without waiting for the end", method: "POST", path: "/v1/admin/remotes/{id}/import", done: "Import started"},
		op{use: "stop <id>", short: "Stop its import", method: "POST", path: "/v1/admin/remotes/{id}/stop", done: "Import stopped"},
		op{use: "conflicts <id>", short: "List the branches and the tags which were changed on both sides", path: "/v1/admin/remotes/{id}/conflicts", list: true,
			cols: []string{"ID:id", "Project:project.path_with_namespace", "Kind:kind", "Name:name", "Commits here:here.commits", "Commits there:there.commits", "Most recent:most_recent", "MR:merge_request.iid"}},
		op{use: "resolve <id> <conflict>", short: "Resolve a conflict", method: "POST", path: "/v1/admin/remotes/{id}/conflicts/{conflict}", done: "Conflict handled",
			fields: []string{"resolution string* merge_request (open one with the other version), there (take the other version) or here (keep this one)"}},
	)
	return cmd
}
