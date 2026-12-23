package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"gitness-api/internal/core"
	"gitness-api/internal/mail"
)

// GitLab's levels: app/models/notification_recipient.rb.
func TestWants(t *testing.T) {
	custom := func(events map[string]any) notificationSetting {
		return notificationSetting{Level: levelCustom, Events: events}
	}
	level := func(n int) notificationSetting { return notificationSetting{Level: n} }
	for _, c := range []struct {
		name   string
		n      notificationSetting
		event  string
		reason string
		left   bool
		want   bool
	}{
		{"disabled", level(levelDisabled), "new_note", becauseMentioned, false, false},
		{"disabled but followed", level(levelDisabled), "new_note", becauseSubscribed, false, true},
		{"mention, mentioned", level(levelMention), "new_note", becauseMentioned, false, true},
		{"mention, author", level(levelMention), "new_note", becauseAuthor, false, false},
		{"mention, assigned", level(levelMention), "reassign_issue", becauseAssigned, false, true},
		{"participating, author", level(levelParticipating), "new_note", becauseAuthor, false, true},
		{"participating, stranger", level(levelParticipating), "new_note", becauseWatching, false, false},
		{"participating, failed", level(levelParticipating), "failed_pipeline", becauseWatching, false, true},
		{"participating, passed", level(levelParticipating), "success_pipeline", becauseWatching, false, false},
		{"watch", level(levelWatch), "new_issue", becauseWatching, false, true},
		{"watch, push", level(levelWatch), "push_to_merge_request", becauseWatching, false, false},
		{"watch, push to mine", level(levelWatch), "push_to_merge_request", becauseAuthor, false, true},
		{"watch, passed", level(levelWatch), "success_pipeline", becauseWatching, false, false},
		{"custom, on", custom(map[string]any{"new_issue": true}), "new_issue", becauseWatching, false, true},
		{"custom, off", custom(map[string]any{"new_issue": false}), "new_issue", becauseWatching, false, false},
		{"custom, failed by default", custom(map[string]any{"failed_pipeline": nil}), "failed_pipeline", becauseWatching, false, true},
		{"custom, failed off", custom(map[string]any{"failed_pipeline": false}), "failed_pipeline", becauseWatching, false, false},
		{"left", level(levelWatch), "new_note", becauseAuthor, true, false},
		{"left but mentioned", level(levelParticipating), "new_note", becauseMentioned, true, true},
	} {
		if got := wants(c.n, c.event, c.reason, c.left); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestSettingFor(t *testing.T) {
	row := func(kind string, id int64, level int) notificationSetting {
		if kind == "" {
			return notificationSetting{Level: level}
		}
		return notificationSetting{SourceType: &kind, SourceID: &id, Level: level}
	}
	groups := []int64{1, 2} // the nearest is the last
	for _, c := range []struct {
		rows []notificationSetting
		want int
	}{
		{nil, levelParticipating},
		{[]notificationSetting{row("", 0, levelMention)}, levelMention},
		{[]notificationSetting{row("", 0, levelMention), row("Namespace", 1, levelWatch), row("Namespace", 2, levelDisabled)}, levelDisabled},
		{[]notificationSetting{row("Namespace", 1, levelWatch), row("Namespace", 2, levelGlobal), row("Project", 9, levelGlobal)}, levelWatch},
		{[]notificationSetting{row("Namespace", 2, levelDisabled), row("Project", 9, levelCustom)}, levelCustom},
	} {
		if got := settingFor(c.rows, 9, groups).Level; got != c.want {
			t.Errorf("%d, want %d", got, c.want)
		}
	}
}

func TestAddressFor(t *testing.T) {
	kind := "Namespace"
	rows := []notificationSetting{{SourceType: &kind, SourceID: core.Ptr(int64(1)), NotificationEmail: core.Ptr("work@x.org")}, {SourceType: &kind, SourceID: core.Ptr(int64(2)), NotificationEmail: core.Ptr("unproved@x.org")}}
	known := []string{"work@x.org", "home@x.org"}
	for _, c := range []struct {
		chosen string
		groups []int64
		want   string
	}{{"", nil, "me@x.org"}, {"home@x.org", nil, "home@x.org"}, {"other@x.org", nil, "me@x.org"}, {"home@x.org", []int64{1, 2}, "work@x.org"}, {"", []int64{2}, "me@x.org"}} {
		if got := addressFor("me@x.org", c.chosen, known, rows, c.groups); got != c.want {
			t.Errorf("%s %v: %s", c.chosen, c.groups, got)
		}
	}
}

// Every text of the e-mails has its translation.
func TestMailTexts(t *testing.T) {
	texts := []string{"Branches"}
	for _, r := range roleNames {
		texts = append(texts, r)
	}
	for _, name := range []string{"mail.go", "mail_events.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		literal := func(e ast.Expr) string {
			if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
				v, _ := strconv.Unquote(l.Value)
				return v
			}
			return ""
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if f, ok := x.Fun.(*ast.Ident); ok && f.Name == "tr" {
					texts = append(texts, literal(x.Args[0]))
				}
				if f, ok := x.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "T" {
					texts = append(texts, literal(x.Args[1]))
				}
			case *ast.BasicLit: // the ones chosen in a map, or given as a button
				if v := literal(x); strings.Contains(v, "{ref}") || strings.HasPrefix(v, "See the ") {
					texts = append(texts, v)
				}
			}
			return true
		})
	}
	used := map[string]bool{}
	for _, v := range texts {
		if v == "" {
			continue
		}
		if used[v] = true; !mail.Known(v) {
			t.Errorf("not translated: %q", v)
		}
	}
	if len(used) < 80 {
		t.Errorf("only %d texts found", len(used))
	}
}
