// Package scion has the formats and the merge rules of the scion.v1 protocol, as its reference
// implementation (https://github.com/CarterT27/scion) specifies them: the same content gives
// the same ids here and there.
//
// Credits: the protocol, its rules, scionpb/scion.proto, testdata/golden.json and the algorithms of
// merge.go come from this project, under the Apache License 2.0 (see LICENSE). Here they are in Go.
package scion

import (
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/zeebo/blake3"
)

// Kind is what an id designates.
type Kind byte

// The kinds of objects.
const (
	Blob Kind = iota + 1
	TreeKind
	ChangesetKind
	MetaKind
)

const kindLetters = "btcm"

// ID is an object id: 0x01 (BLAKE3-256), the kind, then the digest.
type ID [34]byte

// ChangeID is what a change keeps through its revisions.
type ChangeID [16]byte

func (c ChangeID) String() string { return hex.EncodeToString(c[:]) }

// HashID is the id of an encoded object, or of the content of a blob.
func HashID(k Kind, data []byte) ID {
	var id ID
	id[0], id[1] = 1, byte(k)
	sum := blake3.Sum256(data)
	copy(id[2:], sum[:])
	return id
}

// Kind is the kind of the object.
func (id ID) Kind() Kind { return Kind(id[1]) }

// IsZero reports the absence of an id.
func (id ID) IsZero() bool { return id == ID{} }

// Hex is the digest alone.
func (id ID) Hex() string { return hex.EncodeToString(id[2:]) }

// String is the text form: the letter of the kind, 1, then the digest.
func (id ID) String() string {
	if id[1] < 1 || id[1] > 4 {
		return ""
	}
	return kindLetters[id[1]-1:id[1]] + "1" + id.Hex()
}

// MarshalText writes an id in JSON as people read it.
func (id ID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// Short is what people read.
func (id ID) Short() string { return id.String()[:14] }

// ParseID reads the 34 bytes of an id.
func ParseID(b []byte) (ID, error) {
	var id ID
	if len(b) != len(id) {
		return id, Invalid("invalid_kind", "an object id has 34 bytes, got %d", len(b))
	}
	copy(id[:], b)
	if id[0] != 1 {
		return id, Invalid("invalid_algo", "unknown hash algorithm %d", id[0])
	}
	if id[1] < 1 || id[1] > 4 {
		return id, Invalid("invalid_kind", "unknown object kind %d", id[1])
	}
	return id, nil
}

// ParseText reads the text form of an id.
func ParseText(s string) (ID, error) {
	var id ID
	k := -1
	if len(s) == 66 {
		k = strings.IndexByte(kindLetters, s[0])
	}
	if k < 0 || s[1] != '1' || !IsHex(s[2:]) {
		return id, Invalid("bad_id_text", "malformed object id")
	}
	id[0], id[1] = 1, byte(k+1)
	_, _ = hex.Decode(id[2:], []byte(s[2:]))
	return id, nil
}

// IsHex reports lowercase hexadecimal digits.
func IsHex(s string) bool { return strings.Trim(s, "0123456789abcdef") == "" }

func derive(domain string, data []byte) (c ChangeID) {
	h := blake3.New()
	_, _ = h.Write([]byte(domain))
	_, _ = h.Write(data)
	copy(c[:], h.Sum(nil))
	return c
}

// ImportedChange is the change id of a commit which comes from git.
func ImportedChange(sha []byte) ChangeID { return derive("scion-import-v1", sha) }

// RootChange is the change id of the first, empty changeset of a repository.
func RootChange() ChangeID { return derive("scion-root-v1", nil) }

var refName = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,199}$`)

// ValidRef reports a name a scion ref can have.
func ValidRef(name string) bool {
	return refName.MatchString(name) && !strings.Contains(name, "..") && !strings.Contains(name, "//") && !strings.HasSuffix(name, "/")
}
