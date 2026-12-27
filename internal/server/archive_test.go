package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestArchiveAPI(t *testing.T) {
	s := writableNomad(t)
	s.Handler()
	toks := map[string]string{}
	for name, role := range map[string]auth.Role{"ann": auth.Admin, "dave": auth.Deployer} {
		if err := s.store.PutUser(&auth.User{Name: name, Role: role, Created: time.Now()}); err != nil {
			t.Fatal(err)
		}
		secret, rec := auth.NewToken(name, "t")
		if err := s.store.PutToken(name, rec); err != nil {
			t.Fatal(err)
		}
		toks[name] = secret
	}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}, Description: "old"}); err != nil {
		t.Fatal(err)
	}
	code, m := adminCall(t, s, toks["dave"], "GET", "/api/projects/shop/archive", "")
	if code != 200 || m["archived"] != nil || m["preview"] == nil {
		t.Fatalf("preview: %d %v", code, m)
	}
	if code, _ := adminCall(t, s, toks["dave"], "POST", "/api/projects/shop/archive", `{}`); code != 403 {
		t.Fatalf("deployer archived: %d", code)
	}
	if code, m := adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/archive", `{"reason":"`+strings.Repeat("x", 201)+`"}`); code != 422 {
		t.Fatalf("long reason: %d %v", code, m)
	}
	code, m = adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/archive", `{"reason":"client left"}`)
	if code != 202 {
		t.Fatalf("archive: %d %v", code, m)
	}
	if ar, _ := m["archived"].(map[string]any); ar["by"] != "ann" || ar["reason"] != "client left" {
		t.Fatalf("archive: %v", m)
	}
	if code, _ := adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/archive", `{}`); code != 409 {
		t.Fatalf("twice: %d", code)
	}
	// Read-only: writes 423 for everyone, reads go on.
	for _, tok := range []string{toks["ann"], toks["dave"]} {
		code, m := adminCall(t, s, tok, "PUT", "/api/apps/shop--production--web", `{"image":"nginx:1.27","services":[{"name":"web","port":80}]}`)
		if code != 423 || m["code"] != "archived" {
			t.Fatalf("new app: %d %v", code, m)
		}
	}
	if code, m := adminCall(t, s, toks["ann"], "PUT", "/api/projects/shop", `{"description":"new"}`); code != 423 {
		t.Fatalf("project put: %d %v", code, m)
	}
	if code, _ := adminCall(t, s, toks["dave"], "GET", "/api/projects/shop", ""); code != 200 {
		t.Fatalf("read: %d", code)
	}
	// Deletes: the project's admins only.
	if code, _ := adminCall(t, s, toks["dave"], "DELETE", "/api/projects/shop/dashboards/x", ""); code != 423 {
		t.Fatalf("deployer delete: %d", code)
	}
	// Listed apart.
	r, _ := adminCallList(t, s, toks["dave"], "/api/projects?archived=false")
	if len(r) != 0 {
		t.Fatalf("not archived: %v", r)
	}
	r, _ = adminCallList(t, s, toks["dave"], "/api/projects?archived=true")
	if len(r) != 1 || r[0]["archived"] == nil {
		t.Fatalf("archived: %v", r)
	}
	// A PUT cannot clear it (the record keeps the archive).
	p, _ := s.store.GetProject("shop")
	if p.Archived == nil || p.Archived.By != "ann" {
		t.Fatalf("%+v", p.Archived)
	}
	if evs := projectArchiveEvents(p, p.Archived.At.Add(-time.Second)); len(evs) != 1 || evs[0].Event != "project_archived" || !strings.Contains(evs[0].Detail, "client left") {
		t.Fatalf("%+v", evs)
	}
	if code, _ := adminCall(t, s, toks["dave"], "POST", "/api/projects/shop/unarchive", ""); code != 403 {
		t.Fatalf("deployer unarchived: %d", code)
	}
	code, m = adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/unarchive", "")
	if code != 200 {
		t.Fatalf("unarchive: %d %v", code, m)
	}
	if code, _ := adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/unarchive", ""); code != 409 {
		t.Fatalf("twice: %d", code)
	}
	if code, m := adminCall(t, s, toks["ann"], "PUT", "/api/projects/shop", `{"description":"new"}`); code != 200 {
		t.Fatalf("put after: %d %v", code, m)
	}
	p, _ = s.store.GetProject("shop")
	if p.Archived != nil || p.Unarchived == nil || p.Unarchived.By != "ann" || p.Unarchived.ArchivedBy != "ann" || p.Description != "new" {
		t.Fatalf("%+v %+v", p.Archived, p.Unarchived)
	}
	evs := projectArchiveEvents(p, p.Unarchived.ArchivedAt.Add(-time.Second))
	if len(evs) != 2 || evs[0].Event != "project_archived" || evs[1].Event != "project_unarchived" {
		t.Fatalf("%+v", evs)
	}
}

func TestArchiveGateDeleteByAdmin(t *testing.T) {
	s := writableNomad(t)
	s.Handler()
	s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin, Created: time.Now()})
	secret, rec := auth.NewToken("ann", "t")
	s.store.PutToken("ann", rec)
	s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}})
	if code, m := adminCall(t, s, secret, "POST", "/api/projects/shop/archive", `{}`); code != 202 {
		t.Fatalf("%d %v", code, m)
	}
	// An admin's delete passes the gate (and the handler answers).
	if code, m := adminCall(t, s, secret, "DELETE", "/api/projects/shop/dashboards/x", ""); code == 423 {
		t.Fatalf("admin delete refused: %v", m)
	}
}

func TestArchiveHelpers(t *testing.T) {
	ar := &app.Archive{Databases: []app.ArchivedDB{{ID: "a", Status: app.ArchiveDBStopped}, {ID: "b", Status: app.ArchiveDBRunning}, {ID: "c", Status: app.ArchiveDBBackingUp}}}
	if !ar.DBStopped("a") || ar.DBStopped("b") || !ar.DBStopped("c") || ar.DBStopped("x") {
		t.Fatal("DBStopped")
	}
	var none *app.Archive
	if none.DBStopped("a") || none.DBsIn(app.ArchiveDBStopped) != nil {
		t.Fatal("nil archive")
	}
	if len(ar.DBsIn(app.ArchiveDBBackingUp)) != 1 {
		t.Fatal("DBsIn")
	}
	for r, ok := range map[string]bool{"": true, "client left": true, "a\nb": false, strings.Repeat("x", 201): false} {
		if (app.ValidArchiveReason(r) == nil) != ok {
			t.Fatalf("%q", r)
		}
	}
	// The archive's pauses make no app_paused events of their own.
	t0 := time.Now()
	a := &app.App{ID: "p--prod--web", Project: "p", Paused: &app.Pause{At: t0, Origin: app.PauseOriginArchive}}
	if evs := appPauseEvents(a, t0.Add(-time.Minute)); len(evs) != 0 {
		t.Fatalf("%+v", evs)
	}
}

func adminCallList(t *testing.T, s *Server, token, target string) ([]map[string]any, int) {
	t.Helper()
	r := httptest.NewRequest("GET", target, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	var out []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return out, w.Code
}

func TestArchiveBlockedAndRaces(t *testing.T) {
	s := writableNomad(t)
	s.Handler()
	toks := map[string]string{}
	for name, role := range map[string]auth.Role{"ann": auth.Admin, "dave": auth.Deployer} {
		s.store.PutUser(&auth.User{Name: name, Role: role, Created: time.Now()})
		secret, rec := auth.NewToken(name, "t")
		s.store.PutToken(name, rec)
		toks[name] = secret
	}
	s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}})
	db := "shop--production--cache"
	if err := s.store.PutDB(&app.Database{ID: db, Name: "cache", Project: "shop", Environment: "production", Kind: "redis", Version: "7"}); err != nil {
		t.Fatal(err)
	}
	// A rotation in progress refuses the archive and shows in the preview.
	if err := s.store.PutRotation(&store.DBRotation{DB: db, Status: "rotating"}); err != nil {
		t.Fatal(err)
	}
	code, m := adminCall(t, s, toks["ann"], "GET", "/api/projects/shop/archive", "")
	if pv, _ := m["preview"].(map[string]any); code != 200 || pv["blocked"] == nil {
		t.Fatalf("preview: %d %v", code, m)
	}
	if code, m := adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/archive", `{}`); code != 409 || !strings.Contains(m["error"].(string), "rotation") {
		t.Fatalf("busy: %d %v", code, m)
	}
	rot, _ := s.store.GetRotation(db)
	rot.Status = "idle"
	if err := s.store.PutRotation(rot); err != nil {
		t.Fatal(err)
	}
	if code, m := adminCall(t, s, toks["ann"], "POST", "/api/projects/shop/archive", `{}`); code != 202 {
		t.Fatalf("archive: %d %v", code, m)
	}
	// Sessions into it: admins only.
	if code, m := adminCall(t, s, toks["dave"], "POST", "/api/addons/"+db+"/temp-credentials", `{}`); code != 423 || !strings.Contains(m["error"].(string), "admins only") {
		t.Fatalf("deployer session: %d %v", code, m)
	}
	// An unchecked PutProject (another writer's stale copy) keeps the archive.
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}, Description: "stale"}); err != nil {
		t.Fatal(err)
	}
	p, _ := s.store.GetProject("shop")
	if p.Archived == nil || p.Description != "stale" {
		t.Fatalf("%+v", p)
	}
	// An archive still being carried out refuses the unarchive; a stale one does not.
	now := time.Now().UTC()
	s.store.UpdateProject("shop", func(p *app.Project) error {
		p.Archived.Phase, p.Archived.At = app.ArchivePhaseArchiving, now
		return nil
	})
	if _, code, err := s.unarchive("shop", "ann", now.Add(time.Minute)); code != 409 || err == nil {
		t.Fatalf("in progress: %d %v", code, err)
	}
	u, code, err := s.unarchive("shop", "ann", now.Add(app.ArchivingStale+time.Minute))
	if err != nil || u == nil || u.By != "ann" {
		t.Fatalf("stale: %d %v %+v", code, err, u)
	}
	// A second unarchive answers the first's record.
	if u2, _, err := s.unarchive("shop", "bob", now.Add(time.Hour)); err != nil || u2 == nil || u2.By != "ann" {
		t.Fatalf("again: %v %+v", err, u2)
	}
}
