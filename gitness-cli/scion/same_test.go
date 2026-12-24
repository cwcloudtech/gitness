package scion

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// This package is a copy of the one of the API: a difference would make other ids.
func TestSameAsTheAPI(t *testing.T) {
	const origin = "../../gitness-api/internal/scion"
	if _, err := os.Stat(origin); err != nil {
		t.Skip("the API isn't here")
	}
	for _, f := range []string{"id.go", "errors.go", "object.go", "merge.go", "scion_test.go", "testdata/golden.json", "scionpb/scion.pb.go", "scionpb/scion_grpc.pb.go"} {
		a, err := os.ReadFile(filepath.Join(origin, f)) // #nosec G304 -- a fixed list
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(f) // #nosec G304 -- a fixed list
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s isn't the one of the API: copy it again", f)
		}
	}
}
