package auth

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Password rules (NIST SP 800-63B): a minimum length, no composition
// rules, and no password that is known to be common or trivially guessed.
// Errors name the reason and never repeat the password.

const (
	// MinPassword is the default and the lowest allowed minimum length.
	MinPassword = 10
	// MaxMinPassword is the highest minimum length a policy may set.
	MaxMinPassword = 64
	// maxPassword bounds the KDF's input (bytes).
	maxPassword = 256
	// leftoverMin: a password that contains the username, an email's
	// local part or "flotila" needs this many other characters.
	leftoverMin = 8
	// maxAffix: a common word with at most this many digits or symbols
	// around it is refused.
	maxAffix = 6
)

// Reasons a password is refused (WeakPassword.Reason).
const (
	WeakLength   = "length"
	WeakCommon   = "common"
	WeakBase     = "common_base"
	WeakPattern  = "pattern"
	WeakPersonal = "personal"
	WeakBreached = "breached"
)

// WeakPassword is the error for a password the rules refuse.
type WeakPassword struct {
	Reason string
	msg    string
}

func (e *WeakPassword) Error() string { return e.msg }

func weak(reason, msg string) error { return &WeakPassword{Reason: reason, msg: msg} }

// ErrBreached is what a breach check's hit is reported as.
var ErrBreached = weak(WeakBreached, "password has appeared in a known data breach (Have I Been Pwned): choose another one")

// ValidPassword checks a new password with the default minimum length.
func ValidPassword(p string) error { return CheckNewPassword(p, MinPassword) }

// CheckNewPassword checks a new password against the local rules: at least
// minLen characters (MinPassword when lower), not on the common password
// list (case-insensitively, also with leetspeak undone), not a common word
// with a few digits or symbols added, not a repeat or a sequence, and not
// mostly one of personal (the username, emails) or "flotila".
func CheckNewPassword(p string, minLen int, personal ...string) error {
	minLen = max(minLen, MinPassword)
	if n := utf8.RuneCountInString(p); n < minLen {
		return weak(WeakLength, fmt.Sprintf("password must be at least %d characters", minLen))
	}
	if len(p) > maxPassword {
		return errors.New("password too long")
	}
	low := strings.ToLower(p)
	if inCommon(low) || inCommon(leet.Replace(low)) {
		return weak(WeakCommon, "password is on the list of the most common passwords: choose another one")
	}
	if core, affix := passwordCore(p); affix <= maxAffix && utf8.RuneCountInString(core) >= 4 && inCommon("base:"+core) {
		return weak(WeakBase, "password is a common word or password with a few digits or symbols added: choose something less predictable")
	}
	if trivialPassword(low) {
		return weak(WeakPattern, "password is a repeated pattern or a keyboard or alphabet sequence: choose something less predictable")
	}
	terms := []string{"flotila"}
	for _, t := range personal {
		t = strings.ToLower(strings.TrimSpace(t))
		if local, _, ok := strings.Cut(t, "@"); ok {
			t = local
		}
		if utf8.RuneCountInString(t) >= 3 {
			terms = append(terms, t)
		}
	}
	rest := low
	found := false
	for _, t := range terms {
		if strings.Contains(rest, t) {
			found = true
			rest = strings.ReplaceAll(rest, t, "")
		}
	}
	if found && (utf8.RuneCountInString(rest) < leftoverMin || trivialPassword(rest)) {
		return weak(WeakPersonal, "password is mostly your username, email or the word flotila: add more of something else")
	}
	return nil
}

// Rows of keys and the alphabet: neighbours in them count as a sequence.
var sequenceRows = []string{
	"abcdefghijklmnopqrstuvwxyz",
	"01234567890",
	"qwertyuiop", "asdfghjkl", "zxcvbnm",
	"qwertzuiop", "yxcvbnm", "azertyuiop", "qsdfghjklm", "wxcvbn",
	"1qaz2wsx3edc4rfv5tgb6yhn7ujm8ik9ol0p",
	"!@#$%^&*()",
}

func neighbours(a, b rune) bool {
	if a == b {
		return true
	}
	for _, row := range sequenceRows {
		if i := strings.IndexRune(row, a); i >= 0 {
			if (i+1 < len(row) && rune(row[i+1]) == b) || (i > 0 && rune(row[i-1]) == b) {
				return true
			}
		}
	}
	return false
}

// trivialPassword: few distinct characters, a short unit repeated, or
// (almost) every character next to the previous one on the keyboard or in
// the alphabet.
func trivialPassword(low string) bool {
	rs := []rune(low)
	if len(rs) == 0 {
		return true
	}
	distinct := map[rune]bool{}
	for _, r := range rs {
		distinct[r] = true
	}
	if len(distinct) < 4 {
		return true
	}
	for unit := 1; unit <= len(rs)/2 && unit <= 5; unit++ {
		rep := true
		for i := unit; i < len(rs); i++ {
			if rs[i] != rs[i-unit] {
				rep = false
				break
			}
		}
		if rep {
			return true
		}
	}
	breaks := 0
	for i := 1; i < len(rs); i++ {
		if !neighbours(rs[i-1], rs[i]) {
			breaks++
		}
	}
	return breaks <= 1
}
