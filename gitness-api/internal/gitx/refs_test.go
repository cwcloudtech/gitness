package gitx

import (
	"context"
	"testing"
)

// The names are the short ones, with a / after the prefix or not.
func TestRefs(t *testing.T) {
	ctx := context.Background()
	r, err := Init(ctx, t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	by := Signature{Name: "a", Email: "a@example.com"}
	sha, err := r.Replace(ctx, "", "one", by, nil, []NewFile{{Path: "a", Content: []byte("a")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"v1.9.0", "v1.10.0"} {
		if _, err := r.Git(ctx, "update-ref", "refs/tags/"+name, sha); err != nil {
			t.Fatal(err)
		}
	}
	for _, prefix := range []string{"refs/tags", "refs/tags/"} {
		refs, err := r.Refs(ctx, prefix, "", "version_desc")
		if err != nil || len(refs) != 2 || refs[0].Name != "v1.10.0" || refs[1].Name != "v1.9.0" || refs[0].Commit.ID != sha {
			t.Errorf("%s: %+v, %v", prefix, refs, err)
		}
	}
}
