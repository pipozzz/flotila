package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Regression tests of the authentication review (#551).

// writableNomad is setupNomad with the data at the current schema.
func writableNomad(t *testing.T) *Server {
	t.Helper()
	s, _ := setupNomad(t)
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := s.writable(); err != nil {
		t.Fatal(err)
	}
	return s
}

// tokenCall authenticates a request with a bearer token through need(),
// as the mux would.
func tokenCall(s *Server, h http.HandlerFunc, role auth.Role, pattern, method, target, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Pattern = pattern
	w := httptest.NewRecorder()
	s.need(role, h)(w, r)
	return w
}

func TestCappedTokenCannotMintTokens(t *testing.T) {
	s := writableNomad(t)
	if err := s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	mint := func(role auth.Role, projects []string, exp time.Time) string {
		secret, rec := auth.NewToken("ann", "t-"+string(role))
		rec.Role, rec.Projects, rec.ExpiresAt = role, projects, exp
		if err := s.store.PutToken("ann", rec); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	create := func(tok, body string) *httptest.ResponseRecorder {
		return tokenCall(s, s.createToken, auth.Viewer, "POST /api/me/tokens", "POST", "/api/me/tokens", tok, body)
	}
	// A token capped to viewer must not make itself an uncapped (admin)
	// token of the same account.
	viewer := mint(auth.Viewer, nil, time.Time{})
	if w := create(viewer, `{"name":"escape"}`); w.Code != 403 {
		t.Fatalf("viewer-capped token made a token: %d %s", w.Code, w.Body)
	}
	if w := create(viewer, `{"name":"escape","role":"viewer"}`); w.Code != 403 {
		t.Fatalf("viewer-capped token made a viewer token: %d %s", w.Code, w.Body)
	}
	// ... nor change allowlists.
	_, other := auth.NewToken("ann", "other")
	s.store.PutToken("ann", other)
	pr := httptest.NewRequest("PATCH", "/api/me/tokens/"+other.ID, strings.NewReader(`{"allow_ips":[]}`))
	pr.SetPathValue("id", other.ID)
	pr.Header.Set("Authorization", "Bearer "+viewer)
	pr.Pattern = "PATCH /api/me/tokens/{id}"
	pw := httptest.NewRecorder()
	s.need(auth.Viewer, s.patchToken)(pw, pr)
	if pw.Code != 403 {
		t.Fatalf("viewer-capped token changed an allowlist: %d %s", pw.Code, pw.Body)
	}
	// Limited to projects: refused as before.
	if w := create(mint("", []string{"shop"}, time.Time{}), `{"name":"x"}`); w.Code != 403 {
		t.Fatalf("project-limited token made a token: %d", w.Code)
	}
	// An admin-capped token of an admin is the account's full access.
	if w := create(mint(auth.Admin, nil, time.Time{}), `{"name":"ok"}`); w.Code != 200 {
		t.Fatalf("admin token: %d %s", w.Code, w.Body)
	}
	// An expiring token makes tokens that expire no later than itself.
	exp := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	short := mint("", nil, exp)
	w := create(short, `{"name":"inherit"}`)
	var got struct {
		ExpiresAt *time.Time `json:"expires_at"`
	}
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
		t.Fatalf("inherited expiry: %d %s", w.Code, w.Body)
	}
	if w := create(short, `{"name":"longer","expires_in":"30d"}`); w.Code != 422 {
		t.Fatalf("outliving child: %d %s", w.Code, w.Body)
	}
	if w := create(short, `{"name":"shorter","expires_in":"2h"}`); w.Code != 200 {
		t.Fatalf("shorter child: %d %s", w.Code, w.Body)
	}
}

func TestExpiryWithin(t *testing.T) {
	now := time.Now()
	p := now.Add(time.Hour)
	if e, err := expiryWithin(time.Time{}, time.Time{}); err != nil || !e.IsZero() {
		t.Fatal("no parent, no expiry")
	}
	if e, err := expiryWithin(time.Time{}, p); err != nil || !e.Equal(p) {
		t.Fatal("inherit")
	}
	if _, err := expiryWithin(p.Add(time.Second), p); err == nil {
		t.Fatal("later than the parent accepted")
	}
	if e, err := expiryWithin(now, p); err != nil || !e.Equal(now) {
		t.Fatal("earlier")
	}
}

func TestClientIPIgnoresSpoofedForwardedFor(t *testing.T) {
	s := &Server{}
	req := func(peer, xff string) *http.Request {
		r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"username":"ann","password":"x"}`))
		r.RemoteAddr = peer
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	// A client on the internet cannot name its own address.
	if got := s.clientIP(req("203.0.113.5:4000", "198.51.100.1")); got != "203.0.113.5" {
		t.Fatalf("public peer: %s", got)
	}
	// Through a trusted proxy (a private address: the edge) the hop it
	// saw counts, not what the client prepended.
	if got := s.clientIP(req("10.0.0.2:4000", "198.51.100.1, 203.0.113.9")); got != "203.0.113.9" {
		t.Fatalf("via proxy: %s", got)
	}
	// The per-address sign-in limit holds whatever X-Forwarded-For says.
	for range loginMaxIP {
		s.logins.failed("ip:203.0.113.5")
	}
	w := httptest.NewRecorder()
	s.login(w, req("203.0.113.5:4000", "192.0.2.77"))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("throttle bypassed with a forged X-Forwarded-For: %d %s", w.Code, w.Body)
	}
}

func TestEdgeSignInHostMustBeADomain(t *testing.T) {
	s := &Server{}
	s.edgeAuth.domains = map[string]signInTarget{"*.apps.example.com": {App: "p--e--web", Project: "p"}}
	s.edgeAuth.loaded = time.Now()
	if _, ok := s.signInFor("shop.apps.example.com"); !ok {
		t.Fatal("wildcard domain not matched")
	}
	for _, h := range []string{"1572395042/x?.apps.example.com", "evil.com#.apps.example.com", "a@b.apps.example.com", "x y.apps.example.com", ""} {
		if _, ok := s.signInFor(h); ok {
			t.Errorf("%q matched a sign-in domain", h)
		}
	}
	// start answers 404 for such a host instead of redirecting to it.
	r := httptest.NewRequest("GET", "/_flotila/auth/start?d="+strings.ReplaceAll("1572395042/x?.apps.example.com", "?", "%3F")+"&rd=/", nil)
	w := httptest.NewRecorder()
	s.edgeAuthStart(w, r)
	if w.Code != 404 || w.Header().Get("Location") != "" {
		t.Fatalf("start: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestSSOEmptySubjectRefused(t *testing.T) {
	s, _ := setupNomad(t)
	s.store.PutUser(&auth.User{Name: "admin", Role: auth.Admin, Created: time.Now()})
	p := &store.SSOProvider{Name: "corp", Kind: "saml", AutoCreate: "viewer"}
	if u, err := s.ssoUser(p, &ssoIdentity{Subject: "", Key: "x@corp.example", Name: "x"}); err == nil {
		t.Fatalf("signed in without a subject as %s", u.Name)
	}
	// The finishing step refuses before any account is looked at.
	w := httptest.NewRecorder()
	s.finishSSO(w, httptest.NewRequest("GET", "/api/sso/corp/callback", nil), p, &ssoIdentity{Subject: " "}, ssoState{})
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "sso_error=") {
		t.Fatalf("no refusal: %d %q", w.Code, loc)
	}
	if c := w.Result().Cookies(); len(c) > 0 && c[0].Name == sessionCookie && c[0].MaxAge >= 0 {
		t.Fatal("session issued")
	}
}

func TestSecondFactorUsedOnce(t *testing.T) {
	s := writableNomad(t)
	secret := auth.NewTOTPSecret()
	codes, hashes := auth.NewRecoveryCodes()
	if err := s.store.PutUser(&auth.User{Name: "ann", Role: auth.Viewer, TOTP: secret, Recovery: hashes, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// Two replicas read the record before either writes: the same code
	// passes on one of them only.
	a, _ := s.store.GetUser("ann")
	b, _ := s.store.GetUser("ann")
	code, _ := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
	if !s.checkSecondFactor(a, code) {
		t.Fatal("first use refused")
	}
	if s.checkSecondFactor(b, code) {
		t.Fatal("TOTP code accepted twice")
	}
	a, _ = s.store.GetUser("ann")
	b, _ = s.store.GetUser("ann")
	if !s.checkSecondFactor(a, codes[0]) {
		t.Fatal("recovery code refused")
	}
	if s.checkSecondFactor(b, codes[0]) {
		t.Fatal("recovery code accepted twice")
	}
	if u, _ := s.store.GetUser("ann"); len(u.Recovery) != len(codes)-1 {
		t.Fatalf("recovery codes left: %d", len(u.Recovery))
	}
}

func TestSCIMMembersOfProviderOnly(t *testing.T) {
	s, _ := setupNomad(t)
	p := &store.SSOProvider{Name: "corp", Kind: "oidc"}
	s.store.PutUser(&auth.User{Name: "local-admin", Role: auth.Admin, Created: time.Now()})
	s.store.PutUser(&auth.User{Name: "carl", Role: auth.Viewer, SCIM: "corp", Created: time.Now()})
	s.store.PutUser(&auth.User{Name: "dana", Role: auth.Viewer, SSO: map[string]string{"corp": "dana@corp.example"}, Created: time.Now()})
	m := func(ids ...string) any {
		var out []any
		for _, id := range ids {
			out = append(out, map[string]any{"value": id})
		}
		return out
	}
	if got, err := s.scimMembers(p, m("carl", "dana")); err != nil || len(got) != 2 {
		t.Fatalf("provider's users: %v %v", got, err)
	}
	if _, err := s.scimMembers(p, m("carl", "local-admin")); err == nil {
		t.Fatal("a local account not of the provider was put into its team")
	}
}

// TestSensitiveRouteRoles pins the role and token scope of routes whose
// role is a security decision, and two rules for every route: a write
// behind need() needs at least deployer unless it only touches the
// caller's own account or reads (the list below), and the admin areas
// stay admin.
func TestSensitiveRouteRoles(t *testing.T) {
	routes := map[string]apiRoute{}
	for _, r := range parseRoutes(serverSource) {
		routes[r.Method+" "+r.Path] = r
	}
	pins := []struct{ route, role, scope string }{
		{"PUT /api/users/{name}", "admin", scopeAdmin},
		{"DELETE /api/users/{name}", "admin", scopeAdmin},
		{"POST /api/users/{name}/tokens", "admin", scopeAdmin},
		{"GET /api/users/{name}/tokens", "admin", scopeRead},
		{"DELETE /api/users/{name}/totp", "admin", scopeAdmin},
		{"DELETE /api/users/{name}/passkeys", "admin", scopeAdmin},
		{"DELETE /api/users/{name}/sessions", "admin", scopeAdmin},
		{"POST /api/invites", "admin", scopeAdmin},
		{"PUT /api/teams/{team}", "admin", scopeAdmin},
		{"PUT /api/sso/providers/{name}", "admin", scopeAdmin},
		{"POST /api/sso/providers/{name}/scim", "admin", scopeAdmin},
		{"PUT /api/hardening", "admin", scopeAdmin},
		{"PUT /api/two-factor/policy", "admin", scopeAdmin},
		{"PUT /api/sessions/policy", "admin", scopeAdmin},
		{"PUT /api/rate-limits", "admin", scopeAdmin},
		{"PUT /api/tokens/settings", "admin", scopeAdmin},
		{"PUT /api/dormancy/policy", "admin", scopeAdmin},
		{"PUT /api/projects/{project}/ci-trust/{name}", "admin", scopeAdmin},
		{"GET /api/projects/{project}/access-review", "admin", scopeRead},
		{"POST /api/projects/{project}/access-review/attest", "admin", scopeAdmin},
		{"PUT /api/projects/{project}/access-review/settings", "admin", scopeAdmin},
		{"PUT /api/projects/{project}", "admin", scopeAdmin},
		{"POST /api/setup/admin", "admin", scopeAdmin},
		{"POST /api/system/restore", "admin", scopeAdmin},
		{"POST /api/seal/key/rotate", "admin", scopeAdmin},
		{"PUT /api/backups/repository", "admin", scopeAdmin},
		{"POST /api/backups/repositories/{repo}/rotate-key", "admin", scopeAdmin},
		{"GET /api/recordings/{id}", "admin", scopeLogs},
		{"GET /api/addons/{name}/credentials", "deployer", scopeDB},
		{"POST /api/addons/{name}/temp-credentials", "deployer", scopeDB},
		{"POST /api/addons/{name}/users", "admin", scopeDB},
		{"POST /api/addons/{name}/restore", "admin", scopeDB},
		{"POST /api/apps/{name}/restore", "admin", scopeDB},
		{"DELETE /api/addons/{name}", "admin", scopeAdmin},
		{"GET /api/addons/{name}/exec", "admin", scopeExec},
		{"GET /api/apps/{name}/exec", "deployer", scopeExec},
		{"GET /api/addons/{name}/proxy", "deployer", scopeExec},
		{"POST /api/addons/{name}/query", "deployer", scopeDB},
		{"POST /api/addons/{name}/insights/indexes/advice/create", "admin", scopeDB},
		{"POST /api/addons/{name}/dumps", "deployer", scopeDB},
		{"PUT /api/apps/{name}", "deployer", scopeDeploy},
		{"POST /api/apps/{name}/hooks", "deployer", scopeDeploy},
		{"POST /api/me/tokens", "viewer", scopeAdmin},
		{"PATCH /api/me/tokens/{id}", "viewer", scopeAdmin},
		{"PUT /api/me/password", "viewer", scopeAdmin},
		{"POST /api/me/passkeys", "viewer", scopeAdmin},
		{"POST /api/import/dotenv", "viewer", scopeEnv}, // values compared only for the project's deployer (canImport)
		{"GET /api/status-pages/{name}/feed-token", "deployer", scopeAdmin},
	}
	for _, p := range pins {
		r, ok := routes[p.route]
		if !ok {
			t.Errorf("%s: not registered", p.route)
			continue
		}
		if r.Auth != "need" || r.Role != p.role {
			t.Errorf("%s: %s %s, want need %s", p.route, r.Auth, r.Role, p.role)
		}
		if sc := routeScopes[p.route]; sc != p.scope {
			t.Errorf("%s: scope %q, want %q", p.route, sc, p.scope)
		}
	}
	// Writes a viewer may make: their own account, reads that take a body,
	// and routes whose handler checks the role per object.
	viewerWrites := map[string]bool{
		"POST /api/plan": true, "POST /api/seal": true, "POST /api/import/compose": true, "POST /api/import/docker-run": true, "POST /api/import/heroku": true,
		"POST /api/import/render": true, "POST /api/import/kubernetes": true, "POST /api/import/dotenv": true, "POST /api/projects/{project}/signatures/verify": true,
		"POST /api/apps/{name}/template": true, "POST /api/projects/{project}/log-exclusions/preview": true,
		"PUT /api/me/password": true, "PUT /api/me/contacts": true, "POST /api/me/contacts/test": true, "PUT /api/me/notifications": true, "POST /api/me/inbox/read": true, "PUT /api/me/prefs": true,
		"POST /api/me/oncall/calendar": true, "DELETE /api/me/oncall/calendar": true, "POST /api/me/slack/code": true, "DELETE /api/me/slack/links/{id}": true, "POST /api/me/tokens": true,
		"DELETE /api/me/tokens/{id}": true, "PATCH /api/me/tokens/{id}": true, "POST /api/me/totp": true,
		"POST /api/me/totp/confirm": true, "POST /api/me/totp/recovery": true, "DELETE /api/me/totp": true,
		"POST /api/me/passkeys/options": true, "POST /api/me/passkeys": true, "PATCH /api/me/passkeys/{id}": true,
		"DELETE /api/me/passkeys/{id}": true, "DELETE /api/me/sessions": true, "POST /api/me/reauth": true, "POST /api/me/reauth/passkey/options": true, "DELETE /api/me/sessions/{id}": true,
		"POST /api/logs/searches": true, "DELETE /api/logs/searches/{id}": true, "POST /api/watches/{name}/check": true,
		"POST /api/access": true, "POST /api/access/{id}/{action}": true, "POST /api/approvals/{id}/approve": true,
		"POST /api/approvals/{id}/reject": true,
		// Who asked withdraws their own request under the two-person rule
		// (the handler: own only, or a cluster admin).
		"POST /api/admin-approvals/{id}/reject": true,
		// Anyone signed in may give their own CLI a token of their own.
		"POST /api/cli-auth/{code}/approve": true, "POST /api/cli-auth/{code}/deny": true,
		// Hiding a dismissible announcement for oneself (own preferences).
		"POST /api/announcements/{id}/dismiss": true,
		// Comments: whoever sees the target's project discusses it; edits
		// and deletes are the author's own (or the project's admins').
		"POST /api/comments/{kind}/{id}": true, "PATCH /api/comments/{kind}/{id}/{comment}": true, "DELETE /api/comments/{kind}/{id}/{comment}": true,
	}
	adminAreas := []string{"/api/users", "/api/teams", "/api/invites", "/api/sso/providers", "/api/hardening", "/api/rate-limits",
		"/api/cluster", "/api/components", "/api/backups", "/api/registries", "/api/edge", "/api/crowdsec", "/api/audit-stream",
		"/api/recordings", "/api/clouds", "/api/autoscaling", "/api/notifications"}
	for k, r := range routes {
		if r.Auth != "need" {
			continue
		}
		if r.Method != "GET" && r.Role == "viewer" && !viewerWrites[k] {
			t.Errorf("%s: a write open to viewers; needs deployer (or add it to viewerWrites with the reason)", k)
		}
		for _, a := range adminAreas {
			// Whether a lockdown is on is every user's banner (the
			// reason and allowed tokens: admins only, lockdownViewOf).
			if k == "GET /api/hardening/lockdown" {
				continue
			}
			if (r.Path == a || strings.HasPrefix(r.Path, a+"/")) && r.Role != "admin" {
				t.Errorf("%s: %s in an admin area", k, r.Role)
			}
		}
	}
}

// TestSCIMKeepsAnAdmin: SCIM may disable or delete an admin of its provider,
// but never the last enabled admin.
func TestSCIMKeepsAnAdmin(t *testing.T) {
	s, _ := setupNomad(t)
	p := &store.SSOProvider{Name: "corp", Kind: "oidc"}
	s.store.PutUser(&auth.User{Name: "ada", Role: auth.Admin, SCIM: "corp", Created: time.Now()})
	s.store.PutUser(&auth.User{Name: "bob", Role: auth.Admin, SCIM: "corp", Created: time.Now()})
	s.store.PutUser(&auth.User{Name: "off", Role: auth.Admin, Disabled: true, Created: time.Now()})
	deactivate := func(name string) error {
		r := httptest.NewRequest("PATCH", "/api/scim/corp/v2/Users/"+name,
			strings.NewReader(`{"Operations":[{"op":"replace","path":"active","value":false}]}`))
		r.SetPathValue("id", name)
		return s.scimPatchUser(httptest.NewRecorder(), r, p)
	}
	del := func(name string) error {
		r := httptest.NewRequest("DELETE", "/api/scim/corp/v2/Users/"+name, nil)
		r.SetPathValue("id", name)
		return s.scimDeleteUser(httptest.NewRecorder(), r, p)
	}
	if err := deactivate("ada"); err != nil {
		t.Fatalf("disabling one of two admins: %v", err)
	}
	if u, _ := s.store.GetUser("ada"); !u.Disabled {
		t.Fatal("ada not disabled")
	}
	var se *scimError
	if err := deactivate("bob"); !errors.As(err, &se) || se.status != 409 {
		t.Fatalf("disabling the last enabled admin: %v", err)
	}
	if u, _ := s.store.GetUser("bob"); u.Disabled {
		t.Fatal("the last enabled admin was disabled")
	}
	if err := del("bob"); !errors.As(err, &se) || se.status != 409 {
		t.Fatalf("deleting the last enabled admin: %v", err)
	}
	if err := del("ada"); err != nil {
		t.Fatalf("deleting a disabled admin: %v", err)
	}
}
