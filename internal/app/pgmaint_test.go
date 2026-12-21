package app

import (
	"testing"
	"time"
)

func TestMaintenanceValidate(t *testing.T) {
	ok := []string{"0 3 * * *", "0 3 * * 0", "30 */6 * * *", "  0  4 1 * * "}
	for _, s := range ok {
		d := &Database{Kind: "postgres", Maintenance: &DBMaintenance{Schedule: s}}
		d.normalizeMaintenance()
		if errs := d.validateMaintenance(); len(errs) > 0 {
			t.Errorf("%q: %v", s, errs)
		}
	}
	bad := []string{"* * * * *", "*/30 * * * *", "0,30 3 * * *", "nonsense", "61 3 * * *"}
	for _, s := range bad {
		d := &Database{Kind: "postgres", Maintenance: &DBMaintenance{Schedule: s}}
		if errs := d.validateMaintenance(); len(errs) == 0 {
			t.Errorf("%q accepted", s)
		}
	}
	d := &Database{Kind: "mysql", Maintenance: &DBMaintenance{Schedule: "0 3 * * *"}}
	if errs := d.validateMaintenance(); len(errs) == 0 {
		t.Error("mysql accepted")
	}
	d = &Database{Kind: "postgres", Maintenance: &DBMaintenance{Schedule: "  "}}
	d.normalizeMaintenance()
	if d.Maintenance != nil {
		t.Error("an empty schedule is no maintenance")
	}
}

func TestMaintenanceDue(t *testing.T) {
	m := &DBMaintenance{Schedule: "0 3 * * *"}
	now := time.Date(2026, 12, 21, 3, 0, 30, 0, time.UTC)
	fire := time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	if got := m.Due(fire.Add(-time.Hour), now); !got.Equal(fire) {
		t.Fatalf("due %v", got)
	}
	if got := m.Due(fire, now); !got.IsZero() {
		t.Fatalf("ran already: %v", got)
	}
	if got := m.Due(now, now.Add(time.Hour)); !got.IsZero() {
		t.Fatalf("not due: %v", got)
	}
	// Missed while the control plane was down: runs once.
	if got := m.Due(fire.Add(-48*time.Hour), now); !got.Equal(fire) {
		t.Fatalf("missed: %v", got)
	}
	if n := m.Next(now); !n.Equal(fire.Add(24 * time.Hour)) {
		t.Fatalf("next %v", n)
	}
	var none *DBMaintenance
	if !none.Due(time.Time{}, now).IsZero() || !none.Next(now).IsZero() {
		t.Fatal("nil schedule")
	}
}
