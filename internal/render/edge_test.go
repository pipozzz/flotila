package render

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/crypto/bcrypt"
)

func edgeApp(sv app.Service) *app.App {
	sv.Name, sv.Port, sv.Count, sv.CPU, sv.MemoryMB, sv.Health = "web", 8080, 1, 100, 64, "/"
	a := &app.App{ID: app.MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "acme/web:1",
		Services: []app.Service{sv}}
	a.Defaults()
	return a
}

func TestEdgeRules(t *testing.T) {
	a := edgeApp(app.Service{Domains: []string{"shop.example.com"},
		BasicAuth:    []app.BasicAuth{{User: "ops", Password: "correct horse"}},
		AllowIPs:     []string{"10.1.2.3", " 192.168.7.9/16", "2001:db8::/32"},
		RedirectFrom: []string{"WWW.shop.example.com"}})
	sv := &a.Services[0]
	if err := sv.HashPasswords(nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	h := sv.BasicAuth[0].PasswordHash
	if sv.BasicAuth[0].Password != "" || bcrypt.CompareHashAndPassword([]byte(h), []byte("correct horse")) != nil {
		t.Fatalf("hash %+v", sv.BasicAuth[0])
	}
	if got := strings.Join(sv.AllowIPs, " "); got != "10.1.2.3/32 192.168.0.0/16 2001:db8::/32" {
		t.Fatalf("allow_ips %q", got)
	}

	s := AppJob(a).TaskGroups[0].Services[0]
	if !slices.Contains(s.Tags, "flotila.redirect=www.shop.example.com shop.example.com") {
		t.Errorf("tags %v", s.Tags)
	}
	if s.Meta["flotila_allow"] != "10.1.2.3/32 192.168.0.0/16 2001:db8::/32" ||
		s.Meta["flotila_auth_0"] != "ops "+base64.StdEncoding.EncodeToString([]byte(h)) {
		t.Errorf("meta %v", s.Meta)
	}
	if m := AppJob(edgeApp(app.Service{Domains: []string{"a.example.com"}})).TaskGroups[0].Services[0].Meta; m != nil {
		t.Errorf("meta without rules %v", m)
	}

	// The same password again keeps the hash (no job change); a new one, or
	// a user without a password and no old hash, does not.
	next := edgeApp(app.Service{Domains: []string{"shop.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", Password: "correct horse"}, {User: "dev"}}})
	if err := next.Services[0].HashPasswords(sv); err == nil || !strings.Contains(err.Error(), "dev: a password is required") {
		t.Fatalf("missing password: %v", err)
	}
	next.Services[0].BasicAuth = []app.BasicAuth{{User: "ops", Password: "correct horse"}, {User: "dev", Password: "battery staple"}}
	if err := next.Services[0].HashPasswords(sv); err != nil || next.Services[0].BasicAuth[0].PasswordHash != h {
		t.Fatalf("same password: %v", err)
	}
	keep := edgeApp(app.Service{Domains: []string{"shop.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops"}}})
	if err := keep.Services[0].HashPasswords(sv); err != nil || keep.Services[0].BasicAuth[0].PasswordHash != h {
		t.Fatalf("omitted password: %v", err)
	}
}

func TestEdgeValidate(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("password1"), bcrypt.MinCost)
	for _, c := range []struct {
		sv   app.Service
		want string
	}{
		{app.Service{AllowIPs: []string{"10.0.0.0/8"}}, "need a domain"},
		{app.Service{Domains: []string{"a.example.com"}, AllowIPs: []string{"10.0.0.300"}}, "not an IP address"},
		{app.Service{Domains: []string{"a.example.com"}, RedirectFrom: []string{"a.example.com"}}, "one of the service's domains"},
		{app.Service{Domains: []string{"a.example.com"}, RedirectFrom: []string{"*.example.com"}}, "invalid domain"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "a b", PasswordHash: string(hash)}}}, "invalid user"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: "plain"}}}, "bcrypt"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: string(hash)}, {User: "ops", PasswordHash: string(hash)}}}, "twice"},
	} {
		err := edgeApp(c.sv).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want %q", c.sv, err, c.want)
		}
	}
	short := edgeApp(app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", Password: "short"}}})
	if err := short.Services[0].HashPasswords(nil); err == nil || !strings.Contains(err.Error(), "8 to 72") {
		t.Errorf("short password: %v", err)
	}
}
