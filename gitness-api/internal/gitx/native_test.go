package gitx

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"gitness-api/internal/gitn"
	"gitness-api/internal/gitn/gitntest"
)

// The engine must answer as git does: each repository made here by git is read by both.

type world struct {
	t       *testing.T
	rnd     *rand.Rand
	dir     string
	clock   int64
	git     Repo
	native  Repo
	memory  *gitntest.Memory
	commits []string
}

func (w *world) run(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", w.dir}, args...)...) // #nosec G204 -- a test
	w.clock += int64(w.rnd.Intn(3)) * 60
	at := fmt.Sprintf("%d %s", w.clock, []string{"+0000", "+0200", "-0530"}[w.rnd.Intn(3)])
	who := []string{"Ada", "Bob", "Zoé"}[w.rnd.Intn(3)]
	cmd.Env = append(Env(), "GIT_AUTHOR_NAME="+who, "GIT_AUTHOR_EMAIL="+strings.ToLower(who)+"@example.com", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@example.com", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w *world) must(args ...string) string {
	w.t.Helper()
	out, err := w.run(args...)
	if err != nil {
		w.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return out
}

func (w *world) text(n int) string {
	var b strings.Builder
	for range n {
		b.WriteString([]string{"", "\t", "  ", "    "}[w.rnd.Intn(4)] + []string{"if x {", "}", "", "return y", "func run() {", "a = b", "// a note", "call(1)", "end"}[w.rnd.Intn(9)])
		if w.rnd.Intn(3) == 0 {
			fmt.Fprintf(&b, " %d", w.rnd.Intn(50))
		}
		b.WriteString("\n")
	}
	s := b.String()
	if w.rnd.Intn(8) == 0 {
		s = strings.TrimSuffix(s, "\n")
	}
	return s
}

func (w *world) files() []string {
	out, _ := w.run("ls-files")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func (w *world) change() {
	dirs := []string{"", "src/", "src/api/", "docs/", "a b/"}
	for range 1 + w.rnd.Intn(4) {
		files := w.files()
		k := w.rnd.Intn(10)
		if len(files) == 0 || k < 3 {
			name := dirs[w.rnd.Intn(len(dirs))] + fmt.Sprintf("f%d.%s", w.rnd.Intn(12), []string{"txt", "go", "bin"}[w.rnd.Intn(3)])
			p := filepath.Join(w.dir, name)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			data := w.text(5 + w.rnd.Intn(60))
			if strings.HasSuffix(name, ".bin") {
				data = "\x00\x01" + data
			}
			_ = os.Remove(p)
			if w.rnd.Intn(12) == 0 {
				_ = os.Symlink("target", p)
			} else {
				_ = os.WriteFile(p, []byte(data), 0o644)
			}
			_, _ = w.run("add", "-A")
			continue
		}
		f := files[w.rnd.Intn(len(files))]
		p := filepath.Join(w.dir, f)
		switch {
		case k < 7: // some lines
			i, err := os.Lstat(p)
			if err != nil || !i.Mode().IsRegular() {
				continue
			}
			b, _ := os.ReadFile(p)
			l := strings.SplitAfter(string(b), "\n")
			for range 1 + w.rnd.Intn(3) {
				at := w.rnd.Intn(len(l))
				switch w.rnd.Intn(3) {
				case 0:
					l = slices.Insert(l, at, w.text(1+w.rnd.Intn(4)))
				case 1:
					l = slices.Delete(l, at, min(len(l), at+1+w.rnd.Intn(4)))
				default:
					l[at] = w.text(1)
				}
				if len(l) == 0 {
					l = []string{"x\n"}
				}
			}
			_ = os.WriteFile(p, []byte(strings.Join(l, "")), i.Mode()&0o777)
		case k == 7:
			_ = os.Remove(p)
		case k == 8:
			to := dirs[w.rnd.Intn(len(dirs))] + fmt.Sprintf("m%d.txt", w.rnd.Intn(30))
			_ = os.MkdirAll(filepath.Dir(filepath.Join(w.dir, to)), 0o755)
			_, _ = w.run("mv", f, to)
		default:
			_, _ = w.run("update-index", "--chmod=+x", f)
			_ = os.Chmod(p, 0o755)
		}
		_, _ = w.run("add", "-A")
	}
}

func newWorld(t *testing.T, seed int64, steps int) *world {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	w := &world{t: t, rnd: rand.New(rand.NewSource(seed)), dir: t.TempDir(), clock: 1_700_000_000}
	w.must("init", "-q", "-b", "main")
	branches := []string{"main"}
	for i := range steps {
		w.change()
		if _, err := w.run("commit", "-q", "-m", fmt.Sprintf("change %d\n\nAbout Thing-%d\n", i, w.rnd.Intn(5))); err != nil {
			continue
		}
		switch k := w.rnd.Intn(8); {
		case k == 0 && len(branches) < 6:
			b := fmt.Sprintf("feat/b%d", i)
			w.must("switch", "-q", "-c", b)
			branches = append(branches, b)
		case k == 1:
			w.must("switch", "-q", branches[w.rnd.Intn(len(branches))])
		case k == 2:
			if _, err := w.run("merge", "-q", "--no-ff", "-m", "merge", branches[w.rnd.Intn(len(branches))]); err != nil {
				_, _ = w.run("merge", "--abort")
			}
		case k == 3:
			if w.rnd.Intn(2) == 0 {
				_, _ = w.run("tag", fmt.Sprintf("v1.%d", i))
			} else {
				_, _ = w.run("tag", "-a", "-m", "version\n\nnotes", fmt.Sprintf("v1.%d", i))
			}
		}
	}
	w.must("symbolic-ref", "HEAD", "refs/heads/main")
	w.git = Repo{Dir: filepath.Join(w.dir, ".git")}
	w.commits = strings.Fields(w.must("rev-list", "--all"))
	w.memory = gitntest.New()
	load(t, w.git, w.memory)
	w.native = Repo{Native: w.memory}
	return w
}

func load(t *testing.T, git Repo, m *gitntest.Memory) {
	t.Helper()
	ctx := context.Background()
	raw, err := git.run(ctx, nil, nil, "cat-file", "--batch-all-objects", "--batch")
	if err != nil {
		t.Fatal(err)
	}
	for len(raw) > 0 {
		head, rest, _ := bytes.Cut(raw, []byte("\n"))
		var o gitn.Object
		size := 0
		if _, err := fmt.Sscan(string(head), &o.SHA, &o.Kind, &size); err != nil {
			t.Fatal(err)
		}
		o.Data, raw = rest[:size:size], rest[size+1:]
		m.Objects[o.SHA] = o
	}
	refs, err := git.RefMap(ctx, "refs/")
	if err != nil {
		t.Fatal(err)
	}
	for name, sha := range refs {
		m.Names["refs/"+name] = sha
	}
	m.Names["HEAD"] = "ref: refs/heads/" + git.DefaultBranch(ctx)
}

func same(t *testing.T, what string, git, native any) bool {
	t.Helper()
	a, _ := json.MarshalIndent(git, "", " ")
	b, _ := json.MarshalIndent(native, "", " ")
	if bytes.Equal(a, b) || string(a) == "null" && string(b) == "[]" || string(b) == "null" && string(a) == "[]" {
		return true
	}
	x, y := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	i := 0
	for i < len(x) && i < len(y) && x[i] == y[i] {
		i++
	}
	cut := func(l []string) string { return strings.Join(l[max(0, min(i, len(l))-4):min(len(l), i+6)], "\n") }
	t.Errorf("%s: from the line %d\n--- git\n%s\n--- gitness\n%s", what, i, cut(x), cut(y))
	return false
}

func utc(l []Commit) []Commit {
	for i := range l {
		l[i].AuthoredDate, l[i].CommittedDate = l[i].AuthoredDate.Truncate(time.Second), l[i].CommittedDate.Truncate(time.Second)
		if len(l[i].Parents) == 0 {
			l[i].Parents = nil
		}
	}
	return l
}

func TestNativeReads(t *testing.T) {
	ctx := context.Background()
	for seed := range int64(6) {
		w := newWorld(t, seed, 45)
		pick := func() string { return w.commits[w.rnd.Intn(len(w.commits))] }
		both := func(what string, f func(r Repo) any) {
			t.Helper()
			same(t, fmt.Sprintf("seed %d: %s", seed, what), f(w.git), f(w.native))
		}
		revs := []string{"main", "HEAD", "HEAD~2", "main^", "main~1^2", "v1.3", "nothing", w.commits[0][:9], "main^{tree}", "refs/heads/main", "HEAD^{commit}~1", "feat/b1"}
		for _, rev := range revs {
			both("resolve "+rev, func(r Repo) any { s, err := r.Resolve(ctx, rev); return []any{s, err != nil} })
			both("ref "+rev, func(r Repo) any { return r.Ref(ctx, rev) })
		}
		logs := func(rev string, o LogOptions) {
			both(fmt.Sprintf("log %s %+v", rev, o), func(r Repo) any { l, err := r.Log(ctx, rev, o); return []any{utc(l), err != nil} })
		}
		logs("main", LogOptions{})
		logs("main", LogOptions{Stats: true})
		logs("main", LogOptions{Skip: 3, Limit: 5})
		logs("main", LogOptions{FirstParent: true})
		logs("main", LogOptions{Search: "thing-3"})
		logs("main", LogOptions{Author: "Bob"})
		logs("main", LogOptions{Authors: []string{"zo", "bob@"}, Limit: 7})
		logs("main", LogOptions{Since: time.Unix(1_700_001_000, 0).UTC().Format(time.RFC3339)})
		logs("", LogOptions{All: true, DateOrder: true})
		logs("", LogOptions{Heads: true, DateOrder: true, Limit: 20})
		files, _ := w.git.Tree(ctx, "main", "", true)
		for i := range files {
			if i%2 == 0 {
				logs("main", LogOptions{Path: files[i].Path})
			}
		}
		for range 12 {
			a, b := pick(), pick()
			both("ancestor", func(r Repo) any { return r.IsAncestor(ctx, a, b) })
			both("bases", func(r Repo) any { l, err := r.MergeBases(ctx, a, b); sort.Strings(l); return []any{l, err} })
			both("count "+a+".."+b, func(r Repo) any { return r.Count(ctx, a+".."+b) })
			logs(a+".."+b, LogOptions{})
			both("containing", func(r Repo) any { l := r.Containing(ctx, a, "refs/heads"); sort.Strings(l); return l })
			both("sequence", func(r Repo) any {
				n, _ := r.Sequence(ctx, a, true)
				m, _ := r.Sequence(ctx, a, false)
				return []int{n, m}
			})
			both("changed", func(r Repo) any {
				l, _ := r.Changed(ctx, a, b)
				m, _ := r.Changed(ctx, "", a)
				return [][]NameStatus{l, m}
			})
			both("names", func(r Repo) any { l, _ := r.Names(ctx, a); return l })
			both("tree", func(r Repo) any {
				l, _ := r.Tree(ctx, a, "src", false)
				m, _ := r.Tree(ctx, a, "", true)
				return [][]TreeEntry{l, m}
			})
			both("grep", func(r Repo) any { return r.Grep(ctx, a, "CALL(1)", GrepOptions{PerFile: 3, Limit: 40}) })
			both("grep, case", func(r Repo) any { return r.Grep(ctx, a, "call", GrepOptions{Case: true, Limit: 40}) })
			both("grep, word", func(r Repo) any { return r.Grep(ctx, a, "a", GrepOptions{Word: true, Limit: 40}) })
		}
		both("merged", func(r Repo) any { m := r.MergedInto(ctx, w.git.Ref(ctx, "refs/heads/main")); return m })
		for _, sort := range []string{"", "updated_desc", "name_desc", "version_desc"} {
			for _, prefix := range []string{"refs/tags", "refs/heads/"} {
				both("refs "+prefix+" "+sort, func(r Repo) any {
					l, err := r.Refs(ctx, prefix, "", sort)
					for i := range l {
						utc([]Commit{l[i].Commit})
						l[i].Commit.Parents = nil
					}
					return []any{l, err}
				})
			}
		}
		both("names of refs", func(r Repo) any { m, err := r.RefNames(ctx); return []any{m, err} })
		both("map of refs", func(r Repo) any { m, err := r.RefMap(ctx, "refs/heads/"); return []any{m, err} })
		both("contributors", func(r Repo) any { l, err := r.Contributors(ctx, "main"); return []any{l, err} })
		both("default", func(r Repo) any { return []any{r.DefaultBranch(ctx), r.IsEmpty(ctx), r.TagMessage(ctx, "v1.3")} })
	}
}

// The differences must be right, and nearly always the ones of git: the shortest one isn't unique.
func TestNativeDiffs(t *testing.T) {
	ctx := context.Background()
	all, other, renames, blames, badBlames := 0, 0, 0, 0, 0
	for seed := range int64(6) {
		w := newWorld(t, 100+seed, 40)
		for range 30 {
			a, b := w.commits[w.rnd.Intn(len(w.commits))], w.commits[w.rnd.Intn(len(w.commits))]
			x, err := w.git.Diff(ctx, a, b)
			if err != nil {
				t.Fatal(err)
			}
			y, err := w.native.Diff(ctx, a, b)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range y {
				if f.RenamedFile {
					renames++
				}
			}
			strip := func(l []FileDiff) (out []FileDiff) {
				for _, f := range l {
					f.Diff, f.Additions, f.Deletions = "", 0, 0
					out = append(out, f)
				}
				slices.SortFunc(out, func(a, b FileDiff) int { return strings.Compare(a.NewPath+a.OldPath, b.NewPath+b.OldPath) })
				return out
			}
			all++
			if !reflect.DeepEqual(strip(x), strip(y)) {
				other++
				continue
			}
			for i := range x {
				all++
				if x[i].Diff != y[i].Diff {
					other++
				}
			}
			// Whatever the choices, git must find the same files after it.
			apply(t, w, a, b, y)
		}
		files, _ := w.git.Tree(ctx, "main", "", true)
		for _, f := range files {
			if f.Type != "blob" {
				continue
			}
			lines := func(r Repo) (out []string) {
				l, err := r.Blame(ctx, "main", f.Path)
				if err != nil {
					t.Fatal(err)
				}
				for _, g := range l {
					for _, s := range g.Lines {
						out = append(out, g.Commit.ID+" "+g.Commit.AuthorName+" "+g.Commit.Message+" "+s)
					}
				}
				return out
			}
			x, y := lines(w.git), lines(w.native)
			if len(x) != len(y) {
				t.Fatalf("%s: %d lines, git has %d", f.Path, len(y), len(x))
			}
			for i := range x {
				blames++
				if x[i] != y[i] {
					badBlames++
				}
			}
		}
	}
	t.Logf("%d differences, %d not as git; %d renames; %d lines of blame, %d not as git", all, other, renames, blames, badBlames)
	if renames == 0 || other*20 > all || badBlames*50 > blames {
		t.Error("too far from git")
	}
}

// apply gives a difference to git, and checks what it makes.
func apply(t *testing.T, w *world, a, b string, l []FileDiff) {
	t.Helper()
	// A link which becomes a file is deleted and made again: git apply wants both at once.
	gone := map[string]bool{}
	for _, f := range l {
		gone[f.OldPath] = gone[f.OldPath] || f.DeletedFile
	}
	l = slices.DeleteFunc(slices.Clone(l), func(f FileDiff) bool { return f.NewFile && gone[f.NewPath] })
	var p strings.Builder
	for _, f := range l {
		if f.Binary || f.NewFile && f.BMode == "120000" || f.Diff == "" || f.DeletedFile {
			continue
		}
		from := "a/" + f.OldPath
		if f.NewFile {
			from = "/dev/null"
		}
		fmt.Fprintf(&p, "--- %s\t\n+++ b/%s\t\n%s", from, f.OldPath, f.Diff)
	}
	if p.Len() == 0 {
		return
	}
	index := filepath.Join(t.TempDir(), "index")
	env := []string{"GIT_INDEX_FILE=" + index}
	ctx := context.Background()
	if _, err := w.git.run(ctx, nil, env, "read-tree", a); err != nil {
		t.Fatal(err)
	}
	if _, err := w.git.run(ctx, strings.NewReader(p.String()), env, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
		t.Fatalf("%s..%s: %v\n%s", a, b, err, p.String())
	}
	for _, f := range l {
		if f.Binary || f.Diff == "" || f.DeletedFile || f.NewFile && f.BMode == "120000" {
			continue
		}
		got, err := w.git.run(ctx, nil, env, "show", ":"+f.OldPath)
		want, err2 := w.git.ReadFile(ctx, b, f.NewPath, 0)
		if err != nil || err2 != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s isn't what it must be: %v %v", f.NewPath, err, err2)
		}
	}
}

func TestNativeMerges(t *testing.T) {
	ctx := context.Background()
	clean, conflicts, other := 0, 0, 0
	for seed := range int64(10) {
		w := newWorld(t, 200+seed, 40)
		if seed == 0 {
			if _, _, err := w.git.MergeTree(ctx, "main", "main", "main"); err != nil {
				t.Skip("git is too old to merge without a directory")
			}
		}
		for range 40 {
			a, b := w.commits[w.rnd.Intn(len(w.commits))], w.commits[w.rnd.Intn(len(w.commits))]
			x, _, err := w.git.MergeTree(ctx, a, b, "")
			y, l, err2 := w.native.MergeTree(ctx, a, b, "")
			if err != nil && !errors.Is(err, ErrConflict) || err2 != nil && !errors.Is(err2, ErrConflict) {
				t.Fatal(err, err2)
			}
			switch {
			case err == nil && err2 == nil && x == y:
				clean++
			case err == nil && err2 == nil:
				t.Errorf("seed %d: %s + %s aren't merged as git does: %s, git has %s", seed, a, b, y, x)
			case err != nil && err2 != nil:
				conflicts++
				if len(l) == 0 {
					t.Error("a conflict without a path")
				}
			default:
				other++
				t.Logf("seed %d: %s + %s: git %q %v, gitness %q %v %v", seed, a[:8], b[:8], x, err, y, err2, l)
			}
		}
	}
	t.Logf("%d merges as git, %d conflicts as git, %d not", clean, conflicts, other)
	if clean < 50 || conflicts < 20 || other*20 > clean+conflicts {
		t.Error("too far from git")
	}
}

func TestNativeWrites(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, 7, 30)
	by := Signature{"Ada <x>", "ada@example.com"}
	head, _ := w.git.Resolve(ctx, "main")
	tree := func(r Repo, sha string, err error) any {
		if err != nil {
			return []any{err.Error()}
		}
		c, err2 := r.CommitByRev(ctx, sha)
		return []any{c.Tree, c.Parents, c.Message, c.AuthorName, c.CommitterEmail, err2}
	}
	both := func(what string, f func(r Repo) (string, error)) {
		t.Helper()
		x, err := f(w.git)
		y, err2 := f(w.native)
		same(t, what, tree(w.git, x, err), tree(w.native, y, err2))
	}
	files, _ := w.git.Names(ctx, head)
	for name, l := range map[string][]Action{
		"create":        {{Action: "create", FilePath: "new/x.txt", Content: "é\n"}, {Action: "create", FilePath: "run.sh", Content: "x", Executable: true}},
		"exists":        {{Action: "create", FilePath: files[0], Content: "x"}},
		"update":        {{Action: "update", FilePath: files[0], Content: "eA==", Encoding: "base64"}, {Action: "delete", FilePath: files[1]}},
		"missing":       {{Action: "delete", FilePath: "nothing"}},
		"move":          {{Action: "move", PreviousPath: files[0], FilePath: "moved/" + files[0]}, {Action: "chmod", FilePath: files[1], Executable: true}},
		"move, content": {{Action: "move", PreviousPath: files[2], FilePath: "m", Content: "y", HasContent: true}},
		"move, stale":   {{Action: "move", PreviousPath: files[0], FilePath: "m", LastCommitID: head[:39] + "x"}},
		"bad":           {{Action: "create", FilePath: "../x"}},
		"twice":         {{Action: "create", FilePath: "t", Content: "1"}, {Action: "update", FilePath: "t", Content: "2"}},
		"dir":           {{Action: "delete", FilePath: files[0]}, {Action: "create", FilePath: files[0] + "/in", Content: "2"}},
	} {
		both(name, func(r Repo) (string, error) { return r.CommitActions(ctx, head, "a message\n\nmore", by, by, l) })
	}
	both("first commit", func(r Repo) (string, error) {
		return r.CommitActions(ctx, "", "first", by, Signature{}, []Action{{Action: "create", FilePath: "a", Content: "b"}})
	})
	both("replace", func(r Repo) (string, error) {
		return r.Replace(ctx, head, "again", by, []string{"src", "docs"}, []NewFile{{Path: "docs/a", Content: []byte("1")}, {Path: "z/y", Content: []byte("2"), Executable: true}})
	})
	for i, c := range w.commits {
		if i%3 == 0 {
			both("cherry-pick "+c, func(r Repo) (string, error) { s, err := r.CherryPick(ctx, c, head, "", by); return s, plain(err) })
			both("revert "+c, func(r Repo) (string, error) { s, err := r.Revert(ctx, c, head, by); return s, plain(err) })
			both("rebase "+c, func(r Repo) (string, error) { // the commits in between have the time of their creation
				s, err := r.Rebase(ctx, c, head, by)
				if err != nil {
					return "", plain(err)
				}
				t, err := r.rootOf(ctx, s)
				if err != nil {
					return "", err
				}
				return r.commitTree(ctx, t, "rebased", by, by, head)
			})
		}
	}
	for _, r := range []Repo{w.git, w.native} {
		if err := errors.Join(r.CreateTag(ctx, "light", head, "", by), r.CreateTag(ctx, "heavy", head, "a\nb", by), r.UpdateRef(ctx, "refs/heads/x", head, ""), r.SetDefaultBranch(ctx, "x"), r.DeleteRef(ctx, "refs/heads/main")); err != nil {
			t.Fatal(err)
		}
		if err := r.UpdateRefs(ctx, RefUpdate{Ref: "refs/heads/x", New: w.commits[1]}); err == nil {
			t.Error("a reference which exists was created")
		}
		if r.DefaultBranch(ctx) != "x" || r.Ref(ctx, "refs/heads/main") != "" || r.TagMessage(ctx, "heavy") != "a\nb" {
			t.Error("the references aren't right")
		}
	}
}

// plain keeps the kind of an error: git has its own words.
func plain(err error) error {
	for _, e := range []error{ErrConflict, ErrEmpty, ErrNotFound} {
		if errors.Is(err, e) {
			return e
		}
	}
	return err
}

func TestNativeArchives(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, 3, 25)
	_ = os.WriteFile(filepath.Join(w.dir, ".gitattributes"), []byte("docs export-ignore\n*.go linguist-vendored=true text\nsrc/** -text\n[attr]mine linguist-generated\n/f1.txt mine\n*.bin binary\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(w.dir, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(w.dir, "src/.gitattributes"), []byte("f1.go !linguist-vendored\n"), 0o600)
	w.must("add", "-A")
	w.must("commit", "-q", "-m", "attributes")
	load(t, w.git, w.memory)
	names, _ := w.git.Names(ctx, "HEAD")
	attrs := func(r Repo) any {
		m, err := r.Attributes(ctx, "HEAD", names, "linguist-vendored", "linguist-generated", "text", "diff")
		return []any{m, err}
	}
	same(t, "attributes", attrs(w.git), attrs(w.native))
	list := func(format string) func(r Repo) any {
		return func(r Repo) any {
			var b bytes.Buffer
			if err := r.Archive(ctx, w.git.Ref(ctx, "HEAD"), format, "shop-main", "", &b); err != nil {
				t.Fatal(err)
			}
			out := []string{}
			if format == "zip" {
				z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range z.File {
					in, _ := f.Open()
					data, _ := io.ReadAll(in)
					out = append(out, fmt.Sprintf("%s %v %q", f.Name, f.Mode()&(os.ModeSymlink|0o100), data))
				}
				return append(out, z.Comment)
			}
			for in := tar.NewReader(&b); ; {
				h, err := in.Next()
				if err != nil {
					return out
				}
				data, _ := io.ReadAll(in)
				out = append(out, fmt.Sprintf("%s %c %o %s %d %q %v", h.Name, h.Typeflag, h.Mode, h.Linkname, h.ModTime.Unix(), data, h.PAXRecords))
			}
		}
	}
	for _, format := range []string{"zip", "tar"} {
		same(t, format, list(format)(w.git), list(format)(w.native))
	}
}

// The packs: what git writes is read here, and what is written here is read by git.
func TestNativePacks(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, 11, 60)
	all := slices.Sorted(maps.Keys(w.memory.Objects))
	check := func(pack []byte, want int, outside func(string) (gitn.Object, error)) []gitn.Packed {
		t.Helper()
		l, err := gitn.ReadPack(ctx, bytes.NewReader(pack), int64(len(pack)), outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(l) != want {
			t.Fatalf("%d objects, not %d", len(l), want)
		}
		for _, p := range l {
			o := w.memory.Objects[p.SHA]
			if o.Kind != p.Kind || int64(len(o.Data)) != p.Size || p.Kind == gitn.Commit && !bytes.Equal(o.Data, p.Data) {
				t.Fatalf("%s isn't the same", p.SHA)
			}
		}
		return l
	}
	none := func(string) (gitn.Object, error) { return gitn.Object{}, gitn.ErrNotFound }
	for _, args := range [][]string{{"--delta-base-offset"}, {}, {"--window=0"}} {
		out, err := w.git.run(ctx, strings.NewReader(strings.Join(all, "\n")+"\n"), nil, append([]string{"pack-objects", "--stdout", "-q"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		deltas := 0
		for _, p := range check(out, len(all), none) {
			if p.Base != "" {
				deltas++
			}
		}
		if deltas == 0 && len(args) != 1 {
			t.Error("no delta was tested")
		}
		for _, at := range []int{15, len(out) / 2, len(out) - 3} {
			bad := bytes.Clone(out)
			bad[at] ^= 0x10
			if _, err := gitn.ReadPack(ctx, bytes.NewReader(bad), int64(len(bad)), none); err == nil {
				t.Error("a damaged pack was read")
			}
		}
	}
	thin, err := w.git.run(ctx, strings.NewReader("^"+w.commits[len(w.commits)/3]+"\n"), nil, "pack-objects", "--stdout", "-q", "--revs", "--all", "--thin")
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	if _, err := gitn.ReadPack(ctx, bytes.NewReader(thin), int64(len(thin)), func(sha string) (gitn.Object, error) {
		asked++
		if o, ok := w.memory.Objects[sha]; ok {
			return o, nil
		}
		return gitn.Object{}, gitn.ErrNotFound
	}); err != nil || asked == 0 {
		t.Fatal(err, asked)
	}
	// Our own deltas.
	var b bytes.Buffer
	p, err := gitn.NewPackWriter(&b, len(all))
	if err != nil {
		t.Fatal(err)
	}
	last, deltas := map[string]gitn.Object{}, 0
	for _, sha := range all {
		o := w.memory.Objects[sha]
		base, data := "", o.Data
		if x, ok := last[o.Kind]; ok {
			if d := gitn.NewIndex(x.Data).Delta(o.Data, len(o.Data)*3/4); d != nil {
				if y, err := gitn.Patch(x.Data, d); err != nil || !bytes.Equal(y, o.Data) {
					t.Fatal("a delta doesn't give its object", err)
				}
				base, data = x.SHA, d
				deltas++
			}
		}
		last[o.Kind] = o
		if _, err := p.Add(o.Kind, base, int64(len(data)), gitn.Zip(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Close(); err != nil || deltas == 0 {
		t.Fatal(err, deltas)
	}
	check(b.Bytes(), len(all), none)
	fresh, err := Init(ctx, filepath.Join(t.TempDir(), "x.git"), "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.run(ctx, &b, nil, "index-pack", "--stdin"); err != nil {
		t.Fatal(err)
	}
	if err := fresh.UpdateRef(ctx, "refs/heads/main", w.git.Ref(ctx, "refs/heads/main"), ""); err != nil {
		t.Fatal(err)
	}
	if out, err := fresh.Git(ctx, "fsck", "--full"); err != nil || strings.Contains(out, "missing") {
		t.Fatal(out, err)
	}
}

// What a fetch sends is enough for git, and no more than what git sends.
func TestNativeFetch(t *testing.T) {
	ctx := context.Background()
	for seed := range int64(4) {
		w := newWorld(t, 20+seed, 60)
		tip := w.git.Ref(ctx, "refs/heads/main")
		have := func(args ...string) []string { return strings.Fields(w.must(append([]string{"rev-list"}, args...)...)) }
		n := gitn.Repo{DB: w.memory}
		total := func(what string, f gitn.Fetch, args ...string) {
			t.Helper()
			p, err := n.Plan(ctx, f)
			if err != nil {
				t.Fatal(what, err)
			}
			got := map[string]bool{}
			for _, sha := range p.Objects {
				if got[sha] {
					t.Errorf("%s: %s is there twice", what, sha)
				}
				got[sha] = true
			}
			want := have(append([]string{"--objects", "--no-object-names"}, args...)...)
			for _, sha := range want {
				if !got[sha] {
					t.Errorf("%s: %s is missing", what, sha)
				}
			}
			if len(got) > len(want)*3/2+5 {
				t.Errorf("%s: %d objects, git has %d", what, len(got), len(want))
			}
		}
		below := have(tip)
		mid := below[len(below)/2]
		total("clone", gitn.Fetch{Wants: []string{mid}}, mid)
		total("clone again", gitn.Fetch{Wants: []string{tip}}, tip)
		total("clone the same", gitn.Fetch{Wants: []string{tip}}, tip)
		total("clone less", gitn.Fetch{Wants: []string{mid}}, mid)
		total("fetch", gitn.Fetch{Wants: []string{tip}, Haves: []string{mid}}, tip, "^"+mid)
		total("no files", gitn.Fetch{Wants: []string{tip}, Filter: gitn.Filter{Blobs: true}}, tip, "--filter=blob:none")
		total("small files", gitn.Fetch{Wants: []string{tip}, Filter: gitn.Filter{Blobs: true, BlobLimit: 100}}, tip, "--filter=blob:limit=100")
		total("no directories", gitn.Fetch{Wants: []string{tip}, Filter: gitn.Filter{Trees: true, Blobs: true}}, tip, "--filter=tree:0")
		file, err := n.Pack(ctx, []string{tip}, nil)
		if err != nil {
			t.Fatal(err)
		}
		fresh, err := w.native.Export(ctx, filepath.Join(t.TempDir(), "x.git"), "refs/")
		if err != nil {
			t.Fatal(err)
		}
		if out, err := fresh.Git(ctx, "fsck", "--full", "--strict"); err != nil || strings.Contains(out, "missing") {
			t.Fatal(out, err)
		}
		same(t, "exported refs", w.must("for-each-ref"), func() string { s, _ := fresh.Git(ctx, "for-each-ref"); return strings.TrimSpace(s) }())
		if ok, err := n.Complete(ctx, []string{tip}, nil); err != nil || !ok {
			t.Error("the history isn't complete", err)
		}
		// Without one of its objects, it isn't.
		broken := gitntest.New()
		if _, err := broken.Ingest(ctx, file); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(file)
		if ok, err := (gitn.Repo{DB: broken}).Complete(ctx, []string{tip}, nil); err != nil || !ok {
			t.Error("the pack isn't complete", err)
		}
		for i, sha := range slices.Sorted(maps.Keys(broken.Objects)) {
			if i%9 != 0 || sha == tip {
				continue
			}
			o := broken.Objects[sha]
			delete(broken.Objects, sha)
			less := gitntest.New()
			less.Objects = broken.Objects
			if ok, err := (gitn.Repo{DB: less}).Complete(ctx, []string{tip}, nil); err != nil || ok {
				t.Errorf("nobody saw that the %s %s is missing (%v)", o.Kind, sha, err)
			}
			broken.Objects[sha] = o
		}
		same(t, "authors", func() []Signature { l, _ := w.git.Authors(ctx); sortSignatures(l); return l }(), func() []Signature { l, _ := w.native.Authors(ctx); sortSignatures(l); return l }())
	}
}

func sortSignatures(l []Signature) {
	slices.SortFunc(l, func(a, b Signature) int { return strings.Compare(a.Email+a.Name, b.Email+b.Name) })
}
