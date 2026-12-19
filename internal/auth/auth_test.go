package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRoles(t *testing.T) {
	if !Admin.Allows(Viewer) || !Deployer.Allows(Deployer) || Viewer.Allows(Deployer) || Deployer.Allows(Admin) {
		t.Fatal("role ordering")
	}
	if Role("root").Allows(Viewer) || Admin.Allows(Role("")) || Role("").Valid() {
		t.Fatal("unknown roles must allow nothing")
	}
}

func TestPassword(t *testing.T) {
	h := HashPassword("correct horse battery")
	if !CheckPassword(h, "correct horse battery") || CheckPassword(h, "correct horse batterY") {
		t.Fatal("password check")
	}
	if CheckPassword("", "") || CheckPassword("", "flotila-dummy-password") || CheckPassword("garbage", "x") {
		t.Fatal("empty/garbage hash must never match")
	}
	if HashPassword("a-long-password") == HashPassword("a-long-password") {
		t.Fatal("salt not random")
	}
}

func TestSession(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	c := SignSession(key, Session{User: "eva", Gen: 3, Expires: now.Add(time.Hour)})
	s, err := VerifySession(key, c, now)
	if err != nil || s.User != "eva" || s.Gen != 3 {
		t.Fatalf("verify: %v %+v", err, s)
	}
	if _, err := VerifySession(key, c, now.Add(2*time.Hour)); err == nil {
		t.Fatal("expired session accepted")
	}
	if _, err := VerifySession([]byte("another-key-another-key-another-"), c, now); err == nil {
		t.Fatal("wrong key accepted")
	}
	if _, err := VerifySession(nil, c, now); err == nil {
		t.Fatal("empty key accepted")
	}
	// Forge: swap the payload for an admin's, keep the tag.
	forged := b64([]byte("admin|3|9999999999")) + c[strings.Index(c, "."):]
	if _, err := VerifySession(key, forged, now); err == nil {
		t.Fatal("forged payload accepted")
	}
	// With a session ID; dropping the ID breaks the tag.
	c = SignSession(key, Session{User: "eva", Gen: 3, Expires: now.Add(time.Hour), ID: "s1"})
	if s, err := VerifySession(key, c, now); err != nil || s.ID != "s1" {
		t.Fatalf("with id: %v %+v", err, s)
	}
	stripped := b64([]byte(fmt.Sprintf("eva|3|%d", now.Add(time.Hour).Unix()))) + c[strings.Index(c, "."):]
	if _, err := VerifySession(key, stripped, now); err == nil {
		t.Fatal("session without its id accepted")
	}
}

func TestToken(t *testing.T) {
	s, rec := NewToken("ci-bot", "github actions")
	u, id, sec, ok := ParseToken(s)
	if !ok || u != "ci-bot" || id != rec.ID || !rec.Check(sec) || rec.Check(sec+"x") {
		t.Fatalf("token roundtrip: %q", s)
	}
	for _, bad := range []string{"", "hatoken", "flt_", "flt_a.b", "flt_UPPER.id.sec", "flt_../x.id.sec"} {
		if _, _, _, ok := ParseToken(bad); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
}
