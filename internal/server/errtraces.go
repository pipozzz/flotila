package server

// Error groups from traces: OpenTelemetry SDKs record an exception as a
// span event named "exception" with exception.type, exception.message
// and exception.stacktrace. VictoriaTraces keeps a span's events as
// fields with the event's index last: "event:event_name:0",
// "event:event_time_unix_nano:0", "event:event_attr:exception.type:0".
// The error tracking loop (errors.go) reads the apps' spans with such an
// event since its trace cursor and merges them into the same groups as
// the log lines (source "traces", the trace ID kept for the link).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/errtrack"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	// errTraceBatch: at most this many spans a run (the next run goes on).
	errTraceBatch = 500
	// errTraceEvents: the first events of a span searched for an exception.
	errTraceEvents = 8
)

// errTraceFilter: apps' spans (flotila's resource attributes set) with an
// exception event among their first errTraceEvents events.
var errTraceFilter = func() string {
	ors := make([]string, errTraceEvents)
	for i := range ors {
		ors[i] = logQuote("event:event_name:"+strconv.Itoa(i)) + `:="exception"`
	}
	return fProject + ":* " + fEnvironment + ":* " + fApp + ":* (" + strings.Join(ors, " OR ") + ")"
}()

// traceErrorsOnce reads the new exception events from the trace store;
// ran is false when none runs (nothing to do).
func (s *Server) traceErrorsOnce(ctx context.Context, st *store.ErrorTrackState, now time.Time) (rd *errRead, ran bool, err error) {
	from, to, baseline := errWindow(st.TraceCursor, now)
	if !to.After(from) {
		return nil, true, nil
	}
	q := fmt.Sprintf("%s _time:(%s, %s] | sort by (_time asc) | limit %d", errTraceFilter,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), errTraceBatch)
	rows, err := s.traceQuery(ctx, q)
	var unavailable errUnavailable
	if errors.As(err, &unavailable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, fmt.Errorf("traces: %w", err)
	}
	if len(rows) >= errTraceBatch {
		slog.Warn("error tracking: a full batch of spans with exceptions, catching up", "spans", len(rows))
		if t, err := time.Parse(time.RFC3339Nano, rows[len(rows)-1]["_time"]); err == nil && t.After(from) {
			to = t
		}
	}
	order, events := traceExceptions(rows)
	return &errRead{order: order, events: events, baseline: baseline, commit: func() { st.TraceCursor = to }}, true, nil
}

// traceExceptions turns span rows into error events by app ID, in the
// order the apps first appear: one event per exception event of a span.
func traceExceptions(rows []map[string]string) ([]string, map[string][]*errtrack.Event) {
	var order []string
	events := map[string][]*errtrack.Event{}
	for _, m := range rows {
		p, e, n := m["resource_attr:flotila.project"], m["resource_attr:flotila.environment"], m["resource_attr:flotila.app"]
		if !logFieldRe.MatchString(p) || !logFieldRe.MatchString(e) || !logFieldRe.MatchString(n) {
			continue
		}
		id := app.MakeID(p, e, n)
		tid := strings.ToLower(m["trace_id"])
		if !traceIDRe.MatchString(tid) {
			tid = ""
		}
		spanTime, err := time.Parse(time.RFC3339Nano, m["_time"])
		if err != nil {
			spanTime, _ = nanoTime(m["end_time_unix_nano"])
		}
		var idx []int
		for k, v := range m {
			if i, ok := strings.CutPrefix(k, "event:event_name:"); ok && v == "exception" {
				if n, err := strconv.Atoi(i); err == nil {
					idx = append(idx, n)
				}
			}
		}
		slices.Sort(idx)
		for _, i := range idx {
			suf := ":" + strconv.Itoa(i)
			attr := func(name string) string { return m["event:event_attr:"+name+suf] }
			at, ok := nanoTime(m["event:event_time_unix_nano"+suf])
			if !ok {
				at = spanTime
			}
			if at.IsZero() {
				continue
			}
			svc := m["resource_attr:flotila.service"]
			if !logFieldRe.MatchString(svc) {
				svc = ""
			}
			ev := errtrack.Exception(at.UTC(), svc, tid,
				attr("exception.type"), attr("exception.message"), attr("exception.stacktrace"))
			if _, seen := events[id]; !seen {
				order = append(order, id)
			}
			events[id] = append(events[id], ev)
		}
	}
	return order, events
}
