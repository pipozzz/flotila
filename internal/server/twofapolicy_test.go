package server

import (
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
)

func TestTwoFactorPolicy(t *testing.T) {
	for _, bad := range []twoFactorPolicy{{GraceDays: -1}, {GraceDays: 91}, {Roles: []auth.Role{"owner"}}} {
		if bad.validate() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	since := now.Add(-10 * 24 * time.Hour)
	p := twoFactorPolicy{Enabled: true, Roles: []auth.Role{auth.Admin, auth.Deployer}, GraceDays: 7, ExemptSSO: true, Since: since}
	old := now.Add(-100 * 24 * time.Hour)
	pw := &auth.User{Name: "a", Hash: "x", Created: old}
	cases := []struct {
		name string
		u    *auth.User
		role auth.Role
		want string
	}{
		{"viewer not covered", pw, auth.Viewer, ""},
		{"admin past grace", pw, auth.Admin, "blocked"},
		{"with totp", &auth.User{Hash: "x", TOTP: "s", Created: old}, auth.Admin, "ok"},
		{"with passkey", &auth.User{Hash: "x", Passkeys: []auth.Passkey{{}}, Created: old}, auth.Admin, "ok"},
		{"sso only", &auth.User{SSO: map[string]string{"g": "a@b"}, Created: old}, auth.Admin, "exempt"},
		{"sso and password", &auth.User{Hash: "x", SSO: map[string]string{"g": "a@b"}, Created: old}, auth.Admin, "blocked"},
		{"new account in grace", &auth.User{Hash: "x", Created: now.Add(-24 * time.Hour)}, auth.Deployer, "grace"},
		{"token only", &auth.User{Created: old}, auth.Admin, ""},
		{"disabled", &auth.User{Hash: "x", Disabled: true, Created: old}, auth.Admin, ""},
	}
	for _, c := range cases {
		if got := p.state(c.u, c.role, now).Status; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if st := p.state(pw, auth.Admin, now); !st.Deadline.Equal(since.Add(7 * 24 * time.Hour)) {
		t.Errorf("deadline %v", st.Deadline)
	}
	all := twoFactorPolicy{Enabled: true, Since: now}
	if got := all.state(pw, auth.Viewer, now).Status; got != "blocked" {
		t.Errorf("all users, no grace: %q", got)
	}
	if got := (twoFactorPolicy{Roles: nil}).state(pw, auth.Admin, now).Status; got != "" {
		t.Errorf("off: %q", got)
	}
	// Stored and read back.
	if got := readTwoFactorPolicy(p.items()); !reflect.DeepEqual(got, p) {
		t.Errorf("round trip %+v", got)
	}
	if got := readTwoFactorPolicy(map[string]string{"enabled": "true", "grace_days": "500"}); got.Enabled {
		t.Errorf("an invalid stored policy read as %+v", got)
	}
	// Bindings and teams raise the role the policy looks at.
	u := &auth.User{Name: "b", Role: auth.Viewer, Bindings: []auth.Binding{{Project: "p", Role: auth.Deployer}}}
	if r := topRole(u, nil); r != auth.Deployer {
		t.Errorf("top %q", r)
	}
	if r := topRole(u, []auth.Team{{Members: []string{"b"}, Bindings: []auth.Binding{{Project: "q", Role: auth.Admin}}}}); r != auth.Admin {
		t.Errorf("top with team %q", r)
	}
}

func TestTwoFactorAllowed(t *testing.T) {
	for _, c := range []struct {
		method, path string
		ok           bool
	}{
		{"GET", "/api/me", true},
		{"PUT", "/api/me/password", false},
		{"POST", "/api/me/totp", true},
		{"POST", "/api/me/totp/confirm", true},
		{"POST", "/api/me/passkeys/options", true},
		{"DELETE", "/api/me/sessions/x", true},
		{"GET", "/api/two-factor/policy", true},
		{"PUT", "/api/two-factor/policy", false},
		{"POST", "/api/me/tokens", false},
		{"GET", "/api/apps", false},
		{"GET", "/api/me/totpx", false},
	} {
		if got := twoFactorAllowed(httptest.NewRequest(c.method, c.path, nil)); got != c.ok {
			t.Errorf("%s %s: %v", c.method, c.path, got)
		}
	}
}
