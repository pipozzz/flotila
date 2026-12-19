package app

import (
	"strings"
	"testing"
)

func TestSignIn(t *testing.T) {
	sv := Service{Name: "web", Port: 80, Count: 1, Domains: []string{"a.example.com"},
		SignIn: &SignIn{Teams: []string{" Ops ", "ops", ""}, Users: []string{"ann"}}}
	sv.SignIn.normalize()
	if len(sv.SignIn.Teams) != 1 || sv.SignIn.Teams[0] != "ops" {
		t.Fatalf("normalize: %v", sv.SignIn.Teams)
	}
	if errs := sv.validateSignIn(""); len(errs) != 0 {
		t.Fatal(errs)
	}
	if !sv.SignIn.Allows("ann", nil) || !sv.SignIn.Allows("bob", []string{"ops"}) || sv.SignIn.Allows("bob", []string{"dev"}) {
		t.Fatal("allows")
	}
	if !(&SignIn{}).Allows("anyone", nil) {
		t.Fatal("empty lists let every project user in")
	}
	bad := sv
	bad.Domains = nil
	bad.BasicAuth = []BasicAuth{{User: "x", PasswordHash: "h"}}
	bad.SignIn = &SignIn{Users: []string{"Not Valid"}}
	msg := ""
	for _, e := range bad.validateSignIn("") {
		msg += e.Error() + "\n"
	}
	for _, want := range []string{"needs an HTTP service", "basic_auth", "invalid user"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %s", want, msg)
		}
	}
}
