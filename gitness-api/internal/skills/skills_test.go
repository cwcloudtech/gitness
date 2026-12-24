package skills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitness-api/internal/gitx"
)

var by = gitx.Signature{Name: "Ann", Email: "ann@example.com"}

func newRepo(t *testing.T, files map[string]string) (gitx.Repo, string) {
	t.Helper()
	repo, err := gitx.Init(context.Background(), filepath.Join(t.TempDir(), "r.git"), "main")
	if err != nil {
		t.Fatal(err)
	}
	return repo, commit(t, repo, "", nil, files)
}

func commit(t *testing.T, repo gitx.Repo, parent string, remove []string, files map[string]string) string {
	t.Helper()
	if len(files)+len(remove) == 0 {
		return parent
	}
	var list []gitx.NewFile
	for p, text := range files {
		list = append(list, gitx.NewFile{Path: p, Content: []byte(text)})
	}
	sha, err := repo.Replace(context.Background(), parent, "x", by, remove, list)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func tree(t *testing.T, repo gitx.Repo, sha string) []string {
	t.Helper()
	out, err := repo.Git(context.Background(), "ls-tree", "-r", "--name-only", sha)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(out)
}

func text(t *testing.T, repo gitx.Repo, sha, p string) string {
	t.Helper()
	raw, err := repo.ReadFile(context.Background(), sha, p, 0)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return string(raw)
}

func skill(name, body string) string { return string(Render(name, "Use it for "+name, body, "")) }

func found(t *testing.T, name, body string) Found {
	t.Helper()
	k, err := New([]File{{Path: Main, Content: []byte(skill(name, body))}})
	if err != nil {
		t.Fatal(err)
	}
	return Found{k, "group acme", "", (&Config{}).Dirs()}
}

func open(t *testing.T, repo gitx.Repo, sha string) *Workspace {
	t.Helper()
	w, err := Open(context.Background(), repo, sha)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func write(t *testing.T, w *Workspace) string {
	t.Helper()
	sha, err := w.Commit(context.Background(), "skills", by)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

// A skill is written once, every agent finds it, and nothing of it is left after its deletion.
func TestSaveAndRemove(t *testing.T) {
	ctx := context.Background()
	repo, first := newRepo(t, map[string]string{"CLAUDE.md": "# Mine\n\nUse tabs.\n", "GEMINI.md": "See AGENTS.md\n"})
	w := open(t, repo, first)
	if err := w.Save(ctx, "", "review", "Review: a merge request", "Read [the list](references/list.md)."); err != nil {
		t.Fatal(err)
	}
	sha := write(t, w)
	want := []string{".agents/skills/review/SKILL.md", ".claude/skills/review/SKILL.md", ".github/copilot-instructions.md", "AGENT.md", "AGENTS.md", "CLAUDE.md", "GEMINI.md"}
	if got := tree(t, repo, sha); !slices.Equal(got, want) {
		t.Fatalf("files %v", got)
	}
	for p, part := range map[string]string{
		".claude/skills/review/SKILL.md":  "(../../../.agents/skills/review/SKILL.md)",
		"AGENTS.md":                       "- [review](.agents/skills/review/SKILL.md): Review: a merge request\n",
		".github/copilot-instructions.md": "(../AGENTS.md)",
		"AGENT.md":                        "(AGENTS.md)",
		"CLAUDE.md":                       "\n@AGENTS.md\n",
	} {
		if !strings.Contains(text(t, repo, sha, p), part) {
			t.Errorf("%s has no %q:\n%s", p, part, text(t, repo, sha, p))
		}
	}
	if got := text(t, repo, sha, "CLAUDE.md"); !strings.HasPrefix(got, "# Mine\n\nUse tabs.\n\n") {
		t.Errorf("the text of the user has changed: %q", got)
	}
	if got := text(t, repo, sha, "GEMINI.md"); got != "See AGENTS.md\n" {
		t.Errorf("a file which already sends to AGENTS.md has changed: %q", got)
	}
	if _, err := open(t, repo, sha).Commit(ctx, "again", by); !errors.Is(err, gitx.ErrEmpty) {
		t.Errorf("the same skills make another commit: %v", err)
	}
	w = open(t, repo, sha)
	if !w.Remove("review") {
		t.Fatal("not found")
	}
	if last := write(t, w); !slices.Equal(tree(t, repo, last), []string{"CLAUDE.md", "GEMINI.md"}) || text(t, repo, last, "CLAUDE.md") != "# Mine\n\nUse tabs.\n" {
		t.Errorf("left: %v", tree(t, repo, last))
	}
}

// A renamed skill keeps its other files and the other fields of its head.
func TestRename(t *testing.T) {
	old := "---\nname: a\nlicense: MIT\ndescription: Old\nmetadata:\n  team: x\n---\nText\n"
	repo, sha := newRepo(t, map[string]string{".claude/skills/a/SKILL.md": old, ".claude/skills/a/scripts/run.sh": "echo"})
	w := open(t, repo, sha)
	if err := w.Save(context.Background(), "a", "b", "New", "Text"); err != nil {
		t.Fatal(err)
	}
	sha = write(t, w)
	if got := text(t, repo, sha, ".agents/skills/b/SKILL.md"); !strings.Contains(got, "license: MIT") || !strings.Contains(got, "team: x") || !strings.Contains(got, "name: b") || strings.Contains(got, "Old") {
		t.Errorf("head: %s", got)
	}
	if got := tree(t, repo, sha); !slices.Contains(got, ".agents/skills/b/scripts/run.sh") || slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, "/a/") }) {
		t.Errorf("files: %v", got)
	}
}

func TestInstall(t *testing.T) {
	ctx := context.Background()
	repo, sha := newRepo(t, map[string]string{".agents/skills/own/SKILL.md": skill("own", "Mine")})
	install := func(sha string, list, groups []Found) (string, string) {
		w := open(t, repo, sha)
		changes, err := w.Install(list, groups)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range changes {
			out = append(out, c.Name+" "+c.Status)
		}
		next, err := w.Commit(ctx, "x", by)
		if errors.Is(err, gitx.ErrEmpty) {
			next, err = sha, nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return next, strings.Join(out, ", ")
	}
	check := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	list := []Found{found(t, "a", "1"), found(t, "b", "1")}
	sha, got := install(sha, list, []Found{found(t, "a", "of the group"), found(t, "own", "of the group")})
	check(got, "a added, b added, own kept")
	if !strings.Contains(text(t, repo, sha, ".agents/skills/own/SKILL.md"), "Mine") {
		t.Error("the project's own skill was replaced")
	}
	_, got = install(sha, list, nil)
	check(got, "a unchanged, b unchanged")
	// changed by hand: it belongs to the project from now on
	sha = commit(t, repo, sha, nil, map[string]string{".agents/skills/a/SKILL.md": skill("a", "by hand")})
	sha, got = install(sha, []Found{found(t, "a", "2"), found(t, "c", "1")}, nil)
	check(got, "a kept, b removed, c added")
	if !strings.Contains(text(t, repo, sha, ".agents/skills/a/SKILL.md"), "by hand") {
		t.Error("a change made by hand was lost")
	}
	if got := strings.Join(tree(t, repo, sha), " "); strings.Contains(got, "/b/") || !strings.Contains(got, ".claude/skills/c/SKILL.md") {
		t.Errorf("files: %s", got)
	}
	if _, err := open(t, repo, sha).Install([]Found{found(t, "x", "1"), found(t, "x", "2")}, nil); err == nil {
		t.Error("two sources with the same skill are accepted")
	}
}

// A repository where .claude is a link, or a file in the place of a directory, isn't broken.
func TestLinksOfTheUser(t *testing.T) {
	repo, sha := newRepo(t, map[string]string{".claude": "a file"})
	w := open(t, repo, sha)
	if err := w.Save(context.Background(), "", "a", "A", "Text"); err != nil {
		t.Fatal(err)
	}
	if sha = write(t, w); text(t, repo, sha, ".claude") != "a file" {
		t.Error("the file was replaced")
	}
}

func TestLocalSkills(t *testing.T) {
	config := "version: 2\nrepos:\n  - repo: local\n    skills:\n      - path: skills\n        clients: claude-code\n"
	repo, sha := newRepo(t, map[string]string{"pollen.yml": config, "skills/a/SKILL.md": skill("a", "1"), "skills/deep/b/SKILL.md": skill("b", "1")})
	w := open(t, repo, sha)
	if err := w.Save(context.Background(), "", "c", "C", "Text"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(tree(t, repo, write(t, w)), " ")
	if w.ConfigPath != "pollen.yml" || !strings.Contains(got, "skills/c/SKILL.md") || !strings.Contains(got, ".claude/skills/a/SKILL.md") || strings.Contains(got, ".agents") || strings.Contains(got, ".claude/skills/b") {
		t.Errorf("files: %s", got)
	}
}

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig([]byte(`# yaml-language-server: $schema=https://example.com/pollen.schema.json
version: 2
clients: [claude-code, opencode]
repos:
  - repo: https://github.com/toto/tata
    revision: 1.2.3
    skills:
      - path: mydir/
        recurse: true
        exclude: ^toto
      - path: skills/team
        targets: [~/team/skills, ./tools/skills, ../out]
  - repo: local
    agents:
      - path: agents
discovery:
  - url: https://gateway.example.com
    skills:
      - name: pdf-summarizer
        digest: sha256:` + strings.Repeat("ab", 32) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if e := c.Repos[0].Skills[0]; e.Path != "mydir" || !slices.Equal(c.dirs(e.destination), []string{commonDir, claudeDir}) {
		t.Errorf("%+v", e)
	}
	if got := c.dirs(c.Repos[0].Skills[1].destination); !slices.Equal(got, []string{"tools/skills"}) {
		t.Errorf("targets %v", got)
	}
	for name, text := range map[string]string{
		"version 1":           "repos:\n  - repo: https://a.example/x\n    revision: v1\n    paths: [a]\n",
		"unknown field":       "version: 2\nrepo: []\n",
		"no revision":         "version: 2\nrepos: [{repo: https://a.example/x, skills: [{path: a}]}]",
		"local revision":      "version: 2\nrepos: [{repo: local, revision: v1, skills: [{path: a}]}]",
		"path of the server":  "version: 2\nrepos: [{repo: /etc, revision: v1, skills: [{path: a}]}]",
		"other protocol":      "version: 2\nrepos: [{repo: 'ext::sh -c id', revision: v1, skills: [{path: a}]}]",
		"option as a ref":     "version: 2\nrepos: [{repo: https://a.example/x, revision: --upload-pack=x, skills: [{path: a}]}]",
		"credential":          "version: 2\nrepos: [{repo: 'https://u:p@a.example/x', revision: v1, skills: [{path: a}]}]",
		"out of the source":   "version: 2\nrepos: [{repo: https://a.example/x, revision: v1, skills: [{path: ../a}]}]",
		"clients and targets": "version: 2\nrepos: [{repo: local, skills: [{path: a, clients: all, targets: [b]}]}]",
		"discovery path":      "version: 2\ndiscovery: [{url: https://a.example/x}]",
		"regexp":              "version: 2\ndiscovery: [{url: https://a.example, exclude: '('}]",
	} {
		if _, err := ParseConfig([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if name == "version 1" && !strings.Contains(err.Error(), "version: 2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSearch(t *testing.T) {
	var entries []gitx.TreeEntry
	for _, dir := range []string{"skills/a", "skills/a/examples/x", "skills/toto-b", "skills/deep/c", "skillset/d"} {
		entries = append(entries, gitx.TreeEntry{Name: Main, Type: "blob", Mode: "100644", Path: dir + "/" + Main})
	}
	for want, e := range map[string]Entry{
		"skills/a skills/toto-b":               {Path: "skills"},
		"skills/a skills/deep/c skills/toto-b": {Path: "skills", Recurse: true},
		"skills/a":                             {Path: "skills/a", Recurse: true},
		"":                                     {Path: "."},
	} {
		if got := strings.Join(e.search(entries), " "); got != want {
			t.Errorf("%+v: %s", e, got)
		}
	}
	e := Entry{Path: "skills", Exclude: "^toto"}
	e.exclude, _ = compile(e.Exclude)
	if got := e.search(entries); !slices.Equal(got, []string{"skills/a"}) {
		t.Errorf("exclude: %v", got)
	}
}

func TestNew(t *testing.T) {
	for name, files := range map[string][]File{
		"no head":       {{Path: Main, Content: []byte("Text")}},
		"name":          {{Path: Main, Content: []byte(skill("My Skill", ""))}},
		"hidden":        {{Path: Main, Content: []byte(skill("a", "ok\u202eko"))}},
		"git directory": {{Path: Main, Content: []byte(skill("a", ""))}, {Path: "x/.GIT/config"}},
		"climbing":      {{Path: Main, Content: []byte(skill("a", ""))}, {Path: "../x"}},
	} {
		if _, err := New(files); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDiscovery(t *testing.T) {
	pack := func(files map[string]string) []byte {
		var b bytes.Buffer
		g := gzip.NewWriter(&b)
		w := tar.NewWriter(g)
		for p, text := range files {
			_ = w.WriteHeader(&tar.Header{Name: p, Mode: 0o755, Size: int64(len(text)), Typeflag: tar.TypeReg})
			_, _ = w.Write([]byte(text))
		}
		_ = w.Close()
		_ = g.Close()
		return b.Bytes()
	}
	files := map[string][]byte{
		"/.well-known/agent-skills/a/SKILL.md": []byte(skill("a", "1")),
		"/b.tar.gz":                            pack(map[string]string{"./SKILL.md": skill("b", "1"), "./scripts/run.sh": "echo"}),
		"/evil.tar.gz":                         pack(map[string]string{"SKILL.md": skill("evil", "1"), "../../x": "x"}),
		"/changed.md":                          []byte(skill("changed", "2")),
	}
	entry := func(name, kind, url string, raw []byte) string {
		return fmt.Sprintf(`{"name":%q,"type":%q,"description":"d","url":%q,"digest":"sha256:%x"}`, name, kind, url, sha256.Sum256(raw))
	}
	index := `{"$schema":"` + wellKnownSchema + `","skills":[` + strings.Join([]string{
		entry("a", "skill-md", "a/SKILL.md", files["/.well-known/agent-skills/a/SKILL.md"]), entry("b", "archive", "/b.tar.gz", files["/b.tar.gz"]),
		entry("evil", "archive", "/evil.tar.gz", files["/evil.tar.gz"]), entry("changed", "skill-md", "/changed.md", []byte("before")), entry("later", "unknown", "/later", nil)}, ",") + `]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == wellKnownPath {
			_, _ = w.Write([]byte(index))
			return
		}
		_, _ = w.Write(files[r.URL.Path])
	}))
	defer server.Close()
	read := func(rest string, allowPrivate bool) ([]Found, error) {
		c, err := ParseConfig([]byte("version: 2\ndiscovery:\n  - url: " + server.URL + "\n" + rest))
		if err != nil {
			t.Fatal(err)
		}
		return c.FromDiscovery(context.Background(), c.Discovery[0], allowPrivate)
	}
	list, err := read("    exclude: ^(evil|changed)$\n", true)
	if err != nil || len(list) != 2 || list[1].Name != "b" || len(list[1].Files) != 2 || !list[1].Files[1].Executable {
		t.Errorf("%v, %+v", err, list)
	}
	for _, name := range []string{"evil", "changed", "later", "nobody"} {
		if _, err := read("    skills: [{name: "+name+"}]\n", true); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := read("    skills: [{name: a, digest: 'sha256:"+strings.Repeat("0", 64)+"'}]\n", true); err == nil {
		t.Error("another digest than the one of the configuration: accepted")
	}
	if _, err := read("    skills: [{name: a}]\n", false); err == nil {
		t.Error("a private address: accepted")
	}
}
