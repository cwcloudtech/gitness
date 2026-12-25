package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBeside(t *testing.T) {
	dir := t.TempDir()
	src, to := filepath.Join(dir, "src"), filepath.Join(dir, "place", "to")
	if err := errors.Join(os.WriteFile(src, []byte("content"), 0o600), os.Mkdir(filepath.Dir(to), 0o755), beside(src, to)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(to)
	left, _ := os.ReadDir(filepath.Dir(to))
	if _, gone := os.Stat(src); err != nil || string(b) != "content" || len(left) != 1 || !errors.Is(gone, os.ErrNotExist) {
		t.Errorf("%q %v, %d files, source: %v", b, err, len(left), gone)
	}
	if err := beside(src, to); err == nil {
		t.Error("a file which isn't there was copied")
	}
}
