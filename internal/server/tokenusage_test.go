package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestUsageReportSuggestions(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	old := now.Add(-60 * 24 * time.Hour)
	used := func(first time.Time, uses ...[3]string) *store.TokenUsage {
		u := &store.TokenUsage{}
		u.Note(scopeRead, "", false, first)
		for _, x := range uses {
			u.Note(x[0], x[1], x[2] == "outside", now.Add(-time.Hour))
		}
		return u
	}
	cases := []struct {
		name             string
		scopes, projects []string
		created          time.Time
		u                *store.TokenUsage
		wantS, wantP     []string
	}{
		{"never used", nil, nil, old, nil, nil, nil},
		{"young token", nil, nil, now.Add(-3 * 24 * time.Hour), used(now.Add(-2*24*time.Hour), [3]string{scopeDeploy, "shop", ""}), nil, nil},
		{"short history", nil, nil, old, used(now.Add(-5*24*time.Hour), [3]string{scopeDeploy, "shop", ""}), nil, nil},
		{"all scopes, deploy in one project", nil, nil, old, used(old, [3]string{scopeDeploy, "shop", ""}), []string{scopeDeploy}, []string{"shop"}},
		{"read only", nil, nil, old, used(old), []string{scopeRead}, nil},
		{"granted read only", []string{scopeRead}, nil, old, used(old), nil, nil},
		{"uses all it has", []string{scopeDeploy, scopeEnv}, []string{"shop"}, old,
			used(old, [3]string{scopeDeploy, "shop", ""}, [3]string{scopeEnv, "shop", ""}), nil, nil},
		{"subset of scopes and projects", []string{scopeDeploy, scopeEnv, scopeLogs}, []string{"blog", "other", "shop"}, old,
			used(old, [3]string{scopeDeploy, "shop", ""}, [3]string{scopeRead, "blog", ""}), []string{scopeDeploy}, []string{"blog", "shop"}},
		{"reads in every project it has", []string{scopeDeploy}, []string{"blog", "shop"}, old,
			used(old, [3]string{scopeDeploy, "shop", ""}, [3]string{scopeRead, "blog", ""}), nil, nil},
		{"work outside a project", nil, nil, old, used(old, [3]string{scopeAdmin, "", "outside"}, [3]string{scopeDeploy, "shop", ""}), []string{scopeDeploy, scopeAdmin}, nil},
	}
	for _, c := range cases {
		rep := usageReport(c.scopes, c.projects, c.created, c.u, true, now)
		if !slices.Equal(rep.SuggestedScopes, c.wantS) || !slices.Equal(rep.SuggestedProjects, c.wantP) {
			t.Errorf("%s: suggested %v %v, want %v %v (note %q)", c.name, rep.SuggestedScopes, rep.SuggestedProjects, c.wantS, c.wantP, rep.Note)
		}
		if rep.SuggestedScopes == nil && rep.SuggestedProjects == nil && rep.Note == "" {
			t.Errorf("%s: no suggestion and no note", c.name)
		}
	}
	// A CI rule: scopes only.
	rep := usageReport(nil, nil, old, used(old, [3]string{scopeDeploy, "shop", ""}), false, now)
	if rep.SuggestedProjects != nil || rep.UsedProjects != nil || !slices.Equal(rep.SuggestedScopes, []string{scopeDeploy}) {
		t.Fatalf("ci rule: %+v", rep)
	}
}

func TestNarrowToken(t *testing.T) {
	ptr := func(s ...string) *[]string { return &s }
	tok := auth.Token{Scopes: []string{scopeDeploy, scopeEnv}, Projects: []string{"blog", "shop"}}
	for _, bad := range []struct{ s, p *[]string }{
		{ptr(scopeExec), nil},                // not among its scopes
		{ptr(), nil},                         // none = every scope
		{nil, ptr()},                         // none = every project
		{nil, ptr("other")},                  // not among its projects
		{ptr(scopeDeploy), ptr("Bad Name!")}, // invalid
	} {
		c := tok
		if _, err := narrowToken(&c, bad.s, bad.p); err == nil {
			t.Errorf("narrow %v %v: allowed", bad.s, bad.p)
		}
	}
	c := tok
	note, err := narrowToken(&c, ptr(scopeDeploy), ptr("shop"))
	if err != nil || !slices.Equal(c.Scopes, []string{scopeDeploy}) || !slices.Equal(c.Projects, []string{"shop"}) || !strings.Contains(note, "scopes deploy") {
		t.Fatalf("narrow: %v %+v %q", err, c, note)
	}
	// A token without scopes or projects may be narrowed to any.
	all := auth.Token{}
	if _, err := narrowToken(&all, ptr(scopeLogs, scopeRead), ptr("shop")); err != nil || !slices.Equal(all.Scopes, []string{scopeRead, scopeLogs}) {
		t.Fatalf("narrow unlimited: %v %+v", err, all)
	}
}

func TestTokenUsageRecordedAndNarrowed(t *testing.T) {
	s := writableNomad(t)
	if err := s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	secret, rec := auth.NewToken("ann", "ci")
	rec.Created = time.Now().Add(-30 * 24 * time.Hour)
	if err := s.store.PutToken("ann", rec); err != nil {
		t.Fatal(err)
	}
	call := func(role auth.Role, pattern, method, target string, h http.HandlerFunc, body string, pv map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Pattern = pattern
		for k, v := range pv {
			r.SetPathValue(k, v)
		}
		w := httptest.NewRecorder()
		s.need(role, h)(w, r)
		return w
	}
	ok := func(w http.ResponseWriter, r *http.Request) {
		who(r).used(scopeEnv) // a handler's extra scope counts
		w.WriteHeader(204)
	}
	if w := call(auth.Deployer, "PATCH /api/apps/{name}", "PATCH", "/api/apps/shop--prod--web", ok, "{}", map[string]string{"name": "shop--prod--web"}); w.Code != 204 {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	// Pending uses are in the report before a flush.
	w := call(auth.Viewer, "GET /api/tokens/{id}/usage", "GET", "/api/tokens/"+rec.ID+"/usage", s.getTokenUsage, "", map[string]string{"id": rec.ID})
	var got struct {
		Usage tokenUsageReport `json:"usage"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		t.Fatalf("usage: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(got.Usage.UsedScopes, []string{scopeRead, scopeDeploy, scopeEnv}) || !slices.Equal(got.Usage.UsedProjects, []string{"shop"}) {
		t.Fatalf("used: %+v", got.Usage)
	}
	if got.Usage.SuggestedScopes != nil || !strings.Contains(got.Usage.Note, "14 days") {
		t.Fatalf("suggested with a day of history: %+v", got.Usage)
	}
	if strings.Contains(w.Body.String(), `"hash"`) {
		t.Fatal("token hash returned")
	}
	// Flushed into the store; a second replica's uses merge in.
	s.flushTokenUsage()
	if s.pendingUsage(store.TokenUsageKey("ann", rec.ID)) != nil {
		t.Fatal("not flushed")
	}
	key := store.TokenUsageKey("ann", rec.ID)
	early := time.Now().Add(-20 * 24 * time.Hour).UTC().Truncate(time.Minute)
	other := &store.TokenUsage{}
	other.Note(scopeLogs, "blog", false, early)
	if err := s.store.AddTokenUsage(key, other); err != nil {
		t.Fatal(err)
	}
	u, err := s.store.GetTokenUsage(key)
	if err != nil || u == nil || !u.First.Equal(early) || len(u.Scopes) != 4 || u.Projects["shop"].Last.IsZero() || u.Projects["blog"].Last.IsZero() {
		t.Fatalf("stored: %v %+v", err, u)
	}
	// 20 days of history now: deploy, env, logs used of all seven.
	stored, _ := s.store.GetToken("ann", rec.ID)
	rep := s.tokenUsageReport("ann", *stored, time.Now().UTC())
	if !slices.Equal(rep.SuggestedScopes, []string{scopeDeploy, scopeEnv, scopeLogs}) || !slices.Equal(rep.SuggestedProjects, []string{"blog", "shop"}) {
		t.Fatalf("suggestion: %+v", rep)
	}
	// Narrowing by PATCH; widening refused.
	patch := func(body string) *httptest.ResponseRecorder {
		return call(auth.Viewer, "PATCH /api/me/tokens/{id}", "PATCH", "/api/me/tokens/"+rec.ID, s.patchToken, body, map[string]string{"id": rec.ID})
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"projects":["blog","shop"]}`, 200},
		{`{"projects":["shop","other"]}`, 422}, // widening
		{`{"scopes":["deploy","env","logs","admin"]}`, 200},
		{`{"scopes":["deploy","exec"]}`, 422}, // widening
		{`{"scopes":[]}`, 422},                // none = all
	} {
		if w := patch(c.body); w.Code != c.code {
			t.Fatalf("%s: %d %s", c.body, w.Code, w.Body)
		}
	}
	// Limited now, it may not narrow the owner's other tokens.
	_, sib := auth.NewToken("ann", "sibling")
	s.store.PutToken("ann", sib)
	if w := call(auth.Viewer, "PATCH /api/me/tokens/{id}", "PATCH", "/api/me/tokens/"+sib.ID, s.patchToken, `{"scopes":["read"]}`, map[string]string{"id": sib.ID}); w.Code != 403 {
		t.Fatalf("narrowed a sibling: %d %s", w.Code, w.Body)
	}
	if w := patch(`{"scopes":["deploy","env","logs"],"projects":["shop"]}`); w.Code != 200 {
		t.Fatalf("narrow: %d %s", w.Code, w.Body)
	}
	cur, _ := s.store.GetToken("ann", rec.ID)
	if !slices.Equal(cur.Scopes, []string{scopeDeploy, scopeEnv, scopeLogs}) || !slices.Equal(cur.Projects, []string{"shop"}) {
		t.Fatalf("stored token: %+v", cur)
	}
	// Revoking the token removes its usage; later uses are dropped.
	s.noteUsage(key, scopeRead, "", false, time.Now())
	if err := s.store.DeleteToken("ann", rec.ID); err != nil {
		t.Fatal(err)
	}
	s.flushTokenUsage()
	if u, _ := s.store.GetTokenUsage(key); u != nil {
		t.Fatalf("usage of a revoked token kept: %+v", u)
	}
}

func TestUsageKey(t *testing.T) {
	if k := usageKey(identity{Via: "token", cred: "token:ann/abc"}); k != "user/ann/abc" {
		t.Fatal(k)
	}
	if k := usageKey(identity{Via: "ci", Name: "ci:shop/deploy"}); k != "ci/shop/deploy" {
		t.Fatal(k)
	}
	// A read of an admin route about no project is work a token limited
	// to projects could not do; a viewer's read of a list is not.
	s := &Server{}
	tok := identity{Via: "token", cred: "token:ann/abc"}
	s.usageNoter(tok, "", false, auth.Viewer)(scopeRead)
	if u := s.pendingUsage("user/ann/abc"); u == nil || u.Elsewhere != nil {
		t.Fatalf("list read: %+v", u)
	}
	s.usageNoter(tok, "", false, auth.Admin)(scopeRead)
	s.usageNoter(tok, "shop", true, auth.Admin)(scopeAdmin)
	if u := s.pendingUsage("user/ann/abc"); u.Elsewhere == nil || len(u.Projects) != 1 {
		t.Fatalf("admin read: %+v", u)
	}
	if s.usageNoter(identity{Via: "session", cred: "session:x"}, "", false, auth.Viewer) != nil {
		t.Fatal("a session's uses noted")
	}
	for _, id := range []identity{{Via: "session", cred: "session:x"}, {Via: "root"}, {Via: "hook", Name: "hook:a/b"}} {
		if k := usageKey(id); k != "" {
			t.Fatalf("%+v: %q", id, k)
		}
	}
}
