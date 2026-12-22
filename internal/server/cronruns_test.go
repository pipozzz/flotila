package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCronObservations(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 7, 0, 0, time.UTC)
	a := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "busybox:1.37"}
	c := app.Cron{Name: "sync", Schedule: "0 * * * *", MaxDuration: "10m", Grace: "5m"}
	registered := now.Add(-48 * time.Hour)
	kinds := func(obs []observation) string {
		var k []string
		for _, o := range obs {
			k = append(k, o.kind)
			if o.target != "shop--prod--web--cron-sync" || o.project != "shop" || o.ws != "web" {
				t.Fatalf("observation %+v", o)
			}
			if o.detail(0) == "" {
				t.Fatal("no detail")
			}
		}
		return strings.Join(k, ",")
	}
	hist := func(runs ...store.CronRun) *store.CronHistory {
		return &store.CronHistory{Since: now.Add(-24 * time.Hour), Runs: runs}
	}
	ok := store.CronRun{ID: "r1", Started: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), Finished: time.Date(2026, 12, 22, 12, 1, 0, 0, time.UTC), Status: "succeeded"}
	cases := []struct {
		name string
		c    app.Cron
		h    *store.CronHistory
		now  time.Time
		want string
	}{
		{"on time", c, hist(ok), now, ""},
		{"slow finished", c, hist(store.CronRun{ID: "r1", Started: ok.Started, Finished: ok.Started.Add(11 * time.Minute), Status: "succeeded"}), now.Add(10 * time.Minute), "cron_slow"},
		{"slow running", c, hist(store.CronRun{ID: "r1", Started: ok.Started, Status: "running"}), now.Add(5 * time.Minute), "cron_slow"},
		{"running within", c, hist(store.CronRun{ID: "r1", Started: ok.Started, Status: "running"}), now, ""},
		{"next due, within grace", c, hist(ok), time.Date(2026, 12, 22, 13, 4, 0, 0, time.UTC), ""},
		{"missed", c, hist(ok), time.Date(2026, 12, 22, 13, 6, 0, 0, time.UTC), "cron_missed"},
		{"no runs ever", c, hist(), now, "cron_missed"},
		{"suspended", app.Cron{Name: "sync", Schedule: "0 * * * *", Grace: "5m", Suspended: true}, hist(), now, ""},
		{"not seen yet", c, &store.CronHistory{}, now, ""},
		{"no bounds", app.Cron{Name: "sync", Schedule: "0 * * * *"}, hist(), now, ""},
	}
	for _, tc := range cases {
		if got := kinds(cronObservations(a, tc.c, tc.h, registered, tc.now)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// A registration (a resume, a new image) restarts the clock.
	if got := kinds(cronObservations(a, c, hist(), now.Add(-3*time.Minute), now)); got != "" {
		t.Errorf("registered just now: %q", got)
	}
}

func TestMergeCronRuns(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	h := &store.CronHistory{Runs: []store.CronRun{
		{ID: "b", Started: now.Add(-time.Hour), Status: "running"},
		{ID: "a", Started: now.Add(-2 * time.Hour), Status: "failed", Log: "boom"},
		{ID: "gone", Started: now.Add(-40 * 24 * time.Hour), Status: "succeeded"},
	}}
	live := []store.CronRun{
		{ID: "c", Started: now, Status: "running"},
		{ID: "b", Started: now.Add(-time.Hour), Status: "succeeded"},
		{ID: "a", Started: now.Add(-2 * time.Hour), Status: "failed"},
	}
	got := mergeCronRuns(live, h, now)
	if len(got) != 3 || got[0].ID != "c" || got[1].Status != "succeeded" || got[2].Log != "boom" {
		t.Fatalf("%+v", got)
	}
	st := statsOf([]store.CronRun{
		{Status: "succeeded", Started: now, Finished: now.Add(time.Minute)},
		{Status: "failed", Started: now, Finished: now.Add(3 * time.Minute)},
		{Status: "running", Started: now},
	}, 2*time.Minute)
	if st.Runs != 3 || st.Succeeded != 1 || st.Failed != 1 || st.Slow != 1 || st.AvgSecs != 120 || st.MaxSecs != 180 {
		t.Fatalf("%+v", st)
	}
}

func TestTailLines(t *testing.T) {
	if got := tailLines("partial\na\nb\nc\n", 2, true); got != "b\nc" {
		t.Fatalf("%q", got)
	}
	if got := tailLines("one\ntwo\n", 10, true); got != "two" {
		t.Fatalf("%q", got)
	}
	if got := tailLines("one\ntwo\n", 10, false); got != "one\ntwo" {
		t.Fatalf("%q", got)
	}
}

func TestLogPending(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		r    store.CronRun
		want bool
	}{
		{store.CronRun{Status: "failed", Finished: now.Add(-time.Minute)}, true},
		{store.CronRun{Status: "failed", Finished: now.Add(-3 * time.Minute)}, false},
		{store.CronRun{Status: "failed", Finished: now.Add(-time.Minute), Log: "x"}, false},
		{store.CronRun{Status: "lost"}, false},
	} {
		if got := logPending(&c.r, now); got != c.want {
			t.Errorf("%+v: %v", c.r, got)
		}
	}
}
