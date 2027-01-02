package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// setupNomad: variables (list, read, write with check-and-set, delete),
// enough for the setup routes.
func setupNomad(t *testing.T) (*Server, map[string]*api.Variable) {
	t.Helper()
	var mu sync.Mutex
	vars := map[string]*api.Variable{}
	var idx uint64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/vars":
			metas := []*api.VariableMetadata{}
			for p, v := range vars {
				if strings.HasPrefix(p, r.URL.Query().Get("prefix")) {
					metas = append(metas, &api.VariableMetadata{Path: p, ModifyIndex: v.ModifyIndex})
				}
			}
			json.NewEncoder(w).Encode(metas)
		case strings.HasPrefix(r.URL.Path, "/v1/var/"):
			path := strings.TrimPrefix(r.URL.Path, "/v1/var/")
			cur, ok := vars[path]
			if cas := r.URL.Query().Get("cas"); cas != "" && r.Method != "GET" {
				var have uint64
				if ok {
					have = cur.ModifyIndex
				}
				if fmt.Sprint(have) != cas {
					w.WriteHeader(http.StatusConflict)
					if !ok {
						cur = &api.Variable{Path: path}
					}
					json.NewEncoder(w).Encode(cur)
					return
				}
			}
			switch r.Method {
			case "GET":
				if !ok {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(cur)
			case "PUT":
				var v api.Variable
				json.NewDecoder(r.Body).Decode(&v)
				idx++
				v.Path, v.ModifyIndex, v.CreateIndex = path, idx, idx
				vars[path] = &v
				json.NewEncoder(w).Encode(v)
			case "DELETE":
				delete(vars, path)
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{nomad: c, store: store.New(c), token: "root-token"}, vars
}

var rootID = identity{Name: "root", Role: auth.Admin, Via: "root", base: auth.Admin, baseAll: true}

func callAs(h http.HandlerFunc, id identity, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func decodeSetup(t *testing.T, w *httptest.ResponseRecorder) setupView {
	t.Helper()
	var v setupView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return v
}

func stepState(v setupView) map[string]string {
	out := map[string]string{}
	for _, s := range v.Steps {
		out[s.ID] = s.State
	}
	return out
}

func TestSetupSteps(t *testing.T) {
	s, _ := setupNomad(t)
	// A fresh cluster: nothing done, nobody has an account.
	w := callAs(s.getSetup, rootID, "GET", "/api/setup", "")
	v := decodeSetup(t, w)
	if !v.NoUsers || v.Done != 0 || v.Total != 7 || v.Complete || len(v.Steps) != 7 || v.Steps[0].ID != "admin" {
		t.Fatalf("fresh: %+v", v)
	}
	// The admin account, then the first app; the rest make it production-ready.
	var order []string
	for _, st := range v.Steps {
		order = append(order, st.ID+":"+st.Group)
	}
	if got := strings.Join(order, " "); got != "admin:start first_app:start backups:production notifications:production registry:production apps_domain:production templates:production" {
		t.Fatalf("order: %s", got)
	}
	for id, st := range stepState(v) {
		if st != "todo" {
			t.Errorf("%s: %s", id, st)
		}
	}

	// The first admin: created, never replacing an account.
	if w := callAs(s.createSetupAdmin, rootID, "POST", "/api/setup/admin", `{"username":"ada","password":"correct horse battery"}`); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	u, err := s.store.GetUser("ada")
	if err != nil || u.Role != auth.Admin || !auth.CheckPassword(u.Hash, "correct horse battery") {
		t.Fatalf("user: %+v %v", u, err)
	}
	if w := callAs(s.createSetupAdmin, rootID, "POST", "/api/setup/admin", `{"username":"ada","password":"another password!"}`); w.Code != 409 {
		t.Fatalf("existing: %d %s", w.Code, w.Body)
	}
	if u, _ := s.store.GetUser("ada"); !auth.CheckPassword(u.Hash, "correct horse battery") {
		t.Fatal("the existing account's password was replaced")
	}
	for _, body := range []string{
		`{"username":"root","password":"correct horse battery"}`,
		`{"username":"Bad Name","password":"correct horse battery"}`,
		`{"username":"bob","password":"short"}`,
		`{"username":"bob","password":"` + strings.Repeat("x", 300) + `"}`,
	} {
		if w := callAs(s.createSetupAdmin, rootID, "POST", "/api/setup/admin", body); w.Code != 422 {
			t.Errorf("%.40s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := callAs(s.createSetupAdmin, rootID, "POST", "/api/setup/admin", `{"username":"bob","password":"correct horse battery","role":"viewer"}`); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}
	if w := callAs(s.createSetupAdmin, rootID, "POST", "/api/setup/admin", `{"username":"bob","password":"`+strings.Repeat("x", 5000)+`"}`); w.Code != 400 {
		t.Errorf("oversized: %d", w.Code)
	}

	limitedAdm := identity{Name: "x", Role: auth.Admin, Projects: []string{"blog"}, base: auth.Admin, baseIn: []string{"blog"}}
	if w := callAs(s.createSetupAdmin, limitedAdm, "POST", "/api/setup/admin", `{"username":"bob","password":"correct horse battery"}`); w.Code != 403 {
		t.Errorf("project-limited admin: %d %s", w.Code, w.Body)
	}

	// Done from the cluster: a backup repository, a channel, an app.
	if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": "s3:https://key:secret@s3.example.com/backups", "RESTIC_PASSWORD": "pw"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutChannel(&store.Channel{Name: "ops", Kind: "slack"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	// A project alone is not the first app.
	if st := stepState(decodeSetup(t, callAs(s.getSetup, rootID, "GET", "/api/setup", ""))); st["first_app"] != "todo" {
		t.Fatalf("a project without apps: %v", st)
	}
	if err := s.store.PutVar("default", "flotila/apps/shop--production--web", map[string]string{"spec": "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutAppsDomain(&app.AppsDomain{Domain: "apps.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutTemplateRegistry(&store.TemplateRegistry{Name: "tpl", URL: officialRegistryURL + "/"}); err != nil {
		t.Fatal(err)
	}
	w = callAs(s.getSetup, rootID, "GET", "/api/setup", "")
	v = decodeSetup(t, w)
	got := stepState(v)
	if v.NoUsers || got["admin"] != "done" || got["backups"] != "done" || got["notifications"] != "done" || got["first_app"] != "done" || got["registry"] != "todo" || got["apps_domain"] != "done" || got["templates"] != "done" || v.Done != 6 || v.Complete {
		t.Fatalf("after: %+v", v)
	}
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), `"pw"`) {
		t.Fatalf("a secret in the answer: %s", w.Body)
	}

	for _, st := range v.Steps {
		if st.ID == "first_app" && st.Detail != "shop/production/web" {
			t.Errorf("first app's detail: %q", st.Detail)
		}
	}
	// A project-limited admin counts only its projects' apps.
	limited := identity{Name: "x", Role: auth.Admin, Projects: []string{"blog"}, base: auth.Admin, baseIn: []string{"blog"}}
	if st := stepState(decodeSetup(t, callAs(s.getSetup, limited, "GET", "/api/setup", ""))); st["first_app"] != "todo" {
		t.Errorf("limited admin sees another project's app: %v", st)
	}
	// "project", the step of earlier releases, still skips: as first_app.
	w = callAs(s.patchSetup, limited, "PATCH", "/api/setup", `{"steps":{"project":"skipped"}}`)
	if st := stepState(decodeSetup(t, w)); st["first_app"] != "skipped" || st["project"] != "" {
		t.Errorf("alias: %v", st)
	}
	// A skip stored under the old ID counts, and taking it back clears it.
	if _, err := s.store.UpdateSetup(func(st *store.Setup) error {
		st.Skipped = map[string]store.SetupMark{"project": {By: "old"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if v := decodeSetup(t, callAs(s.getSetup, limited, "GET", "/api/setup", "")); stepState(v)["first_app"] != "skipped" || v.Steps[1].Skipped.By != "old" {
		t.Errorf("old skip: %+v", v.Steps[1])
	}
	w = callAs(s.patchSetup, limited, "PATCH", "/api/setup", `{"steps":{"first_app":"todo"}}`)
	if st := stepState(decodeSetup(t, w)); st["first_app"] != "todo" {
		t.Errorf("old skip taken back: %v", st)
	}

	// Skipping the registry completes the setup; taking it back reopens it.
	w = callAs(s.patchSetup, rootID, "PATCH", "/api/setup", `{"steps":{"registry":"skipped"}}`)
	v = decodeSetup(t, w)
	if !v.Complete || v.Steps[4].State != "skipped" || v.Steps[4].Skipped == nil || v.Steps[4].Skipped.By != "root" {
		t.Fatalf("skipped: %+v", v)
	}
	// A skipped step done later counts as done.
	w = callAs(s.patchSetup, rootID, "PATCH", "/api/setup", `{"steps":{"backups":"skipped"}}`)
	if st := stepState(decodeSetup(t, w)); st["backups"] != "done" {
		t.Errorf("done wins over skipped: %v", st)
	}
	w = callAs(s.patchSetup, rootID, "PATCH", "/api/setup", `{"steps":{"registry":"todo"},"dismissed":true}`)
	v = decodeSetup(t, w)
	if v.Complete || v.Dismissed == nil {
		t.Fatalf("undo + dismiss: %+v", v)
	}
	w = callAs(s.patchSetup, rootID, "PATCH", "/api/setup", `{"dismissed":false}`)
	if v := decodeSetup(t, w); v.Dismissed != nil {
		t.Fatalf("shown again: %+v", v)
	}

	for _, body := range []string{`{}`, `{"steps":{"edge":"skipped"}}`, `{"steps":{"backups":"done"}}`} {
		if w := callAs(s.patchSetup, rootID, "PATCH", "/api/setup", body); w.Code != 422 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := callAs(s.patchSetup, rootID, "PATCH", "/api/setup", `{"skip":["registry"]}`); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}
}

// The progress is written check-and-set: a write that lost the race is
// read again and applied on top of the winner's.
func TestSetupCheckAndSet(t *testing.T) {
	s, vars := setupNomad(t)
	first := true
	st, err := s.store.UpdateSetup(func(st *store.Setup) error {
		if first {
			first = false
			// Another replica writes between this read and the write.
			if _, err := s.store.UpdateSetup(func(o *store.Setup) error {
				o.Skipped = map[string]store.SetupMark{"registry": {By: "other"}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if st.Skipped == nil {
			st.Skipped = map[string]store.SetupMark{}
		}
		st.Skipped["backups"] = store.SetupMark{By: "me"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.Skipped["registry"].By != "other" || st.Skipped["backups"].By != "me" {
		t.Fatalf("lost a write: %+v", st)
	}
	if vars["flotila/setup"] == nil {
		t.Fatal("not stored at flotila/setup")
	}
}

// The login hint says whether anyone has an account, and nothing else;
// the setup routes need a sign-in.
func TestLoginHint(t *testing.T) {
	s, _ := setupNomad(t)
	h := s.Handler()
	hint := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/login/hint", nil))
		if w.Code != 200 {
			t.Fatalf("hint: %d %s", w.Code, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := hint(); got != `{"no_users":true}` {
		t.Fatalf("fresh: %s", got)
	}
	if err := s.store.PutUser(&auth.User{Name: "ada", Role: auth.Admin}); err != nil {
		t.Fatal(err)
	}
	if got := hint(); got != `{"no_users":false}` {
		t.Fatalf("with a user: %s", got)
	}
	for _, rq := range []struct{ method, path string }{{"GET", "/api/setup"}, {"PATCH", "/api/setup"}, {"POST", "/api/setup/admin"}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(rq.method, rq.path, strings.NewReader(`{"dismissed":true}`)))
		if w.Code != 401 {
			t.Errorf("%s %s without sign-in: %d", rq.method, rq.path, w.Code)
		}
	}
}
