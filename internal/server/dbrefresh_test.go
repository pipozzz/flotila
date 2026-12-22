package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestRefreshSourceErr(t *testing.T) {
	d := &app.Database{ID: "shop--staging--db", Project: "shop", Kind: "postgres", Refresh: &app.DBRefresh{From: "shop--production--db", Mask: true}}
	src := &app.Database{ID: "shop--production--db", Project: "shop", Kind: "postgres", Masking: []app.MaskRule{{Table: "users", Column: "email", Rule: "email"}}}
	if err := refreshSourceErr(d, src); err != nil {
		t.Fatal(err)
	}
	for want, mod := range map[string]func(s *app.Database){
		"not in project": func(s *app.Database) { s.Project = "blog" },
		"is mysql":       func(s *app.Database) { s.Kind = "mysql" },
		"no masking":     func(s *app.Database) { s.Masking = nil },
	} {
		s := *src
		mod(&s)
		if err := refreshSourceErr(d, &s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestRefreshEvent(t *testing.T) {
	at := time.Date(2026, 12, 22, 4, 10, 0, 0, time.UTC)
	ok := store.RefreshRun{ID: "r1", Source: "shop--production--db", By: "schedule", Status: "succeeded", Snapshot: "abcd1234",
		SnapshotTime: at.Add(-time.Hour), Masked: 2, Finished: at}
	e := refreshEvent("shop--staging--db", "shop", ok)
	if e.Event != "db_refreshed" || e.Key != "refresh/shop--staging--db/r1" || e.Project != "shop" || !e.Time.Equal(at) ||
		!strings.Contains(e.Detail, "abcd1234") || !strings.Contains(e.Detail, "2 masking rules") || strings.Contains(e.Detail, "started by") {
		t.Fatalf("%+v", e)
	}
	bad := store.RefreshRun{ID: "r2", Source: "shop--production--db", By: "ann", Status: "failed", Reason: "no backup of shop--production--db yet",
		Paused: []string{"shop--staging--web"}, Finished: at}
	e = refreshEvent("shop--staging--db", "shop", bad)
	if e.Event != "db_refresh_failed" || !strings.Contains(e.Detail, "started by ann") || !strings.Contains(e.Detail, "no backup") ||
		!strings.Contains(e.Detail, "shop--staging--web") {
		t.Fatalf("%+v", e)
	}
}

func TestRefreshFinish(t *testing.T) {
	now := time.Now().UTC()
	m := &store.DBRefresh{DB: "x", Running: &store.RefreshRun{ID: "1", Status: "restoring", Started: now.Add(-time.Minute), Owner: "me", LeaseUntil: now}}
	for i := range store.RefreshKeep + 2 {
		m.Runs = append(m.Runs, store.RefreshRun{ID: string(rune('a' + i))})
	}
	m.Finish(now, "succeeded", "")
	if m.Running != nil || len(m.Runs) != store.RefreshKeep || m.Runs[0].ID != "1" || m.Runs[0].Status != "succeeded" ||
		m.Runs[0].Owner != "" || m.Runs[0].Seconds != 60 {
		t.Fatalf("%+v", m.Runs[0])
	}
}
