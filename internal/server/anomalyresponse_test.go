package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestAnomalyTargets(t *testing.T) {
	ev := &store.Event{User: "eve", Detail: `API token "ci" of eve, created 5m0s ago from 192.0.2.0/24, was used from 198.51.100.7 (another network)`}
	for _, c := range []struct {
		det, subject string
		e            *store.Event
		values       []string
		user, token  string
		addrs        []string
	}{
		{"token_new_address", "eve/abcdef0123", ev, nil, "eve", "abcdef0123", []string{"198.51.100.7"}},
		{"token_new_address", "eve/../x", nil, nil, "eve", "", nil},
		{"rate_limit_storm", "token:eve/abcdef0123", nil, nil, "eve", "abcdef0123", nil},
		{"rate_limit_storm", "session:s1", &store.Event{User: "eve"}, nil, "eve", "", nil},
		{"rate_limit_storm", "ip:203.0.113.9", nil, nil, "", "", []string{"203.0.113.9"}},
		{"rate_limit_storm", "ip:unknown", nil, nil, "", "", nil},
		{"rate_limit_storm", "ci:shop/gh", nil, nil, "", "", nil},
		{"mass_delete", "eve (token)", nil, nil, "eve", "", nil},
		{"mass_delete", "hook:shop--prod--web/h (hook)", nil, nil, "", "", nil},
		{"mass_delete", "root (root)", nil, nil, "", "", nil},
		{"root_token", "root", nil, nil, "", "", nil},
		{"signin_addresses", "eve", nil, []string{"192.0.2.0/24", "198.51.100.0/24"}, "eve", "", []string{"192.0.2.0/24", "198.51.100.0/24"}},
	} {
		u, tok, addrs := anomalyTargets(c.det, c.subject, c.e, c.values)
		if u != c.user || tok != c.token || !slices.Equal(addrs, c.addrs) {
			t.Errorf("%s %q: %q %q %v, want %q %q %v", c.det, c.subject, u, tok, addrs, c.user, c.token, c.addrs)
		}
	}
	// The detectors fill them in.
	f := newAnomalyFeed(t, nil)
	f.add(time.Second, store.Event{Type: "token_new_address", User: "eve", Name: "abcdef0123", Duration: 600, Detail: ev.Detail})
	got := f.findings("token_new_address")
	if len(got) != 1 || got[0].User != "eve" || got[0].Token != "abcdef0123" || !slices.Equal(got[0].Addresses, []string{"198.51.100.7"}) {
		t.Fatalf("finding: %+v", got)
	}
}

func TestAnomalyPolicyRespond(t *testing.T) {
	p := app.DefaultAnomalyPolicy()
	for _, d := range app.AnomalyDetectors {
		if s := p.Detectors[d.Name]; len(s.Respond) != 0 {
			t.Fatalf("%s: automatic responses on by default", d.Name)
		}
	}
	set := func(name string, respond []string, mins int) error {
		q := app.DefaultAnomalyPolicy()
		s := q.Detectors[name]
		s.Respond, s.BlockMinutes = respond, mins
		q.Detectors[name] = s
		return q.Validate()
	}
	if err := set("token_new_address", []string{"revoke_token", "block_address"}, 120); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		respond []string
		mins    int
	}{
		{"root_token", []string{"disable_user"}, 0},
		{"mass_delete", []string{"revoke_token"}, 0},
		{"mass_delete", []string{"end_sessions", "end_sessions"}, 0},
		{"token_new_address", []string{"nope"}, 0},
		{"token_new_address", []string{"block_address"}, 1},
	} {
		if set(c.name, c.respond, c.mins) == nil {
			t.Errorf("%s %v %d: accepted", c.name, c.respond, c.mins)
		}
	}
}

type respondHarness struct {
	t *testing.T
	s *Server
}

func newRespondHarness(t *testing.T) *respondHarness {
	nc, done := fakeVars(t)
	t.Cleanup(done)
	s := &Server{nomad: nc, store: store.New(nc)}
	// Trusted proxies without the fake's nodes: private ranges only.
	s.proxies.list, s.proxies.at = privateRanges, time.Now().Add(time.Hour)
	for _, u := range []*auth.User{
		{Name: "alice", Role: auth.Admin},
		{Name: "eve", Role: auth.Deployer},
	} {
		if err := s.store.PutUser(u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.PutToken("eve", auth.Token{ID: "abcdef0123", Name: "ci", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.UpdateSessions("eve", func([]store.SessionRec) []store.SessionRec {
		return []store.SessionRec{{ID: "s-eve", Created: time.Now(), Expires: time.Now().Add(time.Hour)}}
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.UpdateAnomalyFindings(func(cur []store.AnomalyFinding) ([]store.AnomalyFinding, bool) {
		return append(cur, store.AnomalyFinding{ID: "token_new_address-7", Detector: "token_new_address", Subject: "eve/abcdef0123",
			Time: time.Now(), User: "eve", Token: "abcdef0123", Addresses: []string{"198.51.100.7"}},
			store.AnomalyFinding{ID: "mass_delete-9", Detector: "mass_delete", Subject: "alice (session)", Time: time.Now()}), true
	}); err != nil {
		t.Fatal(err)
	}
	return &respondHarness{t, s}
}

func (h *respondHarness) call(fn http.HandlerFunc, id identity, path map[string]string, body string, from string) (int, map[string]any) {
	h.t.Helper()
	r := httptest.NewRequest("POST", "/x", strings.NewReader(body))
	for k, v := range path {
		r.SetPathValue(k, v)
	}
	if from != "" {
		r.RemoteAddr = from + ":1234"
	}
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
	w := httptest.NewRecorder()
	fn(w, r)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestAnomalyRespond(t *testing.T) {
	h := newRespondHarness(t)
	s := h.s
	alice := identity{Name: "alice", Via: "session", session: "s-alice", cred: "session:s-alice"}
	tok := map[string]string{"id": "token_new_address-7"}
	respond := func(id identity, finding, body string) (int, map[string]any) {
		return h.call(s.respondAnomaly, id, map[string]string{"id": finding}, body, "192.0.2.10")
	}

	if c, _ := respond(alice, "nope", `{"action":"end_sessions"}`); c != 404 {
		t.Fatalf("unknown finding: %d", c)
	}
	if c, _ := respond(alice, tok["id"], `{"action":"nope"}`); c != 422 {
		t.Fatalf("unknown action: %d", c)
	}
	if c, _ := respond(alice, tok["id"], `{"action":"end_sessions","target":"bob"}`); c != 422 {
		t.Fatalf("another user: %d", c)
	}
	// End eve's sessions: the record goes and her generation moves.
	if c, m := respond(alice, tok["id"], `{"action":"end_sessions"}`); c != 200 || len(m["actions"].([]any)) != 1 {
		t.Fatalf("end sessions: %d %v", c, m)
	}
	if recs, _ := s.store.SessionsLeader("eve"); len(recs) != 0 {
		t.Fatalf("sessions left: %+v", recs)
	}
	if u, _ := s.store.GetUser("eve"); u.Gen != 1 {
		t.Fatalf("generation: %d", u.Gen)
	}
	// Revoke the token.
	if c, _ := respond(alice, tok["id"], `{"action":"revoke_token"}`); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	if _, err := s.store.GetToken("eve", "abcdef0123"); err == nil {
		t.Fatal("token still there")
	}
	if c, _ := respond(alice, tok["id"], `{"action":"revoke_token"}`); c != 404 {
		t.Fatalf("revoked twice: %d", c)
	}
	// Disable eve, then undo.
	c, m := respond(alice, tok["id"], `{"action":"disable_user"}`)
	if c != 200 {
		t.Fatalf("disable: %d %v", c, m)
	}
	if u, _ := s.store.GetUser("eve"); !u.Disabled {
		t.Fatal("not disabled")
	}
	acts := m["actions"].([]any)
	n := fmt.Sprint(acts[len(acts)-1].(map[string]any)["n"])
	undo := func(n string) (int, map[string]any) {
		return h.call(s.undoAnomalyAction, alice, map[string]string{"id": tok["id"], "n": n}, "", "192.0.2.10")
	}
	if c, _ := undo(n); c != 200 {
		t.Fatalf("undo: %d", c)
	}
	if u, _ := s.store.GetUser("eve"); u.Disabled {
		t.Fatal("still disabled")
	}
	if c, _ := undo(n); c != 409 {
		t.Fatalf("undone twice: %d", c)
	}
	if c, _ := undo("1"); c != 422 { // ending sessions has no undo
		t.Fatalf("undo end_sessions: %d", c)
	}
	// Block the finding's address, refused requests from it, then lift it.
	c, m = respond(alice, tok["id"], `{"action":"block_address","minutes":30}`)
	if c != 200 {
		t.Fatalf("block: %d %v", c, m)
	}
	acts = m["actions"].([]any)
	last := acts[len(acts)-1].(map[string]any)
	if last["target"] != "198.51.100.7/32" || last["block"] == "" || last["until"] == nil {
		t.Fatalf("block action: %v", last)
	}
	ok := s.open(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	req := func(from, auth string) int {
		r := httptest.NewRequest("GET", "/api/login/hint", nil)
		r.RemoteAddr = from + ":1"
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		ok(w, r)
		return w.Code
	}
	s.rates.pol, s.rates.polAt = readRateLimits(nil), time.Now().Add(time.Hour)
	if c := req("198.51.100.7", ""); c != 403 {
		t.Fatalf("blocked address: %d", c)
	}
	if c := req("198.51.100.8", ""); c != 204 {
		t.Fatalf("another address: %d", c)
	}
	s.token = "rootsecret"
	if c := req("198.51.100.7", "rootsecret"); c != 204 {
		t.Fatalf("the root token blocked: %d", c)
	}
	// Through a trusted proxy the client's address counts.
	r := httptest.NewRequest("GET", "/api/login/hint", nil)
	r.RemoteAddr, r.Header["X-Forwarded-For"] = "10.0.0.5:1", []string{"198.51.100.7"}
	w := httptest.NewRecorder()
	ok(w, r)
	if w.Code != 403 {
		t.Fatalf("behind the edge: %d", w.Code)
	}
	// Another replica reads the list.
	other := &Server{nomad: s.nomad, store: s.store}
	other.proxies.list, other.proxies.at = privateRanges, time.Now().Add(time.Hour)
	if other.blockedAt(mustAddr("198.51.100.7")).IsZero() {
		t.Fatal("another replica: not blocked")
	}
	if c, _ := undo(fmt.Sprint(last["n"])); c != 200 {
		t.Fatalf("unblock: %d", c)
	}
	if c := req("198.51.100.7", ""); c != 204 {
		t.Fatalf("unblocked: %d", c)
	}
	// Refused targets: private ranges, too wide, and the caller's own
	// address without confirm.
	for _, body := range []string{`{"action":"block_address","target":"10.1.2.3"}`, `{"action":"block_address","target":"203.0.0.0/8"}`, `{"action":"block_address","target":"x"}`, `{"action":"block_address","minutes":1}`} {
		if c, _ := respond(alice, tok["id"], body); c != 422 {
			t.Errorf("%s: %d", body, c)
		}
	}
	c, m = h.call(s.respondAnomaly, alice, tok, `{"action":"block_address","target":"203.0.113.0/24"}`, "203.0.113.50")
	if c != 409 || m["code"] != codeAffectsYou {
		t.Fatalf("own address: %d %v", c, m)
	}
	if c, _ := h.call(s.respondAnomaly, alice, tok, `{"action":"block_address","target":"203.0.113.0/24","confirm":true}`, "203.0.113.50"); c != 200 {
		t.Fatalf("own address confirmed: %d", c)
	}

	// A finding about the caller: their sessions need confirm, disabling
	// themselves is refused; alice is also the last enabled admin.
	md := "mass_delete-9"
	if c, m := respond(alice, md, `{"action":"end_sessions"}`); c != 409 || m["code"] != codeAffectsYou {
		t.Fatalf("own sessions: %d %v", c, m)
	}
	if c, _ := respond(alice, md, `{"action":"disable_user"}`); c != 422 {
		t.Fatalf("disable oneself: %d", c)
	}
	if c, _ := respond(alice, md, `{"action":"revoke_token"}`); c != 422 {
		t.Fatalf("no token: %d", c)
	}
	root := identity{Name: "root", Via: "root"}
	if c, m := respond(root, md, `{"action":"disable_user"}`); c != 422 || !strings.Contains(fmt.Sprint(m["error"]), "last enabled admin") {
		t.Fatalf("last admin: %d %v", c, m)
	}
	if c, _ := respond(alice, md, `{"action":"end_sessions","confirm":true}`); c != 200 {
		t.Fatalf("own sessions confirmed: %d", c)
	}
}

func TestAnomalyAutoRespond(t *testing.T) {
	h := newRespondHarness(t)
	s := h.s
	f, err := s.findingByID("token_new_address-7")
	if err != nil {
		t.Fatal(err)
	}
	s.autoRespond(*f, app.AnomalySetting{Enabled: true, Respond: []string{"revoke_token", "block_address", "disable_user"}, BlockMinutes: 15})
	f, _ = s.findingByID(f.ID)
	if len(f.Actions) != 3 {
		t.Fatalf("actions: %+v", f.Actions)
	}
	for _, a := range f.Actions {
		if !a.Auto || a.By != anomalyBy || a.Skipped != "" {
			t.Fatalf("action: %+v", a)
		}
	}
	if b := f.Actions[1]; b.Target != "198.51.100.7/32" || time.Until(b.Until) > 16*time.Minute {
		t.Fatalf("block: %+v", b)
	}
	if _, err := s.store.GetToken("eve", "abcdef0123"); err == nil {
		t.Fatal("token not revoked")
	}
	if u, _ := s.store.GetUser("eve"); !u.Disabled {
		t.Fatal("not disabled")
	}
	// Never the last enabled admin; no token named: skipped and recorded.
	md, _ := s.findingByID("mass_delete-9")
	s.autoRespond(*md, app.AnomalySetting{Enabled: true, Respond: []string{"disable_user", "revoke_token"}})
	md, _ = s.findingByID(md.ID)
	if len(md.Actions) != 2 || !strings.Contains(md.Actions[0].Skipped, "last enabled admin") || md.Actions[1].Skipped == "" {
		t.Fatalf("skipped: %+v", md.Actions)
	}
	if u, _ := s.store.GetUser("alice"); u.Disabled {
		t.Fatal("the last admin disabled")
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }
