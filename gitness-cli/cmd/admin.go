package cmd

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"gitness-cli/client"

	"github.com/spf13/cobra"
)

// adminCmd is what needs an administrator of the instance.
func adminCmd() *cobra.Command {
	cmd := group("admin", "Administrate the instance (administrators only)",
		adminUserCmd(), adminTokenCmd(),
		ops("runner", "Manage all the runners, and those of the instance", append([]op{
			{use: "ls", short: "List all the runners of the instance", path: "/runners/all", list: true, cols: runnerCols[:6], fields: runnerFilters},
			{use: "create", short: "Create a runner for the whole instance: its token (glrt-...) is only shown once", method: "POST", path: "/user/runners",
				cols: []string{"ID:id", "Token:token"}, fields: runnerNew, fixed: client.Object{"runner_type": "instance_type"}},
		}, runnerOps()...)...),
		ops("variable", "Manage the CI/CD variables of the instance", variableOps("/admin/ci/variables")...),
		chatCmd("the instance", "/v1/admin/integrations", "/v1/admin/integrations"),
		adminWebhookCmd(), adminSettingsCmd(), adminIPCmd(), adminAuditCmd(), adminBackupCmd(), adminStorageCmd(), adminApplicationCmd(), adminVaultCmd(), adminInfrastructureCmd(), adminRemoteCmd(), adminAppearanceCmd(), adminMetricsCmd())
	cmd.Long = "Administrate the instance: these commands need the token of an administrator."
	return cmd
}

func adminUserCmd() *cobra.Command {
	fields := []string{"admin bool An administrator", "external bool Only sees the projects it's a member of", "instance-role external_reporter (only opens issues on the public projects) or default", "can-create-group bool May create groups", "projects-limit int How many projects it can have", "password The password"}
	list := []op{
		{use: "ls", short: "List the users, with their address and their state", path: "/users", list: true, cols: userCols[:6],
			fields: []string{"search The text to find", "username The exact name", "active bool Only the active ones", "blocked bool Only the blocked ones", "admins bool Only the administrators"}},
		{use: "get <id>", short: "Show a user", path: "/users/{id}", cols: userCols},
		{use: "create", short: "Create a user", method: "POST", path: "/users", cols: userCols,
			fields: append([]string{"username string* The username", "name string* The name", "email string* The e-mail address", "reset-password bool Send a link to choose a password", "skip-confirmation bool Don't ask to confirm the address"}, fields...)},
		{use: "update <id>", short: "Change a user", method: "PUT", path: "/users/{id}", cols: userCols,
			fields: append([]string{"username The username", "name The name", "email The e-mail address"}, fields...)},
	}
	for _, action := range [][3]string{
		{"approve", "Accept a user who waits for an approval", "User approved"}, {"reject", "Refuse a user who waits for an approval, and delete it", "User rejected"},
		{"block", "Block a user", "User blocked"}, {"unblock", "Unblock a user", "User unblocked"},
		{"ban", "Ban a user: what it wrote is hidden too", "User banned"}, {"unban", "Unban a user", "User unbanned"},
		{"deactivate", "Deactivate a user until its next sign-in", "User deactivated"}, {"activate", "Activate a user", "User activated"},
	} {
		list = append(list, op{use: action[0] + " <id>", short: action[1], method: "POST", path: "/users/{id}/" + action[0], done: action[2]})
	}
	cmd := ops("user", "Manage the users", append(list,
		op{use: "memberships <id>", short: "List the groups and the projects of a user, with their role", path: "/users/{id}/memberships", list: true,
			cols: []string{"Type:source_type", "ID:source_id", "Path:source_full_path", "Role:access_level", "Expires:expires_at"}, fields: []string{"type Project or Namespace"}},
		op{use: "delete <id>", short: "Delete a user", method: "DELETE", path: "/users/{id}", done: "User deleted", fields: []string{"hard-delete bool With its contributions"}})...)
	reset := &cobra.Command{Use: "reset-mfa <id>", Short: "Remove the second factors of a user", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolve(cmd, "/v1/admin/users/{id}/mfa", args)
			if err != nil {
				return err
			}
			const done = "Second factors removed"
			err = call(cmd, "DELETE", path, nil, nil, done)
			if client.Code(err) != http.StatusNotFound {
				return err
			}
			path, _ = resolve(cmd, "/users/{id}/disable_two_factor", args) // the route of GitLab
			return call(cmd, "PATCH", path, nil, nil, done)
		}}
	markWrite(reset, "DELETE")
	cmd.AddCommand(reset)
	return cmd
}

func adminTokenCmd() *cobra.Command {
	const impersonation = "/users/{user}/impersonation_tokens"
	cmd := ops("token", "Manage the personal access tokens of the users",
		op{use: "ls", short: "List the tokens of everyone, or of a user", path: "/personal_access_tokens", list: true, cols: append([]string{"User:user_id"}, tokenCols[:7]...),
			fields: []string{"user-id int The user", "search The text to find", "revoked bool The revoked ones or not", "state active or inactive"}},
		op{use: "create <user>", short: "Create a token for a user (its id): its value is only shown once", method: "POST", path: "/users/{user}/personal_access_tokens", cols: tokenCols, fields: tokenFields},
		op{use: "revoke <id>", short: "Revoke a token", method: "DELETE", path: "/personal_access_tokens/{id}", done: "Token revoked"},
	)
	cmd.AddCommand(ops("impersonation", "Manage the impersonation tokens of a user, who doesn't see them (GitLab)",
		op{use: "ls <user>", short: "List the impersonation tokens of a user (its id)", path: impersonation, list: true, cols: tokenCols[:7], fields: []string{"state all, active or inactive"}},
		op{use: "create <user>", short: "Create an impersonation token: its value is only shown once", method: "POST", path: impersonation, cols: tokenCols, fields: tokenFields},
		op{use: "revoke <user> <id>", short: "Revoke an impersonation token", method: "DELETE", path: impersonation + "/{id}", done: "Token revoked"},
	))
	return cmd
}

func adminWebhookCmd() *cobra.Command {
	cols := []string{"ID:id", "Name:name", "URL:url", "Push:push_events", "Tags:tag_push_events", "MRs:merge_requests_events", "Repositories:repository_update_events"}
	fields := []string{"name The name", "push=push_events bool Pushes", "tag=tag_push_events bool Tags", "merge-requests=merge_requests_events bool Merge requests",
		"repository=repository_update_events bool Any change of a repository", "secret-token=token The secret sent in X-Gitlab-Token", "ssl-verification=enable_ssl_verification bool Check the certificate"}
	return ops("webhook", "Manage the webhooks of the instance",
		op{use: "ls", short: "List the webhooks", path: "/hooks", list: true, cols: cols},
		op{use: "create", short: "Create a webhook", method: "POST", path: "/hooks", cols: cols, fields: append([]string{"url string* The address to call"}, fields...)},
		op{use: "update <id>", short: "Change a webhook", method: "PUT", path: "/hooks/{id}", cols: cols, fields: append([]string{"url The address to call"}, fields...)},
		op{use: "delete <id>", short: "Delete a webhook", method: "DELETE", path: "/hooks/{id}", done: "Webhook deleted"},
	)
}

func adminVaultCmd() *cobra.Command {
	cols := []string{"URL:url", "Insecure:insecure", "Maintainers:maintainers", "Variables of projects:project_variables", "Of groups:group_variables", "Of the instance:instance_variables"}
	const base = "/v1/admin/vault"
	cmd := ops("vault", "Manage the HashiCorp Vault or the OpenBao whose secrets the CI/CD variables can read",
		op{use: "get", short: "Show it, without its token", path: base, cols: cols},
		op{use: "set", short: "Set it, or change it: its token is tried first", method: "PUT", path: base, cols: cols, fields: []string{"url The address, required the first time", "token The token, such as a root one: the stored one is kept without it",
			"insecure bool Accept a certificate which can't be checked", "maintainers bool Let the maintainers make their own variables read Vault: they can then read everything the token can"}},
		op{use: "test", short: "Try its address and its token", method: "POST", path: base + "/test", done: "Vault accepts the token"},
		op{use: "delete", short: "Forget it, and delete ALL the CI/CD variables which read it", method: "DELETE", path: base, done: "Vault removed, with its variables"},
	)
	cmd.AddCommand(vaultSecretCmd())
	return cmd
}

func adminInfrastructureCmd() *cobra.Command {
	const base, one = "/v1/admin/infrastructure", "/v1/admin/infrastructure/providers/{provider}"
	return ops("infrastructure", "Manage the infrastructure providers, which create the buckets and the container registries",
		op{use: "get", short: "Show them, without their keys", path: base},
		op{use: "set <provider>", short: "Set one, such as cwcloud, or change it: its key is tried first", method: "PUT", path: one, fields: []string{"reuse-mail bool Use the address and the key of the e-mail provider which has the same name",
			"api-key The API key, of an administrator for cwcloud: the stored one is kept without it", "url The address of the API, the usual one without it"}},
		op{use: "delete <provider>", short: "Forget one: the buckets it created stay", method: "DELETE", path: one, done: "Provider removed"},
	)
}

func adminSettingsCmd() *cobra.Command {
	return ops("settings", "Show and change the settings of the instance",
		op{use: "get", short: "Show the settings", path: "/application/settings"},
		op{use: "update", short: "Change the settings (gitness api -X PUT /application/settings -f name=value for the others)", method: "PUT", path: "/application/settings", fields: []string{
			"signup-enabled bool Anyone can create an account",
			"signup-role external_reporter (the new accounts only open issues on the public projects, once their address is confirmed) or default",
			"require-admin-approval=require_admin_approval_after_user_signup bool An administrator approves the new accounts",
			"password-web=password_authentication_enabled_for_web bool Sign in with a password",
			"password-git=password_authentication_enabled_for_git bool Use git over HTTP with a password",
			"no-password-with-sso=disable_password_authentication_for_users_with_sso_identities bool No password for the accounts linked to a sign-in provider",
			"require-mfa=require_two_factor_authentication bool Everyone needs a second factor",
			"require-admin-mfa=require_admin_two_factor_authentication bool The administrators need a second factor",
			"mfa-grace-period=two_factor_grace_period int How many hours are left to add it",
			"disabled-providers=disabled_oauth_sign_in_sources list The sign-in providers that can't be used",
			"domain-allowlist list The only domains of the addresses that can sign up",
			"domain-denylist list The domains of the addresses that can't",
			"domain-denylist-enabled bool Use the list of the refused domains",
			"email-restrictions The addresses that can't sign up, as a regular expression",
			"email-restrictions-enabled bool Use this expression",
			"user-default-external bool The new users are external",
			"user-default-internal-regex Except those whose address matches this regular expression",
		}},
	)
}

func adminIPCmd() *cobra.Command {
	cols := []string{"Address:ip", "Banned:banned", "Reason:ban.reason", "Country:geo.country", "City:geo.city", "Organization:geo.org", "Last visit:last_seen_at"}
	return ops("ip", "See and ban the IP addresses which reach the instance",
		op{use: "ls", short: "List the addresses, the last seen first", path: "/v1/admin/ips", list: true, cols: cols,
			fields: []string{"search An address, a country, a city, an organization or an account", "banned bool Only the banned ones, or only the others", "user-id int Seen with this account"}},
		op{use: "get <ip>", short: "Show an address, with the accounts seen behind it", path: "/v1/admin/ips/{ip}", cols: cols},
		op{use: "ban <ip>", short: "Ban an address, unless an administrator uses it", method: "POST", path: "/v1/admin/ips/{ip}/ban", cols: cols, fields: []string{"reason Why"}},
		op{use: "unban <ip>", short: "Lift a ban", method: "DELETE", path: "/v1/admin/ips/{ip}/ban", cols: cols},
	)
}

func adminAuditCmd() *cobra.Command {
	return ops("audit", "Read the audit trail",
		op{use: "ls", short: "List who changed what, the last actions first", path: "/v1/admin/audit", list: true,
			cols: []string{"Date:created_at", "User:username", "Action:action", "Target:target", "Status:status", "Address:ip", "CID:cid"},
			fields: []string{"search An action, an account, a project, an address or a correlation id", "user-id int Of this account", "ip From this address", "result success or failure",
				"from From this day (2026-12-31) or this time", "to Until this day, included, or this time"}})
}

func adminBackupCmd() *cobra.Command {
	cols := []string{"ID:id", "Status:status", "Size:size", "File:path", "Started:created_at", "Finished:finished_at", "Deleted:deleted_at", "Error:error"}
	return ops("backup", "Back up the instance: its repositories, its uploads, its LFS objects, its database and its secrets",
		op{use: "create", short: "Start a backup, written on the server: it goes on after the command, follow it with backup get", method: "POST", path: "/v1/backup", cols: cols,
			fields: []string{"purge-old=purge_old_backups bool Delete the older backups before this one begins"}},
		op{use: "ls", short: "List the backups, the last one first", path: "/v1/backup", list: true, cols: cols},
		op{use: "get <id>", short: "Show a backup: running, success or failed", path: "/v1/backup/{id}", cols: cols},
	)
}

func adminStorageCmd() *cobra.Command {
	return ops("storage", "See where the files are (uploads, LFS objects, artifacts, backups), and move them to the object storage or back to the disk",
		op{use: "show", short: "Show how many files are on the disk and in the object storage, and the last move", path: "/v1/storage"},
		op{use: "move", short: "Move the files which aren't where the new ones go: it goes on after the command, follow it with storage show", method: "POST", path: "/v1/storage/move",
			cols: []string{"ID:id", "Status:status", "Moved:moved", "Bytes:bytes", "Missing:missing", "Failed:failed", "Started:created_at"}},
	)
}

func adminMetricsCmd() *cobra.Command {
	return ops("metrics", "Read the Prometheus metrics of the instance",
		op{use: "ls", short: "List the metrics, series by series. A histogram has a count and a sum", path: "/v1/admin/metrics", list: true,
			cols:   []string{"Name:name", "Type:type", "Labels:labels", "Value:value", "Count:count", "Sum:sum"},
			fields: []string{"search A part of the name or of the description", "label=labels[] list Only with these labels, name=value"}},
		op{use: "labels", short: "List the labels of the metrics, with their values", path: "/v1/admin/metrics/labels", list: true,
			cols: []string{"Name:name", "Value:value", "Series:series"}, fields: []string{"search A part of name=value"}},
	)
}

// adminAppearanceCmd changes the look of the instance. The flags of the files are for a person: an agent sends the content.
func adminAppearanceCmd() *cobra.Command {
	const path = "/v1/appearance"
	cmd := ops("appearance", "See and change the look of the instance: its default theme, its logos and its CSS",
		op{use: "get", short: "Show the look of the instance", path: path})
	files := map[string]string{"logo": "logo", "header-logo": "header_logo", "favicon": "favicon", "custom-css": "custom_css"}
	o := op{use: "update", short: "Change the look of the instance, only what is given. An empty value goes back to gitness's own", method: "PUT", path: path, fields: []string{
		"theme default, indigo, blue, green, red or gray: the theme of who didn't choose one", "color-mode light, dark or auto: the mode of who didn't choose one",
		"code-theme white, dark, solarized-light, solarized-dark, monokai, dracula or none: the colors of the code in light mode", "dark-code-theme The same in dark mode",
		"title The name beside the logo", "logo The logo of the sign-in page: the text of an SVG or a data: address", "header-logo The logo of the top bar", "favicon The icon of the tab",
		"custom-css The whole CSS, which wins over every theme and replaces the previous one",
		"noindex bool Ask the search engines not to index the instance",
	}}
	update := o.command()
	for flag := range files {
		update.Flags().String(flag+"-file", "", "The file to send as --"+flag)
		_ = update.Flags().SetAnnotation(flag+"-file", localKey, nil)
	}
	update.RunE = func(cmd *cobra.Command, _ []string) error {
		in, err := params(cmd)
		if err != nil {
			return err
		}
		for flag, param := range files {
			name, _ := cmd.Flags().GetString(flag + "-file")
			if name == "" {
				continue
			}
			raw, err := os.ReadFile(name) // #nosec G304 -- the user names it
			if err != nil {
				return err
			}
			if in[param] = string(raw); param != "custom_css" {
				kind := map[string]string{".svg": "image/svg+xml", ".ico": "image/x-icon", ".webp": "image/webp"}[strings.ToLower(filepath.Ext(name))]
				if kind == "" {
					kind = mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
				}
				in[param] = "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(raw)
			}
		}
		if len(in) == 0 {
			return fmt.Errorf("nothing to change: see %s --help", cmd.CommandPath())
		}
		return call(cmd, "PUT", path, in, nil, "Appearance saved")
	}
	cmd.AddCommand(update)
	return cmd
}
