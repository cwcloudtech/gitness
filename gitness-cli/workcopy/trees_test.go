package workcopy

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gitness-cli/scion"
)

// What the working copy has isn't asked to the server: with everything here, no call is made.
func TestTrees(t *testing.T) {
	files := map[string]file{}
	for _, p := range []string{"a", "a.txt", "a/b", "a/c/d", "a/c/e", "a-b/c", "z/y/x"} {
		files[p] = known(scion.Info{Mode: scion.File, ID: scion.HashID(scion.Blob, []byte(p)), Size: uint64(len(p))})
	}
	delete(files, "a") // a name can't be both a file and a directory
	here := trees(files)
	var root scion.ID
	for id, f := range here {
		if len(f.folders) == 3 {
			root = id
		}
	}
	got, err := (&Remote{}).Files(context.Background(), root, nil, here)
	if err != nil || len(got) != len(files) {
		t.Fatalf("%v %v", got, err)
	}
	for p, i := range got {
		if known(i) != files[p] {
			t.Errorf("%s: %v instead of %v", p, i, files[p])
		}
	}
	if got, err = (&Remote{}).Files(context.Background(), root, []string{"a/c"}, here); err != nil || len(got) != 4 {
		t.Errorf("only a/c: %v %v", got, err)
	}
}

func TestNow(t *testing.T) {
	dir := t.TempDir()
	c, err := Create(dir, "https://scion.example.com", "p", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.root.Close() }()
	for p, text := range map[string]string{".gitignore": "*.o\n/out/\n", "a.c": "a", "a.o": "o", "lib/b.c": "b", "lib/b.o": "o", "lib/.gitignore": "!b.o\n", "out/x": "x", "out/kept": "k", "deep/er/still/c": "c"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.Files = map[string]file{"out/kept": {Mode: scion.File}, "gone": {Mode: scion.File}}
	now, err := c.now()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitignore", "a.c", "lib/b.c", "lib/b.o", "lib/.gitignore", "out/kept", "deep/er/still/c"}
	for _, p := range want {
		if _, ok := now[p]; !ok {
			t.Errorf("%s is missing", p)
		}
	}
	if len(now) != len(want) {
		t.Errorf("%d files: %v", len(now), now)
	}
}
