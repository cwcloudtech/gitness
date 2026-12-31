package cmd

import "github.com/spf13/cobra"

// pagesCmd is the website of a project. A job publishes it: there's no command for that.
func pagesCmd() *cobra.Command {
	const (
		base    = "/projects/{project}/pages"
		sites   = "/v1/projects/{project}/pages"
		domains = base + "/domains"
	)
	cols := []string{"URL:url", "Published:served", "Access:access_level", "Everyone:public", "Bucket:ready", "Domain of the instance:configured", "Last problem:problem.message"}
	named := []string{"Domain:domain", "Verified:verified", "TXT record:verification_record", "Its value:verification_value", "Until:enabled_until"}
	cmd := ops("pages", "Manage the website of a project, which a job named pages publishes",
		op{use: "get", short: "Show the address of the website, who can read it, and why the last job wasn't published", path: sites, cols: cols},
		op{use: "ls", short: "List the deployments: the ones online, and the ones which can be put back for 3 days", path: sites + "/deployments", list: true,
			cols: []string{"ID:id", "Online:online", "Prefix:path_prefix", "Ref:ref", "Job:job_id", "Files:file_count", "Size:size", "Created:created_at", "Expires:expires_at"}},
		op{use: "restore <id>", short: "Put a former deployment back online", method: "POST", path: sites + "/deployments/{id}/restore", done: "Deployment restored"},
		op{use: "stop <id>", short: "Take a deployment offline, such as a preview", method: "DELETE", path: sites + "/deployments/{id}", done: "Deployment stopped"},
		op{use: "delete", short: "Take the whole website offline", method: "DELETE", path: base, done: "Website taken offline"},
		op{use: "access", short: "Set who can read the website", method: "PUT", path: "/projects/{project}", done: "Access changed",
			fields: []string{"level=pages_access_level string* disabled, private (the members), enabled (who sees the project) or public (everyone)"}},
	)
	cmd.AddCommand(ops("domain", "Manage the domains of a website",
		op{use: "ls", short: "List the domains", path: domains, list: true, cols: named},
		op{use: "add", short: "Add a domain: the answer has the TXT record which proves that it's yours", method: "POST", path: domains, cols: named, fields: []string{"domain string* The domain, such as www.example.com"}},
		op{use: "verify <domain>", short: "Read the TXT record again", method: "PUT", path: domains + "/{domain}/verify", cols: named},
		op{use: "delete <domain>", short: "Remove a domain", method: "DELETE", path: domains + "/{domain}", done: "Domain removed"},
	))
	return cmd
}
