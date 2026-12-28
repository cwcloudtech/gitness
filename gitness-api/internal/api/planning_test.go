package api

import (
	"slices"
	"testing"

	"gitness-api/internal/httpx"
)

func TestLabelsOf(t *testing.T) {
	good, refused := labelsOf([]httpx.Params{
		{"name": " bug ", "color": "red", "priority": nil}, {"name": "", "color": "#fff"}, {"name": "a,b"}, {"name": "x", "color": "nope"},
		{"name": "y", "priority": "first"}, {"name": "todo", "color": "#EEE600", "priority": "0"}, {"name": "free"},
	})
	if len(good) != 3 || good[0].name != "bug" || !colorRe.MatchString(good[0].color) || good[1].name != "todo" || !colorRe.MatchString(good[2].color) {
		t.Fatalf("%+v", good)
	}
	if len(refused) != 4 || refused[0]["index"] != 1 || refused[3]["name"] != "y" {
		t.Fatalf("%v", refused)
	}
}

func TestBoardsOf(t *testing.T) {
	good, refused := boardsOf([]httpx.Params{
		{"name": " Dev ", "lists": []any{" To do", "Doing", "To do"}}, {"name": "Empty", "lists": []any{}},
		{"lists": []any{"a"}}, {"name": "none"}, {"name": "x", "lists": []any{"a,b"}}, {"name": "y", "lists": []any{4.0}}, {"name": "z", "lists": []any{""}},
	})
	if len(good) != 2 || good[0].name != "Dev" || !slices.Equal(good[0].lists, []string{"To do", "Doing"}) || len(good[1].lists) != 0 {
		t.Fatalf("%+v", good)
	}
	if len(refused) != 5 || refused[0]["index"] != 2 || refused[4]["name"] != "z" {
		t.Fatalf("%v", refused)
	}
}
