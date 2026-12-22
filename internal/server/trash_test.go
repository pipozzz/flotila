package server

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestViewTrash(t *testing.T) {
	now := time.Now().UTC()
	e := &store.TrashEntry{ID: "shop--prod--web", Kind: store.TrashApp, Project: "shop", Environment: "prod", Name: "web",
		Deleted: now, Expires: now.Add(7 * 24 * time.Hour), Items: map[string]string{
			"spec": `{"image":"nginx:1.27","services":[{"name":"web","port":80,"domains":["shop.example.com"]}]}`}}
	v := viewTrash(e)
	if v.Status != "trashed" || v.Image != "nginx:1.27" || len(v.Domains) != 1 || v.Domains[0] != "shop.example.com" {
		t.Fatalf("app: %+v", v)
	}
	d := &store.TrashEntry{ID: "shop--prod--pg", Kind: store.TrashDB, Status: "failed", Error: "boom",
		Items: map[string]string{"spec": `{"kind":"postgres","version":"17"}`}}
	if v := viewTrash(d); v.Status != "failed" || v.DBKind != "postgres" || v.Version != "17" || v.Image != "" {
		t.Fatalf("db: %+v", v)
	}
}

func TestCheckPurge(t *testing.T) {
	req := func(id identity, internal bool) context.Context {
		ctx := context.WithValue(context.Background(), idKey{}, id)
		if internal {
			ctx = withInternal(ctx)
		}
		return ctx
	}
	s := &Server{}
	deployer := identity{Name: "d", Role: auth.Deployer, base: auth.Deployer, baseAll: true}
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	bound := identity{Name: "b", Role: auth.Deployer, base: auth.Deployer, baseAll: true, ProjectRoles: map[string]auth.Role{"shop": auth.Admin}}
	for _, c := range []struct {
		id       identity
		internal bool
		purge    bool
		code     int
	}{
		{deployer, false, false, 0},
		{deployer, false, true, 403},
		{deployer, true, true, 0}, // an environment torn down
		{admin, false, true, 0},
		{bound, false, true, 0},
	} {
		r := httptest.NewRequest("DELETE", "/api/apps/shop--prod--web", nil).WithContext(req(c.id, c.internal))
		if code, _ := s.checkPurge(r, "shop--prod--web", c.purge); code != c.code {
			t.Errorf("%s internal=%v purge=%v: %d, want %d", c.id.Name, c.internal, c.purge, code, c.code)
		}
	}
}
