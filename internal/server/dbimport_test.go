package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestImportEvent(t *testing.T) {
	at := time.Date(2026, 12, 22, 4, 10, 0, 0, time.UTC)
	ok := store.ImportRun{ID: "i1", Source: "postgres://u:***@old.example.com/shop", By: "ann", Status: "succeeded", Finished: at,
		Tables: []app.TableCheck{{Name: "public.a", Source: 1, Target: 1}, {Name: "public.b", Source: 2, Target: 3}}, Mismatched: 1}
	e := importEvent("shop--staging--db", "shop", ok)
	if e.Event != "db_imported" || e.Key != "import/shop--staging--db/i1" || e.Project != "shop" || !e.Time.Equal(at) ||
		!strings.Contains(e.Detail, "2 tables") || !strings.Contains(e.Detail, "1 with other row counts") {
		t.Fatalf("%+v", e)
	}
	bad := ok
	bad.Status, bad.Reason = "failed", "dumping the source failed: connection refused"
	if e := importEvent("shop--staging--db", "shop", bad); e.Event != "db_import_failed" || !strings.Contains(e.Detail, "connection refused") || !strings.Contains(e.Detail, "started by ann") {
		t.Fatalf("%+v", e)
	}
	bad.Status, bad.Reason = "cancelled", "cancelled by bob"
	if e := importEvent("shop--staging--db", "shop", bad); e.Event != "db_import_failed" || !strings.Contains(e.Detail, "was cancelled by bob") {
		t.Fatalf("%+v", e)
	}
}

func TestImportFinish(t *testing.T) {
	now := time.Now().UTC()
	m := &store.DBImports{DB: "x", Running: &store.ImportRun{ID: "1", Status: "importing", Started: now.Add(-time.Minute), Owner: "me", LeaseUntil: now}}
	for i := range store.ImportKeep + 2 {
		m.Runs = append(m.Runs, store.ImportRun{ID: string(rune('a' + i))})
	}
	m.Finish(now, "failed", "x")
	if m.Running != nil || len(m.Runs) != store.ImportKeep || m.Runs[0].ID != "1" || m.Runs[0].Status != "failed" || m.Runs[0].Owner != "" || m.Runs[0].Seconds != 60 {
		t.Fatalf("%+v", m.Runs[0])
	}
}
