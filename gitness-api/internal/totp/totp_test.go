package totp

import (
	"testing"
	"time"
)

// The SHA-1 vectors of RFC 6238, with six digits.
func TestRFC6238(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got, err := Code(secret, at/30); err != nil || got != want {
			t.Errorf("%d = %q, %v, want %q", at, got, err, want)
		}
	}
}

func TestVerify(t *testing.T) {
	secret, now := NewSecret(), time.Unix(1700000000, 0)
	step := now.Unix() / 30
	for d := int64(-2); d <= 2; d++ {
		code, _ := Code(secret, step+d)
		want := step + d
		if d < -1 || d > 1 {
			want = 0
		}
		if got := Verify(secret, code, 0, now); got != want {
			t.Errorf("drift %d: %d, want %d", d, got, want)
		}
		if got := Verify(secret, code, step+1, now); got != 0 {
			t.Errorf("drift %d: a used code is accepted", d)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes := NewRecoveryCodes()
	if len(codes) != 10 || HashRecovery(" "+codes[3]+" ") != hashes[3] || codes[0] == codes[1] {
		t.Errorf("codes = %v", codes)
	}
}
