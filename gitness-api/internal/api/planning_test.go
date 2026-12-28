package api

import (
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
