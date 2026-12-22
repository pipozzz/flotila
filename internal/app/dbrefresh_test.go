package app

import (
	"strings"
	"testing"
	"time"
)

func TestRefreshValidate(t *testing.T) {
	base := func(r *DBRefresh) *Database {
		d := &Database{ID: "shop--staging--db", Project: "shop", Environment: "staging", Name: "db", Kind: "postgres", Refresh: r}
		d.normalizeRefresh()
		return d
	}
	ok := []*DBRefresh{
		{From: "shop--production--db"},
		{From: " shop--production--db ", Schedule: " 0  4 * * * ", Mask: true, StopApps: true},
	}
	for _, r := range ok {
		if errs := base(r).validateRefresh(); len(errs) > 0 {
			t.Errorf("%+v: %v", r, errs)
		}
	}
	if d := base(ok[1]); d.Refresh.From != "shop--production--db" || d.Refresh.Schedule != "0 4 * * *" {
		t.Fatalf("normalized: %+v", d.Refresh)
	}
	bad := map[string]*DBRefresh{
		"refresh.from: the source":   {},
		"another database":           {From: "shop--staging--db"},
		"a database of project shop": {From: "blog--production--db"},
		"at most once an hour":       {From: "shop--production--db", Schedule: "*/5 * * * *"},
		"refresh.schedule":           {From: "shop--production--db", Schedule: "nonsense"},
	}
	for want, r := range bad {
		errs := base(r).validateRefresh()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%+v: %v, want %q", r, errs, want)
		}
	}
	d := &Database{ID: "shop--staging--cache", Project: "shop", Kind: "redis", Refresh: &DBRefresh{From: "shop--production--cache", Mask: true}}
	if errs := d.validateRefresh(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "refresh.mask") {
		t.Fatalf("redis mask: %v", errs)
	}
	d = &Database{ID: "shop--staging--q", Project: "shop", Kind: "nats", Refresh: &DBRefresh{From: "shop--production--q"}}
	if errs := d.validateRefresh(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "no backups") {
		t.Fatalf("nats: %v", errs)
	}
}

func TestRefreshDue(t *testing.T) {
	var none *DBRefresh
	now := time.Date(2026, 12, 22, 4, 0, 20, 0, time.UTC)
	if !none.Due(time.Time{}, now).IsZero() || !(&DBRefresh{From: "x"}).Due(time.Time{}, now).IsZero() || none.ScheduleOf() != "" {
		t.Fatal("no schedule is never due")
	}
	r := &DBRefresh{From: "x", Schedule: "0 4 * * *"}
	fire := time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC)
	if got := r.Due(fire.Add(-time.Hour), now); !got.Equal(fire) {
		t.Fatalf("due %v", got)
	}
	if got := r.Due(fire, now); !got.IsZero() {
		t.Fatalf("ran already: %v", got)
	}
	if got := r.Next(now); !got.Equal(fire.Add(24 * time.Hour)) {
		t.Fatalf("next %v", got)
	}
}
