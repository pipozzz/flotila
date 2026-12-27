package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

type anomalyFeed struct {
	t   *testing.T
	run *anomalyRun
	seq uint64
	at  time.Time
}

func newAnomalyFeed(t *testing.T, pol *app.AnomalyPolicy) *anomalyFeed {
	if pol == nil {
		p := app.DefaultAnomalyPolicy()
		pol = &p
	}
	return &anomalyFeed{t: t, run: newAnomalyRun(pol, &store.AnomalyState{}, true), at: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
}

// add feeds an event d after the previous one.
func (f *anomalyFeed) add(d time.Duration, e store.Event) {
	f.seq++
	f.at = f.at.Add(d)
	e.Seq, e.Time = f.seq, f.at
	if e.Type == "" {
		e.Type = "audit"
	}
	if e.Status == 0 && e.Type == "audit" {
		e.Status = 200
	}
	f.run.feed(&e)
}

func (f *anomalyFeed) findings(det string) []store.AnomalyFinding {
	var out []store.AnomalyFinding
	for _, x := range f.run.found {
		if x.Detector == det {
			out = append(out, x)
		}
	}
	return out
}

func TestAnomalyMassDelete(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	del := func(user, path string) store.Event {
		return store.Event{User: user, Method: "DELETE", Path: path, Detail: "via token"}
	}
	for i := range 4 {
		f.add(time.Minute, del("eve", "/api/apps/shop--prod--a"+string(rune('0'+i))))
	}
	// Not counted: another credential, a failed delete, a sub-resource,
	// a GitOps prune.
	f.add(time.Second, del("bob", "/api/apps/x"))
	f.add(time.Second, store.Event{User: "eve", Method: "DELETE", Path: "/api/apps/y", Detail: "via token", Status: 404})
	f.add(time.Second, del("eve", "/api/apps/y/hooks/z"))
	f.add(time.Second, del("gitops:shop", "/api/apps/z"))
	if got := f.findings("mass_delete"); len(got) != 0 {
		t.Fatalf("early: %+v", got)
	}
	f.add(time.Minute, del("eve", "/api/projects/shop/environments/dev"))
	got := f.findings("mass_delete")
	if len(got) != 1 || got[0].Subject != "eve (token)" || len(got[0].Events) != 5 || !strings.Contains(got[0].Detail, "5 resources") {
		t.Fatalf("finding: %+v", got)
	}
	// Quiet for the window, then again.
	for range 5 {
		f.add(time.Second, del("eve", "/api/addons/d"))
	}
	if len(f.findings("mass_delete")) != 1 {
		t.Fatal("a second finding within the window")
	}
	for range 5 {
		f.add(3*time.Minute, del("eve", "/api/addons/d"))
	}
	if len(f.findings("mass_delete")) != 1 {
		t.Fatal("spread over more than the window: no finding expected")
	}
	f.add(10*time.Minute, del("eve", "/api/addons/d"))
	for range 4 {
		f.add(time.Second, del("eve", "/api/teams/t"))
	}
	if len(f.findings("mass_delete")) != 2 {
		t.Fatalf("after the window: %+v", f.findings("mass_delete"))
	}
}

func TestAnomalySecretReads(t *testing.T) {
	p := app.DefaultAnomalyPolicy()
	p.Detectors["secret_reads"] = app.AnomalySetting{Enabled: true, Threshold: 3, Window: 5}
	f := newAnomalyFeed(t, &p)
	f.add(time.Second, store.Event{User: "eve", Method: "READ", Path: "/api/addons/a/credentials", Detail: "via session: database credentials"})
	f.add(time.Second, store.Event{User: "eve", Method: "POST", Path: "/api/addons/a/dumps", Detail: "via session"})
	f.add(time.Second, store.Event{User: "eve", Method: "POST", Path: "/api/addons/a/backups", Detail: "via session"}) // not a secret
	f.add(time.Second, store.Event{Type: "file_copy", User: "eve", Name: "shop--prod--web", Detail: "upload /x into allocation 1"})
	if len(f.run.found) != 0 {
		t.Fatalf("early: %+v", f.run.found)
	}
	f.add(time.Second, store.Event{Type: "file_copy", User: "eve", Name: "shop--prod--web", Detail: "download /etc from allocation 1: 1 KiB"})
	// file_copy has no "via": a credential of its own.
	f.add(time.Second, store.Event{User: "eve", Method: "POST", Path: "/api/addons/a/temp-credentials", Detail: "via session"})
	got := f.findings("secret_reads")
	if len(got) != 1 || got[0].Subject != "eve (session)" || !strings.Contains(got[0].Detail, "temp-credentials") {
		t.Fatalf("finding: %+v", got)
	}
}

func TestAnomalyOff(t *testing.T) {
	p := app.DefaultAnomalyPolicy()
	p.Detectors["mass_delete"] = app.AnomalySetting{Enabled: false, Threshold: 2, Window: 10}
	f := newAnomalyFeed(t, &p)
	for range 10 {
		f.add(time.Second, store.Event{User: "eve", Method: "DELETE", Path: "/api/apps/a", Detail: "via token"})
	}
	if len(f.run.found) != 0 || len(f.run.st.Windows) != 0 {
		t.Fatalf("detector off: %+v %+v", f.run.found, f.run.st.Windows)
	}
}

func TestAnomalyTokenNewAddress(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	f.add(time.Second, store.Event{Type: "token_new_address", User: "eve", Name: "t1", Duration: 25 * 3600, Detail: "old token"})
	if len(f.run.found) != 0 {
		t.Fatal("a token older than the window")
	}
	f.add(time.Second, store.Event{Type: "token_new_address", User: "eve", Name: "t2", Duration: 600, Detail: "API token \"ci\" ... used from 198.51.100.7"})
	got := f.findings("token_new_address")
	if len(got) != 1 || got[0].Subject != "eve/t2" || got[0].Detail == "" {
		t.Fatalf("finding: %+v", got)
	}
}

func TestAnomalyRootToken(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	f.add(time.Second, store.Event{User: "root", Method: "PUT", Path: "/api/apps/a", Detail: "via root; break glass: outage"})
	f.add(time.Second, store.Event{User: "root", Method: "PUT", Path: "/api/apps/a", Detail: "via root", Status: 422})
	if len(f.run.found) != 0 {
		t.Fatalf("break glass or refused: %+v", f.run.found)
	}
	f.add(time.Second, store.Event{User: "root", Method: "PUT", Path: "/api/apps/a", Detail: "via root"})
	f.add(time.Second, store.Event{User: "root", Method: "DELETE", Path: "/api/apps/b", Detail: "via root"})
	if got := f.findings("root_token"); len(got) != 1 || !strings.Contains(got[0].Detail, "PUT /api/apps/a") {
		t.Fatalf("finding: %+v", got)
	}
	// Without admin users the root token is the way in: nothing.
	g := newAnomalyFeed(t, nil)
	g.run.rootRestricted = false
	g.add(time.Second, store.Event{User: "root", Method: "PUT", Path: "/api/apps/a", Detail: "via root"})
	if len(g.run.found) != 0 {
		t.Fatal("no admins: no finding")
	}
}

func TestAnomalyRoleEscalation(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	// An established admin creating a user and raising a role: fine.
	f.add(time.Second, store.Event{User: "alice", Method: "PUT", Path: "/api/users/mallory", Detail: "via session; created as admin"})
	f.add(time.Second, store.Event{User: "alice", Method: "PUT", Path: "/api/users/bob", Detail: "via session; role viewer -> deployer"})
	if len(f.run.found) != 0 {
		t.Fatalf("established admin: %+v", f.run.found)
	}
	// The fresh admin changes someone else's role an hour later.
	f.add(time.Hour, store.Event{User: "mallory", Method: "PUT", Path: "/api/users/bob", Detail: "via session; role deployer -> admin"})
	got := f.findings("role_escalation")
	if len(got) != 1 || got[0].Subject != "mallory" || !strings.Contains(got[0].Detail, "created 1h0m0s ago") {
		t.Fatalf("fresh admin: %+v", got)
	}
	// A password change only (no role note) by a fresh one is not a role change.
	g := newAnomalyFeed(t, nil)
	g.add(time.Second, store.Event{User: "x", Method: "CREATE-USER", Path: "/api/invites/i/accept", Detail: "invite accepted"})
	g.add(time.Minute, store.Event{User: "x", Method: "PUT", Path: "/api/users/y", Detail: "via session"})
	if len(g.run.found) != 0 {
		t.Fatalf("no role change: %+v", g.run.found)
	}
	g.add(time.Minute, store.Event{User: "x", Method: "POST", Path: "/api/users/y/tokens", Detail: "via session"})
	if len(g.findings("role_escalation")) != 1 {
		t.Fatalf("fresh invitee making another's token: %+v", g.run.found)
	}
	// Self: a team change that includes the caller.
	h := newAnomalyFeed(t, nil)
	h.add(time.Second, store.Event{User: "carol", Method: "PUT", Path: "/api/teams/ops", Detail: "via session; members changed; includes the caller"})
	if got := h.findings("role_escalation"); len(got) != 1 || !strings.Contains(got[0].Detail, "their own access") {
		t.Fatalf("self: %+v", got)
	}
	// Past the window the account is no longer fresh.
	k := newAnomalyFeed(t, nil)
	k.add(time.Second, store.Event{User: "alice", Method: "PUT", Path: "/api/users/m", Detail: "via session; created as admin"})
	k.add(25*time.Hour, store.Event{User: "m", Method: "POST", Path: "/api/invites", Detail: "via session"})
	if len(k.run.found) != 0 {
		t.Fatalf("old account: %+v", k.run.found)
	}
}

func TestAnomalySignInAddresses(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	login := func(user, ip string) store.Event {
		return store.Event{User: user, Method: "LOGIN", Path: "/api/login", Detail: "password sign-in from " + ip}
	}
	f.add(time.Minute, login("eve", "203.0.113.5"))
	f.add(time.Minute, login("eve", "203.0.113.9")) // the same /24
	f.add(time.Minute, login("eve", "198.51.100.1"))
	f.add(time.Minute, login("eve", "2001:db8:1::1"))
	f.add(time.Minute, login("bob", "192.0.2.1"))
	if len(f.run.found) != 0 {
		t.Fatalf("three networks: %+v", f.run.found)
	}
	f.add(time.Minute, login("eve", "192.0.2.77"))
	got := f.findings("signin_addresses")
	if len(got) != 1 || got[0].Subject != "eve" || !strings.Contains(got[0].Detail, "4 networks") || !strings.Contains(got[0].Detail, "192.0.2.0/24") {
		t.Fatalf("finding: %+v", got)
	}
	if loginAddr("sign-in with github from 10.0.0.1") != "10.0.0.1" || loginAddr("password sign-in") != "" {
		t.Fatal("loginAddr")
	}
}

func TestAnomalyRateLimitStorm(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	rl := func() store.Event {
		return store.Event{User: "eve", Method: "RATE-LIMIT", Status: 429, Detail: "token:eve/abc over the write limit of 300 requests a minute (this replica)"}
	}
	f.add(time.Minute, rl())
	f.add(time.Second, rl()) // the same minute (another replica)
	for range 3 {
		f.add(time.Minute, rl())
	}
	if len(f.run.found) != 0 {
		t.Fatalf("four minutes: %+v", f.run.found)
	}
	f.add(time.Minute, rl())
	got := f.findings("rate_limit_storm")
	if len(got) != 1 || got[0].Subject != "token:eve/abc" || !strings.Contains(got[0].Detail, "5 different minutes") {
		t.Fatalf("finding: %+v", got)
	}
}

func TestAnomalyPrune(t *testing.T) {
	f := newAnomalyFeed(t, nil)
	f.add(time.Second, store.Event{User: "eve", Method: "DELETE", Path: "/api/apps/a", Detail: "via token"})
	f.add(time.Second, store.Event{User: "alice", Method: "PUT", Path: "/api/users/m", Detail: "via session; created as admin"})
	if len(f.run.st.Windows) != 1 || len(f.run.st.Fresh) != 1 {
		t.Fatalf("state: %+v", f.run.st)
	}
	f.run.prune(f.at.Add(25 * time.Hour))
	if len(f.run.st.Windows) != 0 || len(f.run.st.Fresh) != 0 {
		t.Fatalf("pruned: %+v", f.run.st)
	}
}

func TestAnomalyCred(t *testing.T) {
	for in, want := range map[string]string{
		"via token":                   "eve (token)",
		"via session; break glass: x": "eve (session)",
		"via session: database cred…": "eve (session)",
		"via token+mcp":               "eve (token+mcp)",
		"invite accepted":             "eve",
	} {
		if got := anomalyCred(&store.Event{User: "eve", Detail: in}); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestAnomalyPolicyValidate(t *testing.T) {
	p := app.AnomalyPolicy{Detectors: map[string]app.AnomalySetting{"mass_delete": {Enabled: false}}}
	p.Normalize()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if s := p.Detectors["mass_delete"]; s.Enabled || s.Threshold != 5 || s.Window != 10 {
		t.Fatalf("normalized: %+v", s)
	}
	if s := p.Detectors["root_token"]; !s.Enabled || s.Threshold != 0 {
		t.Fatalf("a detector not named starts on: %+v", s)
	}
	for _, bad := range []app.AnomalySetting{{Enabled: true, Threshold: 1, Window: 10}, {Enabled: true, Threshold: 5, Window: 20000}} {
		q := app.DefaultAnomalyPolicy()
		q.Detectors["mass_delete"] = bad
		if q.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	q := app.DefaultAnomalyPolicy()
	q.Detectors["root_token"] = app.AnomalySetting{Enabled: true, Threshold: 3, Window: 60}
	if q.Validate() == nil {
		t.Error("a threshold for a detector without one")
	}
	q = app.DefaultAnomalyPolicy()
	q.Detectors["nope"] = app.AnomalySetting{Enabled: true, Window: 1}
	if q.Validate() == nil {
		t.Error("unknown detector")
	}
}
