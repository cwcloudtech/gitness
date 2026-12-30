//go:build !js

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-cli/client"
	"gitness-cli/config"
	"gitness-cli/output"
	"gitness-cli/scion"
	"gitness-cli/workcopy"

	"github.com/spf13/cobra"
)

// scionToken asks gitness for a session on a scion project.
func scionToken(project string) (endpoint, token string, expires time.Time, err error) {
	out, _, err := client.Call("POST", "/projects/"+url.PathEscape(project)+"/scion/token", client.Object{})
	if err != nil {
		return "", "", expires, err
	}
	o, _ := out.(client.Object)
	endpoint, token = fmt.Sprint(o["endpoint"]), fmt.Sprint(o["token"])
	expires, err = time.Parse(time.RFC3339, fmt.Sprint(o["expires_at"]))
	return endpoint, token, expires, err
}

// scionLogin gives a session: SCION_TOKEN, the one of gitness, or the one of a service on another server.
func scionLogin(ctx context.Context, project, endpoint string) (string, string, time.Time, error) {
	if token := os.Getenv("SCION_TOKEN"); token != "" && endpoint != "" {
		return endpoint, token, time.Time{}, nil
	}
	if project != "" {
		return scionToken(project)
	}
	name, secret := os.Getenv("SCION_SERVICE_NAME"), os.Getenv("SCION_SERVICE_SECRET")
	if name == "" || secret == "" {
		return "", "", time.Time{}, errors.New("this server isn't gitness: give SCION_TOKEN, or SCION_SERVICE_NAME and SCION_SERVICE_SECRET")
	}
	r, err := workcopy.Dial(endpoint, "")
	if err != nil {
		return "", "", time.Time{}, err
	}
	defer r.Close()
	token, expires, err := r.Login(ctx, name, secret)
	return endpoint, token, expires, err
}

// onCopy runs a command in the working copy of the current directory, with a connection when it needs one.
func onCopy(online bool, run func(cmd *cobra.Command, c *workcopy.Copy, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		try := func(again bool) (over bool, err error) {
			c, err := workcopy.Open()
			if err != nil {
				return false, err
			}
			defer c.Close()
			if !online {
				return false, run(cmd, c, args)
			}
			if again {
				c.Expires = time.Time{}
			}
			if err := connect(cmd.Context(), c); err != nil {
				return false, err
			}
			err = run(cmd, c, args)
			over = c.Remote.SessionOver(err)
			if err != nil && !over {
				err = c.Explain(cmd.Context(), err)
			}
			return over, err
		}
		over, err := try(false)
		// The server can end a session before its date: the project was converted to git and back, for example.
		if over && os.Getenv("SCION_TOKEN") == "" {
			_, err = try(true)
		}
		return err
	}
}

// dialScion connects to a server, with the cache of this machine.
func dialScion(endpoint, token string) (*workcopy.Remote, error) {
	r, err := workcopy.Dial(endpoint, token)
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(config.Get("scion_local_cache_mb", "2048"), 10, 64)
	if err != nil || size < 0 || size > 1<<30 {
		r.Close()
		return nil, errors.New("scion_local_cache_mb is a number of megabytes: 0 for no cache")
	}
	dir := config.Get("scion_local_cache_path", "")
	if dir == "" {
		if user, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(user, "gitness", "scion")
		}
	}
	r.Cache = workcopy.OpenCache(dir, size<<20)
	return r, nil
}

func connect(ctx context.Context, c *workcopy.Copy) error {
	token := os.Getenv("SCION_TOKEN")
	if token == "" {
		if time.Until(c.Expires) < time.Minute {
			endpoint, fresh, expires, err := scionLogin(ctx, c.Project, c.Endpoint)
			if err != nil {
				return err
			}
			c.Endpoint, c.Token, c.Expires = endpoint, fresh, expires
			if err := c.Save(); err != nil {
				return err
			}
		}
		token = c.Token
	}
	r, err := dialScion(c.Endpoint, token)
	c.Remote = r
	return err
}

// tell prints a result: as JSON or YAML when it's asked, else as the text.
func tell(cmd *cobra.Command, value any, text func(w io.Writer)) error {
	if output.Structured(format(cmd)) {
		return output.Print(cmd.OutOrStdout(), value, nil, structured(cmd))
	}
	text(cmd.OutOrStdout())
	return nil
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

func short(id string) string { return id[:min(14, len(id))] }

func scionAuthor(cmd *cobra.Command) (string, error) {
	if a, _ := cmd.Flags().GetString("author"); a != "" {
		return a, nil
	}
	if a := os.Getenv("SCION_AUTHOR"); a != "" {
		return a, nil
	}
	name, _ := git("config", "user.name")
	mail, _ := git("config", "user.email")
	if name == "" || mail == "" {
		u, err := client.Get("/user")
		if err != nil {
			return "", errors.New("who are you? Give --author \"Name <address>\" or SCION_AUTHOR")
		}
		name, mail = fmt.Sprint(u["name"]), fmt.Sprint(u["email"])
	}
	return name + " <" + mail + ">", nil
}

func scionClone(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	project, endpoint := args[0], ""
	if strings.Contains(project, "://") {
		if path := projectPath(project, config.URL()); path != "" {
			project = path
		} else {
			project, endpoint = "", strings.TrimRight(args[0], "/")
		}
	}
	ref, _ := cmd.Flags().GetString("ref")
	dir := "scion"
	if project != "" {
		p, err := client.Get("/projects/" + url.PathEscape(project))
		if err != nil {
			return err
		}
		if p["repository_type"] != "scion" {
			return fmt.Errorf("%s is a git project: gitness project clone %s", args[0], args[0])
		}
		project, dir = fmt.Sprint(p["path_with_namespace"]), fmt.Sprint(p["path"])
		if ref == "" {
			ref = fmt.Sprint(p["default_branch"])
		}
		endpoint, _ = p["scion_url"].(string)
	}
	if ref == "" {
		ref = "main"
	}
	if len(args) > 1 {
		dir = args[1]
	}
	endpoint, token, expires, err := scionLogin(ctx, project, endpoint)
	if err != nil {
		return err
	}
	r, err := dialScion(endpoint, token)
	if err != nil {
		return err
	}
	id, err := r.Resolve(ctx, ref)
	if err != nil {
		r.Close()
		return err
	}
	c, err := workcopy.Create(dir, endpoint, project, ref)
	if err != nil {
		r.Close()
		return err
	}
	defer c.Close()
	c.Remote = r
	if os.Getenv("SCION_TOKEN") == "" {
		c.Token, c.Expires = token, expires
	}
	folders, _ := cmd.Flags().GetStringSlice("sparse")
	n, err := c.Clone(ctx, id, folders)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s: %s of %s, %s%s\n", dir, id.Short(), ref, count(n, "file"), only(c))
	return nil
}

// revision reads the first argument, or stays on the current changeset.
func revision(ctx context.Context, c *workcopy.Copy, args []string) (scion.ID, error) {
	if len(args) == 0 {
		return c.Head(), nil
	}
	return c.Remote.Resolve(ctx, args[0])
}

func toPaths(c *workcopy.Copy, args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		p, err := c.Path(a)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// only tells which folders a working copy has, when it doesn't have them all.
func only(c *workcopy.Copy) string {
	if len(c.Folders) == 0 {
		return ""
	}
	return ", only " + strings.Join(c.Folders, ", ")
}

func printEntry(w io.Writer, e *workcopy.Entry) {
	fmt.Fprintf(w, "changeset %s\nchange    %s\nAuthor:   %s\nDate:     %s\n\n", short(e.ID), e.ChangeID, e.Author, e.Date.Format("2006-01-02 15:04:05 -0700"))
	for line := range strings.Lines(strings.TrimRight(e.Message, "\n")) {
		fmt.Fprintln(w, "    "+strings.TrimRight(line, "\n"))
	}
	fmt.Fprintln(w)
}

func moved(cmd *cobra.Command, done *workcopy.Done, text string) error {
	return tell(cmd, done, func(w io.Writer) { fmt.Fprintln(w, text) })
}

func scionCmd() *cobra.Command {
	local := func(use, help string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
		return &cobra.Command{Use: use, Short: help, Args: args, RunE: run, Annotations: map[string]string{localKey: ""}}
	}
	clone := local("clone <project> [directory]", "Make a working copy of a scion project, or of another scion server (https://host)", cobra.RangeArgs(1, 2), scionClone)
	clone.Flags().String("ref", "", "The branch to follow (default: the default branch)")
	clone.Flags().StringSlice("sparse", nil, "Only this folder, with the files of the folders above it. It can be repeated (default: the whole project)")

	status := local("status", "Show what changed in the files", cobra.NoArgs, onCopy(false, func(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
		l, err := c.Status()
		if err != nil {
			return err
		}
		return tell(cmd, client.Object{"changeset": c.Base, "ref": c.Ref, "folders": append([]string{}, c.Folders...), "changes": l, "rebase": c.Rebase}, func(w io.Writer) {
			fmt.Fprintf(w, "On %s, following %s%s\n", short(c.Base), c.Ref, only(c))
			for _, x := range l {
				fmt.Fprintln(w, x.Kind, x.Path)
			}
			if c.Rebase != nil {
				for _, p := range c.Rebase.Conflicts {
					fmt.Fprintln(w, "Conflict:", p)
				}
				fmt.Fprintln(w, "A rebase waits: resolve, then commit, or rebase --abort")
			} else if len(l) == 0 {
				fmt.Fprintln(w, "Nothing changed")
			}
		})
	}))

	diff := local("diff [path...]", "Show the changes of the files", cobra.ArbitraryArgs, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		paths, err := toPaths(c, args)
		if err != nil {
			return err
		}
		l, err := c.Diff(cmd.Context(), paths)
		if err != nil {
			return err
		}
		return tell(cmd, l, func(w io.Writer) {
			for _, p := range l {
				fmt.Fprint(w, p.Text)
			}
		})
	}))

	commit := local("commit [path...]", "Send the changes as a changeset, on top of the current one", cobra.ArbitraryArgs, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		paths, err := toPaths(c, args)
		if err != nil {
			return err
		}
		author, err := scionAuthor(cmd)
		if err != nil {
			return err
		}
		message, _ := cmd.Flags().GetString("message")
		done, err := c.Commit(cmd.Context(), author, message, paths)
		if err != nil {
			return err
		}
		return moved(cmd, done, fmt.Sprintf("Committed %s: %s", short(done.Changeset), count(done.Files, "file")))
	}))
	commit.Flags().StringP("message", "m", "", "What changes")
	commit.Flags().String("author", "", "The author, as \"Name <address>\" (default: SCION_AUTHOR, the one of git, else you)")

	amend := local("amend", "Send a new revision of the current changeset, with the changes of the files", cobra.NoArgs, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
		message, _ := cmd.Flags().GetString("message")
		done, err := c.Amend(cmd.Context(), message)
		if err != nil {
			return err
		}
		return moved(cmd, done, fmt.Sprintf("Amended as %s: %s. The change is still %s", short(done.Changeset), count(done.Files, "file"), done.ChangeID))
	}))
	amend.Flags().StringP("message", "m", "", "The new message (default: the same)")

	restore := local("restore <path>...", "Give up the changes of files", cobra.MinimumNArgs(1), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		paths, err := toPaths(c, args)
		if err != nil {
			return err
		}
		n, err := c.Restore(cmd.Context(), paths)
		if err != nil {
			return err
		}
		return tell(cmd, client.Object{"files": n}, func(w io.Writer) { fmt.Fprintf(w, "%s restored\n", count(n, "file")) })
	}))

	goTo := local("goto <revision>", "Move the files to another revision: a branch, a changeset or the beginning of its id", cobra.ExactArgs(1), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		if c.Rebase != nil {
			return workcopy.ErrConflicts
		}
		if l, err := c.Status(); err != nil {
			return err
		} else if len(l) > 0 {
			return workcopy.ErrDirty
		}
		id, err := revision(cmd.Context(), c, args)
		if err != nil {
			return err
		}
		written, removed, err := c.Goto(cmd.Context(), id)
		if err != nil {
			return err
		}
		return moved(cmd, &workcopy.Done{Changeset: c.Base, Files: written + removed}, fmt.Sprintf("On %s: %s written, %d removed", short(c.Base), count(written, "file"), removed))
	}))

	choose := func(use, help string, args cobra.PositionalArgs, pick func(c *workcopy.Copy, paths []string) ([]string, error)) *cobra.Command {
		return local(use, help, args, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
			paths, err := toPaths(c, args)
			if err != nil {
				return err
			}
			if paths, err = pick(c, paths); err != nil {
				return err
			}
			written, removed, err := c.Choose(cmd.Context(), paths)
			if err != nil {
				return err
			}
			return tell(cmd, client.Object{"folders": append([]string{}, c.Folders...), "written": written, "removed": removed}, func(w io.Writer) {
				fmt.Fprintf(w, "%s written, %d removed%s\n", count(written, "file"), removed, only(c))
			})
		}))
	}
	sparse := local("sparse", "Show the folders the working copy has, when it doesn't have the whole project", cobra.NoArgs, onCopy(false, func(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
		return tell(cmd, client.Object{"folders": append([]string{}, c.Folders...)}, func(w io.Writer) {
			if len(c.Folders) == 0 {
				fmt.Fprintln(w, "The whole project")
			}
			for _, p := range c.Folders {
				fmt.Fprintln(w, p)
			}
		})
	}))
	sparse.AddCommand(
		choose("set <folder>...", "Only have these folders, with the files of the folders above them", cobra.MinimumNArgs(1), func(_ *workcopy.Copy, paths []string) ([]string, error) { return paths, nil }),
		choose("add <folder>...", "Also have these folders", cobra.MinimumNArgs(1), func(c *workcopy.Copy, paths []string) ([]string, error) {
			if len(c.Folders) == 0 {
				return nil, errors.New("the working copy already has the whole project")
			}
			return append(paths, c.Folders...), nil
		}),
		choose("remove <folder>...", "Close these folders", cobra.MinimumNArgs(1), func(c *workcopy.Copy, paths []string) ([]string, error) {
			left := slices.Clone(c.Folders)
			for _, p := range paths {
				i := slices.Index(left, p)
				if i < 0 {
					return nil, fmt.Errorf("%s isn't one of the folders of the working copy", p)
				}
				left = slices.Delete(left, i, i+1)
			}
			if len(left) == 0 {
				return nil, errors.New("this would leave no folder: choose another one with gitness scion sparse set <folder>, or have the whole project with gitness scion sparse off")
			}
			return left, nil
		}),
		choose("off", "Have the whole project", cobra.NoArgs, func(*workcopy.Copy, []string) ([]string, error) { return nil, nil }))

	rebase := local("rebase", "Move your changesets on top of the latest version of a branch", cobra.NoArgs, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
		if abort, _ := cmd.Flags().GetBool("abort"); abort {
			if err := c.Abort(cmd.Context()); err != nil {
				return err
			}
			return moved(cmd, &workcopy.Done{Changeset: c.Base}, "Back on "+short(c.Base))
		}
		onto, _ := cmd.Flags().GetString("onto")
		if onto == "" {
			onto = c.Ref
		}
		id, err := c.Remote.Resolve(cmd.Context(), onto)
		if err != nil {
			return err
		}
		done, err := c.RebaseOn(cmd.Context(), id)
		if errors.Is(err, workcopy.ErrConflicts) && c.Rebase != nil {
			for _, p := range c.Rebase.Conflicts {
				fmt.Fprintln(cmd.ErrOrStderr(), "Conflict:", p)
			}
		}
		if err != nil {
			return err
		}
		return moved(cmd, done, fmt.Sprintf("On %s: %s moved, %s written or removed", short(done.Changeset), count(done.Moved, "changeset"), count(done.Files, "file")))
	}))
	rebase.Flags().String("onto", "", "The revision (default: the branch the working copy follows)")
	rebase.Flags().Bool("abort", false, "Give up a rebase which waits, and go back")

	resolve := local("resolve <path>...", "Mark the conflicts of files as solved", cobra.MinimumNArgs(1), onCopy(false, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		paths, err := toPaths(c, args)
		if err != nil {
			return err
		}
		left, err := c.Resolve(paths)
		if err != nil {
			return err
		}
		return tell(cmd, client.Object{"conflicts": left}, func(w io.Writer) {
			if len(left) == 0 {
				fmt.Fprintln(w, "No conflict anymore: gitness scion commit")
			}
			for _, p := range left {
				fmt.Fprintln(w, "Conflict:", p)
			}
		})
	}))

	land := local("land", "Put your changesets on a branch, without a merge request", cobra.NoArgs, onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
		ref, _ := cmd.Flags().GetString("ref")
		if ref == "" {
			ref = c.Ref
		}
		done, err := c.Land(cmd.Context(), ref)
		if err != nil {
			return err
		}
		if done.Version == 0 {
			return moved(cmd, done, fmt.Sprintf("Nothing to land: %s is already on %s", short(done.Changeset), ref))
		}
		return moved(cmd, done, fmt.Sprintf("%s is on %s (version %d): %s landed", short(done.Changeset), ref, done.Version, count(done.Moved, "changeset")))
	}))
	land.Flags().String("ref", "", "The branch, created when it doesn't exist (default: the one the working copy follows)")

	log := local("log [revision]", "Show the history", cobra.MaximumNArgs(1), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		id, err := revision(cmd.Context(), c, args)
		if err != nil {
			return err
		}
		path, _ := cmd.Flags().GetString("path")
		if path != "" {
			if path, err = c.Path(path); err != nil {
				return err
			}
		}
		n, _ := cmd.Flags().GetUint32("limit")
		l, err := c.Remote.Log(cmd.Context(), id, path, n)
		if err != nil {
			return err
		}
		return tell(cmd, l, func(w io.Writer) {
			for i := range l {
				printEntry(w, &l[i])
			}
		})
	}))
	log.Flags().Uint32P("limit", "n", 20, "How many changesets")
	log.Flags().String("path", "", "Only the changesets which changed this file or this folder")

	showOne := local("show [revision]", "Show a changeset and its changes", cobra.MaximumNArgs(1), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		id, err := revision(cmd.Context(), c, args)
		if err != nil {
			return err
		}
		e, l, err := c.Remote.Show(cmd.Context(), id)
		if err != nil {
			return err
		}
		return tell(cmd, client.Object{"changeset": e, "files": l}, func(w io.Writer) {
			printEntry(w, e)
			for _, p := range l {
				fmt.Fprint(w, p.Text)
			}
		})
	}))

	blame := local("blame <path> [revision]", "Show which changeset brought each line of a file", cobra.RangeArgs(1, 2), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		path, err := c.Path(args[0])
		if err != nil {
			return err
		}
		id, err := revision(cmd.Context(), c, args[1:])
		if err != nil {
			return err
		}
		l, err := c.Remote.Blame(cmd.Context(), id, path)
		if err != nil {
			return err
		}
		return tell(cmd, l, func(w io.Writer) {
			for _, x := range l {
				fmt.Fprintf(w, "%s %5d  %s\n", short(x.Changeset), x.Number, x.Text)
			}
		})
	}))

	cat := local("cat <path> [revision]", "Print a file of a revision", cobra.RangeArgs(1, 2), onCopy(true, func(cmd *cobra.Command, c *workcopy.Copy, args []string) error {
		path, err := c.Path(args[0])
		if err != nil {
			return err
		}
		id, err := revision(cmd.Context(), c, args[1:])
		if err != nil {
			return err
		}
		b, err := c.Remote.Cat(cmd.Context(), id, path)
		if err == nil {
			_, err = cmd.OutOrStdout().Write(b)
		}
		return err
	}))

	mr := local("mr", "Open the merge request of your changesets: it then follows their new revisions", cobra.NoArgs, onCopy(true, scionMR))
	mr.Flags().String("title", "", "The title (default: the first line of the last message)")
	mr.Flags().String("description", "", "The description (default: the rest of the message)")
	mr.Flags().String("target", "", "The branch it goes to (default: the one the working copy follows)")
	mr.Flags().Bool("draft", false, "Not ready to be merged")

	token := &cobra.Command{Use: "token", Short: "Print the environment another scion client needs for a project, valid for 12 hours", Args: cobra.NoArgs, Annotations: map[string]string{localKey: ""},
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := projectOf(cmd)
			if err != nil {
				return err
			}
			endpoint, token, expires, err := scionToken(project)
			if err != nil {
				return err
			}
			return tell(cmd, client.Object{"endpoint": endpoint, "token": token, "expires_at": expires}, func(w io.Writer) {
				fmt.Fprintf(w, "export SCION_ENDPOINT=%s\nexport SCION_TOKEN=%s\n", endpoint, token)
			})
		}}
	projectFlag(token)

	const base = "/projects/{project}/scion/changes"
	out := ops("scion", "Work on a scion project, without git",
		op{use: "changes", short: "List the changes which were sent and aren't on a branch yet", path: base, list: true, cols: []string{"Change:change_id", "Title:title", "Author:author_name", "Revisions:revisions", "Files:files_count", "Date:created_at"}},
		op{use: "branch <change>", short: "Make the branch of a change, for its merge request", method: "POST", path: base + "/{change}/branch", cols: []string{"Branch:branch", "Commit:commit_id"}})
	out.AddCommand(clone, status, diff, commit, amend, restore, goTo, sparse, rebase, resolve, land, log, showOne, blame, cat, mr, token)
	return out
}

func scionMR(cmd *cobra.Command, c *workcopy.Copy, _ []string) error {
	ctx := cmd.Context()
	if c.Project == "" {
		return errors.New("this server isn't gitness: it has no merge requests")
	}
	if c.Rebase != nil {
		return workcopy.ErrConflicts
	}
	target, _ := cmd.Flags().GetString("target")
	if target == "" {
		target = c.Ref
	}
	tip, err := c.Remote.Resolve(ctx, target)
	if err != nil {
		return err
	}
	stack, err := c.Stack(ctx, tip)
	if err != nil {
		return err
	}
	if len(stack) == 0 {
		return fmt.Errorf("no changeset to review: %s has them all", target)
	}
	if l, err := c.Status(); err == nil && len(l) > 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "The changes which aren't in a changeset yet aren't part of it")
	}
	l, err := c.Remote.Log(ctx, c.Head(), "", 1)
	if err != nil || len(l) == 0 {
		return errors.Join(errors.New("the changeset can't be read"), err)
	}
	title, text, _ := strings.Cut(strings.TrimSpace(l[0].Message), "\n")
	in := client.Object{"target_branch": target, "title": title, "description": strings.TrimSpace(text)}
	for _, name := range []string{"title", "description"} {
		if v, _ := cmd.Flags().GetString(name); v != "" {
			in[name] = v
		}
	}
	if draft, _ := cmd.Flags().GetBool("draft"); draft {
		in["title"] = "Draft: " + fmt.Sprint(in["title"])
	}
	path := "/projects/" + url.PathEscape(c.Project)
	made, _, err := client.Call("POST", path+"/scion/changes/"+l[0].ChangeID+"/branch", client.Object{})
	if err != nil {
		return err
	}
	branch, _ := made.(client.Object)
	in["source_branch"] = branch["branch"]
	return call(cmd, "POST", path+"/merge_requests", in, []string{"IID:iid", "Title:title", "State:state", "Source:source_branch", "Target:target_branch", "URL:web_url"}, "")
}
