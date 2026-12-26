package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

var (
	appCols   = []string{"ID:id", "Name:application_name", "Client ID:application_id", "Return addresses:callback_url", "Scopes:scopes", "Confidential:confidential", "Secret:secret"}
	appFields = []string{"name The name, shown to the users", "redirect-uri The return addresses, separated by spaces", "scopes list What it may ask: openid, profile, email, read_user, api...",
		"confidential bool It can keep its secret (default: true): false for a web page, a phone or a computer"}
)

// applicationOps are the applications which sign in with gitness, over OAuth2 and OpenID Connect.
func applicationOps(path string, fields ...string) []op {
	fields = append(appFields[:len(appFields):len(appFields)], fields...)
	return []op{
		{use: "ls", short: "List the applications", path: path, list: true, cols: appCols[:6]},
		{use: "get <id>", short: "Show an application", path: path + "/{id}", cols: appCols[:6]},
		{use: "create", short: "Add an application: its secret is only shown once", method: "POST", path: path, cols: appCols,
			fields: append([]string{"name string* The name, shown to the users", "redirect-uri string* The return addresses, separated by spaces", "scopes list* What it may ask: openid, profile, email, read_user, api..."}, fields[3:]...)},
		{use: "update <id>", short: "Change an application", method: "PUT", path: path + "/{id}", cols: appCols[:6], fields: fields},
		{use: "renew-secret <id>", short: "Give an application a new secret: the old one stops working at once", method: "POST", path: path + "/{id}/renew-secret", cols: appCols},
		{use: "delete <id>", short: "Remove an application: its tokens stop working", method: "DELETE", path: path + "/{id}", done: "Application deleted"},
	}
}

func applicationCmd() *cobra.Command {
	const accepted = "/v1/user/authorized_applications"
	cmd := ops("application", "Manage the applications which sign their users in with gitness (OAuth2, OpenID Connect): yours, or a group's", applicationOps("/v1/user/applications")...)
	cmd.AddCommand(ops("group", "Manage the applications of a group", applicationOps("/v1/groups/{group}/applications")...),
		ops("accepted", "See the applications you accepted",
			op{use: "ls", short: "List the applications you accepted", path: accepted, list: true, cols: []string{"ID:id", "Name:name", "Scopes:scopes", "Since:authorized_at"}},
			op{use: "revoke <id>", short: "Take back what an application got from you", method: "DELETE", path: accepted + "/{id}", done: "Application revoked"}))
	return cmd
}

// adminApplicationCmd manages the applications of the instance, and the SAML ones.
func adminApplicationCmd() *cobra.Command {
	const saml = "/v1/admin/saml/applications"
	cols := []string{"ID:id", "Name:name", "Entity ID:entity_id", "ACS:acs_url", "NameID:name_id"}
	fields := []string{"entity-id The entity ID of the application", "acs-url Where the answers are posted", "name-id What identifies a user: persistent, email or username", "certificate The certificate which encrypts the answers, in PEM", "metadata The metadata of the application, in XML, instead of the others"}
	withFile := func(o op) *cobra.Command {
		c := o.command()
		c.Flags().String("metadata-file", "", "The file to send as --metadata")
		_ = c.Flags().SetAnnotation("metadata-file", localKey, nil)
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if name, _ := cmd.Flags().GetString("metadata-file"); name != "" {
				raw, err := os.ReadFile(name) // #nosec G304 -- the user names it
				if err != nil {
					return err
				}
				if err := cmd.Flags().Set("metadata", string(raw)); err != nil {
					return err
				}
			}
			return o.run(cmd, args)
		}
		return c
	}
	samlCmd := ops("saml", "Manage the applications which sign in with gitness over SAML",
		op{use: "show", short: "Show what the applications need to know about gitness: metadata, address and certificate", path: "/v1/admin/saml"},
		op{use: "ls", short: "List the SAML applications", path: saml, list: true, cols: cols},
		op{use: "get <id>", short: "Show a SAML application", path: saml + "/{id}"},
		op{use: "delete <id>", short: "Remove a SAML application", method: "DELETE", path: saml + "/{id}", done: "Application deleted"})
	samlCmd.AddCommand(
		withFile(op{use: "create", short: "Add a SAML application, from its metadata or from its addresses", method: "POST", path: saml, cols: cols, fields: append([]string{"name string* The name"}, fields...)}),
		withFile(op{use: "update <id>", short: "Change a SAML application", method: "PUT", path: saml + "/{id}", cols: cols, fields: append([]string{"name The name"}, fields...)}))
	cmd := ops("application", "Manage the applications which sign their users in with gitness (OAuth2, OpenID Connect, SAML)", applicationOps("/applications", "trusted bool The users aren't asked to accept it")...)
	cmd.AddCommand(samlCmd)
	return cmd
}
