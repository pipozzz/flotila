package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestFreezeNotes(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	now := time.Now().UTC()
	p := &app.Project{Name: "shop", Environments: []string{"prod", "qa"}, Freezes: []app.Freeze{
		{Environments: []string{"prod"}, From: now.Add(-time.Hour), Until: now.Add(time.Hour), Reason: "launch"}}}
	if err := s.store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	pl := &plan{Project: "shop", Changes: []change{{Kind: "project", ID: "shop"}, {Kind: "app", ID: "shop--qa--web"}}}
	if n := s.freezeNotes(pl); len(n) != 0 {
		t.Fatal(n)
	}
	pl.Changes = append(pl.Changes, change{Kind: "app", ID: "shop--prod--web"}, change{Kind: "addon", ID: "shop--prod--db"})
	if n := s.freezeNotes(pl); len(n) != 1 || !strings.Contains(n[0], "environment prod of shop is frozen until") || !strings.Contains(n[0], "launch") {
		t.Fatal(n)
	}
}

func TestOnlyCounts(t *testing.T) {
	for body, want := range map[string]bool{
		`{"services":{"web":{"count":3}}}`:                      true,
		`{"services":{"web":{"count":3},"worker":{"count":0}}}`: true,
		`{"services":{"web":{"count":3,"memory_mb":512}}}`:      false,
		`{"services":{"web":{"count":3},"worker":{"cpu":200}}}`: false,
		`{"services":{"web":{"count":3}},"image":"web:2"}`:      false,
		`{"services":{"web":null}}`:                             false,
		`{"services":{}}`:                                       false,
		`{"image":"web:2"}`:                                     false,
		`{"services":[{"name":"web","count":3}]}`:               false,
		``: false,
	} {
		if got := onlyCounts([]byte(body)); got != want {
			t.Errorf("%s: %v", body, got)
		}
	}
}
