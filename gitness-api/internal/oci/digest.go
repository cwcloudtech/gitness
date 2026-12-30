package oci

import (
	"crypto/sha256"
	"encoding/hex"
)

// Digest is the name of a content.
func Digest(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}
