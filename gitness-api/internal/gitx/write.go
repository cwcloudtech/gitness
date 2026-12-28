package gitx

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gitness-api/internal/gitn"
)

// Signature is the identity written in a commit.
type Signature struct{ Name, Email string }

func (s Signature) env(author Signature) []string {
	clean := func(v, fallback string) string {
		if v = strings.NewReplacer("<", "", ">", "", "\n", " ").Replace(v); strings.TrimSpace(v) == "" {
			return fallback
		}
		return v
	}
	return []string{
		"GIT_AUTHOR_NAME=" + clean(author.Name, s.Name), "GIT_AUTHOR_EMAIL=" + clean(author.Email, s.Email),
		"GIT_COMMITTER_NAME=" + clean(s.Name, "gitness"), "GIT_COMMITTER_EMAIL=" + clean(s.Email, "noreply@localhost"),
	}
}

// Action is a change of the commits API: create, update, delete, move or chmod.
type Action struct {
	Action, FilePath, PreviousPath, Content, Encoding, LastCommitID string
	Executable                                                      bool
	HasContent                                                      bool
}

// edited is the path which the author of a change has seen: the former one of a file which moves.
func (a Action) edited(p string) string {
	if a.Action != "move" {
		return p
	}
	from, _ := cleanPath(a.PreviousPath)
	return from
}

// ActionError is a change which can't be applied: its message is shown to the user.
type ActionError string

func (e ActionError) Error() string { return string(e) }

func cleanPath(p string) (string, error) {
	c := strings.TrimPrefix(path.Clean("/"+p), "/")
	first, _, _ := strings.Cut(strings.ToLower(c), "/")
	if c == "" || first == ".git" || strings.Contains(p, "..") || strings.ContainsAny(p, "\x00\n") {
		return "", ActionError("Invalid path: " + p)
	}
	return c, nil
}

// CommitActions writes a commit on top of parent (empty: a first commit), without
// touching any reference.
func (r Repo) CommitActions(ctx context.Context, parent, message string, author, committer Signature, actions []Action) (string, error) {
	if r.Native != nil {
		return r.native().commitActions(ctx, parent, message, author, committer, actions)
	}
	tmp, err := os.MkdirTemp("", "gitness-index-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + tmp + "/index"}
	if parent != "" {
		if _, err := r.run(ctx, nil, env, "read-tree", parent); err != nil {
			return "", err
		}
	}
	mode := func(p string) string { // the mode of a file of the index, empty when it isn't there
		out, _ := r.run(ctx, nil, env, "ls-files", "--stage", "-z", "--", ":(literal)"+p)
		for _, line := range strings.Split(string(out), "\x00") {
			if meta, name, ok := strings.Cut(line, "\t"); ok && name == p {
				return strings.Fields(meta)[0] + " " + strings.Fields(meta)[1]
			}
		}
		return ""
	}
	set := func(mode, blob, p string) error {
		_, err := r.run(ctx, nil, env, "update-index", "--add", "--replace", "--cacheinfo", mode+","+blob+","+p)
		return err
	}
	remove := func(p string) error {
		_, err := r.run(ctx, strings.NewReader("0 "+strings.Repeat("0", 40)+"\t"+p+"\x00"), env, "update-index", "-z", "--index-info")
		return err
	}
	for _, a := range actions {
		p, err := cleanPath(a.FilePath)
		if err != nil {
			return "", err
		}
		content := []byte(a.Content)
		if a.Encoding == "base64" {
			if content, err = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(a.Content), "")); err != nil {
				return "", ActionError("The content of " + p + " isn't valid Base64")
			}
		}
		current := mode(p)
		if a.LastCommitID != "" && a.Action != "create" {
			last, _ := r.LastChange(ctx, parent, a.edited(p))
			if last != "" && last != a.LastCommitID {
				return "", ActionError("You are attempting to update a file that has changed since you started editing it.")
			}
		}
		write := func(m string) error {
			out, err := r.run(ctx, strings.NewReader(string(content)), nil, "hash-object", "-w", "--stdin")
			if err != nil {
				return err
			}
			return set(m, strings.TrimSpace(string(out)), p)
		}
		fileMode := "100644"
		if a.Executable {
			fileMode = "100755"
		}
		switch a.Action {
		case "create":
			if current != "" {
				return "", ActionError("A file with this name already exists")
			}
			err = write(fileMode)
		case "update":
			if current == "" {
				return "", ActionError("A file with this name doesn't exist")
			}
			err = write(strings.Fields(current)[0])
		case "delete":
			if current == "" {
				return "", ActionError("A file with this name doesn't exist")
			}
			err = remove(p)
		case "move":
			from, perr := cleanPath(a.PreviousPath)
			if perr != nil {
				return "", perr
			}
			old := strings.Fields(mode(from))
			if len(old) != 2 {
				return "", ActionError("A file with this name doesn't exist")
			}
			if current != "" {
				return "", ActionError("A file with this name already exists")
			}
			if err = remove(from); err == nil {
				if a.HasContent {
					err = write(old[0])
				} else {
					err = set(old[0], old[1], p)
				}
			}
		case "chmod":
			if current == "" {
				return "", ActionError("A file with this name doesn't exist")
			}
			err = set(fileMode, strings.Fields(current)[1], p)
		default:
			return "", ActionError("Unknown action: " + a.Action)
		}
		if err != nil {
			return "", err
		}
	}
	tree, err := r.run(ctx, nil, env, "write-tree")
	if err != nil {
		return "", err
	}
	return r.commitTree(ctx, strings.TrimSpace(string(tree)), message, author, committer, parent)
}

func (r Repo) commitTree(ctx context.Context, tree, message string, author, committer Signature, parents ...string) (string, error) {
	if r.Native != nil {
		return r.native().commitTree(ctx, nil, tree, message, author, committer, parents...)
	}
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		if p != "" {
			args = append(args, "-p", p)
		}
	}
	out, err := r.run(ctx, strings.NewReader(message), committer.env(author), args...)
	return strings.TrimSpace(string(out)), err
}

// MergeTree merges two commits without writing any reference. ErrConflict comes with
// the paths which can't be merged.
func (r Repo) MergeTree(ctx context.Context, ours, theirs string, base string) (tree string, conflicts []string, err error) {
	if r.Native != nil {
		return r.native().mergeTree(ctx, ours, theirs, base)
	}
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "--allow-unrelated-histories"}
	if base != "" {
		args = append(args, "--merge-base="+base)
	}
	out, err := r.Git(ctx, append(args, ours, theirs)...)
	lines := strings.Split(out, "\n")
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Err.Error() == "exit status 1" && len(lines) > 0 {
			return "", lines[1:], ErrConflict
		}
		return "", nil, err
	}
	return lines[0], nil, nil
}

// Merge writes the merge commit of source into target.
func (r Repo) Merge(ctx context.Context, target, source, message string, by Signature) (string, error) {
	tree, _, err := r.MergeTree(ctx, target, source, "")
	if err != nil {
		return "", err
	}
	return r.commitTree(ctx, tree, message, by, by, target, source)
}

// Squash writes one commit with all the changes of source since base, on top of parent.
func (r Repo) Squash(ctx context.Context, base, source, parent, message string, author, by Signature) (string, error) {
	tree, _, err := r.MergeTree(ctx, parent, source, base)
	if err != nil {
		return "", err
	}
	return r.commitTree(ctx, tree, message, author, by, parent)
}

// Rebase replays the commits of source which aren't in target on top of it.
func (r Repo) Rebase(ctx context.Context, target, source string, by Signature) (string, error) {
	list, err := r.above(ctx, target, source)
	if err != nil {
		return "", err
	}
	head := target
	for _, sha := range list {
		if head, err = r.CherryPick(ctx, sha, head, "", by); err != nil {
			return "", err
		}
	}
	return head, nil
}

// CherryPick applies a commit on top of onto.
func (r Repo) CherryPick(ctx context.Context, sha, onto, message string, by Signature) (string, error) {
	c, err := r.CommitByRev(ctx, sha)
	if err != nil || len(c.Parents) == 0 {
		return "", errors.Join(ErrNotFound, err)
	}
	tree, _, err := r.MergeTree(ctx, onto, sha, c.Parents[0])
	if err != nil {
		return "", err
	}
	if same, err := r.rootOf(ctx, onto); err == nil && same == tree {
		return "", ErrEmpty
	}
	if message == "" {
		message = c.Message
	}
	return r.commitTree(ctx, tree, message, Signature{c.AuthorName, c.AuthorEmail}, by, onto)
}

// Revert undoes a commit on top of onto.
func (r Repo) Revert(ctx context.Context, sha, onto string, by Signature) (string, error) {
	c, err := r.CommitByRev(ctx, sha)
	if err != nil || len(c.Parents) == 0 {
		return "", errors.Join(ErrNotFound, err)
	}
	tree, _, err := r.MergeTree(ctx, onto, c.Parents[0], sha)
	if err != nil {
		return "", err
	}
	if same, err := r.rootOf(ctx, onto); err == nil && same == tree {
		return "", ErrEmpty
	}
	return r.commitTree(ctx, tree, fmt.Sprintf("Revert %q\n\nThis reverts commit %s", c.Title(), sha), by, by, onto)
}

// CreateTag writes a light tag, or an annotated one when there's a message.
func (r Repo) CreateTag(ctx context.Context, name, sha, message string, by Signature) error {
	if r.Native != nil {
		if message != "" {
			var err error
			if sha, err = r.native().tag(ctx, sha, message, by, name); err != nil {
				return err
			}
		}
		return r.UpdateRefs(ctx, RefUpdate{Ref: "refs/tags/" + name, New: sha})
	}
	args := []string{"tag"}
	if message != "" {
		args = append(args, "-a", "-m", message)
	}
	_, err := r.run(ctx, nil, by.env(by), append(args, "--end-of-options", name, sha)...)
	return err
}

// FileDiff is a file of a comparison, as in GitLab's API.
type FileDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	AMode       string `json:"a_mode"`
	BMode       string `json:"b_mode"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
	Binary      bool   `json:"-"`
	TooLarge    bool   `json:"too_large"`
	Additions   int    `json:"-"`
	Deletions   int    `json:"-"`
}

const maxFileDiff = 200 << 10

var (
	renameRe = regexp.MustCompile(`(?m)^rename (from|to) (.*)$`)
	modeRe   = regexp.MustCompile(`(?m)^(old|new|new file|deleted file) mode (\d+)$`)
	indexRe  = regexp.MustCompile(`(?m)^index \w+\.\.\w+ (\d+)$`)
	sideRe   = regexp.MustCompile(`(?m)^(---|\+\+\+) (.*)$`)
	gitRe    = regexp.MustCompile(`^a/(.*) b/(.*)$`)
)

// Diff compares two commits (an empty from is the empty tree). The paths narrow it.
func (r Repo) Diff(ctx context.Context, from, to string, paths ...string) ([]FileDiff, error) {
	if r.Native != nil {
		return r.native().diff(ctx, from, to, paths...)
	}
	if from == "" {
		from = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	}
	args := append([]string{"-c", "diff.noprefix=false", "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--find-renames", "--src-prefix=a/", "--dst-prefix=b/", from, to, "--"}, paths...)
	out, err := r.Git(ctx, args...)
	if err != nil {
		return nil, err
	}
	files := []FileDiff{}
	if out == "" {
		return files, nil
	}
	for _, part := range strings.Split("\n"+out, "\ndiff --git ")[1:] {
		files = append(files, parseFileDiff(part))
	}
	return files, nil
}

func parseFileDiff(part string) FileDiff {
	head, body := part, ""
	if i := strings.Index(part, "\n@@ "); i >= 0 {
		head, body = part[:i], part[i+1:]+"\n"
	}
	f := FileDiff{AMode: "100644", BMode: "100644", Binary: strings.Contains(head, "\nBinary files ")}
	first, _, _ := strings.Cut(head, "\n")
	if m := gitRe.FindStringSubmatch(first); m != nil {
		f.OldPath, f.NewPath = m[1], m[2]
		if n := len(first); n%2 == 1 && first[2:n/2] == first[n/2+3:] { // a path with " b/" in it
			f.OldPath, f.NewPath = first[2:n/2], first[n/2+3:]
		}
	}
	for _, m := range renameRe.FindAllStringSubmatch(head, -1) {
		f.RenamedFile = true
		if m[1] == "from" {
			f.OldPath = unquote(m[2])
		} else {
			f.NewPath = unquote(m[2])
		}
	}
	for _, m := range sideRe.FindAllStringSubmatch(head, -1) {
		if p := strings.TrimSuffix(unquote(m[2]), "\t"); p != "/dev/null" && m[1] == "---" {
			f.OldPath = strings.TrimPrefix(p, "a/")
		} else if p != "/dev/null" {
			f.NewPath = strings.TrimPrefix(p, "b/")
		}
	}
	if m := indexRe.FindStringSubmatch(head); m != nil {
		f.AMode, f.BMode = m[1], m[1]
	}
	for _, m := range modeRe.FindAllStringSubmatch(head, -1) {
		switch m[1] {
		case "old":
			f.AMode = m[2]
		case "new":
			f.BMode = m[2]
		case "new file":
			f.NewFile, f.AMode, f.BMode = true, "0", m[2]
		case "deleted file":
			f.DeletedFile, f.AMode, f.BMode = true, m[2], "0"
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "+") {
			f.Additions++
		} else if strings.HasPrefix(line, "-") {
			f.Deletions++
		}
	}
	if len(body) > maxFileDiff {
		f.TooLarge, body = true, ""
	}
	f.Diff = body
	return f
}

func unquote(s string) string {
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}

// rootOf is the directory of a commit.
func (r Repo) rootOf(ctx context.Context, sha string) (string, error) {
	if r.Native != nil {
		t, err := r.native().Parse(ctx, sha+"^{tree}")
		return t, nativeError(err)
	}
	return r.Git(ctx, "rev-parse", "--verify", "--end-of-options", sha+"^{tree}")
}

// above lists the commits of source which target doesn't have, the oldest first and without the merges.
func (r Repo) above(ctx context.Context, target, source string) ([]string, error) {
	if r.Native != nil {
		n := r.native()
		tips, not, err := n.Span(ctx, target+".."+source)
		if err != nil {
			return nil, nativeError(err)
		}
		l, err := n.Repo.Log(ctx, tips, not, gitn.LogOptions{NoMerges: true})
		var out []string
		for _, c := range slices.Backward(l) {
			out = append(out, c.SHA)
		}
		return out, nativeError(err)
	}
	out, err := r.Git(ctx, "rev-list", "--reverse", "--no-merges", target+".."+source)
	return strings.Fields(out), err
}
