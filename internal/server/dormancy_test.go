package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestDormancyPolicyNormalize(t *testing.T) {
	ok := dormancyPolicy{UsersDays: 90, TokensDays: 30, WarnDays: 7, ExemptUsers: []string{" bob", "alice", "bob", ""}, ExemptTokens: []string{"0123456789"}}
	if err := ok.normalize(); err != nil || strings.Join(ok.ExemptUsers, ",") != "alice,bob" {
		t.Fatalf("%v %v", err, ok.ExemptUsers)
	}
	for _, c := range []struct {
		p    dormancyPolicy
		want string
	}{
		{dormancyPolicy{UsersDays: 3, WarnDays: 1}, "users_days"},
		{dormancyPolicy{TokensDays: 4000, WarnDays: 1}, "tokens_days"},
		{dormancyPolicy{UsersDays: 10, WarnDays: 10}, "less than users_days"},
		{dormancyPolicy{WarnDays: 0}, "warn_days"},
		{dormancyPolicy{WarnDays: 91}, "warn_days"},
		{dormancyPolicy{WarnDays: 7, ExemptUsers: []string{"../x"}}, "exempt_users"},
		{dormancyPolicy{WarnDays: 7, ExemptTokens: []string{"nothex"}}, "exempt_tokens"},
	} {
		if err := c.p.normalize(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.p, err, c.want)
		}
	}
}

func TestDormancyPlan(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	ago := func(d int) time.Time { return now.Add(-time.Duration(d) * 24 * time.Hour) }
	p := dormancyPolicy{UsersDays: 90, TokensDays: 30, WarnDays: 7}
	in := dormancyInput{
		users: []*auth.User{
			{Name: "fresh", Role: auth.Deployer, Created: ago(10)},
			{Name: "idle", Role: auth.Deployer, Created: ago(400)},
			{Name: "nearly", Role: auth.Viewer, Created: ago(400)},
			{Name: "ci", Role: auth.Deployer, Created: ago(400)}, // used through its token
			{Name: "sso", Role: auth.Viewer, Created: ago(400), SSO: map[string]string{"okta": "a@b.c"}},
			{Name: "scim", Role: auth.Viewer, Created: ago(400), SCIM: "okta", Hash: "x"},
			{Name: "off", Role: auth.Viewer, Created: ago(400), Disabled: true},
			{Name: "exempt", Role: auth.Viewer, Created: ago(400)},
			{Name: "admin1", Role: auth.Admin, Created: ago(400)},
			{Name: "admin2", Role: auth.Admin, Created: ago(400)},
		},
		tokens: []store.UserToken{
			{User: "ci", Token: auth.Token{ID: "aaaaaaaaaa", Name: "deploy", Created: ago(300), LastUsed: ago(1)}},
			{User: "fresh", Token: auth.Token{ID: "bbbbbbbbbb", Name: "old", Created: ago(100)}},
			{User: "fresh", Token: auth.Token{ID: "cccccccccc", Name: "kept", Created: ago(100)}},
			{User: "fresh", Token: auth.Token{ID: "dddddddddd", Name: "expired", Created: ago(100), ExpiresAt: ago(1)}},
			{User: "off", Token: auth.Token{ID: "eeeeeeeeee", Name: "x", Created: ago(100)}},
		},
		signIns: map[string]time.Time{"nearly": ago(85), "admin2": ago(200)},
	}
	p.ExemptUsers, p.ExemptTokens = []string{"exempt"}, []string{"cccccccccc"}
	byKey := func(items []dormantItem) map[string]dormantItem {
		m := map[string]dormantItem{}
		for _, it := range items {
			m[it.key()] = it
		}
		return m
	}
	got := byKey(dormancyPlan(p, nil, in, now))
	want := map[string]string{
		"user/idle":              "warn",
		"user/nearly":            "warn", // 85 days: inside the warning window
		"user/sso":               "kept",
		"user/scim":              "kept",
		"user/exempt":            "kept",
		"user/admin1":            "warn",
		"user/admin2":            "warn",
		"token/fresh/bbbbbbbbbb": "warn",
		"token/fresh/cccccccccc": "kept",
	}
	if len(got) != len(want) {
		t.Errorf("items: %v", got)
	}
	for k, st := range want {
		if got[k].Status != st {
			t.Errorf("%s: %+v, want %s", k, got[k], st)
		}
	}
	// A warning is due a full warn_days after it at least, and not
	// before the period ends.
	if d := got["user/idle"].Due; !d.Equal(now.Add(7 * 24 * time.Hour)) {
		t.Errorf("idle due %v", d)
	}
	if d := got["user/nearly"].Due; !d.Equal(now.Add(7 * 24 * time.Hour)) { // the full warning, past day 90
		t.Errorf("nearly due %v", d)
	}
	if got["user/sso"].Reason != "managed by single sign-on" {
		t.Errorf("sso: %+v", got["user/sso"])
	}
	p.IncludeManaged = true
	if g := byKey(dormancyPlan(p, nil, in, now)); g["user/sso"].Status != "warn" || g["user/scim"].Status != "warn" {
		t.Errorf("include_managed: %+v %+v", g["user/sso"], g["user/scim"])
	}
	p.IncludeManaged = false

	// Warned 8 days ago: acted on now. Both admins are dormant: the one
	// active more recently stays.
	st := &store.DormancyState{Marks: map[string]*store.DormancyMark{}}
	for k, it := range got {
		if it.Status == "warn" {
			st.Marks[k] = &store.DormancyMark{Kind: it.Kind, User: it.User, Token: it.Token, Last: it.LastActive, Warned: ago(8), Due: ago(1)}
		}
	}
	st.Marks["user/nearly"].Due = ago(85).Add(90 * 24 * time.Hour)
	got = byKey(dormancyPlan(p, st, in, now))
	for k, s := range map[string]string{"user/idle": "act", "user/nearly": "warned", "user/admin1": "act", "user/admin2": "kept", "token/fresh/bbbbbbbbbb": "act"} {
		if got[k].Status != s {
			t.Errorf("after warning %s: %+v, want %s", k, got[k], s)
		}
	}
	if got["user/admin2"].Reason != dormancyLastAdmin {
		t.Errorf("admin2: %+v", got["user/admin2"])
	}

	// Activity after the warning cancels it.
	in.signIns["idle"] = ago(0)
	if _, ok := byKey(dormancyPlan(p, st, in, now))["user/idle"]; ok {
		t.Error("an account signed in after the warning is still listed")
	}
	// Restored by an admin after the loop disabled it: a full period.
	st.Restored = map[string]time.Time{"nearly": ago(1)}
	if _, ok := byKey(dormancyPlan(p, st, in, now))["user/nearly"]; ok {
		t.Error("a restored account is listed")
	}
}

func TestDormancyApply(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	old := now.Add(-400 * 24 * time.Hour)
	for _, u := range []*auth.User{
		{Name: "idle", Role: auth.Deployer, Created: old},
		{Name: "boss", Role: auth.Admin, Created: old},
	} {
		if err := s.store.PutUser(u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.PutToken("idle", auth.Token{ID: "aaaaaaaaaa", Name: "ci", Created: old}); err != nil {
		t.Fatal(err)
	}
	p := dormancyPolicy{UsersDays: 90, TokensDays: 30, WarnDays: 7}
	run := func(at time.Time) *store.DormancyState {
		t.Helper()
		st, err := s.store.GetDormancyState()
		if err != nil {
			t.Fatal(err)
		}
		in, err := s.dormancyInput()
		if err != nil {
			t.Fatal(err)
		}
		s.dormancyApply(p, st, in, at)
		if err := s.store.PutDormancyState(st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := run(now)
	if len(st.Marks) != 3 || len(st.Actions) != 0 {
		t.Fatalf("first run: %+v", st)
	}
	evs := dormancyEventsOf(st, now.Add(-time.Minute))
	if len(evs) != 3 {
		t.Fatalf("warnings: %+v", evs)
	}
	for _, e := range evs {
		if e.owner == "" || !strings.Contains(e.Detail, "2027-01-01") || (e.Event != "account_dormant" && e.Event != "token_dormant") {
			t.Errorf("warning: %+v", e)
		}
	}
	// An hour later nothing new is sent.
	st = run(now.Add(time.Hour))
	if evs := dormancyEventsOf(st, now.Add(time.Minute)); len(evs) != 0 || len(st.Marks) != 3 {
		t.Fatalf("again: %+v %+v", evs, st.Marks)
	}
	// After warn_days: the account is disabled, the token revoked, the
	// only admin kept (and keeps its warning).
	later := now.Add(7*24*time.Hour + time.Minute)
	st = run(later)
	u, _ := s.store.GetUser("idle")
	if !u.Disabled || u.Gen != 1 {
		t.Fatalf("idle not disabled: %+v", u)
	}
	if b, _ := s.store.GetUser("boss"); b.Disabled {
		t.Fatal("the last admin was disabled")
	}
	if _, err := s.store.GetToken("idle", "aaaaaaaaaa"); err == nil {
		t.Fatal("token not revoked")
	}
	if len(st.Actions) != 2 || st.Marks["user/boss"] == nil || !st.Disabled["idle"].Equal(later) {
		t.Fatalf("after: %+v", st)
	}
	evs = dormancyEventsOf(st, later.Add(-time.Minute))
	if len(evs) != 2 || !strings.Contains(evs[0].Detail+evs[1].Detail, "was disabled") || !strings.Contains(evs[0].Detail+evs[1].Detail, "was revoked") {
		t.Fatalf("action events: %+v", evs)
	}
	// Enabled again by an admin: a full period before the next warning.
	if _, err := s.store.UpdateUser("idle", func(u *auth.User) error { u.Disabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	st = run(later.Add(time.Hour))
	if st.Restored["idle"].IsZero() || st.Marks["user/idle"] != nil {
		t.Fatalf("restored: %+v", st)
	}
}

func TestSignInLastSuccess(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	h := &store.SignInHistory{}
	h.Add(store.SignIn{Method: "password", Result: "ok"}, "d", now.Add(-200*24*time.Hour))
	h.Add(store.SignIn{Method: "password", Result: "failed"}, "", now)
	if !h.LastSuccess().Equal(now.Add(-200 * 24 * time.Hour)) {
		t.Fatalf("last success %v", h.LastSuccess())
	}
	if len(h.Entries) != 1 {
		t.Fatalf("old entry kept: %+v", h.Entries)
	}
}
