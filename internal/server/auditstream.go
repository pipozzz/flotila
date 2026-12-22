package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Audit log streaming: the event log (audit and the other events, by
// type) sent to cluster-wide sinks: syslog (RFC 5424 over TLS or TCP), an
// S3-compatible bucket (JSON lines objects per hour) or an HTTP endpoint
// (NDJSON batches). Admin only. One replica streams (a lease); each sink
// has a cursor in flotila/audit-stream/state/<sink> that moves only after
// the sink accepted a batch: at-least-once (a replica that dies between
// the send and the cursor's write sends that batch again; S3 objects are
// named by their first event, so the retry overwrites the same object).
// The stream reads the stored log and never sits in the way of a write:
// a sink that is down only falls behind (lag, audit_stream_failed), and
// events that leave the log (it keeps 10,000) before they were sent are
// counted as lost.

const (
	auditStreamLease  = 60 * time.Second
	auditRoundBudget  = 30 * time.Second // per sink and round, below the lease
	auditParallel     = 4
	auditAlertAfter   = 3 // consecutive failures before audit_stream_failed
	auditSyslogBatch  = 200
	auditS3Batch      = 1000
	auditTestS3Object = "flotila-test.jsonl"
)

// auditBackoff is the wait after the n-th consecutive failure. A sink is
// tried for as long as it exists: audit events are never given up.
func auditBackoff(n int) time.Duration {
	steps := []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	return steps[min(max(n, 1), len(steps))-1]
}

func auditBatchSize(k *store.AuditSink) int {
	switch k.Kind {
	case auditS3:
		return auditS3Batch
	case auditHTTP:
		return max(k.BatchSize, 1)
	}
	return auditSyslogBatch
}

func auditKeep(k *store.AuditSink) func(*store.Event) bool {
	return func(e *store.Event) bool { return len(k.Types) == 0 || slices.Contains(k.Types, e.Type) }
}

// auditBatch decides what to send of the events read after the cursor
// (next: the last event looked at; full: the read hit the batch size).
// An S3 batch stays in the hour of its first event and waits up to the
// sink's interval to collect more; other sinks send what there is.
func auditBatch(k *store.AuditSink, evs []store.Event, next uint64, full bool, now time.Time) (send []store.Event, cursor uint64, wait bool) {
	if len(evs) == 0 || k.Kind != auditS3 {
		return evs, next, false
	}
	hour := evs[0].Time.UTC().Truncate(time.Hour)
	for i, e := range evs {
		if !e.Time.UTC().Truncate(time.Hour).Equal(hour) {
			return evs[:i], evs[i-1].Seq, false
		}
	}
	if !full && now.Sub(evs[0].Time) < time.Duration(k.Interval)*time.Second {
		return nil, 0, true
	}
	return evs, next, false
}

// ---------- API ----------

// auditSinkView is a sink as the API shows it: which credentials are set,
// never their values, and where it is.
type auditSinkView struct {
	store.AuditSink
	HasClientKey bool     `json:"has_client_key"`
	HasAccessKey bool     `json:"has_access_key"`
	HasSecretKey bool     `json:"has_secret_key"`
	HeaderNames  []string `json:"header_names"`
	// Insecure: plain TCP or http: events cross the network unencrypted.
	Insecure bool           `json:"insecure"`
	State    auditStateView `json:"state"`
}

type auditStateView struct {
	*store.AuditStreamState
	Failing bool `json:"failing"`
	// LagEvents: events in the log after the cursor (filtered ones too);
	// LagSeconds: the age of the oldest event waiting to be sent.
	LagEvents  uint64 `json:"lag_events"`
	LagSeconds int64  `json:"lag_seconds"`
}

func newAuditSinkView(k *store.AuditSink, sec *store.AuditSinkSecrets, st *store.AuditStreamState) auditSinkView {
	v := auditSinkView{AuditSink: *k, HeaderNames: []string{}}
	if v.Types == nil {
		v.Types = []string{}
	}
	if sec != nil {
		v.HasClientKey, v.HasAccessKey, v.HasSecretKey = sec.ClientKey != "", sec.AccessKey != "", sec.SecretKey != ""
		for n := range sec.Headers {
			v.HeaderNames = append(v.HeaderNames, n)
		}
		sort.Strings(v.HeaderNames)
	}
	v.Insecure = (k.Kind == auditSyslog && k.Transport == "tcp") ||
		(k.Kind == auditHTTP && strings.HasPrefix(k.URL, "http:")) || (k.Kind == auditS3 && strings.HasPrefix(k.Endpoint, "http:"))
	if st == nil {
		st = &store.AuditStreamState{}
	}
	v.State = auditStateView{AuditStreamState: st, Failing: !st.FailingSince.IsZero()}
	return v
}

// withLag fills the lag of a view.
func (s *Server) withLag(v *auditSinkView, latest uint64, now time.Time) {
	st := v.State.AuditStreamState
	if latest > st.Cursor {
		v.State.LagEvents = latest - st.Cursor
		if evs, _, err := s.store.EventsAfter(st.Cursor, 1, auditKeep(&v.AuditSink)); err == nil && len(evs) > 0 {
			v.State.LagSeconds = max(0, int64(now.Sub(evs[0].Time).Seconds()))
		}
	}
}

// listAuditSinks: GET /api/audit-stream (admin).
func (s *Server) listAuditSinks(w http.ResponseWriter, r *http.Request) {
	ks, secs, err := s.store.ListAuditSinks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	latest, err := s.store.LatestEventSeq()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	out := []auditSinkView{}
	for i, k := range ks {
		st, _, err := s.store.AuditState(k.Name)
		if err != nil {
			st = &store.AuditStreamState{LastError: err.Error()}
		}
		v := newAuditSinkView(k, secs[i], st)
		s.withLag(&v, latest, now)
		out = append(out, v)
	}
	writeJSON(w, map[string]any{"sinks": out, "latest": latest})
}

func (s *Server) loadAuditSink(w http.ResponseWriter, r *http.Request) (*store.AuditSink, *store.AuditSinkSecrets, bool) {
	if !chanNameRe.MatchString(r.PathValue("name")) {
		httpErr(w, 404, fmt.Errorf("audit sink %q not found", r.PathValue("name")))
		return nil, nil, false
	}
	k, sec, _, err := s.store.GetAuditSink(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("audit sink %q not found", r.PathValue("name")))
		return nil, nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, nil, false
	}
	return k, sec, true
}

// getAuditSink: GET /api/audit-stream/sinks/{name} (admin).
func (s *Server) getAuditSink(w http.ResponseWriter, r *http.Request) {
	k, sec, ok := s.loadAuditSink(w, r)
	if !ok {
		return
	}
	st, _, err := s.store.AuditState(k.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := newAuditSinkView(k, sec, st)
	if latest, err := s.store.LatestEventSeq(); err == nil {
		s.withLag(&v, latest, time.Now().UTC())
	}
	writeJSON(w, v)
}

// auditSinkBody is a PUT: the sink plus its write-only credentials
// (omitted: kept while the kind stays; "" removes one).
type auditSinkBody struct {
	store.AuditSink
	ClientKey *string            `json:"client_key"`
	AccessKey *string            `json:"access_key"`
	SecretKey *string            `json:"secret_key"`
	Headers   *map[string]string `json:"headers"`
	Start     string             `json:"start"` // creation: now (default) | oldest
}

// mergeAuditSecrets: the stored credentials (same kind only) with the
// body's changes. headers replaces the set; an empty value keeps the
// stored value of that header.
func mergeAuditSecrets(old *store.AuditSinkSecrets, sameKind bool, in *auditSinkBody) *store.AuditSinkSecrets {
	out := &store.AuditSinkSecrets{}
	if sameKind && old != nil {
		*out = *old
		out.Headers = nil
		if old.Headers != nil {
			out.Headers = map[string]string{}
			for n, v := range old.Headers {
				out.Headers[n] = v
			}
		}
	}
	if in.ClientKey != nil {
		out.ClientKey = *in.ClientKey
	}
	if in.AccessKey != nil {
		out.AccessKey = *in.AccessKey
	}
	if in.SecretKey != nil {
		out.SecretKey = *in.SecretKey
	}
	if in.Headers != nil {
		hs := map[string]string{}
		for n, v := range *in.Headers {
			if v == "" && out.Headers != nil {
				v = out.Headers[http.CanonicalHeaderKey(n)]
			}
			hs[n] = v
		}
		out.Headers = hs
	}
	return out
}

// auditOrigin is scheme://host:port of a URL, lowercase ("" when it
// does not parse).
func auditOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// auditHeadersKept: whether a PUT keeps a stored header's value (headers
// omitted, or one sent with an empty value).
func auditHeadersKept(old *store.AuditSinkSecrets, in *auditSinkBody) bool {
	if old == nil || len(old.Headers) == 0 {
		return false
	}
	if in.Headers == nil {
		return true
	}
	for n, v := range *in.Headers {
		if _, ok := old.Headers[http.CanonicalHeaderKey(n)]; ok && v == "" {
			return true
		}
	}
	return false
}

// putAuditSink: PUT /api/audit-stream/sinks/{name} (admin). A new sink
// starts with the events from now on (start "oldest": every event the log
// still keeps).
func (s *Server) putAuditSink(w http.ResponseWriter, r *http.Request) {
	var in auditSinkBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := r.PathValue("name")
	if !chanNameRe.MatchString(name) || strings.Contains(name, "--") {
		httpErr(w, 422, errors.New("name: lowercase letters, digits and single dashes, up to 31, starting with a letter"))
		return
	}
	old, oldSec, idx, err := s.store.GetAuditSink(name)
	created := errors.Is(err, store.ErrNotFound)
	if err != nil && !created {
		httpErr(w, 500, err)
		return
	}
	k := in.AuditSink
	k.Name = name
	now, by := time.Now().UTC(), who(r).Name
	if created {
		k.By, k.Created = by, now
	} else {
		k.By, k.Created = old.By, old.Created
	}
	k.UpdatedBy, k.Updated = by, now
	if old != nil && old.Kind == auditHTTP && k.Kind == auditHTTP && auditOrigin(old.URL) != auditOrigin(k.URL) && auditHeadersKept(oldSec, &in) {
		// A stored header (a token) only goes where it was set for: an
		// admin cannot read it, nor send it elsewhere to read it there.
		httpErr(w, 422, errors.New("headers: the URL's scheme, host or port changed: enter the values of the stored headers again"))
		return
	}
	sec := mergeAuditSecrets(oldSec, old != nil && old.Kind == k.Kind, &in)
	if err := checkAuditSink(&k, sec); err != nil {
		httpErr(w, 422, err)
		return
	}
	if in.Start != "" && in.Start != "now" && in.Start != "oldest" {
		httpErr(w, 422, errors.New("start: now or oldest"))
		return
	}
	var st *store.AuditStreamState
	if created {
		var cursor uint64
		if in.Start == "oldest" {
			o, err := s.store.OldestEventSeq()
			if err != nil {
				httpErr(w, 500, err)
				return
			}
			cursor = o - 1
		} else if cursor, err = s.store.LatestEventSeq(); err != nil {
			httpErr(w, 500, err)
			return
		}
		st = &store.AuditStreamState{Cursor: cursor}
		// A state left from a sink of this name deleted meanwhile is replaced.
		_, sidx, err := s.store.AuditState(name)
		if err == nil {
			err = s.store.PutAuditState(name, st, sidx)
		}
		if err != nil {
			httpErr(w, 500, err)
			return
		}
	} else if st, _, err = s.store.AuditState(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.PutAuditSink(&k, sec, idx); errors.Is(err, store.ErrConflict) {
		httpErr(w, 409, errors.New("the sink changed meanwhile: reload and try again"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := newAuditSinkView(&k, sec, st)
	if created {
		w.WriteHeader(http.StatusCreated)
	}
	writeJSON(w, v)
}

// deleteAuditSink: DELETE /api/audit-stream/sinks/{name} (admin).
func (s *Server) deleteAuditSink(w http.ResponseWriter, r *http.Request) {
	k, _, ok := s.loadAuditSink(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteAuditSink(k.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testAuditSink: POST /api/audit-stream/sinks/{name}/test (admin) sends a
// "test" event (seq 0, outside the chain) now; S3 writes it to
// <prefix>flotila-test.jsonl. The cursor does not move.
func (s *Server) testAuditSink(w http.ResponseWriter, r *http.Request) {
	k, sec, ok := s.loadAuditSink(w, r)
	if !ok {
		return
	}
	e := store.Event{Time: time.Now().UTC(), Type: "test", Name: k.Name, User: who(r).Name, Detail: "a test delivery from flotila"}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), auditSendTimeout)
	defer cancel()
	var err error
	if k.Kind == auditS3 {
		err = sendAuditS3(ctx, k, sec, []store.Event{e}, k.Prefix+auditTestS3Object)
	} else {
		err = sendAudit(ctx, k, sec, []store.Event{e})
	}
	out := map[string]any{"ok": err == nil, "duration_ms": time.Since(start).Milliseconds()}
	if err != nil {
		out["error"] = clipStr(err.Error(), 300)
	}
	writeJSON(w, out)
}

// ---------- the loop ----------

// AuditStream sends the event log to the sinks; one replica at a time.
func (s *Server) AuditStream(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("audit-stream", func() { s.auditStreamOnce(ctx) })
		}
	}
}

func (s *Server) auditStreamOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	now := time.Now().UTC()
	if held, err := s.store.TakeAuditStreamLease(replicaID, now, now.Add(auditStreamLease)); err != nil || !held {
		return
	}
	ks, secs, err := s.store.ListAuditSinks()
	if err != nil {
		slog.Warn("audit stream: list", "err", err)
		return
	}
	sem := make(chan struct{}, auditParallel)
	var wg sync.WaitGroup
	for i, k := range ks {
		if k.Paused {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			s.deliverAudit(ctx, k, secs[i], now)
		}()
	}
	wg.Wait()
}

// deliverAudit sends a sink's waiting events in order, batch by batch,
// moving the cursor past each batch the sink accepted.
func (s *Server) deliverAudit(ctx context.Context, k *store.AuditSink, sec *store.AuditSinkSecrets, now time.Time) {
	st, idx, err := s.store.AuditState(k.Name)
	if err != nil {
		slog.Warn("audit stream: state", "sink", k.Name, "err", err)
		return
	}
	changed := false
	if idx == 0 { // no state (written with the sink): start from now
		if st.Cursor, err = s.store.LatestEventSeq(); err != nil {
			return
		}
		changed = true
	}
	if now.Before(st.Next) {
		return
	}
	keep, size := auditKeep(k), auditBatchSize(k)
	deadline := now.Add(auditRoundBudget)
	var lost uint64
	for time.Now().Before(deadline) && ctx.Err() == nil {
		// A strict read: events that left the log (it keeps 10,000) are
		// never passed over silently, also when they go during this round.
		evs, next, gone, err := s.store.EventsAfterStrict(st.Cursor, size, keep)
		if err != nil {
			slog.Warn("audit stream: events", "sink", k.Name, "err", err)
			break
		}
		if gone > st.Cursor {
			lost += gone - st.Cursor
			st.Cursor, changed = gone, true
			continue
		}
		send, cursor, wait := auditBatch(k, evs, next, len(evs) >= size, now)
		if wait {
			break
		}
		if len(send) == 0 {
			if cursor > st.Cursor { // filtered out: look further
				st.Cursor, changed = cursor, true
				continue
			}
			break
		}
		changed = true
		if err := sendAudit(ctx, k, sec, send); err != nil {
			t := time.Now().UTC()
			st.Fail(err.Error(), t)
			st.Next = t.Add(auditBackoff(st.Attempts))
			cp.auditStream.Inc("failed")
			// Once per failure period (FailAlerted: a lost-events alert
			// in between does not raise it again).
			if st.Attempts >= auditAlertAfter && !st.FailAlerted.Equal(st.FailingSince) && !st.AlertedPeriod.Equal(st.FailingSince) {
				st.Alerted, st.AlertedPeriod, st.FailAlerted = t, st.FailingSince, st.FailingSince
				st.AlertDetail = fmt.Sprintf("streaming the event log to %s (%s) fails since %s: %s",
					k.Name, k.Kind, st.FailingSince.Format(time.RFC3339), st.LastError)
			}
			slog.Warn("audit stream: send", "sink", k.Name, "attempts", st.Attempts, "err", err)
			break
		}
		cp.auditStream.Inc("ok")
		st.Cursor, st.Sent, st.LastSent, st.LastSeq = cursor, st.Sent+uint64(len(send)), time.Now().UTC(), send[len(send)-1].Seq
		st.Attempts, st.Next = 0, time.Time{}
		if !st.FailingSince.IsZero() {
			st.FailingSince, st.Recovered = time.Time{}, time.Now().UTC()
		}
	}
	if lost > 0 {
		st.Lost += lost
		st.LostAt, st.Alerted, st.AlertedPeriod = now, now, now
		st.AlertDetail = fmt.Sprintf("%d events left the event log before they were sent to %s (the log keeps the newest %d)",
			lost, k.Name, store.EventsPerSegment*store.EventSegmentsMax)
		slog.Warn("audit stream: events lost", "sink", k.Name, "n", lost)
	}
	if changed {
		if err := s.store.PutAuditState(k.Name, st, idx); err != nil {
			// Deleted or changed meanwhile: the next round reads it again
			// (a batch sent here may then be sent once more).
			slog.Warn("audit stream: save state", "sink", k.Name, "err", err)
		}
	}
}

// auditStreamEvents are the audit_stream_failed raised since from
// (notifications): one per failure period of a sink, and one when events
// were lost.
func (s *Server) auditStreamEvents(from time.Time) []event {
	ks, _, err := s.store.ListAuditSinks()
	if err != nil {
		return nil
	}
	var out []event
	for _, k := range ks {
		st, _, err := s.store.AuditState(k.Name)
		if err != nil || st.Alerted.IsZero() || st.Alerted.Before(from) {
			continue
		}
		out = append(out, event{Key: fmt.Sprintf("audit-stream/%s/%d", k.Name, st.AlertedPeriod.Unix()), Event: "audit_stream_failed",
			Name: k.Name, Detail: st.AlertDetail, Time: st.Alerted})
	}
	return out
}
