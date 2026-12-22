package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCheckStartup(t *testing.T) {
	long := strings.Repeat("a", minRootToken)
	for _, tc := range []struct {
		token, dev string
		wantDev    bool
		warn, err  bool
	}{
		{"", "", false, false, true},          // production without a token: refused
		{"", "false", false, false, true},     // ... also said explicitly
		{"", "yes", false, false, true},       // FLOTILA_DEV must be true or false
		{"", "true", true, true, false},       // development: open, warned
		{long + "\n", "", false, false, true}, // a newline from a file
		{"a b" + long, "", false, false, true},
		{"short", "", false, true, false}, // short: warned only
		{"short", "true", true, false, false},
		{long, "", false, false, false},
	} {
		dev, warn, err := CheckStartup(tc.token, tc.dev)
		if (err != nil) != tc.err || (warn != "") != tc.warn || dev != tc.wantDev {
			t.Errorf("CheckStartup(%q, %q) = %v, %q, %v", tc.token, tc.dev, dev, warn, err)
		}
	}
}

func TestDevFallbackNeedsDev(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	r := httptest.NewRequest("GET", "/api/me", nil)
	// No token, no users, not development: nobody gets in.
	if _, err := s.authenticate(r); !errors.Is(err, errUnauth) {
		t.Fatalf("production without a token: %v", err)
	}
	s.SetDev(true)
	if id, err := s.authenticate(r); err != nil || id.Via != "open" {
		t.Fatalf("dev: %+v %v", id, err)
	}
	// With a user, development is closed too.
	if err := s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.authenticate(r); !errors.Is(err, errUnauth) {
		t.Fatalf("dev with a user: %v", err)
	}
}

func hardeningCall(t *testing.T, s *Server, method, remote, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/hardening", strings.NewReader(body))
	r.RemoteAddr = remote + ":5555"
	r = withAuditNote(r)
	w := httptest.NewRecorder()
	if method == "GET" {
		s.getHardening(w, r)
	} else {
		s.putHardening(w, r)
	}
	var m map[string]any
	json.NewDecoder(w.Body).Decode(&m)
	return w.Code, m
}

func TestRootBreakGlass(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	const tok = "root-token-0123456789abcdef0123456789"
	s := &Server{nomad: nc, store: store.New(nc), token: tok}
	root := func(hdr map[string]string) (identity, error) {
		r := httptest.NewRequest("GET", "/api/apps", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return s.authenticate(r)
	}
	if id, err := root(nil); err != nil || id.Via != "root" {
		t.Fatalf("full: %+v %v", id, err)
	}
	// Break glass without an admin user: refused (the token is the only way in).
	if code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"root_token":"break_glass"}`); code != 422 || !strings.Contains(m["error"].(string), "admin user") {
		t.Fatalf("no admin: %d %v", code, m)
	}
	if code, _ := hardeningCall(t, s, "PUT", "10.0.0.5", `{"root_token":"sometimes"}`); code != 422 {
		t.Fatalf("bad mode: %d", code)
	}
	// A disabled admin does not count.
	s.store.PutUser(&auth.User{Name: "off", Role: auth.Admin, Disabled: true})
	s.store.PutUser(&auth.User{Name: "dev1", Role: auth.Deployer})
	if code, _ := hardeningCall(t, s, "PUT", "10.0.0.5", `{"root_token":"break_glass"}`); code != 422 {
		t.Fatalf("disabled admin: %d", code)
	}
	s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin})
	code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"root_token":"break_glass"}`)
	if code != 200 || m["root_token"] != "break_glass" || m["root_token_restricted"] != true || m["admins"] != 1.0 {
		t.Fatalf("break glass: %d %v", code, m)
	}
	// Without a reason: 401 break_glass_required.
	if _, err := root(nil); !errors.As(err, new(breakGlassRequired)) {
		t.Fatalf("no reason: %v", err)
	}
	for _, bad := range []string{"x", strings.Repeat("y", breakGlassMaxLen+1), "db\x07down"} {
		if _, err := root(map[string]string{breakGlassHeader: bad}); !errors.As(err, new(breakGlassRequired)) {
			t.Errorf("reason %q accepted", bad)
		}
	}
	id, err := root(map[string]string{breakGlassHeader: "  admins locked out by SSO outage "})
	if err != nil || id.Via != "root" || id.breakGlass != "admins locked out by SSO outage" {
		t.Fatalf("with a reason: %+v %v", id, err)
	}
	// Reported once a minute per address and reason.
	n := 0
	s.hard.rootUse.Range(func(any, any) bool { n++; return true })
	root(map[string]string{breakGlassHeader: "admins locked out by SSO outage"})
	m2 := 0
	s.hard.rootUse.Range(func(any, any) bool { m2++; return true })
	if n != 1 || m2 != 1 {
		t.Errorf("uses recorded: %d then %d", n, m2)
	}
	// Websockets: the reason as a subprotocol.
	r := httptest.NewRequest("GET", "/api/apps/x/exec", nil)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-Websocket-Protocol", "flotila, bearer."+tok+", "+breakGlassProto+base64.RawURLEncoding.EncodeToString([]byte("shell on the db")))
	if id, err := s.authenticate(r); err != nil || id.breakGlass != "shell on the db" {
		t.Fatalf("websocket: %+v %v", id, err)
	}
	// The response through need(): 401 with the code.
	h := s.need(auth.Viewer, func(w http.ResponseWriter, r *http.Request) {})
	w := httptest.NewRecorder()
	rq := httptest.NewRequest("GET", "/api/apps", nil)
	rq.Header.Set("Authorization", "Bearer "+tok)
	h(w, rq)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "break_glass_required") {
		t.Fatalf("need: %d %s", w.Code, w.Body)
	}
	// No enabled admin left: the root token works fully again.
	s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin, Disabled: true})
	s.hard.known = false
	if id, err := root(nil); err != nil || id.breakGlass != "" {
		t.Fatalf("no admin left: %+v %v", id, err)
	}
	// Back to full.
	if code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"root_token":"full"}`); code != 200 || m["root_token"] != "full" {
		t.Fatalf("full again: %d %v", code, m)
	}
	// Nomad unreadable before the first read: restricted (fail closed).
	s2 := &Server{nomad: nc, store: store.New(nc), token: tok}
	down.Store(true)
	if mode, _ := s2.rootPolicy(); mode != rootBreakGlass {
		t.Errorf("unread policy: %s", mode)
	}
	down.Store(false)
}

func TestAdminAllowPut(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	for _, bad := range []string{`["not-an-ip"]`, `["10.0.0.0/33"]`, `["private","10.0.0.0/8"]`, `["0.0.0.0/0"]`, `["::/0"]`,
		`["fe80::1%eth0"]`, manyIPs(maxAllowIPs + 1)} {
		if code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"admin_allow":`+bad+`}`); code != 422 {
			t.Errorf("%s: %d %v", bad, code, m)
		}
	}
	// Leaving out the caller's own address: 409 unless confirmed.
	code, m := hardeningCall(t, s, "PUT", "203.0.113.9", `{"admin_allow":["198.51.100.0/24"]}`)
	if code != 409 || m["code"] != "admin_lockout" || !strings.Contains(m["error"].(string), "203.0.113.9") {
		t.Fatalf("lockout: %d %v", code, m)
	}
	if v, _ := s.store.EdgeVarItem(adminAllowItem); v != "" {
		t.Fatalf("saved anyway: %q", v)
	}
	if code, _ := hardeningCall(t, s, "PUT", "203.0.113.9", `{"admin_allow":["198.51.100.0/24"],"confirm":true}`); code != 200 {
		t.Fatalf("confirmed: %d", code)
	}
	// The caller's address inside: saved canonically.
	code, m = hardeningCall(t, s, "PUT", "203.0.113.9", `{"admin_allow":["203.0.113.9","198.51.100.0/24 10.0.0.0/8"]}`)
	if code != 200 || len(m["admin_allow"].([]any)) != 3 || m["your_address"] != "203.0.113.9" {
		t.Fatalf("own address: %d %v", code, m)
	}
	if v, _ := s.store.EdgeVarItem(adminAllowItem); v != "10.0.0.0/8 198.51.100.0/24 203.0.113.9/32" {
		t.Fatalf("item: %q", v)
	}
	// Private: only from a private address without confirm.
	if code, _ := hardeningCall(t, s, "PUT", "203.0.113.9", `{"admin_allow":["private"]}`); code != 409 {
		t.Fatalf("private from a public address: %d", code)
	}
	code, m = hardeningCall(t, s, "PUT", "10.1.2.3", `{"admin_allow":["private"]}`)
	if code != 200 || m["admin_allow"].([]any)[0] != "private" {
		t.Fatalf("private: %d %v", code, m)
	}
	if v, _ := s.store.EdgeVarItem(adminAllowItem); v != adminAllowPrivate {
		t.Fatalf("item: %q", v)
	}
	// The root token's mode is untouched by an allowlist change.
	if m["root_token"] != "full" {
		t.Errorf("root token: %v", m["root_token"])
	}
	// Empty: no restriction (never a lockout).
	if code, m = hardeningCall(t, s, "PUT", "203.0.113.9", `{"admin_allow":[]}`); code != 200 || len(m["admin_allow"].([]any)) != 0 {
		t.Fatalf("off: %d %v", code, m)
	}
	if v, _ := s.store.EdgeVarItem(adminAllowItem); v != "" {
		t.Fatalf("item after off: %q", v)
	}
	if code, _ := hardeningCall(t, s, "PUT", "10.0.0.5", `{"admin_allow":`); code != 400 {
		t.Errorf("bad JSON: %d", code)
	}
}

// manyIPs is a JSON list of n distinct ranges.
func manyIPs(n int) string {
	var b []string
	for i := range n {
		b = append(b, fmt.Sprintf(`"10.2.%d.0/24"`, i))
	}
	return "[" + strings.Join(b, ",") + "]"
}

func TestAdminAllowed(t *testing.T) {
	for _, tc := range []struct {
		list []string
		addr string
		ok   bool
	}{
		{nil, "203.0.113.1", true},
		{[]string{"private"}, "10.0.0.1", true},
		{[]string{"private"}, "127.0.0.1", true},
		{[]string{"private"}, "203.0.113.1", false},
		{[]string{"private"}, "", false},
		{[]string{"203.0.113.0/24"}, "203.0.113.1", true},
		{[]string{"203.0.113.0/24"}, "", false},
	} {
		a, _ := netip.ParseAddr(tc.addr)
		if got := adminAllowed(tc.list, a); got != tc.ok {
			t.Errorf("%v %q: %v", tc.list, tc.addr, got)
		}
	}
}

// The edge template leaves the same paths open as the API says.
func TestAdminOpenPathsInEdge(t *testing.T) {
	src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if want := "not path " + strings.Join(adminOpenPaths, " "); !strings.Contains(string(src), want) {
		t.Errorf("edge template without %q", want)
	}
	if !strings.Contains(string(src), "$adminAllow = ."+adminAllowItem+".Value") {
		t.Error("edge template does not read " + adminAllowItem)
	}
}

// Review fixes: reasons with invisible formatting characters, IPv4-mapped
// ranges, MCP tool calls of a break-glass root token, old use records.
func TestBreakGlassReview(t *testing.T) {
	reason := func(v string) (string, error) {
		r := httptest.NewRequest("GET", "/api/apps", nil)
		r.Header.Set(breakGlassHeader, v)
		return breakGlassReason(r)
	}
	for _, bad := range []string{"ok‮drawkcab", "zero​width", "line\nbreak", "\xe1\xe9\xed latin-1"} {
		if _, err := reason(bad); !errors.As(err, new(breakGlassRequired)) {
			t.Errorf("reason %q accepted", bad)
		}
	}
	if v, err := reason("SSO je dole, tiket č. 4711"); err != nil || v != "SSO je dole, tiket č. 4711" {
		t.Errorf("UTF-8 reason: %q %v", v, err)
	}

	// An IPv4-mapped range wider than /96 has no IPv4 equivalent: refused,
	// never written as "invalid Prefix" (the edge would close to everyone).
	if _, _, err := normalizeAdminAllow([]string{"::ffff:10.0.0.0/64"}); err == nil {
		t.Error("::ffff:10.0.0.0/64 accepted")
	}
	if list, item, err := normalizeAdminAllow([]string{"::ffff:10.0.0.0/104"}); err != nil || item != "10.0.0.0/8" || len(list) != 1 {
		t.Errorf("mapped /104: %v %q %v", list, item, err)
	}

	// MCP: tool calls go through the routes with the caller's reason.
	s := &Server{token: "root-token"}
	var got string
	fake := http.NewServeMux()
	fake.HandleFunc("GET /api/apps", func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(breakGlassHeader)
		writeJSON(w, []any{})
	})
	s.mux = fake
	r := httptest.NewRequest("POST", "/api/mcp", nil)
	r.Header.Set("Authorization", "Bearer root-token")
	r.Header.Set(breakGlassHeader, "agent fixing an outage")
	if _, err := (&mcpCall{s: s, r: r}).api("GET", "/api/apps", nil); err != nil || got != "agent fixing an outage" {
		t.Fatalf("mcp: %q %v", got, err)
	}

	// Use records older than a minute are dropped.
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s2 := &Server{nomad: nc, store: store.New(nc)}
	now := time.Now()
	s2.hard.rootUse.Store("old", now.Add(-2*rootUseEvery))
	rq := httptest.NewRequest("GET", "/api/apps", nil)
	s2.rootUsed(rq, "new reason", now)
	n := 0
	s2.hard.rootUse.Range(func(k, _ any) bool { n++; return k != "old" })
	if _, ok := s2.hard.rootUse.Load("old"); ok || n != 1 {
		t.Errorf("records: %d, old kept: %v", n, ok)
	}
}
