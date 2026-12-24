package gitx

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// A pack made here is one git reads, in memory or in a file, and the other way round.
func TestPack(t *testing.T) {
	ctx := context.Background()
	for name, size := range map[string]int{"memory": 1000, "file": packMemory + 1000} {
		w, want := NewPackWriter(t.TempDir()), []string{}
		for _, text := range []string{"", "a", strings.Repeat("b", 15), strings.Repeat("c", 16), strings.Repeat("d", 3000), noise(size)} {
			sha := ObjectID("blob", []byte(text))
			want = append(want, sha)
			if err := w.Add("blob", sha, []byte(text)); err != nil {
				t.Fatal(err)
			}
			if err := w.Add("blob", sha, []byte(text)); err != nil { // counted once
				t.Fatal(err)
			}
		}
		p, err := w.Finish()
		if err != nil {
			t.Fatal(err)
		}
		if (p.File != "") != (name == "file") {
			t.Fatalf("%s: the pack is in %q", name, p.File)
		}
		data := p.Data
		if p.File != "" {
			if data, err = os.ReadFile(p.File); err != nil {
				t.Fatal(err)
			}
		}
		if int64(len(data)) != p.Size {
			t.Fatalf("%s: %d bytes, not %d", name, len(data), p.Size)
		}
		for i, add := range []func(Repo) error{
			func(r Repo) error { return r.IndexPack(ctx, bytes.NewReader(data)) },
			func(r Repo) error { return r.AddPack(ctx, data) },
		} {
			r, err := Init(ctx, t.TempDir(), "main")
			if err != nil {
				t.Fatal(err)
			}
			if err := add(r); err != nil {
				t.Fatalf("%s, %d: %v", name, i, err)
			}
			got, err := r.AllObjects(ctx)
			if err != nil || len(got) != len(want) {
				t.Fatalf("%s, %d: %d objects, not %d (%v)", name, i, len(got), len(want), err)
			}
			back, err := r.PackObjects(ctx, nil, got)
			if err != nil {
				t.Fatal(err)
			}
			back.Discard()
		}
		data[len(data)/2] ^= 1
		r, _ := Init(ctx, t.TempDir(), "main")
		if r.AddPack(ctx, data) == nil {
			t.Fatalf("%s: a damaged pack was accepted", name)
		}
		p.Discard()
	}
}

func noise(n int) string {
	b, x := make([]byte, n), uint32(1)
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = byte(x >> 24)
	}
	return string(b)
}

// The references of a copy take the values of the journal, even when a branch takes the name of a directory.
func TestSetRefs(t *testing.T) {
	ctx := context.Background()
	r, err := Init(ctx, t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.CommitActions(ctx, "", "a", Signature{"a", "a@b"}, Signature{"a", "a@b"}, []Action{{Action: "create", FilePath: "a", Content: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	head := headPrefix + "topic"
	steps := []struct {
		refs     map[string]*string
		complete bool
		want     string
	}{
		{map[string]*string{"refs/heads/main": &sha, "refs/heads/topic/x": &sha, keepPrefix + sha: &sha}, false, "main refs/heads/main refs/heads/topic/x " + keepPrefix + sha},
		{map[string]*string{"refs/heads/topic/x": nil, "refs/heads/topic": &sha, "refs/heads/gone": nil, "HEAD": &head}, false, "topic refs/heads/main refs/heads/topic " + keepPrefix + sha},
		{map[string]*string{"refs/tags/v1": &sha, "refs/heads/topic": &sha}, true, "topic refs/heads/topic refs/tags/v1"},
		{map[string]*string{"refs/tags/v2": &sha, keepPrefix + sha: &sha, "refs/heads/new": &sha}, false, "topic refs/heads/new refs/heads/topic " + keepPrefix + sha + " refs/tags/v1 refs/tags/v2"},
		{map[string]*string{keepPrefix + sha: nil, "refs/heads/new": nil, "refs/heads/new/x": &sha}, false, "topic refs/heads/new/x refs/heads/topic refs/tags/v1 refs/tags/v2"},
	}
	for i, x := range steps {
		if i == 1 { // a deletion must find what git has packed too
			if _, err := r.Git(ctx, "pack-refs", "--all"); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.SetRefs(ctx, x.refs, x.complete); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		out, err := r.Git(ctx, "for-each-ref", "--format=%(refname)")
		if got := r.DefaultBranch(ctx) + " " + strings.Join(strings.Fields(out), " "); err != nil || got != x.want {
			t.Fatalf("%d: %s, not %s (%v)", i, got, x.want, err)
		}
	}
}
