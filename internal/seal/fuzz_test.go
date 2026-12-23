package seal

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
	"unicode/utf8"

	"golang.org/x/crypto/nacl/box"
)

// FuzzOpen: malformed sealed values fail without a panic, and what opens
// carries a key.
func FuzzOpen(f *testing.F) {
	k, err := NewKey()
	if err != nil {
		f.Fatal(err)
	}
	good, _ := Seal(k.Public, "DB_PASSWORD", "shop", "s3cr3t")
	for _, s := range []string{good, good[:len(good)-1], Prefix, Prefix + "AAAA", "sealed:v2:abc", "sealed:", "plain", Prefix + "!!!!",
		Prefix + base64.RawURLEncoding.EncodeToString(make([]byte, 48)), Prefix + base64.RawURLEncoding.EncodeToString(make([]byte, 49))} {
		f.Add(s)
	}
	keys := []Key{{ID: "bad", Public: "x", Private: "y"}, {ID: "short", Public: k.Public, Private: "AAAA"}, k}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 2*MaxLen {
			t.Skip()
		}
		p, id, err := Open(keys, s)
		if err == nil && (p.Key == "" || id == "") {
			t.Fatalf("opened %q without a key name or key ID: %+v %q", s, p, id)
		}
	})
}

// FuzzSealOpen: whatever Seal accepts opens to the same payload.
func FuzzSealOpen(f *testing.F) {
	f.Add("DB_PASSWORD", "shop", "s3cr3t: \"quoted\"\nline")
	f.Add("lower_case", "", "")
	f.Add("A", "p", "\x00\xff ")
	f.Add("1BAD", "-", "x")
	k, err := NewKey()
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, key, project, value string) {
		if len(value) > 2*MaxLen {
			t.Skip()
		}
		s, err := Seal(k.Public, key, project, value)
		if err != nil {
			return
		}
		p, id, err := Open([]Key{k}, s)
		if err != nil || id != k.ID {
			t.Fatalf("does not open: %v", err)
		}
		// JSON keeps strings as UTF-8: invalid bytes come back as U+FFFD.
		if p.Key != key || p.Project != project || (p.Value != value && utf8.ValidString(value)) {
			t.Fatalf("payload %+v, sealed %q %q %q", p, key, project, value)
		}
	})
}

// FuzzOpenPayload: a sealed box that opens but carries any bytes is
// refused unless it is a payload with a key.
func FuzzOpenPayload(f *testing.F) {
	for _, s := range []string{`{"k":"A","p":"shop","v":"x"}`, `{"k":""}`, `{}`, `null`, `[]`, `{"k":1}`, `{"k":"A","v":null}`, "", "\xff"} {
		f.Add([]byte(s))
	}
	k, err := NewKey()
	if err != nil {
		f.Fatal(err)
	}
	pub, _ := ParsePublic(k.Public)
	f.Fuzz(func(t *testing.T, msg []byte) {
		if len(msg) > MaxLen/2 {
			t.Skip()
		}
		out, err := box.SealAnonymous(nil, msg, pub, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := Open([]Key{k}, Prefix+base64.RawURLEncoding.EncodeToString(out))
		if err == nil && p.Key == "" {
			t.Fatalf("%q opened without a key name", msg)
		}
	})
}
