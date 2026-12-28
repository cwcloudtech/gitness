package gitx

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/gitn"
)

// A native repository has no directory: its objects and its references are in a database, and gitness reads
// them without git. Each method of this file does what git does in the one which has its name.

// native is the engine of a repository without a directory.
type native struct {
	gitn.Repo
}

func (r Repo) native() native { return native{gitn.Repo{DB: r.Native}} }

// errNative is a git command on a repository which has none.
var errNative = errors.New("this repository has no directory for git")

func nativeError(err error) error {
	switch {
	case errors.Is(err, gitn.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, gitn.ErrConflict):
		return fmt.Errorf("%w: %w", ErrConflict, err)
	}
	return err
}

func refuse(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git")
	cmd.Err = errNative
	return cmd
}

func (n native) resolve(ctx context.Context, rev string) (string, error) {
	candidates := []string{"refs/heads/" + rev, "refs/tags/" + rev, rev}
	if IsSHA(rev) || strings.HasPrefix(rev, "refs/") {
		candidates = []string{rev}
	}
	for _, c := range candidates {
		sha, err := n.Resolve(ctx, c)
		if err == nil {
			return sha, nil
		}
		if !errors.Is(err, gitn.ErrNotFound) {
			return "", err
		}
	}
	return "", ErrNotFound
}

func (n native) head(ctx context.Context) string {
	refs, _ := n.DB.Find(ctx, "HEAD")
	return strings.TrimPrefix(strings.TrimPrefix(refs["HEAD"], "ref: "), "refs/heads/")
}

func (n native) refs(ctx context.Context, prefix string) (map[string]string, error) {
	refs, err := n.DB.Refs(ctx, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, err
	}
	dir := strings.TrimSuffix(prefix, "/") + "/"
	out := map[string]string{}
	for name, sha := range refs {
		if name != "HEAD" && (name == prefix || strings.HasPrefix(name, dir)) {
			out[name] = sha
		}
	}
	return out, nil
}

func (n native) isEmpty(ctx context.Context) bool {
	refs, err := n.refs(ctx, "refs/heads")
	return err != nil || len(refs) == 0
}

// validRef applies the rules of git check-ref-format.
func validRef(name string) bool {
	if name == "" || name == "@" || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.Contains(name, "//") || strings.ContainsAny(name, " ~^:?*[\\\x7f") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(c rune) bool { return c < 32 })
}

func update(u RefUpdate, check bool) gitn.Update {
	old, now := u.Old, u.New
	if strings.Trim(old, "0") == "" {
		old = ""
	}
	if strings.Trim(now, "0") == "" {
		now = ""
	}
	return gitn.Update{Ref: u.Ref, New: now, Old: old, Check: check}
}

func (n native) commit(ctx context.Context, c *gitn.Info, stats bool) (Commit, error) {
	out := Commit{ID: c.SHA, Tree: c.Tree, Parents: append([]string{}, c.Parents...), AuthorName: c.Author.Name, AuthorEmail: c.Author.Email, AuthoredDate: c.Author.At,
		CommitterName: c.Committer.Name, CommitterEmail: c.Committer.Email, CommittedDate: c.Committer.At, Message: strings.TrimRight(c.Message, "\n")}
	if stats {
		var err error
		if out.Additions, out.Deletions, err = n.Counts(ctx, c); err != nil {
			return out, err
		}
		out.Total = out.Additions + out.Deletions
	}
	return out, nil
}

func (n native) log(ctx context.Context, rev string, o LogOptions) ([]Commit, error) {
	var tips, not []string
	var err error
	switch {
	case o.All:
		tips, err = n.Tips(ctx, "refs/")
	case o.Heads:
		tips, err = n.Tips(ctx, "refs/heads/", "refs/tags/")
	default:
		tips, not, err = n.Span(ctx, rev)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	x := gitn.LogOptions{Path: o.Path, Skip: o.Skip, Limit: o.Limit, FirstParent: o.FirstParent, ByDate: o.DateOrder}
	if o.Since != "" {
		x.Since = gitn.Date(o.Since)
	}
	if o.Until != "" {
		x.Until = gitn.Date(o.Until)
	}
	if o.Author != "" {
		x.Authors = append(x.Authors, gitn.Basic(o.Author, o.Search != "" || len(o.Authors) > 0))
	}
	for _, a := range o.Authors {
		re, err := regexp.Compile("(?i)" + a)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		x.Authors = append(x.Authors, re)
	}
	if o.Search != "" {
		x.Search = gitn.Basic(o.Search, true)
	}
	l, err := n.Log(ctx, tips, not, x)
	if err != nil {
		return nil, err
	}
	var out []Commit
	for _, c := range l {
		m, err := n.commit(ctx, c, o.Stats)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (n native) count(ctx context.Context, rev string, first bool) (int, error) {
	tips, not, err := n.Span(ctx, rev)
	if err != nil {
		return 0, err
	}
	if !first {
		l, err := n.Ahead(ctx, tips, not)
		return len(l), err
	}
	return n.FirstParents(ctx, tips[0])
}

func (n native) listRefs(ctx context.Context, prefix, search, sort string) ([]RefInfo, error) {
	all, err := n.refs(ctx, prefix)
	if err != nil {
		return nil, err
	}
	wanted := refSearch(search)
	dir := strings.TrimSuffix(prefix, "/") + "/"
	refs := []RefInfo{}
	var ids []string
	for name, sha := range all {
		short := strings.TrimPrefix(name, dir)
		if wanted.MatchString(strings.ToLower(short)) {
			refs = append(refs, RefInfo{Name: short, Target: sha})
			ids = append(ids, sha)
		}
	}
	if len(refs) == 0 {
		return nil, nil
	}
	objects := map[string]gitn.Object{}
	read := func(ids []string) error {
		for part := range slices.Chunk(ids, 1000) {
			l, err := n.DB.Read(ctx, part)
			if err != nil {
				return err
			}
			for s, o := range l {
				objects[s] = o
			}
		}
		return nil
	}
	if err := read(ids); err != nil {
		return nil, err
	}
	var more []string
	for i := range refs {
		if o := objects[refs[i].Target]; o.Kind == gitn.Tag {
			t := gitn.ParseTag(o.Data)
			refs[i].TagObject, refs[i].Target, refs[i].Message, refs[i].Created = refs[i].Target, t.Object, strings.TrimSpace(t.Message), t.Tagger.At
			more = append(more, t.Object)
		}
	}
	if err := read(more); err != nil {
		return nil, err
	}
	for i := range refs {
		if o := objects[refs[i].Target]; o.Kind == gitn.Commit {
			c, err := gitn.ParseCommit(o)
			if err != nil {
				return nil, err
			}
			refs[i].Commit, _ = n.commit(ctx, c, false)
			if refs[i].TagObject == "" {
				refs[i].Created = c.Committer.At
			}
		}
	}
	slices.SortFunc(refs, func(a, b RefInfo) int { return strings.Compare(a.Name, b.Name) })
	switch sort {
	case "updated_desc":
		slices.SortStableFunc(refs, func(a, b RefInfo) int { return cmp.Compare(b.Created.Unix(), a.Created.Unix()) })
	case "updated_asc":
		slices.SortStableFunc(refs, func(a, b RefInfo) int { return cmp.Compare(a.Created.Unix(), b.Created.Unix()) })
	case "name_desc":
		slices.Reverse(refs)
	case "version_desc":
		slices.SortStableFunc(refs, func(a, b RefInfo) int { return versions(b.Name, a.Name) })
	}
	return refs, nil
}

// versions compares names as versions: the numbers by their value.
func versions(a, b string) int {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for a != "" && b != "" {
		if !digit(a[0]) || !digit(b[0]) {
			if a[0] != b[0] {
				return cmp.Compare(a[0], b[0])
			}
			a, b = a[1:], b[1:]
			continue
		}
		cut := func(s string) (string, string) {
			i := 0
			for i < len(s) && digit(s[i]) {
				i++
			}
			return s[:i], s[i:]
		}
		x, restA := cut(a)
		y, restB := cut(b)
		if x[0] == '0' || y[0] == '0' { // as after a comma
			if c := strings.Compare(x, y); c != 0 {
				return c
			}
		} else if c := cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y)); c != 0 {
			return c
		}
		a, b = restA, restB
	}
	return cmp.Compare(len(a), len(b))
}

// reach lists the references of a prefix whose commit is on a side of another one.
func (n native) reach(ctx context.Context, prefix string, keep func(sha string) (bool, error)) ([]string, error) {
	refs, err := n.refs(ctx, prefix)
	if err != nil {
		return nil, err
	}
	var out []string
	known := map[string]bool{}
	for name, sha := range refs {
		c, err := n.Resolve(ctx, sha)
		if err != nil {
			continue
		}
		ok, seen := known[c]
		if !seen {
			if ok, err = keep(c); err != nil {
				return nil, err
			}
			known[c] = ok
		}
		if ok {
			f := strings.SplitN(name, "/", 3)
			out = append(out, f[len(f)-1])
		}
	}
	slices.Sort(out)
	return out, nil
}

func (n native) root(ctx context.Context, rev string) (sha, tree string, err error) {
	if sha, err = n.resolve(ctx, rev); err != nil {
		return "", "", err
	}
	tree, err = n.Parse(ctx, sha+"^{tree}")
	return sha, tree, nativeError(err)
}

func padded(mode string) string {
	if mode == gitn.Dir {
		return "0" + mode
	}
	return mode
}

func (n native) tree(ctx context.Context, rev, dir string, recursive bool) ([]TreeEntry, error) {
	_, root, err := n.root(ctx, rev)
	if err != nil {
		return nil, err
	}
	dir = strings.Trim(dir, "/")
	at, err := n.At(ctx, []string{root}, dir)
	if err != nil {
		return nil, nativeError(err)
	}
	if at[0].Mode != gitn.Dir {
		return nil, ErrNotFound
	}
	var list []gitn.Item
	if recursive {
		list, err = n.Walk(ctx, at[0].SHA, dir, true)
	} else {
		var l map[string][]gitn.Entry
		l, err = n.Trees(ctx, []string{at[0].SHA})
		for _, e := range l[at[0].SHA] {
			list = append(list, gitn.Item{Entry: e, Path: path.Join(dir, e.Name)})
		}
	}
	if err != nil {
		return nil, nativeError(err)
	}
	var ids []string
	for _, i := range list {
		if i.Kind() == gitn.Blob {
			ids = append(ids, i.SHA)
		}
	}
	sizes, err := n.sizes(ctx, ids)
	if err != nil {
		return nil, err
	}
	var dirs, files []TreeEntry
	for _, i := range list {
		e := TreeEntry{ID: i.SHA, Name: i.Name, Type: i.Kind(), Path: i.Path, Mode: padded(i.Mode), Size: sizes[i.SHA].Size}
		if e.Type == gitn.Tree {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	return append(dirs, files...), nil
}

func (n native) sizes(ctx context.Context, ids []string) (map[string]gitn.Size, error) {
	out := map[string]gitn.Size{}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for part := range slices.Chunk(slices.Compact(ids), 5000) {
		l, err := n.DB.Sizes(ctx, part)
		if err != nil {
			return nil, err
		}
		for s, x := range l {
			out[s] = x
		}
	}
	return out, nil
}

func (n native) stat(ctx context.Context, rev, p string) (Blob, error) {
	sha, root, err := n.root(ctx, rev)
	if err != nil {
		return Blob{}, err
	}
	l, err := n.At(ctx, []string{root}, p)
	if err != nil {
		return Blob{}, nativeError(err)
	}
	if l[0].Mode == "" || l[0].Kind() != gitn.Blob {
		return Blob{}, ErrNotFound
	}
	sizes, err := n.sizes(ctx, []string{l[0].SHA})
	return Blob{ID: l[0].SHA, Mode: l[0].Mode, CommitID: sha, Size: sizes[l[0].SHA].Size}, err
}

func (n native) catFile(ctx context.Context, id string, w io.Writer) error {
	o, err := n.One(ctx, gitn.Blob, id)
	if err != nil {
		return nativeError(err)
	}
	_, err = w.Write(o.Data)
	return err
}

// each reads files by parts, in their order. What isn't there is skipped.
func (n native) each(ctx context.Context, ids []string, f func(i int, data []byte) error) error {
	at := 0
	for part := range slices.Chunk(ids, 200) {
		ask := slices.Clone(part)
		slices.Sort(ask)
		l, err := n.DB.Read(ctx, slices.Compact(ask))
		if err != nil {
			return err
		}
		for _, id := range part {
			if o, ok := l[id]; ok {
				if err := f(at, o.Data); err != nil {
					return err
				}
			}
			at++
		}
	}
	return nil
}

func (n native) archive(ctx context.Context, rev, format, prefix, p string, w io.Writer) error {
	sha, root, err := n.root(ctx, rev)
	if err != nil {
		return err
	}
	c, err := n.Commits(ctx, []string{sha})
	if err != nil {
		return err
	}
	at, err := n.At(ctx, []string{root}, p)
	if err != nil {
		return nativeError(err)
	}
	p = strings.Trim(p, "/")
	list := []gitn.Item{{Entry: at[0], Path: p}}
	switch at[0].Mode {
	case "":
		return ErrNotFound
	case gitn.Dir:
		if list, err = n.Walk(ctx, at[0].SHA, p, true); err != nil {
			return err
		}
	}
	paths := []string{}
	for _, i := range list {
		paths = append(paths, i.Path)
	}
	ignored, err := n.Attributes(ctx, root, paths, "export-ignore")
	if err != nil {
		return err
	}
	hidden := func(p string) bool {
		for ; p != "."; p = path.Dir(p) {
			if ignored[p]["export-ignore"] == "set" {
				return true
			}
		}
		return false
	}
	list = slices.DeleteFunc(list, func(i gitn.Item) bool { return hidden(i.Path) })
	when := c[0].Committer.At
	var add func(name string, e gitn.Entry, data []byte) error
	var end func() error
	switch format {
	case "zip":
		z := zip.NewWriter(w)
		_ = z.SetComment(sha)
		end = z.Close
		add = func(name string, e gitn.Entry, data []byte) error {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: when}
			switch e.Mode {
			case gitn.Dir, gitn.Link:
				h.Name, h.Method = name+"/", zip.Store
				h.SetMode(0o755 | 1<<31)
			case gitn.Symlink:
				h.SetMode(0o777 | 1<<27)
			case gitn.Executable:
				h.SetMode(0o755)
			default:
				h.SetMode(0o644)
			}
			f, err := z.CreateHeader(h)
			if err == nil {
				_, err = f.Write(data)
			}
			return err
		}
	case "tar", "tar.gz", "tgz":
		var gz *gzip.Writer
		if format != "tar" {
			gz = gzip.NewWriter(w)
			w = gz
		}
		t := tar.NewWriter(w)
		if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": sha}}); err != nil {
			return err
		}
		end = func() error {
			err := t.Close()
			if gz != nil {
				err = errors.Join(err, gz.Close())
			}
			return err
		}
		add = func(name string, e gitn.Entry, data []byte) error {
			h := &tar.Header{Name: name, ModTime: when, Uname: "root", Gname: "root", Typeflag: tar.TypeReg, Mode: 0o664, Size: int64(len(data))}
			switch e.Mode {
			case gitn.Dir, gitn.Link:
				h.Name, h.Typeflag, h.Mode = name+"/", tar.TypeDir, 0o775
			case gitn.Symlink:
				h.Typeflag, h.Mode, h.Linkname, h.Size = tar.TypeSymlink, 0o777, string(data), 0
				data = nil
			case gitn.Executable:
				h.Mode = 0o775
			}
			if err := t.WriteHeader(h); err != nil {
				return err
			}
			_, err := t.Write(data)
			return err
		}
	default:
		return fmt.Errorf("unknown archive format %q", format)
	}
	if err := add(prefix, gitn.Entry{Mode: gitn.Dir}, nil); err != nil {
		return err
	}
	for part := range slices.Chunk(list, 200) {
		var ids []string
		for _, i := range part {
			if i.Kind() == gitn.Blob {
				ids = append(ids, i.SHA)
			}
		}
		slices.Sort(ids)
		l, err := n.DB.Read(ctx, slices.Compact(ids))
		if err != nil {
			return err
		}
		for _, i := range part {
			o, ok := l[i.SHA]
			if i.Kind() == gitn.Blob && !ok {
				return fmt.Errorf("%s: %w", i.Path, ErrNotFound)
			}
			if err := add(prefix+"/"+i.Path, i.Entry, o.Data); err != nil {
				return err
			}
		}
	}
	return end()
}

func (n native) blame(ctx context.Context, rev, p string) ([]BlameLine, error) {
	sha, err := n.resolve(ctx, rev)
	if err != nil {
		return nil, err
	}
	l, err := n.Blame(ctx, sha, p)
	if err != nil {
		return nil, nativeError(err)
	}
	var shas []string
	for _, x := range l {
		shas = append(shas, x.SHA)
	}
	slices.Sort(shas)
	shas = slices.Compact(shas)
	infos, err := n.Commits(ctx, shas)
	if err != nil {
		return nil, err
	}
	commits := map[string]Commit{}
	for _, c := range infos {
		title, _, _ := strings.Cut(strings.TrimRight(c.Message, "\n"), "\n\n")
		commits[c.SHA] = Commit{ID: c.SHA, AuthorName: c.Author.Name, AuthorEmail: c.Author.Email, AuthoredDate: c.Author.At.UTC(),
			CommitterName: c.Committer.Name, CommitterEmail: c.Committer.Email, CommittedDate: c.Committer.At.UTC(), Message: strings.ReplaceAll(title, "\n", " ")}
	}
	var out []BlameLine
	for _, x := range l {
		text := strings.TrimSuffix(string(x.Text), "\n")
		if k := len(out); k > 0 && out[k-1].Commit.ID == x.SHA {
			out[k-1].Lines = append(out[k-1].Lines, text)
		} else {
			out = append(out, BlameLine{Commit: commits[x.SHA], Lines: []string{text}})
		}
	}
	return out, nil
}

func (n native) grep(ctx context.Context, rev, term string, o GrepOptions) (out []GrepMatch) {
	_, root, err := n.root(ctx, rev)
	if err != nil {
		return nil
	}
	l, err := n.Walk(ctx, root, "", false)
	if err != nil {
		return nil
	}
	l = slices.DeleteFunc(l, func(i gitn.Item) bool { return i.Mode != gitn.File && i.Mode != gitn.Executable })
	var ids []string
	for _, i := range l {
		ids = append(ids, i.SHA)
	}
	pattern := regexp.QuoteMeta(term)
	if o.Word {
		pattern = `(?:^|\W)` + pattern + `(?:\W|$)`
	}
	if !o.Case {
		pattern = "(?i)" + pattern
	}
	re := regexp.MustCompile("(?m)" + pattern)
	stop := errors.New("enough")
	_ = n.each(ctx, ids, func(i int, data []byte) error {
		if gitn.Binary(data) || !re.Match(data) {
			return nil
		}
		found, number := 0, 0
		for line := range bytes.Lines(data) {
			number++
			if re.Match(bytes.TrimSuffix(line, []byte("\n"))) {
				out = append(out, GrepMatch{Path: l[i].Path, Line: number, Text: string(bytes.TrimSuffix(line, []byte("\n")))})
				if len(out) >= o.Limit {
					return stop
				}
				if found++; found == o.PerFile {
					break
				}
			}
		}
		return nil
	})
	return out
}

func (n native) person(s Signature, fallback Signature) gitn.Person {
	return gitn.Person{Name: cmp.Or(gitn.CleanName(s.Name), gitn.CleanName(fallback.Name)), Email: cmp.Or(gitn.CleanName(s.Email), gitn.CleanName(fallback.Email)), At: time.Now()}
}

func (n native) commitTree(ctx context.Context, news []gitn.Object, tree, message string, author, committer Signature, parents ...string) (string, error) {
	by := n.person(committer, Signature{"gitness", "noreply@localhost"})
	who := n.person(author, Signature{by.Name, by.Email})
	who.At = by.At
	c := gitn.EncodeCommit(tree, parents, who, by, message)
	if err := n.DB.Write(ctx, append(news, c)); err != nil {
		return "", err
	}
	return c.SHA, nil
}

// files are the changes of a commit which is being made.
type files struct {
	n     native
	root  string
	edits map[string]gitn.Entry
	news  []gitn.Object
}

func (f *files) at(ctx context.Context, p string) (gitn.Entry, error) {
	if e, ok := f.edits[p]; ok {
		return e, nil
	}
	l, err := f.n.At(ctx, []string{f.root}, p)
	if err != nil || l[0].Mode == gitn.Dir {
		return gitn.Entry{}, err
	}
	return l[0], nil
}

func (f *files) write(p, mode string, content []byte) {
	o := gitn.New(gitn.Blob, content)
	f.news = append(f.news, o)
	f.edits[p] = gitn.Entry{Mode: mode, SHA: o.SHA}
}

func (n native) files(ctx context.Context, parent string) (*files, error) {
	f := &files{n: n, root: gitn.EmptyTree, edits: map[string]gitn.Entry{}}
	if parent != "" {
		var err error
		if f.root, err = n.Parse(ctx, parent+"^{tree}"); err != nil {
			return nil, nativeError(err)
		}
	}
	return f, nil
}

func (n native) commitActions(ctx context.Context, parent, message string, author, committer Signature, actions []Action) (string, error) {
	f, err := n.files(ctx, parent)
	if err != nil {
		return "", err
	}
	const missing, exists = ActionError("A file with this name doesn't exist"), ActionError("A file with this name already exists")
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
		current, err := f.at(ctx, p)
		if err != nil {
			return "", err
		}
		if a.LastCommitID != "" && a.Action != "create" && parent != "" {
			last, err := n.lastChange(ctx, parent, a.edited(p))
			if err != nil {
				return "", err
			}
			if last != "" && last != a.LastCommitID {
				return "", ActionError("You are attempting to update a file that has changed since you started editing it.")
			}
		}
		mode := gitn.File
		if a.Executable {
			mode = gitn.Executable
		}
		switch a.Action {
		case "create":
			if current.Mode != "" {
				return "", exists
			}
			f.write(p, mode, content)
		case "update":
			if current.Mode == "" {
				return "", missing
			}
			f.write(p, current.Mode, content)
		case "delete":
			if current.Mode == "" {
				return "", missing
			}
			f.edits[p] = gitn.Entry{}
		case "move":
			from, err := cleanPath(a.PreviousPath)
			if err != nil {
				return "", err
			}
			old, err := f.at(ctx, from)
			if err != nil {
				return "", err
			}
			if old.Mode == "" {
				return "", missing
			}
			if current.Mode != "" {
				return "", exists
			}
			f.edits[from] = gitn.Entry{}
			if a.HasContent {
				f.write(p, old.Mode, content)
			} else {
				f.edits[p] = gitn.Entry{Mode: old.Mode, SHA: old.SHA}
			}
		case "chmod":
			if current.Mode == "" {
				return "", missing
			}
			f.edits[p] = gitn.Entry{Mode: mode, SHA: current.SHA}
		default:
			return "", ActionError("Unknown action: " + a.Action)
		}
	}
	tree, news, err := n.Edit(ctx, f.root, f.edits)
	if err != nil {
		return "", err
	}
	return n.commitTree(ctx, append(f.news, news...), tree, message, author, committer, parent)
}

func (n native) replace(ctx context.Context, parent, message string, by Signature, dirs []string, list []NewFile) (string, error) {
	f, err := n.files(ctx, parent)
	if err != nil {
		return "", err
	}
	for _, d := range dirs {
		l, err := n.At(ctx, []string{f.root}, d)
		if err != nil {
			return "", err
		}
		d = strings.Trim(d, "/")
		if l[0].Mode == gitn.Dir {
			inside, err := n.Walk(ctx, l[0].SHA, d, false)
			if err != nil {
				return "", err
			}
			for _, i := range inside {
				f.edits[i.Path] = gitn.Entry{}
			}
		} else if l[0].Mode != "" {
			f.edits[d] = gitn.Entry{}
		}
	}
	for _, x := range list {
		p, err := cleanPath(x.Path)
		if err != nil {
			return "", err
		}
		mode := gitn.File
		if x.Executable {
			mode = gitn.Executable
		}
		f.write(p, mode, x.Content)
	}
	tree, news, err := n.Edit(ctx, f.root, f.edits)
	if err != nil {
		return "", err
	}
	if parent != "" && tree == f.root {
		return "", ErrEmpty
	}
	return n.commitTree(ctx, append(f.news, news...), tree, message, by, by, parent)
}

func (n native) lastChange(ctx context.Context, rev, p string) (string, error) {
	sha, err := n.resolve(ctx, rev)
	if err != nil {
		return "", err
	}
	l, err := n.Log(ctx, []string{sha}, nil, gitn.LogOptions{Path: p, Limit: 1})
	if err != nil || len(l) == 0 {
		return "", err
	}
	return l[0].SHA, nil
}

func (n native) mergeTree(ctx context.Context, ours, theirs, base string) (tree string, conflicts []string, err error) {
	for _, rev := range []*string{&ours, &theirs, &base} {
		if *rev != "" {
			if *rev, err = n.Resolve(ctx, *rev); err != nil {
				return "", nil, nativeError(err)
			}
		}
	}
	m, err := n.MergeCommits(ctx, ours, theirs, base)
	if err != nil {
		return "", nil, nativeError(err)
	}
	if len(m.Conflicts) > 0 {
		return "", m.Conflicts, ErrConflict
	}
	return m.Tree, nil, n.DB.Write(ctx, m.News)
}

func (n native) tag(ctx context.Context, sha, message string, by Signature, name string) (string, error) {
	o, err := n.One(ctx, "", sha)
	if err != nil {
		return "", nativeError(err)
	}
	who := n.person(by, Signature{"gitness", "noreply@localhost"})
	t := gitn.New(gitn.Tag, []byte("object "+o.SHA+"\ntype "+o.Kind+"\ntag "+name+"\ntagger "+who.String()+"\n\n"+strings.TrimSpace(message)+"\n"))
	return t.SHA, n.DB.Write(ctx, []gitn.Object{t})
}

func (n native) diff(ctx context.Context, from, to string, paths ...string) ([]FileDiff, error) {
	trees := []string{gitn.EmptyTree, ""}
	for i, rev := range []string{from, to} {
		if rev != "" && rev != gitn.EmptyTree {
			var err error
			if trees[i], err = n.Parse(ctx, rev+"^{tree}"); err != nil {
				return nil, nativeError(err)
			}
		}
	}
	l, err := n.Diff(ctx, trees[0], trees[1], paths...)
	if err != nil {
		return nil, nativeError(err)
	}
	out := []FileDiff{}
	for _, f := range l {
		x := FileDiff{OldPath: f.OldPath, NewPath: f.NewPath, AMode: f.OldMode, BMode: f.NewMode, Diff: string(f.Text), NewFile: f.New, RenamedFile: f.Renamed, DeletedFile: f.Gone,
			Binary: f.Binary, TooLarge: f.Large, Additions: f.Added, Deletions: f.Deleted}
		if len(x.Diff) > maxFileDiff {
			x.TooLarge, x.Diff = true, ""
		}
		out = append(out, x)
	}
	return out, nil
}

func (n native) contributors(ctx context.Context, sha string) ([]*Contributor, error) {
	names := gitn.Mailmap{}
	if root, err := n.Parse(ctx, "HEAD^{tree}"); err == nil {
		if names, err = n.ReadMailmap(ctx, root); err != nil {
			return nil, err
		}
	}
	sha, err := n.Resolve(ctx, sha)
	if err != nil {
		return nil, nativeError(err)
	}
	l, err := n.Log(ctx, []string{sha}, nil, gitn.LogOptions{NoMerges: true})
	if err != nil {
		return nil, nativeError(err)
	}
	var list []*Contributor
	of := map[string]*Contributor{}
	for _, x := range l {
		name, email := names.Of(x.Author)
		key := strings.ToLower(strings.TrimSpace(email))
		c := of[key]
		if c == nil {
			c = &Contributor{Name: name, Email: email, Days: map[string]int{}}
			of[key], list = c, append(list, c)
		}
		c.Commits++
		c.Days[x.Committer.At.Format("2006-01-02")]++
	}
	return list, nil
}

func (n native) refNames(ctx context.Context) (map[string][]RefName, error) {
	out := map[string][]RefName{}
	for _, k := range [][2]string{{"refs/heads", "branch"}, {"refs/tags", "tag"}} {
		refs, err := n.refs(ctx, k[0])
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(refs))
		for name := range refs {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			sha := refs[name]
			if n.DB.Graph().Known(sha) {
				out[sha] = append(out[sha], RefName{k[1], strings.TrimPrefix(name, k[0]+"/")})
				continue
			}
			if c, err := n.Parse(ctx, sha+"^{}"); err == nil {
				sha = c
			}
			out[sha] = append(out[sha], RefName{k[1], strings.TrimPrefix(name, k[0]+"/")})
		}
	}
	return out, nil
}

// NameStatus is a file of a commit: A added, M modified, D deleted.
type NameStatus struct{ Status, Path string }

// Changed lists the files which aren't the same in two commits, without looking for the renames. An empty
// from is the parent of to: a merge has none then.
func (r Repo) Changed(ctx context.Context, from, to string) ([]NameStatus, error) {
	if r.Native == nil {
		args := []string{"diff-tree", "-r", "-z", "--root", "--no-commit-id", "--name-status", "--no-renames"}
		if from != "" {
			args = append(args, from)
		}
		out, err := r.Git(ctx, append(args, to)...)
		if err != nil {
			return nil, err
		}
		var list []NameStatus
		f := strings.Split(out, "\x00")
		for i := 0; i+1 < len(f); i += 2 {
			list = append(list, NameStatus{f[i], f[i+1]})
		}
		return list, nil
	}
	n := r.native()
	if from == "" {
		c, err := n.Commits(ctx, []string{to})
		if err != nil || len(c[0].Parents) > 1 {
			return nil, nativeError(err)
		}
		if len(c[0].Parents) == 1 {
			from = c[0].Parents[0]
		}
	}
	a, b := gitn.EmptyTree, ""
	var err error
	if from != "" {
		if a, err = n.Parse(ctx, from+"^{tree}"); err != nil {
			return nil, nativeError(err)
		}
	}
	if b, err = n.Parse(ctx, to+"^{tree}"); err != nil {
		return nil, nativeError(err)
	}
	l, err := n.Compare(ctx, a, b)
	var list []NameStatus
	for _, c := range l {
		s := "M"
		switch {
		case c.Old.Mode == "":
			s = "A"
		case c.New.Mode == "":
			s = "D"
		case (c.Old.Mode == gitn.Symlink) != (c.New.Mode == gitn.Symlink) || (c.Old.Mode == gitn.Link) != (c.New.Mode == gitn.Link):
			s = "T"
		}
		list = append(list, NameStatus{s, c.Path})
	}
	return list, nativeError(err)
}

// Names lists all the files of a commit.
func (r Repo) Names(ctx context.Context, sha string) ([]string, error) {
	if r.Native == nil {
		out, err := r.Git(ctx, "ls-tree", "-r", "-z", "--name-only", sha)
		if err != nil || out == "" {
			return nil, err
		}
		return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
	}
	n := r.native()
	_, root, err := n.root(ctx, sha)
	if err != nil {
		return nil, err
	}
	l, err := n.Walk(ctx, root, "", false)
	var out []string
	for _, i := range l {
		out = append(out, i.Path)
	}
	return out, nativeError(err)
}

// LastChange is the last commit which changed a path, empty when there's none.
func (r Repo) LastChange(ctx context.Context, rev, p string) (string, error) {
	if r.Native != nil {
		return r.native().lastChange(ctx, rev, p)
	}
	return r.Git(ctx, "log", "-1", "--format=%H", "--end-of-options", rev, "--", p)
}

// MergeBases are all the best common ancestors.
func (r Repo) MergeBases(ctx context.Context, a, b string) ([]string, error) {
	if r.Native != nil {
		l, err := r.native().mergeBases(ctx, a, b)
		return l, nativeError(err)
	}
	out, err := r.Git(ctx, "merge-base", "--all", a, b)
	var e *Error
	if errors.As(err, &e) && e.Stderr == "" {
		return nil, nil // none in common
	}
	return strings.Fields(out), err
}

// BranchOf is a branch which has a commit, the first by its name. Empty: there's none.
func (r Repo) BranchOf(ctx context.Context, sha string) (string, error) {
	if r.Native != nil {
		const heads = "refs/heads/"
		refs, err := r.Native.Refs(ctx, heads)
		if err != nil {
			return "", nativeError(err)
		}
		for _, name := range slices.Sorted(maps.Keys(refs)) {
			if ok, err := r.native().IsAncestor(ctx, sha, refs[name]); ok || err != nil {
				return strings.TrimPrefix(name, heads), nativeError(err)
			}
		}
		return "", nil
	}
	return r.Git(ctx, "for-each-ref", "--contains", sha, "--format=%(refname:short)", "--count=1", "refs/heads/")
}

// TagMessage is the message of an annotated tag, empty for a light one.
func (r Repo) TagMessage(ctx context.Context, name string) string {
	if r.Native != nil {
		n := r.native()
		refs, _ := n.DB.Find(ctx, "refs/tags/"+name)
		if o, err := n.One(ctx, gitn.Tag, refs["refs/tags/"+name]); err == nil {
			return strings.TrimRight(gitn.ParseTag(o.Data).Message, "\n")
		}
		return ""
	}
	out, _ := r.Git(ctx, "for-each-ref", "--format=%(if:equals=tag)%(objecttype)%(then)%(contents)%(end)", "refs/tags/"+name)
	return out
}

func (n native) mergeBases(ctx context.Context, a, b string) ([]string, error) {
	for _, rev := range []*string{&a, &b} {
		var err error
		if *rev, err = n.Resolve(ctx, *rev); err != nil {
			return nil, err
		}
	}
	return n.MergeBases(ctx, a, b)
}

func (n native) authors(ctx context.Context) ([]Signature, error) {
	tips, err := n.Tips(ctx, "refs/heads/")
	if err != nil {
		return nil, err
	}
	shas, err := n.Order(ctx, tips, nil)
	if err != nil {
		return nil, err
	}
	counts := map[Signature]int{}
	for part := range slices.Chunk(shas, 2000) {
		l, err := n.Commits(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, c := range l {
			counts[Signature{Name: strings.TrimSpace(c.Author.Name), Email: strings.ToLower(c.Author.Email)}]++
		}
	}
	return slices.SortedFunc(maps.Keys(counts), func(a, b Signature) int {
		return cmp.Or(counts[b]-counts[a], strings.Compare(a.Name, b.Name), strings.Compare(a.Email, b.Email))
	}), nil
}
