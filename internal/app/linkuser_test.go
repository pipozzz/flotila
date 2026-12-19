package app

import (
	"regexp"
	"testing"
)

func TestLinkUser(t *testing.T) {
	re := regexp.MustCompile(`^u_[a-z0-9_]+_[0-9a-f]{6}$`)
	a, b := LinkUser("shop--production--web"), LinkUser("shop--staging--web")
	if !re.MatchString(a) || a == b || a[:6] != "u_web_" {
		t.Fatalf("%s %s", a, b)
	}
	if u := LinkUser("p--e--a-very-long-application-name"); len(u) > 24 || !re.MatchString(u) {
		t.Fatalf("long: %s", u)
	}
}

func TestLinkRole(t *testing.T) {
	ok := []DBLink{{DB: "x"}, {DB: "x", Role: "owner", Kind: "postgres"}, {DB: "x", Role: "readonly", Kind: "mariadb", Replica: true}}
	for _, l := range ok {
		if err := l.ValidateRole(); err != nil {
			t.Fatal(l, err)
		}
	}
	bad := []DBLink{{DB: "x", Role: "admin"}, {DB: "x", Role: "readwrite", Pooled: true}, {DB: "x", Role: "readonly", Kind: "redis"}}
	for _, l := range bad {
		if err := l.ValidateRole(); err == nil {
			t.Fatal("accepted", l)
		}
	}
}
