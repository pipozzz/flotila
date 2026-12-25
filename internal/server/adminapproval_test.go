package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Every covered route is a route behind need() (the gate runs there).
func TestAdminApprovalRoutes(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`mux\.HandleFunc\("([^"]+)",\s*s\.need(?:Any|Opt)?\(`)
	routes := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		routes[m[1]] = true
	}
	for p, c := range adminApprovalRoutes {
		if !routes[p] {
			t.Errorf("adminApprovalRoutes names %q, which is no route behind need()", p)
		}
		if c == nil {
			t.Errorf("%s: no classifier", p)
		}
		if strings.HasPrefix(p, "GET ") {
			t.Errorf("%s: a read", p)
		}
	}
	// What a held request's approver confirms is sensitive itself.
	for _, p := range []string{"PUT /api/admin-approval", "POST /api/admin-approvals/{id}/approve"} {
		if _, ok := reauthRoutes[p]; !ok {
			t.Errorf("%s is not in reauthRoutes", p)
		}
	}
}

func TestNormalizeAdminActions(t *testing.T) {
	got, err := normalizeAdminActions([]string{"purge", "admins", "users", "purge"})
	if err != nil || strings.Join(got, ",") != "users,purge" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := normalizeAdminActions([]string{"everything"}); err == nil {
		t.Fatal("unknown action accepted")
	}
}

func adminTestServer(t *testing.T) (*Server, map[string]string) {
	t.Helper()
	s := writableNomad(t)
	s.Handler() // the routes approvals replay through
	toks := map[string]string{}
	for name, role := range map[string]auth.Role{"ann": auth.Admin, "bob": auth.Admin, "carl": auth.Viewer, "dave": auth.Deployer} {
		if err := s.store.PutUser(&auth.User{Name: name, Role: role, Created: time.Now()}); err != nil {
			t.Fatal(err)
		}
		secret, rec := auth.NewToken(name, "t")
		if err := s.store.PutToken(name, rec); err != nil {
			t.Fatal(err)
		}
		toks[name] = secret
	}
	return s, toks
}

func adminCall(t *testing.T, s *Server, token, method, target, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func heldID(t *testing.T, m map[string]any) string {
	t.Helper()
	a, _ := m["admin_approval"].(map[string]any)
	id, _ := a["id"].(string)
	if id == "" {
		t.Fatalf("no request held: %v", m)
	}
	return id
}

func TestTwoPersonRule(t *testing.T) {
	s, tok := adminTestServer(t)
	// One enabled admin: the rule cannot be turned on.
	bob, _ := s.store.GetUser("bob")
	bob.Disabled = true
	s.store.PutUser(bob)
	if code, m := adminCall(t, s, tok["ann"], "PUT", "/api/admin-approval", `{"enabled":true}`); code != 422 {
		t.Fatalf("one admin: %d %v", code, m)
	}
	bob.Disabled = false
	s.store.PutUser(bob)
	code, m := adminCall(t, s, tok["ann"], "PUT", "/api/admin-approval", `{"enabled":true,"actions":["security_policies","purge"]}`)
	if code != 200 || m["enabled"] != true || m["admins"] != float64(2) {
		t.Fatalf("on: %d %v", code, m)
	}

	// A covered change waits; its body is never stored in plain text.
	code, m = adminCall(t, s, tok["ann"], "PUT", "/api/password-policy", `{"min_length":14,"check_breached":false}`)
	if code != http.StatusAccepted {
		t.Fatalf("held: %d %v", code, m)
	}
	id := heldID(t, m)
	raw, err := s.store.GetVar("default", "flotila/admin-approvals/"+id)
	if err != nil || strings.Contains(raw["approval"], "min_length") || !strings.Contains(raw["approval"], "sealed:v1:") {
		t.Fatalf("stored body: %v %v", raw, err)
	}
	if s.passwordPolicy().MinLength == 14 {
		t.Fatal("applied before approval")
	}
	// Who asked cannot approve; a viewer cannot either, nor see it.
	if code, m := adminCall(t, s, tok["ann"], "POST", "/api/admin-approvals/"+id+"/approve", `{}`); code != 403 {
		t.Fatalf("requester approved: %d %v", code, m)
	}
	if code, _ := adminCall(t, s, tok["carl"], "POST", "/api/admin-approvals/"+id+"/approve", `{}`); code != 403 {
		t.Fatalf("viewer approved: %d", code)
	}
	if code, _ := adminCall(t, s, tok["carl"], "GET", "/api/admin-approvals/"+id, ``); code != 404 {
		t.Fatalf("viewer sees it: %d", code)
	}
	// The other admin approves: it runs as them.
	code, m = adminCall(t, s, tok["bob"], "POST", "/api/admin-approvals/"+id+"/approve", `{"comment":"ok"}`)
	if code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	a, _, err := s.store.GetAdminApproval(id)
	if err != nil || a.Status != store.ApprovalApproved || a.DecidedBy != "bob" || a.Body != "" || a.Code != 200 {
		t.Fatalf("record: %+v %v", a, err)
	}
	v, _ := s.store.GetVar("default", passwordPolicyPath)
	if !strings.Contains(fmt.Sprint(v), "14") {
		t.Fatalf("policy not applied: %v", v)
	}
	if code, _ := adminCall(t, s, tok["bob"], "POST", "/api/admin-approvals/"+id+"/approve", `{}`); code != 409 {
		t.Fatalf("approved twice: %d", code)
	}

	// Actions not chosen run at once; the admin accounts are always covered.
	if code, m := adminCall(t, s, tok["ann"], "PUT", "/api/hardening", `{}`); code == http.StatusAccepted {
		t.Fatalf("hardening held though not chosen: %v", m)
	}
	code, m = adminCall(t, s, tok["ann"], "PUT", "/api/users/dave", `{"role":"admin"}`)
	if code != http.StatusAccepted {
		t.Fatalf("raise to admin: %d %v", code, m)
	}
	id = heldID(t, m)
	if u, _ := s.store.GetUser("dave"); u.Role != auth.Deployer {
		t.Fatal("raised before approval")
	}
	// The other admin rejects; who asked sees it, the viewer lists nothing.
	if code, m := adminCall(t, s, tok["bob"], "POST", "/api/admin-approvals/"+id+"/reject", `{"comment":"no"}`); code != 200 || m["status"] != "rejected" {
		t.Fatalf("reject: %d %v", code, m)
	}
	if code, m := adminCall(t, s, tok["carl"], "GET", "/api/admin-approvals", ``); code != 200 || m != nil {
		t.Fatalf("viewer list: %d %v", code, m)
	}
	// A user who is not admin changes as before.
	if code, m := adminCall(t, s, tok["ann"], "PUT", "/api/users/carl", `{"role":"deployer"}`); code != 200 {
		t.Fatalf("non-admin change: %d %v", code, m)
	}

	// The root token is break glass: never held.
	s.token = strings.Repeat("r", 40)
	if code, m := adminCall(t, s, s.token, "PUT", "/api/password-policy", `{"min_length":16}`); code != 200 {
		t.Fatalf("root: %d %v", code, m)
	}

	// Turning it off waits for another admin too; withdrawn by who asked.
	code, m = adminCall(t, s, tok["ann"], "PUT", "/api/admin-approval", `{"enabled":false}`)
	if code != http.StatusAccepted {
		t.Fatalf("off held: %d %v", code, m)
	}
	id = heldID(t, m)
	if code, m := adminCall(t, s, tok["ann"], "POST", "/api/admin-approvals/"+id+"/reject", `{}`); code != 200 || m["comment"] != "withdrawn" {
		t.Fatalf("withdraw: %d %v", code, m)
	}
	code, m = adminCall(t, s, tok["ann"], "PUT", "/api/admin-approval", `{"enabled":false}`)
	id = heldID(t, m)
	if code, m := adminCall(t, s, tok["bob"], "POST", "/api/admin-approvals/"+id+"/approve", `{}`); code != 200 {
		t.Fatalf("off approved: %d %v", code, m)
	}
	if st, _, _ := s.store.AdminApprovalSettings(); st.Enabled {
		t.Fatal("still on")
	}

	// Fewer than two enabled admins: suspended rather than locked.
	st, idx, _ := s.store.AdminApprovalSettings()
	st.Enabled = true
	s.store.PutAdminApprovalSettings(st, idx)
	bob.Disabled = true
	s.store.PutUser(bob)
	if code, m := adminCall(t, s, tok["ann"], "PUT", "/api/password-policy", `{"min_length":12}`); code != 200 {
		t.Fatalf("suspended: %d %v", code, m)
	}
	if _, m := adminCall(t, s, tok["ann"], "GET", "/api/admin-approval", ``); m["suspended"] != true {
		t.Fatalf("not reported suspended: %v", m)
	}
}

func TestAdminApprovalExpires(t *testing.T) {
	s, tok := adminTestServer(t)
	a := &store.AdminApproval{ID: "aa-0000000000aa", Action: "users", Summary: "delete user carl", Method: "DELETE", Path: "/api/users/carl",
		RequestedBy: "ann", Requested: time.Now().Add(-25 * time.Hour), Expires: time.Now().Add(-time.Hour), Status: store.ApprovalPending}
	if err := s.store.PutAdminApproval(a); err != nil {
		t.Fatal(err)
	}
	if code, m := adminCall(t, s, tok["bob"], "POST", "/api/admin-approvals/"+a.ID+"/approve", `{}`); code != 409 {
		t.Fatalf("expired approved: %d %v", code, m)
	}
	if got, _, _ := s.store.GetAdminApproval(a.ID); got.Status != store.ApprovalExpired {
		t.Fatalf("status %s", got.Status)
	}
	if u, err := s.store.GetUser("carl"); err != nil || u == nil {
		t.Fatal("carl deleted")
	}
}

func TestClassifyPutUser(t *testing.T) {
	s, _ := adminTestServer(t)
	for _, c := range []struct {
		name, body, want string
	}{
		{"ann", `{"password":"x"}`, adminActionAdmins},
		{"ann", `{"projects":[]}`, ""},
		{"ann", `{"role":"admin"}`, ""},
		{"ann", `{"role":"viewer"}`, adminActionAdmins},
		{"ann", `{"disabled":true}`, adminActionAdmins},
		{"carl", `{"role":"admin"}`, adminActionAdmins},
		{"carl", `{"password":"x","disabled":true}`, ""},
		{"newbie", `{"role":"admin"}`, adminActionAdmins},
		{"newbie", `{"role":"viewer"}`, ""},
	} {
		r := httptest.NewRequest("PUT", "/api/users/"+c.name, nil)
		r.SetPathValue("name", c.name)
		if got, _ := classifyPutUser(s, r, []byte(c.body)); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.name, c.body, got, c.want)
		}
	}
}
