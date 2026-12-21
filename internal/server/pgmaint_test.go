package server

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestMaintPlan(t *testing.T) {
	for _, c := range []struct {
		req                 maintRequest
		stmt, target, kinds string
	}{
		{maintRequest{Action: "vacuum"}, "VACUUM (ANALYZE)", "", ""},
		{maintRequest{Action: "analyze"}, "ANALYZE", "", ""},
		{maintRequest{Action: "vacuum", Table: "items"}, `VACUUM (ANALYZE) "public"."items"`, "public.items", "rmp"},
		{maintRequest{Action: "analyze", Schema: "shop", Table: "Order Lines"}, `ANALYZE "shop"."Order Lines"`, "shop.Order Lines", "rmp"},
		{maintRequest{Action: "vacuum", Schema: `we"ird`, Table: `a"b`}, `VACUUM (ANALYZE) "we""ird"."a""b"`, `we"ird.a"b`, "rmp"},
		{maintRequest{Action: "reindex", Index: "items_name"}, `REINDEX INDEX CONCURRENTLY "public"."items_name"`, "public.items_name", "iI"},
	} {
		stmt, target, kinds, err := maintPlan(c.req)
		if err != nil || stmt != c.stmt || target != c.target || kinds != c.kinds {
			t.Errorf("%+v: %q %q %q %v", c.req, stmt, target, kinds, err)
		}
	}
	for _, req := range []maintRequest{
		{Action: "drop"},
		{Action: "reindex"},
		{Action: "reindex", Table: "items"},
		{Action: "vacuum", Index: "items_name"},
		{Action: "vacuum", Schema: "public"},
		{Action: "vacuum", Schema: "pg_catalog", Table: "pg_class"},
		{Action: "vacuum", Schema: "information_schema", Table: "x"},
		{Action: "vacuum", Table: `a\b`},
		{Action: "vacuum", Table: "a\nb"},
		{Action: "vacuum", Table: strings.Repeat("x", 64)},
	} {
		if _, _, _, err := maintPlan(req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
}

func TestMaintQuoting(t *testing.T) {
	if q := relkindQuery("pub'lic", "it's"); !strings.Contains(q, "n.nspname = 'pub''lic' AND c.relname = 'it''s'") {
		t.Fatal(q)
	}
	cmd := maintCmd(&app.Database{Kind: "postgres", Name: "shop-db"}, "VACUUM (ANALYZE)")
	// Each statement its own -c (outside a transaction), the timeout first.
	if i := slices.Index(cmd, "-c"); i < 0 || cmd[i+1] != "SET statement_timeout = '7200s'" || cmd[len(cmd)-1] != "VACUUM (ANALYZE)" || cmd[len(cmd)-2] != "-c" {
		t.Fatal(cmd)
	}
	if !slices.Contains(cmd, "dbname='shop-db' application_name=flotila-maintenance") || slices.Contains(cmd, "-1") {
		t.Fatal(cmd)
	}
}

func TestMaintFinish(t *testing.T) {
	now := time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	m := &store.DBMaint{DB: "db"}
	for i := range store.MaintKeep + 3 {
		m.Running = &store.MaintRun{ID: string(rune('a' + i)), Status: "running", Started: now, Owner: "r", LeaseUntil: now.Add(time.Minute)}
		var err error
		if i%2 == 0 {
			err = errors.New("boom")
		}
		m.Finish(now.Add(1500*time.Millisecond), err)
	}
	if m.Running != nil || len(m.Runs) != store.MaintKeep {
		t.Fatalf("%+v", m)
	}
	last := m.Runs[0]
	if last.Status != "failed" || last.Error != "boom" || last.Seconds != 1.5 || last.Owner != "" || !last.LeaseUntil.IsZero() {
		t.Fatalf("%+v", last)
	}
	if m.Runs[1].Status != "succeeded" || m.Runs[1].Error != "" {
		t.Fatalf("%+v", m.Runs[1])
	}
}

func TestWraparound(t *testing.T) {
	now := time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	recs := []*store.DBMaint{
		{DB: "shop--prod--db", XIDAge: 1_200_000_000, Measured: now.Add(-5 * time.Minute)}, // 55.9%
		{DB: "shop--prod--old", XIDAge: 1_900_000_000, Measured: now.Add(-2 * time.Hour)},  // stale
		{DB: "blog--prod--db", XIDAge: 10_000_000, Measured: now.Add(-time.Minute)},        // fine
		{DB: "gone", XIDAge: 2_000_000, Measured: now},                                     // not a database
		{DB: "shop--prod--new"}, // never measured
	}
	refs := map[string]workloadRef{"shop--prod--db": {"shop", "prod", "db"}, "shop--prod--old": {"shop", "prod", "old"},
		"blog--prod--db": {"blog", "prod", "db"}, "shop--prod--new": {"shop", "prod", "new"}}
	obs := wraparoundObservations(recs, refs, now)
	if len(obs) != 2 {
		t.Fatalf("%+v", obs)
	}
	rules := builtinRules()
	cs := conditions(rules, obs)
	if len(cs) != 1 || cs[0].Key != "db_wraparound/shop--prod--db" || cs[0].Project != "shop" || !strings.Contains(cs[0].Detail, "1200 million") ||
		!strings.Contains(cs[0].Detail, "55.9%") {
		t.Fatalf("%+v", cs)
	}

	c := wraparoundCheck(recs, now)
	if c.Status != "warn" || len(c.Items) != 1 || !strings.Contains(c.Finding, "shop--prod--db (55.9%)") {
		t.Fatalf("%+v", c)
	}
	recs[3].XIDAge = 1_700_000_000
	if c := wraparoundCheck(recs, now); c.Status != "fail" || !strings.Contains(c.Finding, "gone (79.2%)") {
		t.Fatalf("%+v", c)
	}
	if c := wraparoundCheck(recs[2:3], now); c.Status != "ok" || !strings.Contains(c.Finding, "1 postgres database(s)") {
		t.Fatalf("%+v", c)
	}
	if c := wraparoundCheck(nil, now); c.Status != "ok" {
		t.Fatalf("%+v", c)
	}
}
