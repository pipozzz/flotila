package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Two-factor sign-in with time-based one-time passwords (RFC 6238: SHA-1,
// 6 digits, 30 s), the kind every authenticator app speaks, plus single-use
// recovery codes for a lost phone.

const (
	totpStep   = 30
	totpDigits = 6
	// RecoveryCodes is how many recovery codes enabling 2FA hands out.
	RecoveryCodes = 10
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret, base32 as apps expect it.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

// TOTPURL is the otpauth:// URL an authenticator app scans as a QR code.
func TOTPURL(issuer, account, secret string) string {
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", fmt.Sprint(totpDigits))
	v.Set("period", fmt.Sprint(totpStep))
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	return "otpauth://totp/" + label + "?" + v.Encode()
}

// TOTPCode is the code for a time step.
func TOTPCode(secret string, step int64) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", fmt.Errorf("totp secret: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	h := hmac.New(sha1.New, key)
	h.Write(msg[:])
	sum := h.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, n%1_000_000), nil
}

// TOTPStep is the time step of t.
func TOTPStep(t time.Time) int64 { return t.Unix() / totpStep }

// CheckTOTP accepts the code of the current step or one step either side
// (clock drift), but never a step at or before last: a code works once.
// It returns the matched step, to be stored as the new last.
func CheckTOTP(secret, code string, now time.Time, last int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits {
		return 0, false
	}
	cur := TOTPStep(now)
	matched, ok := int64(0), false
	for _, s := range []int64{cur - 1, cur, cur + 1} {
		want, err := TOTPCode(secret, s)
		if err != nil {
			return 0, false
		}
		// Compare every candidate, so timing does not reveal which matched.
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && s > last {
			matched, ok = s, true
		}
	}
	return matched, ok
}

// NewRecoveryCodes returns codes to show once ("xxxxx-xxxxx", lowercase
// base32 without look-alikes) and their hashes to store.
func NewRecoveryCodes() (codes, hashes []string) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	for range RecoveryCodes {
		b := make([]byte, 10)
		rand.Read(b)
		var sb strings.Builder
		for i, c := range b {
			if i == 5 {
				sb.WriteByte('-')
			}
			sb.WriteByte(alphabet[int(c)%len(alphabet)])
		}
		codes = append(codes, sb.String())
		hashes = append(hashes, hashSecret(sb.String()))
	}
	return codes, hashes
}

// IsRecoveryCode tells a recovery code from a TOTP code by its shape.
func IsRecoveryCode(code string) bool { return strings.Contains(code, "-") }

// UseRecoveryCode removes the matching code from hashes. ok is false when
// none matches.
func UseRecoveryCode(hashes []string, code string) (rest []string, ok bool) {
	h := hashSecret(strings.ToLower(strings.TrimSpace(code)))
	for i, x := range hashes {
		if subtle.ConstantTimeCompare([]byte(x), []byte(h)) == 1 {
			return append(append([]string{}, hashes[:i]...), hashes[i+1:]...), true
		}
	}
	return hashes, false
}
