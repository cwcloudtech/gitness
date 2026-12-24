package scion

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

type hexed []byte

func (h *hexed) UnmarshalText(b []byte) (err error) {
	*h, err = hex.DecodeString(string(b))
	return err
}

// The vectors are the ones of the reference implementation: a different byte would give
// other ids, and a different difference would give other conflicts.
func TestGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Name, Kind string
		Hex        hexed
		ID         string `json:"id_text"`
		A          hexed  `json:"a_hex"`
		B          hexed  `json:"b_hex"`
		Hunks      []struct{ Base, New [2]int }
		Base       hexed `json:"base_hex"`
		Ours       hexed `json:"ours_hex"`
		Theirs     hexed `json:"theirs_hex"`
		Merged     hexed `json:"result_hex"`
		Conflicts  []struct{ Base, Ours, Theirs [2]uint32 }
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) < 100 {
		t.Fatalf("%d vectors", len(list))
	}
	for _, v := range list {
		t.Run(v.Kind+"_"+v.Name, func(t *testing.T) {
			var again []byte
			var err error
			switch v.Kind {
			case "diff":
				got := diffLines(lines(v.A), lines(v.B))
				if len(got) != len(v.Hunks) {
					t.Fatalf("got %v, want %v", got, v.Hunks)
				}
				for i, h := range v.Hunks {
					if got[i] != (span{h.Base[0], h.Base[1], h.New[0], h.New[1]}) {
						t.Fatalf("got %v, want %v", got, v.Hunks)
					}
				}
				return
			case "merge":
				text, conflicts := MergeText(v.Base, v.Ours, v.Theirs)
				if len(conflicts) != len(v.Conflicts) || !bytes.Equal(text, v.Merged) {
					t.Fatalf("got %q %v, want %q %v", text, conflicts, v.Merged, v.Conflicts)
				}
				for i, c := range v.Conflicts {
					if conflicts[i] != (Region{c.Base[0], c.Base[1], c.Ours[0], c.Ours[1], c.Theirs[0], c.Theirs[1]}) {
						t.Fatalf("got %v, want %v", conflicts, v.Conflicts)
					}
				}
				return
			case "blob":
				again = v.Hex
			case "tree":
				var x *Tree
				if x, err = DecodeTree(v.Hex); err == nil {
					again = x.Encode()
				}
			case "meta":
				var x *Meta
				if x, err = DecodeMeta(v.Hex); err == nil {
					again = x.Encode()
				}
			case "changeset":
				var x *Changeset
				if x, err = DecodeChangeset(v.Hex); err == nil {
					again = x.Encode()
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			id, err := ParseText(v.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, v.Hex) || HashID(id.Kind(), again) != id || id.String() != v.ID {
				t.Fatalf("got %x, want %x", again, v.Hex)
			}
		})
	}
}

// A cut or a changed object is refused, and never panics.
func TestDamaged(t *testing.T) {
	c := Changeset{Root: EmptyTree, Meta: HashID(MetaKind, nil), Change: RootChange(), Delta: []Change{{Path: "a/b", File: &Info{File, HashID(Blob, nil), 0}}, {Path: "a/c"}}}
	whole := c.Encode()
	for i := range whole {
		if _, err := DecodeChangeset(whole[:i]); err == nil {
			t.Fatalf("cut at %d is accepted", i)
		}
	}
	if _, err := DecodeChangeset(append(whole, 0)); err == nil {
		t.Fatal("trailing bytes are accepted")
	}
}

// The rounds which were dropped are computed again: the result is the same as without dropping any.
func TestLongDiff(t *testing.T) {
	var a, b []byte
	for i := range 900 {
		a = append(a, byte('a'+i%7), '\n')
		b = append(b, byte('a'+i*i%11), '\n')
	}
	var back [][]byte
	x, y := lines(a), lines(b)
	pos := 0
	for _, s := range diffLines(x, y) {
		back = append(append(back, x[pos:s.a0]...), y[s.b0:s.b1]...)
		pos = s.a1
	}
	if got := bytes.Join(append(back, x[pos:]...), nil); !bytes.Equal(got, b) {
		t.Fatal("the difference doesn't give the new text")
	}
}
