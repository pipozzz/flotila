package server

// Error tracking: the errors apps print, grouped like an error tracker
// does without an SDK. A loop under a lease reads the new error lines of
// apps from central logs (level error, stderr lines without a level, and
// the lines a stack trace continues with), joins each stack trace into
// one event, and keys a group by app, service and the fingerprint of the
// exception type and top frames (internal/errtrack). While tracing runs
// the same run also reads the spans with OpenTelemetry exception events
// (errtraces.go) into the same groups. Groups live in
// flotila/error-groups/<app>/<fingerprint> (store/errorgroups.go): title,
// first/last seen, a count per hour for 7 days, the latest sample masked
// like other output (masksecrets.go), the deploy it was first seen in and
// a status (open, resolved, ignored); at most store.ErrorGroupsMax per
// app. A group never seen, or a resolved one that comes back (a
// regression), raises the error_new alert once; the digest counts them.
//
//	GET  /api/apps/{name}/errors[?status=open|resolved|ignored|all]
//	GET  /api/apps/{name}/errors/{group}
//	POST /api/apps/{name}/errors/{group} {"action": "resolve|ignore|reopen"}

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/errtrack"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	// errBatch: at most this many lines a run (the next run goes on).
	errBatch = 5000
	// errLag: the store answers late arrivals a little later.
	errLag = time.Minute
	// errStart: how far back the first run (or one far behind) reads.
	errStart     = 5 * time.Minute
	errMaxBehind = time.Hour
	errKeepDays  = 30 // a group not seen for this long is dropped
	errRecentMax = 200
)

// errLogFilter: the lines of apps that are errors or continue one.
// Levels come from the collector (log-collector.nomad.hcl); a trace's
// later lines have none, so lines without a level on stderr are read too,
// and on stdout only the shapes of a Java trace (Java logs print it
// there); errtrack.Join keeps only those that follow an error.
var errLogFilter = `namespace:="default" project:* app:* (level:="error" OR (level:"" AND (stream:="stderr" OR _msg:~` +
	logQuote(`^(\s+at |Caused by|\s*\.\.\. \d+ more|[\w$.]*(Exception|Error|Throwable)\b)`) + `)))`

const errLogFields = "_time, _msg, level, stream, project, environment, app, group, task, alloc, trace_id"

// errNewPerRun: at most this many groups of one app raise error_new in
// one run (an app spewing distinct errors pages once, not fifty times).
const errNewPerRun = 3

var (
	ansiRe     = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	logLevelRe = regexp.MustCompile(`(?i)\b(fatal|panic|critical|crit|error|err|warning|warn|info|notice|debug|trace)\b`)
)

// colouredCalm: a line whose level is not an error, but stands inside colour
// codes, where a collector before 0.100 did not see it and took a later word
// ("GET /x-error.js").
func colouredCalm(msg string) bool {
	if !strings.Contains(msg, "\x1b[") {
		return false
	}
	switch strings.ToLower(logLevelRe.FindString(truncate(ansiRe.ReplaceAllString(msg, ""), 120))) {
	case "warning", "warn", "info", "notice", "debug", "trace":
		return true
	}
	return false
}

// ErrorTracking groups new error lines every so often, under a lease.
func (s *Server) ErrorTracking(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("error-tracking", func() {
				if err := s.errorsOnce(ctx, time.Now().UTC()); err != nil {
					slog.Warn("error tracking", "err", err)
				}
			})
		}
	}
}

// errAgg is what one run read of a group.
type errAgg struct {
	sum         errtrack.Summary
	service     string
	first, last time.Time
	n           int64
	hours       map[int64]int64
	latest      *errtrack.Event
	source      string // logs | traces
}

func (s *Server) errorsOnce(ctx context.Context, now time.Time) error {
	if s.writable() != nil {
		return nil
	}
	if ok, err := s.store.TakeErrorTrackLease(replicaID, now, now.Add(5*time.Minute)); err != nil || !ok {
		return err
	}
	st, err := s.store.GetErrorTrackState(true)
	if err != nil {
		return err
	}
	var reads []*errRead
	var errs []error
	addr, lerr := s.logStore()
	if lerr == nil {
		rd, err := s.logErrorsOnce(addr, st, now)
		if err != nil {
			errs = append(errs, err)
		} else if rd != nil {
			reads = append(reads, rd)
		}
	}
	rd, ran, err := s.traceErrorsOnce(ctx, st, now)
	if err != nil {
		errs = append(errs, err)
	} else if rd != nil {
		reads = append(reads, rd)
	}
	if lerr != nil && !ran {
		return nil // neither central logs nor tracing: nothing to read
	}
	recent, err := s.trackEvents(ctx, reads, pruneRecent(st.Recent, now), now)
	if err != nil {
		return err
	}
	for _, rd := range reads {
		rd.commit()
	}
	if len(recent) > errRecentMax {
		recent = recent[len(recent)-errRecentMax:]
	}
	st.Recent = recent
	if now.Sub(st.Pruned) > time.Hour {
		s.pruneErrorGroups(now)
		st.Pruned = now
	}
	if err := s.store.PutErrorTrackState(st); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// errWindow is the window a source reads from its cursor: the first run
// (and one far behind) reads the last errStart and takes what it finds
// as the baseline (groups, but no error_new for them).
func errWindow(cursor, now time.Time) (from, to time.Time, baseline bool) {
	baseline = cursor.IsZero()
	from, to = cursor, now.Add(-errLag)
	if from.IsZero() || to.Sub(from) > errMaxBehind {
		from = to.Add(-errStart)
	}
	return from, to, baseline
}

// errRead is what one source read in a run: events by app (order: as
// the apps first appear), whether it is the source's baseline, and commit
// moving its cursor once the events are in the groups.
type errRead struct {
	order    []string
	events   map[string][]*errtrack.Event
	baseline bool
	commit   func()
}

// logErrorsOnce reads the new error lines from central logs (nil: none
// to read yet).
func (s *Server) logErrorsOnce(addr string, st *store.ErrorTrackState, now time.Time) (*errRead, error) {
	from, to, baseline := errWindow(st.Cursor, now)
	if !to.After(from) {
		return nil, nil
	}
	q := fmt.Sprintf("%s _time:(%s, %s] | sort by (_time asc) | limit %d | fields %s", errLogFilter,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), errBatch, errLogFields)
	rows, err := logQuery(addr, q)
	if err != nil {
		return nil, err
	}
	byApp := map[string][]errtrack.Line{}
	var order []string
	for _, m := range rows {
		t, err := time.Parse(time.RFC3339Nano, m["_time"])
		if err != nil {
			continue
		}
		if m["level"] == "error" && colouredCalm(m["_msg"]) {
			continue
		}
		id := app.MakeID(m["project"], m["environment"], m["app"])
		if _, ok := byApp[id]; !ok {
			order = append(order, id)
		}
		byApp[id] = append(byApp[id], errtrack.Line{Time: t, Msg: ansiRe.ReplaceAllString(m["_msg"], ""), Stream: m["stream"], Level: m["level"],
			Service: m["group"], Alloc: m["alloc"], Task: m["task"], TraceID: m["trace_id"]})
	}
	if len(rows) >= errBatch {
		// A full batch: it ends at its last line, the rest next run.
		slog.Warn("error tracking: a full batch of error lines, catching up", "lines", len(rows))
		if t, err := time.Parse(time.RFC3339Nano, rows[len(rows)-1]["_time"]); err == nil {
			to = t
		}
	}
	events := map[string][]*errtrack.Event{}
	for _, id := range order {
		events[id] = errtrack.Join(byApp[id])
	}
	cursor := errCut(events, from, to)
	for id, evs := range events {
		var keep []*errtrack.Event
		for _, e := range evs {
			if !e.Time.After(cursor) {
				keep = append(keep, e)
			}
		}
		events[id] = keep
	}
	return &errRead{order: order, events: events, baseline: baseline, commit: func() { st.Cursor = cursor }}, nil
}

// trackEvents merges what the sources read into the groups of each app
// (both sources' events at once, so the cap and the alert limit count per
// app) and notes the groups that became new, unless a source the app's
// events came from is reading its baseline. Events from traces name their
// service themselves (the app sets its resource attributes): ones naming
// none of the app's services are dropped.
func (s *Server) trackEvents(ctx context.Context, reads []*errRead, recent []store.ErrorRecent, now time.Time) ([]store.ErrorRecent, error) {
	var order []string
	byApp := map[string][]*errtrack.Event{}
	baseline := map[string]bool{}
	for _, rd := range reads {
		for _, id := range rd.order {
			if len(rd.events[id]) == 0 {
				continue
			}
			if _, ok := byApp[id]; !ok {
				order = append(order, id)
			}
			byApp[id] = append(byApp[id], rd.events[id]...)
			baseline[id] = baseline[id] || rd.baseline
		}
	}
	for _, id := range order {
		if ctx.Err() != nil {
			return recent, ctx.Err()
		}
		a, err := s.store.GetSpec(id)
		if err != nil {
			continue // a database's lines, or not an app any more
		}
		evs := byApp[id][:0:0]
		for _, e := range byApp[id] {
			if e.Source != "traces" || a.Service(e.Service) != nil {
				evs = append(evs, e)
			}
		}
		news := s.trackAppErrors(id, evs, now)
		if baseline[id] {
			continue
		}
		for i, g := range news {
			if i == errNewPerRun {
				break
			}
			recent = append(recent, store.ErrorRecent{App: id, Group: g.ID, At: g.NewAt})
		}
	}
	return recent, nil
}

// errCut is where a run stops: at to, or just before the first event
// whose last line is within the join gap of to (its trace may go on in
// lines the next run reads, so the whole event is read again then). Never
// at or before from, so a run always moves on.
func errCut(events map[string][]*errtrack.Event, from, to time.Time) time.Time {
	cut := to
	for _, evs := range events {
		for _, e := range evs {
			if to.Sub(e.Last) < 2*time.Second && e.Time.Before(cut) {
				cut = e.Time.Add(-time.Nanosecond)
			}
		}
	}
	if !cut.After(from) {
		return to
	}
	return cut
}

func pruneRecent(rs []store.ErrorRecent, now time.Time) []store.ErrorRecent {
	var out []store.ErrorRecent
	for _, r := range rs {
		if now.Sub(r.At) < store.ErrorRecentKeep {
			out = append(out, r)
		}
	}
	return out
}

// aggregateErrors sums an app's events by group.
func aggregateErrors(events []*errtrack.Event) map[string]*errAgg {
	out := map[string]*errAgg{}
	for _, e := range events {
		sum := errtrack.Summarize(e.Service, e)
		g := out[sum.Fingerprint]
		if g == nil {
			g = &errAgg{sum: sum, service: e.Service, first: e.Time, hours: map[int64]int64{}, source: cmp.Or(e.Source, "logs")}
			out[sum.Fingerprint] = g
		}
		g.n++
		g.hours[e.Time.Unix()/3600]++
		if !e.Time.Before(g.last) {
			g.last, g.latest = e.Time, e
		}
	}
	return out
}

// trackAppErrors merges a run's events into the app's groups; it
// returns the groups that became new (first seen or a regression), the
// most frequent first. Groups the app has are merged first; a new group
// past the cap makes room by evicting one this run did not see.
func (s *Server) trackAppErrors(id string, events []*errtrack.Event, now time.Time) []*store.ErrorGroup {
	aggs := aggregateErrors(events)
	if len(aggs) == 0 {
		return nil
	}
	ids, err := s.store.ErrorGroupIDs(id)
	if err != nil {
		return nil
	}
	have := map[string]bool{}
	for _, x := range ids {
		have[x] = true
	}
	fps := slices.Collect(maps.Keys(aggs))
	slices.SortFunc(fps, func(a, b string) int {
		if have[a] != have[b] { // the existing ones first
			if have[a] {
				return -1
			}
			return 1
		}
		if aggs[a].n != aggs[b].n { // then the most frequent
			if aggs[a].n > aggs[b].n {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	mask := func(t string) string { return s.maskString(id, "error tracking", t) }
	var deploy *store.ErrorDeploy
	deployRead := false
	var out []*store.ErrorGroup
	for _, fp := range fps {
		ag := aggs[fp]
		if !have[fp] && len(have) >= store.ErrorGroupsMax {
			victim := s.errorVictim(id, aggs)
			if victim == "" {
				continue
			}
			s.store.DeleteErrorGroup(id, victim)
			delete(have, victim)
		}
		var became bool
		g, err := s.store.UpdateErrorGroup(id, fp, func(g *store.ErrorGroup) (*store.ErrorGroup, error) {
			next, b := mergeErrorGroup(g, id, fp, ag, mask, now)
			became = b
			if b {
				if !deployRead {
					deploy, deployRead = s.errorDeploy(id), true
				}
				next.FirstDeploy = deploy
			}
			return next, nil
		})
		if err != nil {
			slog.Warn("error tracking: group", "app", id, "err", err)
			continue
		}
		have[fp] = true
		if became {
			out = append(out, g)
		}
	}
	return out
}

// errorVictim is the group to evict for a new one: not one this run saw,
// resolved ones first, then open, then ignored, each the one seen longest
// ago ("" when none can go).
func (s *Server) errorVictim(id string, seen map[string]*errAgg) string {
	gs, err := s.store.AppErrorGroups(id)
	if err != nil {
		return ""
	}
	for _, status := range []string{"resolved", "open", "ignored"} {
		for i := len(gs) - 1; i >= 0; i-- { // oldest last seen last
			if g := gs[i]; g.Status == status && seen[g.ID] == nil {
				return g.ID
			}
		}
	}
	return ""
}

// mergeErrorGroup adds a run's occurrences to a group (nil: a new one);
// became says it is new now: never seen, or resolved before and seen
// again after (a regression).
func mergeErrorGroup(old *store.ErrorGroup, appID, fp string, ag *errAgg, mask func(string) string, now time.Time) (g *store.ErrorGroup, became bool) {
	if old == nil {
		g = &store.ErrorGroup{ID: fp, App: appID, Service: ag.service, Type: ag.sum.Type, Title: mask(ag.sum.Title()),
			Culprit: ag.sum.Culprit(), FirstSeen: ag.first, Status: "open", NewAt: ag.first}
		became = true
	} else {
		c := *old
		g = &c
		if g.Status == "resolved" && ag.last.After(g.StatusAt) {
			g.Status, g.StatusBy, g.StatusAt = "open", "", now
			g.Regression, g.Regressions, g.NewAt = true, g.Regressions+1, ag.last
			became = true
		}
	}
	if ag.source != "" && !slices.Contains(g.Sources, ag.source) {
		if len(g.Sources) == 0 && old != nil && ag.source != "logs" {
			g.Sources = []string{"logs"} // an older group: from the logs
		}
		g.Sources = append(slices.Clone(g.Sources), ag.source)
	}
	g.Count += ag.n
	hours := map[int64]int64{}
	oldest := now.Unix()/3600 - store.ErrorHoursKeep
	for h, n := range g.Hours {
		if h > oldest {
			hours[h] = n
		}
	}
	for h, n := range ag.hours {
		if h > oldest {
			hours[h] += n
		}
	}
	g.Hours = hours
	if ag.last.After(g.LastSeen) {
		g.LastSeen = ag.last
		if e := ag.latest; e != nil {
			g.Sample, g.SampleTime, g.SampleAlloc, g.SampleTrace = mask(e.Text()), e.Time, e.Alloc, e.TraceID
		}
	}
	return g, became
}

// errorDeploy is the app's newest deploy record.
func (s *Server) errorDeploy(id string) *store.ErrorDeploy {
	ds, err := s.store.Deploys(id)
	if err != nil || len(ds) == 0 {
		return nil
	}
	d := ds[len(ds)-1]
	return &store.ErrorDeploy{Seq: d.Seq, JobVersion: d.JobVersion, Image: d.Image}
}

// pruneErrorGroups drops groups not seen for errKeepDays (the loop, once
// an hour).
func (s *Server) pruneErrorGroups(now time.Time) {
	gs, err := s.store.ListErrorGroups("")
	if err != nil {
		return
	}
	for _, g := range gs {
		if now.Sub(g.LastSeen) > errKeepDays*24*time.Hour {
			s.store.DeleteErrorGroup(g.App, g.ID)
		}
	}
}

// ---------- API ----------

// errorGroupView is a group as the API answers it.
type errorGroupView struct {
	*store.ErrorGroup
	// Hourly: errors per hour, the last 168 hours, oldest first.
	Hourly []int64 `json:"hourly"`
	// New: it became new (first seen or a regression) in the last day.
	New bool `json:"new"`
	// LogsURL and TraceURL: the UI's log search for it, the sample's trace.
	LogsURL  string `json:"logs_url"`
	TraceURL string `json:"trace_url,omitempty"`
}

func errorView(g *store.ErrorGroup, withSample bool, now time.Time) errorGroupView {
	c := *g
	v := errorGroupView{ErrorGroup: &c, Hourly: make([]int64, store.ErrorHoursKeep)}
	end := now.Unix() / 3600
	for h, n := range g.Hours {
		if i := store.ErrorHoursKeep - 1 - int(end-h); i >= 0 && i < store.ErrorHoursKeep {
			v.Hourly[i] = n
		}
	}
	c.Hours = nil
	if len(c.Sources) == 0 {
		c.Sources = []string{"logs"}
	}
	if !withSample {
		c.Sample = ""
	}
	v.New = g.Status == "open" && now.Sub(g.NewAt) < store.ErrorRecentKeep
	p, e, n := splitID(g.App)
	// No level: a trace's lines often have none (a Python traceback).
	q := url.Values{"project": {p}, "environment": {e}, "app": {n}, "range": {"7d"}}
	if g.Service != "" {
		q.Set("service", g.Service)
	}
	if t := errSearchText(g); t != "" {
		q.Set("q", t)
	}
	v.LogsURL = "#/logs?" + q.Encode()
	if traceIDRe.MatchString(g.SampleTrace) {
		v.TraceURL = "#/traces?trace=" + g.SampleTrace
	}
	return v
}

var errWordsRe = regexp.MustCompile(`[A-Za-z_][\w.$:]{2,}`)

// errSearchText is a word of the group to search the logs for: the type,
// else the title's first longer word.
func errSearchText(g *store.ErrorGroup) string {
	if g.Type != "" {
		return truncate(g.Type, 200)
	}
	for _, w := range errWordsRe.FindAllString(g.Title, 8) {
		if len(w) >= 5 && !strings.EqualFold(w, "error") {
			return w
		}
	}
	return ""
}

// errorsAvailable says whether central logs or tracing run (the groups
// come from them).
func (s *Server) errorsAvailable() (bool, string) {
	_, err := s.logStore()
	if err == nil {
		return true, ""
	}
	if _, terr := s.traceStore(); terr == nil {
		return true, ""
	}
	return false, err.Error()
}

// getAppErrors: GET /api/apps/{name}/errors[?status=open|resolved|ignored|all]
// (default open), newest last seen first, without samples.
func (s *Server) getAppErrors(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "":
		status = "open"
	case "open", "resolved", "ignored", "all":
	default:
		httpErr(w, 400, errors.New("status: open, resolved, ignored or all"))
		return
	}
	gs, err := s.store.AppErrorGroups(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	out := []errorGroupView{}
	counts := map[string]int{"open": 0, "resolved": 0, "ignored": 0}
	for _, g := range gs {
		counts[g.Status]++
		if status == "all" || g.Status == status {
			out = append(out, errorView(g, false, now))
		}
	}
	avail, reason := s.errorsAvailable()
	res := map[string]any{"available": avail, "groups": out, "counts": counts, "max": store.ErrorGroupsMax}
	if reason != "" {
		res["reason"] = reason
	}
	writeJSON(w, res)
}

var errGroupIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (s *Server) loadErrorGroup(w http.ResponseWriter, r *http.Request) (*app.App, *store.ErrorGroup, bool) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return nil, nil, false
	}
	id := r.PathValue("group")
	if !errGroupIDRe.MatchString(id) {
		httpErr(w, 404, store.ErrNoErrorGroup)
		return nil, nil, false
	}
	g, err := s.store.GetErrorGroup(a.ID, id)
	if err != nil {
		httpErr(w, 500, err)
		return nil, nil, false
	}
	if g == nil {
		httpErr(w, 404, store.ErrNoErrorGroup)
		return nil, nil, false
	}
	return a, g, true
}

// getAppError: GET /api/apps/{name}/errors/{group}, with the sample.
func (s *Server) getAppError(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.loadErrorGroup(w, r)
	if !ok {
		return
	}
	writeJSON(w, errorView(g, true, time.Now()))
}

// postAppError: POST /api/apps/{name}/errors/{group} {"action":
// "resolve"|"ignore"|"reopen"} (deployer). A resolved group seen again
// is a regression; an ignored one raises nothing.
func (s *Server) postAppError(w http.ResponseWriter, r *http.Request) {
	a, g, ok := s.loadErrorGroup(w, r)
	if !ok {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	status := map[string]string{"resolve": "resolved", "ignore": "ignored", "reopen": "open"}[req.Action]
	if status == "" {
		httpErr(w, 400, errors.New("action: resolve, ignore or reopen"))
		return
	}
	by, now := who(r).Name, time.Now().UTC()
	g, err := s.store.UpdateErrorGroup(a.ID, g.ID, func(cur *store.ErrorGroup) (*store.ErrorGroup, error) {
		if cur == nil {
			return nil, store.ErrNoErrorGroup
		}
		c := *cur
		c.Status, c.StatusBy, c.StatusAt = status, by, now
		if status != "open" {
			c.Regression = false
		}
		return &c, nil
	})
	if errors.Is(err, store.ErrNoErrorGroup) {
		httpErr(w, 404, err)
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, errorView(g, true, now))
}

// ---------- alerts and digest ----------

// errorObservations: the error_new alert, once per group that became new
// in the last day and is still open (resolving or ignoring it resolves
// the alert, so does the day passing).
func (s *Server) errorObservations(now time.Time) ([]observation, error) {
	st, err := s.store.GetErrorTrackState(false)
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, rc := range pruneRecent(st.Recent, now) {
		g, err := s.store.GetErrorGroup(rc.App, rc.Group)
		if err != nil {
			return nil, err
		}
		if g == nil || g.Status != "open" || !g.NewAt.Equal(rc.At) {
			continue
		}
		p, e, n := splitID(g.App)
		what := "new error"
		if g.Regression {
			what = "error came back"
		}
		detail := fmt.Sprintf("%s in %s/%s/%s service %s: %s", what, p, e, n, g.Service, g.Title)
		if g.Culprit != "" {
			detail += " (at " + g.Culprit + ")"
		}
		if d := g.FirstDeploy; d != nil {
			detail += fmt.Sprintf("; since deploy #%d", d.Seq)
		}
		out = append(out, observation{kind: "error_new", target: fmt.Sprintf("%s/%s@%d", g.App, g.ID, rc.At.Unix()),
			name: "app " + g.App, project: p, env: e, ws: n, detail: func(float64) string { return detail }})
	}
	return out, nil
}

// digestError is a group that became new in a digest's period.
type digestError struct {
	App        string `json:"app"` // p/e/name
	Service    string `json:"service"`
	Title      string `json:"title"`
	Count      int64  `json:"count"`
	Regression bool   `json:"regression,omitempty"`
}

// digestErrors lists the project's groups that became new since from and
// are still open, the most frequent first.
func (s *Server) digestErrors(project string, from time.Time) ([]digestError, error) {
	gs, err := s.store.ListErrorGroups(project + app.Sep)
	if err != nil {
		return nil, err
	}
	out := []digestError{}
	for _, g := range gs {
		if g.Status != "open" || g.NewAt.Before(from) {
			continue
		}
		out = append(out, digestError{App: strings.ReplaceAll(g.App, app.Sep, "/"), Service: g.Service, Title: g.Title,
			Count: g.Count, Regression: g.Regression})
	}
	slices.SortFunc(out, func(a, b digestError) int {
		if a.Count != b.Count {
			if a.Count > b.Count {
				return -1
			}
			return 1
		}
		return strings.Compare(a.App+a.Title, b.App+b.Title)
	})
	return out, nil
}
