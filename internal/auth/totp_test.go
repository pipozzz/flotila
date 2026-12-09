package auth

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B (SHA-1), last 6 of the 8 digits.
func TestTOTPVectors(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		got, err := TOTPCode(secret, unix/30)
		if err != nil || got != want {
			t.Errorf("t=%d: %q %v, want %q", unix, got, err, want)
		}
	}
}

func TestCheckTOTP(t *testing.T) {
	s := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	cur := TOTPStep(now)
	code := func(step int64) string { c, _ := TOTPCode(s, step); return c }

	if st, ok := CheckTOTP(s, code(cur), now, 0); !ok || st != cur {
		t.Fatal("current code refused")
	}
	if _, ok := CheckTOTP(s, code(cur-1), now, 0); !ok {
		t.Fatal("previous step (drift) refused")
	}
	if _, ok := CheckTOTP(s, code(cur+2), now, 0); ok {
		t.Fatal("code two steps ahead accepted")
	}
	if _, ok := CheckTOTP(s, code(cur), now, cur); ok {
		t.Fatal("replayed code accepted")
	}
	if _, ok := CheckTOTP(s, code(cur-1), now, cur); ok {
		t.Fatal("code older than the last used accepted")
	}
	if _, ok := CheckTOTP(s, code(cur)[:3]+" "+code(cur)[3:], now, 0); !ok {
		t.Fatal("code with a space refused")
	}
	if _, ok := CheckTOTP(s, "", now, 0); ok {
		t.Fatal("empty code accepted")
	}
	if !strings.HasPrefix(TOTPURL("flotila x", "jane", s), "otpauth://totp/flotila%20x:jane?") {
		t.Fatal(TOTPURL("flotila x", "jane", s))
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes := NewRecoveryCodes()
	if len(codes) != RecoveryCodes || len(hashes) != RecoveryCodes || !IsRecoveryCode(codes[0]) || IsRecoveryCode("123456") {
		t.Fatal(codes)
	}
	rest, ok := UseRecoveryCode(hashes, strings.ToUpper(codes[3]))
	if !ok || len(rest) != RecoveryCodes-1 || len(hashes) != RecoveryCodes {
		t.Fatal("use (case-insensitive, without changing the input)")
	}
	if _, ok := UseRecoveryCode(rest, codes[3]); ok {
		t.Fatal("recovery code worked twice")
	}
}
