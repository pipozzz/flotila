package store

import (
	"strings"
	"testing"
)

func TestTrashPath(t *testing.T) {
	if p := TrashPath("shop--prod--web"); p != "flotila/trash/shop/prod/web" {
		t.Fatalf("path: %s", p)
	}
	if p := TrashPath("legacy"); p != "" {
		t.Fatalf("legacy: %q", p)
	}
	// The longest names (30 characters each) stay within Nomad's 128.
	seg := strings.Repeat("a", 30)
	if p := TrashPath(seg + "--" + seg + "--" + seg); len(p) > 128 {
		t.Fatalf("%d characters", len(p))
	}
}

func TestTrashEntryDecode(t *testing.T) {
	e := &TrashEntry{ID: "shop--prod--web", Kind: TrashApp, Items: map[string]string{
		"spec": `{"name":"web","project":"shop","environment":"prod","image":"nginx:1.27","services":[{"name":"web","port":80,"domains":["shop.example.com"]}]}`}}
	a, err := e.App()
	if err != nil || a.ID != e.ID || a.Image != "nginx:1.27" || len(a.Services) != 1 {
		t.Fatalf("app: %+v %v", a, err)
	}
	if _, err := e.DB(); err == nil {
		t.Fatal("an app decoded as a database")
	}
	d := &TrashEntry{ID: "shop--prod--pg", Kind: TrashDB, Items: map[string]string{"spec": `{"name":"pg","kind":"postgres","version":"17"}`}}
	db, err := d.DB()
	if err != nil || db.ID != d.ID || db.Kind != "postgres" {
		t.Fatalf("db: %+v %v", db, err)
	}
	if _, err := d.App(); err == nil {
		t.Fatal("a database decoded as an app")
	}
}
