// Package totp is the second factor by one-time codes (RFC 6238) and its recovery codes.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gitness-api/internal/crypt"
)

const period = 30

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret is a 160-bit secret in Base32.
func NewSecret() string {
	raw := make([]byte, 20)
	_, _ = rand.Read(raw)
	return encoding.EncodeToString(raw)
}

// URL is what the QR code holds.
func URL(issuer, account, secret string) string {
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// Code is the code of a step.
func Code(secret string, step int64) (string, error) {
	key, err := encoding.DecodeString(strings.TrimRight(strings.ToUpper(strings.ReplaceAll(secret, " ", "")), "="))
	if err != nil || len(key) == 0 {
		return "", errors.New("totp: invalid secret")
	}
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0xf
	n := binary.BigEndian.Uint32(sum[at:at+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1000000), nil
}

// Verify gives the step of a code, 0 when it's wrong. One step of clock drift is accepted
// on both sides; a step up to last was already used.
func Verify(secret, code string, last int64, now time.Time) int64 {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	current, found := now.Unix()/period, int64(0)
	for step := current - 1; step <= current+1; step++ {
		want, err := Code(secret, step)
		if err != nil {
			return 0
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && step > last {
			found = step
		}
	}
	return found
}

// NewRecoveryCodes are ten one-time codes, with the hashes to store.
func NewRecoveryCodes() (codes, hashes []string) {
	for range 10 {
		raw := make([]byte, 10)
		_, _ = rand.Read(raw)
		s := strings.ToLower(encoding.EncodeToString(raw))
		code := s[:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:]
		codes, hashes = append(codes, code), append(hashes, HashRecovery(code))
	}
	return codes, hashes
}

// HashRecovery is the stored form of a recovery code, whatever the way it's typed.
func HashRecovery(code string) string {
	return crypt.SHA256Hex(strings.NewReplacer("-", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(code))))
}
