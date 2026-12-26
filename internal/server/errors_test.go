package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/errtrack"
	"github.com/pipozzz/flotila/internal/store"
)

func TestErrorGroupMerge(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	line := func(at time.Time, msg string) errtrack.Line {
		return errtrack.Line{Time: at, Msg: msg, Stream: "stderr", Level: "error", Service: "web", Alloc: "a1", Task: "app"}
	}
	aggs := aggregateErrors(errtrack.Join([]errtrack.Line{
		line(now.Add(-2*time.Hour), "TypeError: x is undefined"),
		line(now.Add(-2*time.Hour+time.Millisecond), "    at load (/app/a.js:1:2)"),
		line(now.Add(-time.Minute), "TypeError: y is undefined"),
		line(now.Add(-time.Minute+time.Millisecond), "    at load (/app/a.js:9:2)"),
		line(now.Add(-30*time.Second), "ERROR token=s3cret refused"),
	}))
	if len(aggs) != 2 {
		t.Fatalf("groups: %d", len(aggs))
	}
	var te, generic *errAgg
	for _, a := range aggs {
		if a.sum.Type == "TypeError" {
			te = a
		} else {
			generic = a
		}
	}
	if te == nil || generic == nil || te.n != 2 || len(te.hours) != 2 {
		t.Fatalf("aggregates: %+v %+v", te, generic)
	}
	mask := func(s string) string { return strings.ReplaceAll(s, "s3cret", "*****") }

	g, became := mergeErrorGroup(nil, "p--e--api", te.sum.Fingerprint, te, mask, now)
	if !became || g.Status != "open" || g.Count != 2 || !g.NewAt.Equal(now.Add(-2*time.Hour)) || g.Culprit != "load" ||
		!strings.Contains(g.Sample, "y is undefined") || g.Title != "TypeError: x is undefined" {
		t.Fatalf("new group: %+v", g)
	}
	gg, _ := mergeErrorGroup(nil, "p--e--api", generic.sum.Fingerprint, generic, mask, now)
	if strings.Contains(gg.Title+gg.Sample, "s3cret") {
		t.Fatalf("not masked: %+v", gg)
	}

	// Seen again while open: counted, not new.
	g2, became := mergeErrorGroup(g, g.App, g.ID, te, mask, now)
	if became || g2.Count != 4 || g.Count != 2 {
		t.Fatalf("again: %+v (old %d)", g2, g.Count)
	}
	// Resolved, then seen after: a regression.
	g2.Status, g2.StatusAt = "resolved", now.Add(-10*time.Minute)
	g3, became := mergeErrorGroup(g2, g.App, g.ID, te, mask, now)
	if !became || !g3.Regression || g3.Regressions != 1 || g3.Status != "open" {
		t.Fatalf("regression: %+v", g3)
	}
	// Resolved after the occurrences read: not a regression.
	g3.Status, g3.StatusAt = "resolved", now
	if g4, became := mergeErrorGroup(g3, g.App, g.ID, te, mask, now); became || g4.Status != "resolved" {
		t.Fatalf("resolved later: %+v", g4)
	}
	// Ignored: never new.
	g3.Status = "ignored"
	if _, became := mergeErrorGroup(g3, g.App, g.ID, te, mask, now.Add(time.Hour)); became {
		t.Fatal("ignored came back as new")
	}
	// Hours older than 7 days are dropped.
	old := *g
	old.Hours = map[int64]int64{now.Unix()/3600 - 200: 5}
	if g5, _ := mergeErrorGroup(&old, g.App, g.ID, te, mask, now); len(g5.Hours) != 2 {
		t.Fatalf("hours: %v", g5.Hours)
	}

	v := errorView(g, false, now)
	if v.Sample != "" || g.Sample == "" || len(v.Hourly) != store.ErrorHoursKeep || v.Hourly[store.ErrorHoursKeep-2] != 1 ||
		v.Hourly[store.ErrorHoursKeep-3] != 1 || !v.New {
		t.Fatalf("view: %+v", v)
	}
	if !strings.Contains(v.LogsURL, "app=api") || !strings.Contains(v.LogsURL, "q=TypeError") || !strings.Contains(v.LogsURL, "service=web") {
		t.Fatalf("logs link: %s", v.LogsURL)
	}
}

func TestPruneRecent(t *testing.T) {
	now := time.Now()
	rs := pruneRecent([]store.ErrorRecent{{App: "a", At: now.Add(-25 * time.Hour)}, {App: "b", At: now.Add(-time.Hour)}}, now)
	if len(rs) != 1 || rs[0].App != "b" {
		t.Fatalf("%v", rs)
	}
}

func TestErrCut(t *testing.T) {
	from := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Minute)
	ev := func(start, last time.Duration) *errtrack.Event {
		return &errtrack.Event{Time: from.Add(start), Last: from.Add(last)}
	}
	if c := errCut(map[string][]*errtrack.Event{"a": {ev(time.Second, 2*time.Second)}}, from, to); !c.Equal(to) {
		t.Fatalf("nothing open: %v", c)
	}
	// A trace still going at the end is read again next run, whole.
	c := errCut(map[string][]*errtrack.Event{"a": {ev(time.Second, 2*time.Second)}, "b": {ev(50*time.Second, 59*time.Second)}}, from, to)
	if !c.Equal(from.Add(50*time.Second - time.Nanosecond)) {
		t.Fatalf("open trace: %v", c)
	}
	// Never at or before from: a run always moves on.
	if c := errCut(map[string][]*errtrack.Event{"a": {ev(0, 59500*time.Millisecond)}}, from, to); !c.Equal(to) {
		t.Fatalf("stuck: %v", c)
	}
}

func TestTraceExceptions(t *testing.T) {
	rows := []map[string]string{
		{ // a Python exception on a span of shop/prod/api
			"_time": "2026-12-26T10:00:01Z", "trace_id": "0af7651916cd43dd8448eb211c80319c", "name": "GET /orders",
			"resource_attr:flotila.project": "shop", "resource_attr:flotila.environment": "prod", "resource_attr:flotila.app": "api",
			"resource_attr:flotila.service":           "web",
			"event:event_name:0":                      "log",
			"event:event_name:1":                      "exception",
			"event:event_time_unix_nano:1":            "1798279200500000000",
			"event:event_attr:exception.type:1":       "ValueError",
			"event:event_attr:exception.message:1":    "bad id 42 token=s3cret",
			"event:event_attr:exception.stacktrace:1": "Traceback (most recent call last):\n  File \"/app/orders.py\", line 3, in load\nValueError: bad id 42 token=s3cret",
		},
		{ // two exceptions on one span, no event time
			"_time": "2026-12-26T10:00:02Z", "trace_id": "1af7651916cd43dd8448eb211c80319c",
			"resource_attr:flotila.project": "shop", "resource_attr:flotila.environment": "prod", "resource_attr:flotila.app": "worker",
			"resource_attr:flotila.service":     "worker",
			"event:event_name:0":                "exception",
			"event:event_attr:exception.type:0": "TimeoutError",
			"event:event_name:2":                "exception",
			"event:event_attr:exception.type:2": "ConnectionError", "event:event_attr:exception.message:2": "refused",
		},
		{"_time": "2026-12-26T10:00:03Z", "resource_attr:flotila.project": "Bad Name", "resource_attr:flotila.environment": "prod",
			"resource_attr:flotila.app": "x", "event:event_name:0": "exception"},
	}
	order, evs := traceExceptions(rows)
	if len(order) != 2 || order[0] != "shop--prod--api" || order[1] != "shop--prod--worker" {
		t.Fatalf("order: %v", order)
	}
	api := evs["shop--prod--api"]
	if len(api) != 1 || api[0].Service != "web" || api[0].TraceID != "0af7651916cd43dd8448eb211c80319c" ||
		!api[0].Time.Equal(time.Unix(0, 1798279200500000000)) || api[0].Source != "traces" {
		t.Fatalf("api: %+v", api)
	}
	w := evs["shop--prod--worker"]
	if len(w) != 2 || w[0].Type != "TimeoutError" || w[1].Type != "ConnectionError" || !w[0].Time.Equal(time.Date(2026, 12, 26, 10, 0, 2, 0, time.UTC)) {
		t.Fatalf("worker: %+v", w)
	}

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	aggs := aggregateErrors(api)
	if len(aggs) != 1 {
		t.Fatalf("aggs: %d", len(aggs))
	}
	mask := func(s string) string { return strings.ReplaceAll(s, "s3cret", "*****") }
	for fp, ag := range aggs {
		g, became := mergeErrorGroup(nil, "shop--prod--api", fp, ag, mask, now)
		if !became || g.Type != "ValueError" || g.Culprit != "app/orders.py in load" || g.SampleTrace != "0af7651916cd43dd8448eb211c80319c" ||
			strings.Contains(g.Title+g.Sample, "s3cret") || len(g.Sources) != 1 || g.Sources[0] != "traces" {
			t.Fatalf("group: %+v", g)
		}
		if v := errorView(g, false, now); v.TraceURL != "#/traces?trace=0af7651916cd43dd8448eb211c80319c" {
			t.Fatalf("view: %+v", v)
		}
		// An older group (no sources: the logs) seen in a trace.
		old := *g
		old.Sources = nil
		g2, _ := mergeErrorGroup(&old, old.App, fp, ag, mask, now)
		if strings.Join(g2.Sources, ",") != "logs,traces" {
			t.Fatalf("sources: %v", g2.Sources)
		}
	}
	if v := errorView(&store.ErrorGroup{App: "a--b--c"}, false, now); len(v.Sources) != 1 || v.Sources[0] != "logs" {
		t.Fatalf("default source: %v", v.Sources)
	}
}
