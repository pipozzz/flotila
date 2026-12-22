package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestUpdateEvent(t *testing.T) {
	at := time.Date(2026, 12, 22, 3, 10, 0, 0, time.UTC)
	ok := store.UpdateRun{ID: "u1", From: "16.4", To: "16.6", By: "window", Status: "succeeded", Backup: "shop--production--db-backup", Finished: at}
	e := updateEvent("shop--production--db", "shop", ok)
	if e.Event != "db_updated" || e.Key != "dbupdate/shop--production--db/u1" || e.Project != "shop" || !e.Time.Equal(at) ||
		!strings.Contains(e.Detail, "16.4 to 16.6 in the maintenance window") || !strings.Contains(e.Detail, "pre-update backup") {
		t.Fatalf("%+v", e)
	}
	bad := store.UpdateRun{ID: "u2", From: "16.4", To: "16.6", By: "ann", Status: "failed", Reason: "the deployment failed", Finished: at}
	e = updateEvent("shop--production--db", "shop", bad)
	if e.Event != "db_update_failed" || !strings.Contains(e.Detail, "started by ann") || !strings.Contains(e.Detail, "deployment failed") {
		t.Fatalf("%+v", e)
	}
}

func TestUpdateFinish(t *testing.T) {
	now := time.Now().UTC()
	m := &store.DBUpdate{DB: "x", Running: &store.UpdateRun{ID: "1", To: "16.6", Status: "updating", Started: now.Add(-time.Minute), Owner: "me", LeaseUntil: now}}
	for i := range store.UpdateKeep + 2 {
		m.Runs = append(m.Runs, store.UpdateRun{ID: string(rune('a' + i)), To: "16.5", Status: "failed"})
	}
	m.Finish(now, "failed", "boom")
	if m.Running != nil || len(m.Runs) != store.UpdateKeep || m.Runs[0].ID != "1" || m.Runs[0].Owner != "" || m.Runs[0].Seconds != 60 {
		t.Fatalf("%+v", m.Runs[0])
	}
	// The newest run to a tag decides whether the window tries it again.
	if !m.FailedTo("16.6") || !m.FailedTo("16.5") || m.FailedTo("16.7") {
		t.Fatal("FailedTo")
	}
	m.Runs[0].Status = "succeeded"
	if m.FailedTo("16.6") {
		t.Fatal("FailedTo after a success")
	}
}
