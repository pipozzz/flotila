package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestLockdownAPI(t *testing.T) {
	s := writableNomad(t)
	s.Handler()
	toks := map[string]string{}
	ids := map[string]string{}
	for name, role := range map[string]auth.Role{"ann": auth.Admin, "carl": auth.Viewer, "dave": auth.Deployer} {
		if err := s.store.PutUser(&auth.User{Name: name, Role: role, Created: time.Now()}); err != nil {
			t.Fatal(err)
		}
		secret, rec := auth.NewToken(name, "t")
		if err := s.store.PutToken(name, rec); err != nil {
			t.Fatal(err)
		}
		toks[name], ids[name] = secret, rec.ID
	}
	// A spare token of dave's to be revoked, and an admin token capped
	// to deployer (not a cluster admin's).
	_, spare := auth.NewToken("dave", "spare")
	s.store.PutToken("dave", spare)
	_, capped := auth.NewToken("ann", "capped")
	capped.Role = auth.Deployer
	s.store.PutToken("ann", capped)
	// Session records of two users.
	for _, u := range []string{"carl", "dave"} {
		s.store.UpdateSessions(u, func([]store.SessionRec) []store.SessionRec {
			return []store.SessionRec{{ID: "s-" + u, Created: time.Now(), LastSeen: time.Now(), Expires: time.Now().Add(time.Hour)}}
		})
	}

	if code, m := adminCall(t, s, toks["carl"], "GET", "/api/hardening/lockdown", ""); code != 200 || m["on"] != false {
		t.Fatalf("off: %d %v", code, m)
	}
	if code, _ := adminCall(t, s, toks["dave"], "POST", "/api/hardening/lockdown", `{"reason":"suspected leak"}`); code != 403 {
		t.Fatalf("deployer turned it on: %d", code)
	}
	for _, bad := range []string{`{"reason":"x"}`, `{"reason":"leak","scope":"nope"}`, `{"reason":"leak","allow_tokens":["a b"]}`} {
		if code, m := adminCall(t, s, toks["ann"], "POST", "/api/hardening/lockdown", bad); code != 422 {
			t.Fatalf("%s: %d %v", bad, code, m)
		}
	}
	code, m := adminCall(t, s, toks["ann"], "POST", "/api/hardening/lockdown",
		`{"reason":"suspected leak INC-7","allow_tokens":["carl/`+ids["carl"]+`"],"revoke_sessions":true,"revoke_tokens":true}`)
	if code != 200 || m["on"] != true || m["scope"] != "cluster" || m["by"] != "ann" || m["reason"] != "suspected leak INC-7" {
		t.Fatalf("on: %d %v", code, m)
	}
	// Revoked: dave's tokens (not carl's allowed one, nor ann's own), the
	// capped admin token, every session.
	if _, err := s.store.GetToken("dave", spare.ID); err == nil {
		t.Fatal("dave's spare token kept")
	}
	if _, err := s.store.GetToken("ann", capped.ID); err == nil {
		t.Fatal("capped admin token kept")
	}
	if _, err := s.store.GetToken("carl", ids["carl"]); err != nil {
		t.Fatal("allowed token revoked")
	}
	if _, err := s.store.GetToken("ann", ids["ann"]); err != nil {
		t.Fatal("the caller's own token revoked")
	}
	if m["revoked_tokens"] != 3.0 || m["revoked_sessions"] != 2.0 {
		t.Fatalf("counts: %v", m)
	}
	for _, u := range []string{"carl", "dave"} {
		if recs, _ := s.store.SessionsLeader(u); len(recs) != 0 {
			t.Fatalf("%s: sessions kept %v", u, recs)
		}
	}
	// The allowed viewer token keeps reading and sees no reason.
	if code, m := adminCall(t, s, toks["carl"], "GET", "/api/hardening/lockdown", ""); code != 200 || m["on"] != true || m["reason"] != nil || m["exempt"] != false {
		t.Fatalf("viewer view: %d %v", code, m)
	}
	// Admins keep working; the health check fails.
	if code, _ := adminCall(t, s, toks["ann"], "GET", "/api/apps", ""); code != 200 {
		t.Fatalf("admin read: %d", code)
	}
	if c := s.checkLockdown(); c.Status != "fail" || !strings.Contains(c.Finding, "INC-7") {
		t.Fatalf("health: %+v", c)
	}
	// Changing it keeps its start.
	since := m["since"]
	if code, m := adminCall(t, s, toks["ann"], "POST", "/api/hardening/lockdown", `{"reason":"still looking"}`); code != 200 || m["since"] != since && since != nil {
		t.Fatalf("change: %d %v", code, m)
	}
	// Lifted.
	if code, m := adminCall(t, s, toks["ann"], "DELETE", "/api/hardening/lockdown", ""); code != 200 || m["on"] != false || m["lifted_by"] != "ann" {
		t.Fatalf("lift: %d %v", code, m)
	}
	if c := s.checkLockdown(); c.Status != "ok" {
		t.Fatalf("health after: %+v", c)
	}
	if code, _ := adminCall(t, s, toks["ann"], "DELETE", "/api/hardening/lockdown", ""); code != 200 {
		t.Fatalf("lift twice: %d", code)
	}
}

func TestLockdownGate(t *testing.T) {
	s := &Server{}
	on := store.Lockdown{On: true, Scope: "cluster", At: time.Now(), AllowTokens: []string{"bob/tok1", "ci:shop/deploy"}}
	admin := identity{Name: "ann", Via: "session", base: auth.Admin, baseAll: true}
	dev := identity{Name: "dave", Via: "session", base: auth.Deployer, baseAll: true}
	tok := identity{Name: "dave", Via: "token", base: auth.Deployer, baseAll: true, cred: "token:dave/x"}
	allowedTok := identity{Name: "bob", Via: "token", base: auth.Deployer, baseAll: true, cred: "token:bob/tok1"}
	ci := identity{Name: "ci:shop/deploy", Via: "ci", base: auth.Deployer, baseIn: []string{"shop"}, tokenLimited: true}
	cappedAdmin := identity{Name: "ann", Via: "token", base: auth.Deployer, baseAll: true, tokenCapped: true, cred: "token:ann/c"}
	hook := worker("hook:shop--prod--web/x", "deploy hook", []string{"shop"})
	sched := identity{Name: "ann", Via: "scheduled deploy 1", base: auth.Admin, baseAll: true}
	root := identity{Name: "root", Via: "root", base: auth.Admin, baseAll: true, breakGlass: "SSO down"}

	call := func(l store.Lockdown, id identity, pattern, project string, hdr map[string]string) (int, string) {
		method, path, _ := strings.Cut(pattern, " ")
		r := httptest.NewRequest(method, strings.ReplaceAll(path, "{name}", "shop--prod--web"), nil)
		r.Pattern = pattern
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		s.setLockdownCache(l)
		w := httptest.NewRecorder()
		if s.lockdownGate(w, r, id, project, project != "") {
			return 0, ""
		}
		return w.Code, w.Body.String()
	}
	reason := map[string]string{sessionReasonHeader: "INC-7 look at logs"}
	for _, tc := range []struct {
		name    string
		l       store.Lockdown
		id      identity
		pattern string
		project string
		hdr     map[string]string
		want    int
	}{
		{"off", store.Lockdown{}, dev, "PUT /api/apps/{name}", "shop", nil, 0},
		{"deployer write", on, dev, "PUT /api/apps/{name}", "shop", nil, 423},
		{"deployer read", on, dev, "GET /api/apps/{name}", "shop", nil, 0},
		{"own password", on, dev, "PUT /api/me/password", "", nil, 0},
		{"own token create", on, dev, "POST /api/me/tokens", "", nil, 423},
		{"admin write", on, admin, "PUT /api/apps/{name}", "shop", nil, 0},
		{"token read", on, tok, "GET /api/apps", "", nil, 401},
		{"allowed token write", on, allowedTok, "PUT /api/apps/{name}", "shop", nil, 0},
		{"allowed ci", on, ci, "PUT /api/apps/{name}", "shop", nil, 0},
		{"capped admin token", on, cappedAdmin, "GET /api/apps", "", nil, 401},
		{"hook", on, hook, "PATCH /api/apps/{name}", "shop", nil, 423},
		{"scheduled by an admin", on, sched, "PATCH /api/apps/{name}", "shop", nil, 423},
		{"exec deployer", on, dev, "GET /api/apps/{name}/exec", "shop", reason, 423},
		{"exec admin no reason", on, admin, "GET /api/apps/{name}/exec", "shop", nil, 428},
		{"exec admin reason", on, admin, "GET /api/apps/{name}/exec", "shop", reason, 0},
		{"exec root break glass", on, root, "GET /api/addons/{name}/exec", "shop", nil, 0},
		{"temp creds deployer", on, dev, "POST /api/addons/{name}/temp-credentials", "shop", reason, 423},
		{"allowed token exec", on, allowedTok, "GET /api/apps/{name}/exec", "shop", reason, 423},
		{"project scope other", store.Lockdown{On: true, Scope: "shop"}, dev, "PUT /api/apps/{name}", "blog", nil, 0},
		{"project scope same", store.Lockdown{On: true, Scope: "shop"}, dev, "PUT /api/apps/{name}", "shop", nil, 423},
		{"approved by another admin", on, viaOf(admin, "session+admin-approval"), "PUT /api/users/{name}", "", nil, 0},
		{"deployer through mcp", on, viaOf(dev, "session+mcp"), "PUT /api/apps/{name}", "shop", nil, 423},
		{"project scope token elsewhere", store.Lockdown{On: true, Scope: "shop"}, tok, "GET /api/apps", "", nil, 0},
	} {
		code, body := call(tc.l, tc.id, tc.pattern, tc.project, tc.hdr)
		if code != tc.want {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
		if code == 423 || code == 401 {
			if !strings.Contains(body, `"code":"lockdown"`) {
				t.Errorf("%s: no code: %s", tc.name, body)
			}
		}
	}
}

func viaOf(id identity, via string) identity { id.Via = via; return id }

// A project-scoped lockdown also covers changes whose project need()
// does not know (apply, templates, clones name it in the body): gate()
// checks the project the change lands in.
func TestLockdownGateProject(t *testing.T) {
	s := writableNomad(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	s.setLockdownCache(store.Lockdown{On: true, Scope: "shop", At: time.Now()})
	ran := false
	h := s.gate("app.put", func(w http.ResponseWriter, r *http.Request) { ran = true })
	dev := identity{Name: "dave", Via: "session", base: auth.Deployer, baseAll: true}
	r := httptest.NewRequest("PUT", "/api/apps/shop--prod--web", strings.NewReader(`{"image":"busybox:1.37"}`))
	r.SetPathValue("name", "shop--prod--web")
	r = r.WithContext(context.WithValue(withInternal(r.Context()), idKey{}, dev))
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != 423 || ran {
		t.Fatalf("deployer into a locked project: %d %s", w.Code, w.Body)
	}
	s.setLockdownCache(store.Lockdown{On: true, Scope: "blog", At: time.Now()})
	r = httptest.NewRequest("PUT", "/api/apps/shop--prod--web", strings.NewReader(`{"image":"busybox:1.37"}`))
	r.SetPathValue("name", "shop--prod--web")
	r = r.WithContext(context.WithValue(withInternal(r.Context()), idKey{}, dev))
	h(httptest.NewRecorder(), r)
	if !ran {
		t.Fatal("another project's lockdown refused it")
	}
}

func TestLockdownCoversAndHolds(t *testing.T) {
	if lockdownCovers(store.Lockdown{}, "a", true) || !lockdownCovers(store.Lockdown{On: true}, "", false) ||
		lockdownCovers(store.Lockdown{On: true, Scope: "a"}, "", false) || !lockdownCovers(store.Lockdown{On: true, Scope: "a"}, "a", true) {
		t.Fatal("covers")
	}
	now := time.Now()
	f := moveFacts{Health: stageHealth{State: "healthy", Since: now.Add(-time.Hour)}, Soak: time.Minute, Locked: "paused: lockdown"}
	if m := decideMove(f, func() (string, string) { return "", "" }, now); m.Status != "held" || m.Hold != "lockdown" {
		t.Fatalf("pipeline: %+v", m)
	}
	if got, err := normalizeAllowTokens([]string{" bob/tok1 ", "ci:shop/deploy", "bob/tok1"}); err != nil || !slices.Equal(got, []string{"bob/tok1", "ci:shop/deploy"}) {
		t.Fatalf("allow: %v %v", got, err)
	}
	if _, err := normalizeAllowTokens([]string{"ci:Shop/x"}); err == nil {
		t.Fatal("bad ci rule accepted")
	}
}

// Builds nobody started by hand wait during a lockdown of their project;
// other projects build.
func TestLockdownPushedBuilds(t *testing.T) {
	s := writableNomad(t)
	s.setLockdownCache(store.Lockdown{On: true, Scope: "shop", At: time.Now()})
	a := &app.App{Name: "web", Project: "shop", Source: &app.GitSource{Git: "https://example.com/r.git", Ref: "main"}}
	if _, err := s.startPushedBuild(a, "main"); err == nil || !strings.Contains(err.Error(), "lockdown") {
		t.Fatalf("locked project built: %v", err)
	}
	b := &app.App{Name: "web", Project: "blog", Source: &app.GitSource{Upload: true}}
	if _, err := s.startPushedBuild(b, "main"); !errors.Is(err, errUploadOnly) {
		t.Fatalf("other project not passed on to startBuild: %v", err)
	}
}
