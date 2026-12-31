package cmd

import (
	"github.com/spf13/cobra"

	"gitness-cli/client"
)

// packageCmd is the package registry. The packages are published with their own tools: npm, mvn, twine...
func packageCmd() *cobra.Command {
	const base = "/projects/{project}/packages"
	cols := []string{"ID:id", "Name:name", "Version:version", "Type:package_type", "Size:size", "Created:created_at", "Project:project_path", "Tags:tags", "Status:status", "Last download:last_downloaded_at"}
	fields := []string{"search=package_name Part of the name", "version=package_version The version", "type=package_type npm, maven, nuget, pypi, composer, generic or terraform_module", "order-by created_at, name, version, type or project_path", "sort asc or desc"}
	cmd := ops("package", "Manage the packages of a project",
		op{use: "ls", short: "List the packages", path: base, list: true, cols: cols[:6], fields: fields},
		op{use: "get <id>", short: "Show a package", path: base + "/{id}", cols: cols},
		op{use: "files <id>", short: "List the files of a package", path: base + "/{id}/package_files", list: true, cols: []string{"ID:id", "Name:file_name", "Size:size", "SHA256:file_sha256", "Created:created_at"}},
		op{use: "delete <id>", short: "Delete a package and its files", method: "DELETE", path: base + "/{id}", done: "Package deleted"},
		op{use: "delete-file <id> <file>", short: "Delete a file of a package", method: "DELETE", path: base + "/{id}/package_files/{file}", done: "File deleted"},
	)
	cmd.AddCommand(ops("group", "Read the packages of a group",
		op{use: "ls", short: "List the packages of a group and of its subgroups", path: "/groups/{group}/packages", list: true, cols: cols[:7], fields: fields}))
	return cmd
}

// registryCmd is the container registry. The images are pushed with docker, and the charts with helm.
func registryCmd() *cobra.Command {
	const base = "/projects/{project}/registry/repositories"
	cols := []string{"ID:id", "Location:location", "Tags:tags_count", "Updated:updated_at"}
	counted := client.Object{"tags_count": true}
	cmd := ops("registry", "Manage the images and the Helm charts of a project",
		op{use: "ls", short: "List the images and the charts", path: base, list: true, cols: cols, fixed: counted, fields: []string{"search Part of the name"}},
		op{use: "tags <id>", short: "List the tags of an image", path: base + "/{id}/tags", list: true, cols: []string{"Name:name", "Location:location"}},
		op{use: "tag <id> <tag>", short: "Show a tag: its size, its digest and its date", path: base + "/{id}/tags/{tag}",
			cols: []string{"Name:name", "Location:location", "Kind:kind", "Size:total_size", "Digest:digest", "Platforms:platforms", "Created:created_at"}},
		op{use: "delete-tag <id> <tag>", short: "Delete a tag. The others which have the same image stay", method: "DELETE", path: base + "/{id}/tags/{tag}", done: "Tag deleted"},
		op{use: "delete <id>", short: "Delete an image with all its tags", method: "DELETE", path: base + "/{id}", done: "Image deleted"},
	)
	cmd.AddCommand(ops("group", "Read the images and the charts of a group",
		op{use: "ls", short: "List the images and the charts of a group and of its subgroups", path: "/groups/{group}/registry/repositories", list: true, cols: cols, fixed: counted, fields: []string{"search Part of the name"}}))
	return cmd
}

func storeOps(base string) []op {
	const one = "/{kind}"
	cols := []string{"Kind:kind", "Enabled:enabled", "Inherited from:inherited_from", "Provider:provider", "Cloud:cloud", "Region:region", "Name:name", "Folder:folder", "Address:endpoint", "In a bucket:on_bucket", "Access key:access_key", "Key set:key_set"}
	return []op{
		{use: "get <kind>", short: "Show the registry (registry), the bucket of the packages (packages) or the one of the websites (pages)", path: base + one, cols: cols},
		{use: "create <kind>", short: "Have the infrastructure provider create it: it may take a few minutes. Without registries there, the images go in a bucket", method: "POST", path: base + one, cols: cols,
			fields: []string{"cloud The cloud, when the provider has several of them: see store clouds", "region string* The region: see store regions", "in-bucket bool For the images: a bucket at once, and not a container registry, which may cost more"}},
		{use: "give <kind>", short: "Use a bucket whose settings you give, for the images, the packages or the websites: no infrastructure provider is needed", method: "POST", path: base + one, cols: cols,
			fields: []string{"bucket string* Its name", "endpoint The address of its S3 API, the one of AWS by default", "region Its region, us-east-1 by default", "folder A folder of the bucket", "path-style auto, true or false: whether the bucket is in the path of the address", "access-key string* Its access key", "secret-key string* Its secret key"}},
		{use: "import <kind>", short: "Use one which the infrastructure provider already has (administrators)", method: "POST", path: base + one, cols: cols,
			fields: []string{"existing string* Its ID: see store existing"}},
		{use: "set <kind>", short: "Replace its key", method: "PUT", path: base + one, cols: cols,
			fields: []string{"access-key string* The access key, or the user of the registry", "secret-key string* The secret key, or the password of the registry"}},
		{use: "refresh <kind>", short: "Have the infrastructure provider replace its key: the former stops working at once", method: "POST", path: base + one + "/key", cols: cols},
		{use: "delete <kind>", short: "Forget it, once it's empty: it stays at the provider", method: "DELETE", path: base + one, done: "Store removed"},
	}
}

// storeCmd is where the images, the packages and the websites are.
func storeCmd() *cobra.Command {
	kind := "kind registry or bucket (default: bucket)"
	name := []string{"Name:name"}
	cmd := ops("store", "Manage where the images, the packages and the websites are: a registry or a bucket which the infrastructure provider creates, or a bucket of yours", append(storeOps("/v1/projects/{project}/artifacts"),
		op{use: "clouds", short: "List the clouds of the infrastructure provider", path: "/v1/infrastructure/clouds", cols: name, fields: []string{kind}},
		op{use: "existing", short: "List the ones which the infrastructure provider already has, and which can be imported (administrators)", path: "/v1/infrastructure/existing",
			cols: []string{"ID:id", "Name:name", "Cloud:cloud", "Region:region", "Address:endpoint", "Key set:key_set"}, fields: []string{kind}},
		op{use: "regions", short: "List the regions of a cloud", path: "/v1/infrastructure/regions", cols: name, fields: []string{kind, "cloud The cloud, when the provider has several of them"}})...)
	cmd.AddCommand(ops("group", "Manage the ones of a group, which its projects follow", storeOps("/v1/groups/{group}/artifacts")...))
	return cmd
}
