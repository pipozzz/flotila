package seal

import (
	"errors"
	"strings"
	"testing"
)

func TestSealOpen(t *testing.T) {
	k1, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := NewKey()
	if k1.ID == k2.ID || len(k1.ID) != 12 {
		t.Fatalf("ids %q %q", k1.ID, k2.ID)
	}
	s, err := Seal(k1.Public, "DB_PASSWORD", "shop", "s3cr3t: \"quoted\"\nline")
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(s) || strings.Contains(s, "s3cr3t") || strings.ContainsAny(s[len(Prefix):], "+/=:") {
		t.Fatalf("sealed %q", s)
	}
	s2, _ := Seal(k1.Public, "DB_PASSWORD", "shop", "s3cr3t: \"quoted\"\nline")
	if s == s2 {
		t.Fatal("two seals of one value are equal")
	}
	// The old key still opens after a rotation (newest first).
	p, id, err := Open([]Key{k2, k1}, s)
	if err != nil || id != k1.ID {
		t.Fatalf("open: %v %q", err, id)
	}
	if p.Key != "DB_PASSWORD" || p.Project != "shop" || p.Value != "s3cr3t: \"quoted\"\nline" {
		t.Fatalf("payload %+v", p)
	}
	if _, _, err := Open([]Key{k2}, s); !errors.Is(err, ErrNoKey) {
		t.Fatalf("other key: %v", err)
	}
	// Altered ciphertext does not open.
	b := []byte(s)
	i := len(b) - 5
	if b[i] == 'A' {
		b[i] = 'B'
	} else {
		b[i] = 'A'
	}
	if _, _, err := Open([]Key{k1}, string(b)); err == nil {
		t.Fatal("altered value opened")
	}
	for _, bad := range []string{"plain", "sealed:v2:abc", Prefix + "!!", Prefix + "AAAA"} {
		if _, _, err := Open([]Key{k1}, bad); err == nil || errors.Is(err, ErrNoKey) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// Unbound project, url-safe public key form.
	pubURL := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimRight(k1.Public, "="))
	s3, err := Seal(pubURL, "X", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p, _, err := Open([]Key{k1}, s3); err != nil || p.Project != "" || p.Value != "" || p.Key != "X" {
		t.Fatalf("%+v %v", p, err)
	}
	for _, c := range [][3]string{{k1.Public, "1X", ""}, {k1.Public, "X", "Bad_Project"}, {"short", "X", ""}} {
		if _, err := Seal(c[0], c[1], c[2], "v"); err == nil {
			t.Fatalf("%v accepted", c)
		}
	}
	if k1.Strip().Public != k1.Public {
		t.Fatal("strip")
	}
}
