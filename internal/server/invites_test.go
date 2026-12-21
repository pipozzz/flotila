package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCheckInvite(t *testing.T) {
	admin := identity{Name: "peter", Role: auth.Admin, Via: "session", base: auth.Admin, baseAll: true}
	// A deployer who is admin in one project (a binding).
	dep := identity{Name: "eva", Role: auth.Deployer, Via: "session", base: auth.Deployer, baseAll: true,
		ProjectRoles: map[string]auth.Role{"shop": auth.Admin}}
	teams := []auth.Team{
		{Name: "blog-team", Bindings: []auth.Binding{{Project: "blog", Role: auth.Admin}}},
		{Name: "okta-ops", SCIM: "okta"},
	}
	cases := []struct {
		name string
		req  inviteRequest
		by   identity
		err  string
	}{
		{"viewer", inviteRequest{Role: auth.Viewer}, admin, ""},
		{"no role", inviteRequest{}, admin, "role"},
		{"bad role", inviteRequest{Role: "root"}, admin, "role"},
		{"above own", inviteRequest{Role: auth.Admin}, dep, "above your own"},
		{"admin with projects", inviteRequest{Role: auth.Admin, Projects: []string{"shop"}}, admin, "global"},
		{"bad project", inviteRequest{Role: auth.Viewer, Projects: []string{"No"}}, admin, "projects"},
		{"binding in own admin project", inviteRequest{Role: auth.Viewer, Bindings: []auth.Binding{{Project: "shop", Role: auth.Admin}}}, dep, ""},
		{"binding above own", inviteRequest{Role: auth.Viewer, Bindings: []auth.Binding{{Project: "blog", Role: auth.Admin}}}, dep, "above your own role"},
		{"team", inviteRequest{Role: auth.Viewer, Teams: []string{"blog-team"}}, admin, ""},
		{"team above own", inviteRequest{Role: auth.Viewer, Teams: []string{"blog-team"}}, dep, "above your own role"},
		{"unknown team", inviteRequest{Role: auth.Viewer, Teams: []string{"nope"}}, admin, "no team"},
		{"scim team", inviteRequest{Role: auth.Viewer, Teams: []string{"okta-ops"}}, admin, "SCIM"},
		{"email", inviteRequest{Role: auth.Viewer, Email: " jana@firma.sk "}, admin, ""},
		{"bad email", inviteRequest{Role: auth.Viewer, Email: "jana@firma.sk\r\nBcc: x@y.z"}, admin, "email"},
		{"expiry", inviteRequest{Role: auth.Viewer, ExpiresIn: "2d"}, admin, ""},
		{"too short", inviteRequest{Role: auth.Viewer, ExpiresIn: "10m"}, admin, "between"},
		{"too long", inviteRequest{Role: auth.Viewer, ExpiresIn: "60d"}, admin, "between"},
		{"bad expiry", inviteRequest{Role: auth.Viewer, ExpiresIn: "soon"}, admin, "expires_in"},
	}
	for _, c := range cases {
		inv, ttl, err := checkInvite(c.req, c.by, teams)
		if c.err == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			} else if inv.Role != c.req.Role || ttl <= 0 {
				t.Errorf("%s: %+v %v", c.name, inv, ttl)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %v, want %q", c.name, err, c.err)
		}
	}
	inv, ttl, _ := checkInvite(inviteRequest{Role: auth.Viewer, Email: " jana@firma.sk ", Projects: []string{"shop", "blog", "shop"}}, admin, teams)
	if ttl != inviteDefaultTTL || inv.Email != "jana@firma.sk" || strings.Join(inv.Projects, ",") != "blog,shop" || inv.Bindings != nil {
		t.Fatalf("normalized: %+v %v", inv, ttl)
	}
}

func TestInviteToken(t *testing.T) {
	for range 20 {
		if tok := randToken(); !inviteTokenRe.MatchString(tok) {
			t.Fatalf("token %q does not match the pattern", tok)
		}
	}
	if inviteTokenRe.MatchString("short") || inviteTokenRe.MatchString(strings.Repeat("a", 42)+".") {
		t.Fatal("pattern too loose")
	}
	s := &Server{}
	tok := randToken()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/invite/"+tok, nil)
	req.SetPathValue("token", tok)
	s.inviteRedirect(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/#/invite/"+tok {
		t.Fatalf("redirect: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

func TestInviteGrants(t *testing.T) {
	inv := &store.Invite{ID: "abc", Role: auth.Viewer, Projects: []string{"shop"}, Bindings: []auth.Binding{{Project: "blog", Role: auth.Deployer}},
		Teams: []string{"ops"}, Expires: time.Now().Add(time.Hour)}
	if g := inviteGrants(inv); g != "viewer in shop, deployer in blog, teams ops" {
		t.Fatalf("grants: %q", g)
	}
	if inviteLabel(inv) != "invite abc" {
		t.Fatal(inviteLabel(inv))
	}
	if inv.Expired(time.Now()) || !inv.Expired(inv.Expires) {
		t.Fatal("expiry")
	}
}

func TestInviteRoutes(t *testing.T) {
	// The public and admin routes share a path; the mux must take both.
	h := (&Server{}).Handler()
	req := httptest.NewRequest("GET", "/invite/"+randToken(), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("GET /invite/<token>: %d", rec.Code)
	}
}
