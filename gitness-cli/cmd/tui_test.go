//go:build !js

package cmd

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"gitness-cli/client"
	"gitness-cli/tui"
)

func tuiView(t *testing.T, admin bool, name string) tui.View {
	t.Helper()
	views := tuiViews(admin)
	i := slices.IndexFunc(views, func(v tui.View) bool { return v.Name == name })
	if i < 0 {
		t.Fatalf("no view %s", name)
	}
	return views[i]
}

func tuiDo(t *testing.T, v tui.View, key string, s tui.Scope, r tui.Row, values map[string]string) (tui.Step, error) {
	t.Helper()
	i := slices.IndexFunc(v.Actions, func(a tui.Action) bool { return a.Key == key })
	if i < 0 {
		t.Fatalf("no key %s in %s", key, v.Name)
	}
	return v.Actions[i].Run(s, r, values)
}

// Someone sees their projects, or all the visible ones when they ask. An administrator sees them all at once.
func TestTuiLists(t *testing.T) {
	seen := server(t, map[string]string{"GET /projects": "[]", "GET /groups": "[]", "GET /groups/a%2Fb/projects": "[]", "GET /runners": "[]", "GET /runners/all": "[]"})
	for _, c := range []struct {
		admin bool
		view  string
		scope tui.Scope
		has   string
		not   string
	}{
		{false, "projects", nil, "GET /projects?membership=true", ""},
		{false, "projects", tui.Scope{"all": "yes"}, "GET /projects?", "membership"},
		{true, "projects", nil, "GET /projects?", "membership"},
		{false, "projects", tui.Scope{"group": "a/b"}, "GET /groups/a%2Fb/projects?include_subgroups=true", ""},
		{false, "groups", nil, "GET /groups?min_access_level=10", ""},
		{true, "groups", nil, "GET /groups?", "min_access_level"},
		{false, "runners", nil, "GET /runners?", ""},
		{true, "runners", nil, "GET /runners/all?", ""},
	} {
		if _, err := tuiView(t, c.admin, c.view).Load(tui.Query{Scope: c.scope, Page: 1}); err != nil {
			t.Fatal(err)
		}
		if last := (*seen)[len(*seen)-1]; !strings.HasPrefix(last, c.has) || c.not != "" && strings.Contains(last, c.not) {
			t.Errorf("admin %v, %s %v: %s", c.admin, c.view, c.scope, last)
		}
	}
}

// An edited file is committed on the version that was read. A branch which doesn't exist starts from the one being read.
func TestTuiEdit(t *testing.T) {
	seen := server(t, map[string]string{
		"GET /projects/a%2Fb/repository/files/src%2Fmain.go": `{"content":"b25lCg==","last_commit_id":"abc"}`,
		"GET /projects/a%2Fb/repository/files/logo.png":      `{"content":"AAE=","last_commit_id":"abc"}`,
		"GET /projects/a%2Fb/repository/branches/dev":        `{"name":"dev"}`,
		"POST /projects/a%2Fb/repository/commits":            `{"short_id":"beef"}`,
	})
	files := tuiView(t, false, "files")
	blob := client.Object{"type": "blob"}
	step, err := tuiDo(t, files, "e", tui.Scope{"project": "a/b", "ref": "main", "path": "src"}, tui.Row{ID: "main.go", Object: blob}, nil)
	if err != nil || string(step.Edit.Content) != "one\n" {
		t.Fatalf("%+v %v", step, err)
	}
	two := base64.StdEncoding.EncodeToString([]byte("two\n"))
	for branch, start := range map[string]string{"main": "", "dev": "", "new": `"start_branch":"main"`} {
		done, err := step.Edit.Done([]byte("two\n"), map[string]string{"message": "Why", "branch": branch})
		last := (*seen)[len(*seen)-1]
		if err != nil || !strings.Contains(done.Message, "beef") || strings.Contains(last, "start_branch") != (start != "") {
			t.Fatalf("%s: %s %v", branch, last, err)
		}
		for _, part := range []string{`"action":"update"`, `"file_path":"src/main.go"`, `"last_commit_id":"abc"`, `"branch":"` + branch + `"`, `"commit_message":"Why"`, `"content":"` + two + `"`, start} {
			if !strings.Contains(last, part) {
				t.Errorf("%s: no %s in %s", branch, part, last)
			}
		}
	}
	for _, r := range []tui.Row{{ID: "logo.png", Object: blob}, {ID: "src", Object: client.Object{"type": "tree"}}} {
		if _, err := tuiDo(t, files, "e", tui.Scope{"project": "a/b", "ref": "main"}, r, nil); err == nil {
			t.Errorf("%s was opened in the editor", r.ID)
		}
	}
}

// The history is the one of the branch, of a file, or of a contributor.
func TestTuiCommits(t *testing.T) {
	seen := server(t, map[string]string{"GET /projects/a%2Fb/repository/commits": "[]"})
	s := tui.Scope{"project": "a/b", "ref": "main", "path": "src"}
	ofFile, _ := tuiDo(t, tuiView(t, false, "files"), "c", s, tui.Row{ID: "main.go"}, nil)
	ofSomeone, _ := tuiView(t, false, "contributors").Open(s, tui.Row{ID: "ada@x.io"})
	for want, step := range map[string]tui.Step{"path=src%2Fmain.go": ofFile, "author=ada%40x.io": ofSomeone} {
		if _, err := tuiView(t, false, step.View).Load(tui.Query{Scope: step.Scope, Page: 1}); err != nil {
			t.Fatal(err)
		}
		last := (*seen)[len(*seen)-1]
		if !strings.Contains(last, want) || !strings.Contains(last, "ref_name=main") || strings.Contains(last, "path=") && strings.Contains(last, "author=") {
			t.Errorf("%s: %s", want, last)
		}
	}
}

// The commands of the administrators are only for them, and a command about a line gets its id.
func TestTuiCommands(t *testing.T) {
	for user, want := range map[string]bool{`{"username":"ada","is_admin":true}`: true, `{"username":"ada"}`: false} {
		server(t, map[string]string{"GET /user": user})
		cfg, err := tuiConfig("test")
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(cfg.Commands, func(c tui.Command) bool { return c.Path[0] == "admin" }); got != want {
			t.Errorf("%s: %v", user, got)
		}
		for _, c := range cfg.Commands {
			if c.Name() == "issue create" {
				if got := tuiPrefill(c, "issues", tui.Scope{"project": "a/b"}, &tui.Row{ID: "3"}); got["project"] != "a/b" || got["title"] != "" {
					t.Errorf("issue create: %v", got)
				}
			}
			if c.Name() == "issue update" {
				if got := tuiPrefill(c, "issues", tui.Scope{"project": "a/b"}, &tui.Row{ID: "3"}); got["project"] != "a/b" || got[c.Fields[0].Name] != "3" {
					t.Errorf("issue update: %v", got)
				}
			}
		}
	}
}
