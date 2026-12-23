package api

import (
	"slices"
	"strings"
	"testing"

	"gitness-api/internal/gitx"
)

func TestFindFiles(t *testing.T) {
	var list []gitx.TreeEntry
	for _, path := range []string{"api/main.go", "docs/main/README.md", "cmd/api/tools/main_test.go", "ui/App.jsx"} {
		list = append(list, gitx.TreeEntry{Type: "blob", Path: path, Name: path[strings.LastIndexByte(path, '/')+1:]})
	}
	list = append(list, gitx.TreeEntry{Type: "tree", Path: "main", Name: "main"})
	for search, want := range map[string][]string{
		"main":     {"api/main.go", "cmd/api/tools/main_test.go", "docs/main/README.md"},
		"api main": {"api/main.go", "cmd/api/tools/main_test.go"},
		"app":      {"ui/App.jsx"},
		"nothing":  nil,
	} {
		var got []string
		for _, e := range findFiles(slices.Clone(list), strings.Fields(search)) {
			got = append(got, e.Path)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", search, got, want)
		}
	}
}
