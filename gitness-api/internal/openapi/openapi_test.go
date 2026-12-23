package openapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	got := Parse("name* string Full name = Ann\nstate opened|closed\n\nids[] integer[] = 1, 2")
	want := []Field{{Name: "name", Type: "string", Description: "Full name", Required: true, Example: "Ann"}, {Name: "state", Type: "opened|closed"}, {Name: "ids[]", Type: "integer[]", Example: "1, 2"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestBuild(t *testing.T) {
	raw, _ := json.Marshal(Build([]Route{
		{"GET", "/api/v4/projects/:id/issues", "Issues", "List", "state opened|closed State", "Issue[]"},
		{"POST", "/api/v4/projects/:id/uploads", "Projects", "Upload", "file* file File", "Unknown"},
		{"DELETE", "/v1/things/:thing_id", "Things", "Delete", "", ""},
	}, "1"))
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters  []struct{ Name, In string }
			RequestBody struct {
				Required bool
				Content  map[string]struct {
					Schema struct{ Required []string }
				}
			}
			Responses map[string]any
		}
		Components struct{ Schemas map[string]any }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range doc.Paths["/api/v4/projects/{id}/issues"]["get"].Parameters {
		names = append(names, p.In+":"+p.Name)
	}
	if got := strings.Join(names, " "); got != "path:id query:state query:page query:per_page" {
		t.Error(got)
	}
	up := doc.Paths["/api/v4/projects/{id}/uploads"]["post"]
	if s := up.RequestBody.Content["multipart/form-data"].Schema.Required; !up.RequestBody.Required || len(s) != 1 || s[0] != "file" {
		t.Errorf("%+v", up.RequestBody)
	}
	if doc.Paths["/v1/things/{thing_id}"]["delete"].Responses["204"] == nil {
		t.Error("no 204")
	}
	for _, name := range []string{"Issue", "UserSummary", "Milestone", "Unknown", "Error"} {
		if doc.Components.Schemas[name] == nil {
			t.Errorf("%s is missing", name)
		}
	}
}

// Every schema named by another one must exist: a typo would be documented as an empty object.
func TestSchemasAreComplete(t *testing.T) {
	for name, lines := range Schemas {
		for _, f := range Parse(lines) {
			kind := strings.TrimSuffix(strings.TrimSuffix(f.Type, "?"), "[]")
			if kind == "" {
				t.Errorf("%s.%s has no type", name, f.Name)
			} else if kind[0] >= 'A' && kind[0] <= 'Z' && Schemas[kind] == "" {
				t.Errorf("%s.%s: unknown schema %s", name, f.Name, kind)
			}
		}
	}
}
