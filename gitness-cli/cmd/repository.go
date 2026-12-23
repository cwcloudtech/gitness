package cmd

import "github.com/spf13/cobra"

var commitCols = []string{"SHA:short_id", "Title:title", "Author:author_name", "Date:created_at"}

func branchCmd() *cobra.Command {
	const base = "/projects/{project}/repository/branches"
	cols := []string{"Name:name", "Default:default", "Protected:protected", "Merged:merged", "Commit:commit.short_id", "Title:commit.title", "URL:web_url"}
	return ops("branch", "Manage the branches",
		op{use: "ls", short: "List the branches", path: base, list: true, cols: cols[:6], fields: []string{"search The text to find"}},
		op{use: "get <branch>", short: "Show a branch", path: base + "/{branch}", cols: cols},
		op{use: "create", short: "Create a branch", method: "POST", path: base, cols: cols, fields: []string{"name=branch string* The name", "ref string* The branch, the tag or the commit it starts from"}},
		op{use: "delete <branch>", short: "Delete a branch", method: "DELETE", path: base + "/{branch}", done: "Branch deleted"},
	)
}

func tagCmd() *cobra.Command {
	const base = "/projects/{project}/repository/tags"
	cols := []string{"Name:name", "Commit:commit.short_id", "Title:commit.title", "Protected:protected", "Message:message"}
	return ops("tag", "Manage the tags",
		op{use: "ls", short: "List the tags", path: base, list: true, cols: cols, fields: []string{"search The text to find", "order-by name, updated or version", "sort asc or desc"}},
		op{use: "get <tag>", short: "Show a tag", path: base + "/{tag}", cols: cols},
		op{use: "create", short: "Create a tag", method: "POST", path: base, cols: cols, fields: []string{"name=tag_name string* The name", "ref string* The branch or the commit", "message The message of an annotated tag"}},
		op{use: "delete <tag>", short: "Delete a tag", method: "DELETE", path: base + "/{tag}", done: "Tag deleted"},
	)
}

func releaseCmd() *cobra.Command {
	const base = "/projects/{project}/releases"
	cols := []string{"Tag:tag_name", "Name:name", "Date:released_at", "Author:author.username", "Commit:commit.short_id", "URL:_links.self", "Description:description"}
	fields := []string{"name The name", "description The description, in Markdown", "milestones list The titles of the milestones", "released-at The date, as 2030-01-31T12:00:00Z"}
	return ops("release", "Manage the releases",
		op{use: "ls", short: "List the releases", path: base, list: true, cols: cols[:6]},
		op{use: "get <tag>", short: "Show a release", path: base + "/{tag}", cols: cols},
		op{use: "create", short: "Create a release", method: "POST", path: base, cols: cols, fields: append([]string{"tag=tag_name string* The tag, created if it doesn't exist", "ref The branch or the commit of a new tag", "tag-message The message of a new tag"}, fields...)},
		op{use: "update <tag>", short: "Change a release", method: "PUT", path: base + "/{tag}", cols: cols, fields: fields},
		op{use: "delete <tag>", short: "Delete a release, not its tag", method: "DELETE", path: base + "/{tag}", done: "Release deleted"},
	)
}
