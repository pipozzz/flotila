package server

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// TestSessionGate: reasons and approvals of sessions (sessiongate.go).
func TestSessionGate(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"staging", "production"},
		Protected: []app.ProtectedEnv{{Environment: "production", Approvers: "sre"}},
		Terminal:  &app.TerminalPolicy{RequireReason: true, RequireApproval: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "open", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	ana := identity{Name: "ana", Via: "session", Role: auth.Deployer, base: auth.Deployer, baseAll: true}
	try := func(id identity, target string, hdr map[string]string) (*httptest.ResponseRecorder, string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/apps/"+target+"/exec", nil)
		r.SetPathValue("name", target)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		r = r.WithContext(context.WithValue(withAuditNote(r).Context(), idKey{}, id))
		w := httptest.NewRecorder()
		r2, ok := s.gateSession(w, r, "a terminal")
		if ok != (w.Code == 200) {
			t.Fatalf("ok %v with code %d", ok, w.Code)
		}
		if !ok {
			return w, ""
		}
		return w, sessionNote(r2) + "|" + auditNote(r2)
	}

	// No policy: through, a reason given is still kept.
	if w, note := try(ana, "open--production--web", nil); w.Code != 200 || note != "|" {
		t.Fatalf("open: %d %q", w.Code, note)
	}
	if _, note := try(ana, "open--production--web", map[string]string{sessionReasonHeader: " debugging #12 "}); note != "; reason: debugging #12|; reason: debugging #12" {
		t.Fatalf("open with a reason: %q", note)
	}
	// require_reason: 428 without one; the header or the subprotocol.
	if w, _ := try(ana, "shop--staging--web", nil); w.Code != 428 || !strings.Contains(w.Body.String(), "reason_required") {
		t.Fatalf("no reason: %d %s", w.Code, w.Body)
	}
	if w, note := try(ana, "shop--staging--web", map[string]string{sessionReasonHeader: "INC-7 stuck queue"}); w.Code != 200 || !strings.Contains(note, "reason: INC-7 stuck queue") {
		t.Fatalf("header: %d %q", w.Code, note)
	}
	proto := map[string]string{"Upgrade": "websocket", "Connection": "Upgrade",
		"Sec-Websocket-Protocol": "flotila, reason." + base64.RawURLEncoding.EncodeToString([]byte("from the browser"))}
	if w, note := try(ana, "shop--staging--web", proto); w.Code != 200 || !strings.Contains(note, "reason: from the browser") {
		t.Fatalf("subprotocol: %d %q", w.Code, note)
	}
	if w, note := try(ana, "shop--staging--web", map[string]string{sessionReasonHeader + "-Base64": base64.RawURLEncoding.EncodeToString([]byte("oprava účtov"))}); w.Code != 200 || !strings.Contains(note, "reason: oprava účtov") {
		t.Fatalf("base64 header: %d %q", w.Code, note)
	}
	for _, bad := range []string{"no", "evil‮reversed", "line\nbreak", strings.Repeat("x", 501)} {
		if w, _ := try(ana, "shop--staging--web", map[string]string{sessionReasonHeader: bad}); w.Code != 422 {
			t.Errorf("reason %q: %d", bad, w.Code)
		}
	}
	// require_approval in a protected environment: 403 without a grant.
	why := map[string]string{sessionReasonHeader: "INC-8 hot fix"}
	if w, _ := try(ana, "shop--production--web", why); w.Code != 403 || !strings.Contains(w.Body.String(), "approval_required") {
		t.Fatalf("no grant: %d %s", w.Code, w.Body)
	}
	now := time.Now().UTC()
	pending := &store.AccessRequest{ID: "ac-1", Kind: store.AccessSession, User: "ana", Project: "shop", Environment: "production",
		Target: "shop--production--web", Minutes: 30, Reason: "INC-8 hot fix", Status: store.AccessPending, Created: now}
	other := &store.AccessRequest{ID: "ac-2", Kind: store.AccessSession, User: "bob", Project: "shop", Environment: "production",
		Target: "shop--production--web", Minutes: 30, Reason: "bob's", Status: store.AccessApproved, Created: now, Until: now.Add(time.Hour)}
	role := &store.AccessRequest{ID: "ac-3", User: "ana", Project: "shop", Role: auth.Admin, Hours: 1, Reason: "role",
		Status: store.AccessApproved, Created: now, Until: now.Add(time.Hour)}
	if err := s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
		all[pending.ID], all[other.ID], all[role.ID] = pending, other, role
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w, _ := try(ana, "shop--production--web", why); w.Code != 403 || !strings.Contains(w.Body.String(), `"request":"ac-1"`) {
		t.Fatalf("pending: %d %s", w.Code, w.Body)
	}
	// A role elevation is not a session grant, and a session grant is
	// not an elevation.
	if g := s.activeGrants("ana"); len(g) != 1 || g[0].ID != "ac-3" {
		t.Fatalf("elevations: %+v", g)
	}
	if g := s.activeGrants("bob"); len(g) != 0 {
		t.Fatalf("a session grant counted as an elevation: %+v", g)
	}
	// Approved: through, the grant's reason when none is given.
	s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
		a := all["ac-1"]
		a.Status, a.DecidedBy, a.Decided, a.Until = store.AccessApproved, "eve", now, now.Add(a.Duration())
		return nil
	})
	if w, note := try(ana, "shop--production--web", nil); w.Code != 200 || note != "; reason: INC-8 hot fix; grant ac-1|; reason: INC-8 hot fix; grant ac-1" {
		t.Fatalf("granted: %d %q", w.Code, note)
	}
	// For that app only.
	if w, _ := try(ana, "shop--production--api", why); w.Code != 403 {
		t.Fatalf("another app: %d", w.Code)
	}
	// The root token is break glass already.
	root := identity{Name: "root", Via: "root", Role: auth.Admin, base: auth.Admin, baseAll: true}
	if w, _ := try(root, "shop--production--api", why); w.Code != 200 {
		t.Fatalf("root: %d %s", w.Code, w.Body)
	}
	// Who decides a session request: an admin of the project, the
	// environment's approvers team; never the requester.
	if s.mayDecide(identity{Name: "sam", Teams: []string{"sre"}}, pending) != nil {
		t.Error("the environment's approvers may not decide")
	}
	if s.mayDecide(identity{Name: "sam", Teams: []string{"sre"}}, role) == nil {
		t.Error("the environment's approvers decide role requests")
	}
	if s.mayDecide(identity{Name: "ana", Role: auth.Admin, base: auth.Admin, baseAll: true}, pending) == nil {
		t.Error("the requester decides")
	}
	// A project that cannot be read refuses.
	down.Store(true)
	if w, _ := try(ana, "open--production--web", nil); w.Code != 503 {
		t.Fatalf("down: %d", w.Code)
	}
}

func TestCheckReason(t *testing.T) {
	for v, ok := range map[string]bool{"INC-1": true, "ab": false, "zero​width": false, "tab\there": false, "čšž ok": true} {
		if (app.CheckReason(v) == nil) != ok {
			t.Errorf("%q: %v", v, app.CheckReason(v))
		}
	}
}
