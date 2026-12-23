// Package crypt reads and writes the secrets the way GitLab stores them, so that the
// tokens of an existing instance keep working.
package crypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const nonceSize = 12

// Box holds the keys derived from db_key_base.
type Box struct {
	base  string
	key32 []byte
}

// New builds the box of a db_key_base of at least 32 characters.
func New(dbKeyBase string) *Box { return &Box{base: dbKeyBase, key32: []byte(dbKeyBase)[:32]} }

// Key32 is the AES-256 key of the attributes encrypted by GitLab.
func (b *Box) Key32() []byte { return b.key32 }

// Base is db_key_base itself, the key of GitLab's oldest attributes.
func (b *Box) Base() string { return b.base }

// Digest is the stored form of a personal access token.
func (b *Box) Digest(token string) string {
	sum := sha256.Sum256([]byte(token + b.base[:32]))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (b *Box) gcm() cipher.AEAD {
	block, err := aes.NewCipher(b.key32)
	if err != nil {
		panic(err) // the key always has 32 bytes
	}
	aead, _ := cipher.NewGCM(block)
	return aead
}

// EncryptToken is GitLab's deterministic encryption: "|" + ciphertext + nonce, the nonce
// being derived from the token so that a token can be looked up by its encrypted form.
func (b *Box) EncryptToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	nonce := []byte(hex.EncodeToString(sum[:]))[:nonceSize]
	return "|" + base64.StdEncoding.EncodeToString(b.gcm().Seal(nil, nonce, []byte(token), nil)) + string(nonce)
}

// EncryptTokenLegacy is the form written before the dynamic nonces, still found in old rows.
func (b *Box) EncryptTokenLegacy(token string) string {
	return base64.StdEncoding.EncodeToString(b.gcm().Seal(nil, b.key32[:nonceSize], []byte(token), nil))
}

// DecryptToken reads both forms.
func (b *Box) DecryptToken(stored string) (string, error) {
	nonce := b.key32[:nonceSize]
	if strings.HasPrefix(stored, "|") && len(stored) > nonceSize+1 {
		nonce = []byte(stored[len(stored)-nonceSize:])
		stored = stored[1 : len(stored)-nonceSize]
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(stored, "\n", ""))
	if err != nil {
		return "", err
	}
	plain, err := b.gcm().Open(nil, nonce, raw, nil)
	return string(plain), err
}

// SealAttr and OpenAttr are attr_encrypted's aes-256-gcm with a random IV per value.
func (b *Box) SealAttr(plain string) (value, iv []byte) {
	iv = make([]byte, nonceSize)
	_, _ = rand.Read(iv)
	return b.gcm().Seal(nil, iv, []byte(plain), nil), iv
}

func (b *Box) OpenAttr(value, iv []byte) (string, error) {
	if len(iv) != nonceSize {
		return "", errors.New("crypt: unexpected IV size")
	}
	plain, err := b.gcm().Open(nil, iv, value, nil)
	return string(plain), err
}

// RandomToken is a token of n url-safe characters after the prefix, like Devise.friendly_token.
func RandomToken(prefix string, n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	s := strings.NewReplacer("l", "s", "I", "x", "O", "y", "0", "z", "-", "a", "_", "b").
		Replace(base64.RawURLEncoding.EncodeToString(raw))
	return prefix + s[:n]
}

// HashPassword and CheckPassword are Devise's bcrypt, without pepper.
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	return string(h), err
}

func CheckPassword(hash, password string) bool {
	return hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// SHA256Hex is the stored form of gitness's own session tokens.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SealGCM and OpenGCM are attr_encrypted's per_attribute_iv mode in a text column:
// both parts in Base64.
func (b *Box) SealGCM(plain string) (value, iv string) {
	v, n := b.SealAttr(plain)
	return base64.StdEncoding.EncodeToString(v) + "\n", base64.StdEncoding.EncodeToString(n) + "\n"
}

func (b *Box) OpenGCM(value, iv string) (string, error) {
	v, err := rubyBase64(value)
	if err != nil {
		return "", err
	}
	n, err := rubyBase64(iv)
	if err != nil {
		return "", err
	}
	return b.OpenAttr(v, n)
}

// SealSalted and OpenSalted are attr_encrypted's per_attribute_iv_and_salt mode with
// aes-256-cbc, used by the CI/CD variables of the projects, groups and pipelines.
func (b *Box) SealSalted(plain string) (value, iv, salt string) {
	s, n := make([]byte, 16), make([]byte, aes.BlockSize)
	_, _ = rand.Read(s)
	_, _ = rand.Read(n)
	block, _ := aes.NewCipher(b.saltedKey(s))
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append([]byte(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, n).CryptBlocks(data, data)
	enc := func(raw []byte) string { return base64.StdEncoding.EncodeToString(raw) + "\n" }
	return enc(data), enc(n), "_" + enc(s)
}

func (b *Box) OpenSalted(value, iv, salt string) (string, error) {
	if value == "" {
		return "", nil
	}
	data, err := rubyBase64(value)
	if err != nil {
		return "", err
	}
	n, err := rubyBase64(iv)
	if err != nil {
		return "", err
	}
	s := []byte(salt)
	if strings.HasPrefix(salt, "_") {
		if s, err = rubyBase64(salt[1:]); err != nil {
			return "", err
		}
	}
	if len(n) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", errors.New("crypt: malformed value")
	}
	block, _ := aes.NewCipher(b.saltedKey(s))
	cipher.NewCBCDecrypter(block, n).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.Equal(data[len(data)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return "", errors.New("crypt: wrong key")
	}
	return string(data[:len(data)-pad]), nil
}

func (b *Box) saltedKey(salt []byte) []byte {
	key, err := pbkdf2.Key(sha1.New, b.base, salt, 2000, 32)
	if err != nil {
		panic(err)
	}
	return key
}

// Ruby's Base64 has a line break every 60 characters.
func rubyBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(s))
}
