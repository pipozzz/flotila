package server

// Idle apps: apps nobody uses in a project, over its idle window
// (idle_days, default 14): no edge requests but from bots (the edge's
// access log in central logs, like traffic analytics), no deploy (the
// deploy records, else the job's submit time) and low CPU (the metrics
// history's Prometheus), each judged by app.IdleTraffic/IdleDeploys/
// IdleCPU. A source that is not installed, or does not reach back half
// the window, makes its signal unknown: such an app is reported as
// unknown, never idle. GET /api/projects/{project}/idle builds the
// report on demand with each app's monthly cost from the cost estimate
// and suggestions (sleep_after, pause, delete); a loop under a lease
// keeps each project's idle apps in flotila/idle-apps/<project> hourly,
// which the app_idle event (once per window an app stays idle) and the
// digest read.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// idleSource says whether a source of the report could be read, and how
// far back it reaches (days).
type idleSource struct {
	Available   bool    `json:"available"`
	Reason      string  `json:"reason,omitempty"`
	CoveredDays float64 `json:"covered_days,omitempty"`
}

// idleApp is one app of the report.
type idleApp struct {
	ID          string          `json:"id"`
	Environment string          `json:"environment"`
	Name        string          `json:"name"`
	Status      string          `json:"status"` // idle | active | unknown | paused
	Signals     app.IdleSignals `json:"signals"`
	Reasons     []string        `json:"reasons,omitempty"` // idle: what makes it idle
	Domains     []string        `json:"domains,omitempty"`
	Requests    *int64          `json:"requests,omitempty"` // but from bots, over the window
	Bots        *int64          `json:"bots,omitempty"`
	LastDeploy  *time.Time      `json:"last_deploy,omitempty"`
	CPUP95      *float64        `json:"cpu_p95_mhz,omitempty"`
	Instances   int             `json:"instances"` // running now
	Cost        *app.Cost       `json:"monthly_cost,omitempty"`
	Suggestions []string        `json:"suggestions,omitempty"`
	// IdleSince: when the idle loop first found it idle.
	IdleSince *time.Time `json:"idle_since,omitempty"`
}

type idleReport struct {
	Project string    `json:"project"`
	Days    int       `json:"days"`
	From    time.Time `json:"from"`
	// Notify: the app_idle events and the digest section are on
	// (idle_days is not 0).
	Notify   bool       `json:"notify"`
	Traffic  idleSource `json:"traffic"`
	Metrics  idleSource `json:"metrics"`
	Currency string     `json:"currency,omitempty"` // with the cluster's prices
	Apps     []idleApp  `json:"apps"`
	Idle     int        `json:"idle"`
	Unknown  int        `json:"unknown"`
	// IdleCost: what the idle apps cost a month (with prices).
	IdleCost *float64 `json:"idle_cost,omitempty"`
	Errors   []string `json:"errors,omitempty"` // parts that could not be read
}

// idleBots matches the access lines of bots (traffic.go's isBot).
func idleBots() string {
	return `"request.headers.User-Agent":~` + logQuote(botRe.String()) + ` or "request.headers.User-Agent":""`
}

// idleTrafficStats counts the requests (n) and those from bots (b).
func idleTrafficStats() string {
	return ` | stats count() n, count() if (` + idleBots() + `) b`
}

type idleCounts struct{ humans, bots int64 }

// idleTraffic counts the requests of each app over span: one query by
// host for the domains, one per app served only at paths (its share of
// a shared domain). why: the logs cannot be read; cover: days the edge's
// access lines reach back.
func (s *Server) idleTraffic(apps []*app.App, span time.Duration) (counts map[string]idleCounts, cover float64, why string, errs []string) {
	counts = map[string]idleCounts{}
	if !slices.ContainsFunc(apps, func(a *app.App) bool { return len(appRoutes(a, "")) > 0 }) {
		return counts, 0, "", nil // nothing to count
	}
	addr, err := s.logStore()
	switch {
	case err != nil:
		return nil, 0, "central logs are not running: install them on the Components page", nil
	case !s.accessLogOn():
		return nil, 0, "the edge does not write its access log: turn it on on the Edge page (Access log)", nil
	}
	var whole []*app.App
	var paths []*app.App
	for _, a := range apps {
		rs := appRoutes(a, "")
		if len(rs) == 0 {
			continue
		}
		if slices.ContainsFunc(rs, func(r app.Route) bool { return r.Path == "" }) {
			whole = append(whole, a)
		} else {
			paths = append(paths, a)
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	run := func(name, q string, use func([]map[string]string)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows, err := logQuery(addr, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, name+": "+err.Error())
				return
			}
			use(rows)
		}()
	}
	run("logs", fmt.Sprintf(`_time:%ds job:="flotila-edge" "http.log.access" | stats min(_time) first`, int(span.Seconds())), func(rows []map[string]string) {
		if len(rows) > 0 {
			if t, err := time.Parse(time.RFC3339Nano, rows[0]["first"]); err == nil {
				cover = time.Since(t).Hours() / 24
			}
		}
	})
	if len(whole) > 0 {
		hostApp, domains := trafficHostApps(whole)
		run("requests", trafficBase(span, domains)+` | stats by (request.host) count() n, count() if (`+idleBots()+`) b`, func(rows []map[string]string) {
			for _, m := range rows {
				if id := hostAppOf(hostApp, m["request.host"]); id != "" {
					c := counts[id]
					c.humans += num(m["n"]) - num(m["b"])
					c.bots += num(m["b"])
					counts[id] = c
				}
			}
		})
	}
	for _, a := range paths {
		run("requests of "+a.ID, trafficPipe(span, trafficFilter(appRoutes(a, "")))+idleTrafficStats(), func(rows []map[string]string) {
			if len(rows) > 0 {
				counts[a.ID] = idleCounts{num(rows[0]["n"]) - num(rows[0]["b"]), num(rows[0]["b"])}
			}
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, 0, "central logs: " + errs[0], errs
	}
	return counts, cover, "", nil
}

// idleCPUQueries are the project's instant queries: the busiest 5
// minutes of each job's CPU (all instances and tasks) at the 95th
// percentile, the hours of samples, and how far back the history goes
// (seconds).
func idleCPUQueries(project string, span time.Duration) (p95, hours, cover string) {
	sel := fmt.Sprintf(`namespace="default",job=~%q`, "^"+regexp.QuoteMeta(project+app.Sep)+".+")
	inner := fmt.Sprintf(`(sum by (job) (nomad_client_allocs_cpu_total_ticks{%s}))[%s:5m]`, sel, promDur(span))
	return `quantile_over_time(0.95, ` + inner + `)`,
		`count_over_time(` + inner + `) / 12`,
		fmt.Sprintf(`time() - min(min_over_time((timestamp(up))[%s:1h]))`, promDur(span))
}

type idleCPUData struct {
	p95, hours map[string]float64
	cover      float64 // days
}

// idleCPU reads the CPU of the project's jobs; why: it cannot.
func (s *Server) idleCPU(ctx context.Context, project string, span time.Duration) (*idleCPUData, string) {
	prom, err := s.prometheus()
	if err != nil {
		return nil, "the metrics history is not running: turn on app autoscaling (the autoscaler's Prometheus) on the Components page"
	}
	qp, qh, qc := idleCPUQueries(project, span)
	d := &idleCPUData{p95: map[string]float64{}, hours: map[string]float64{}}
	for _, q := range []struct {
		promQL string
		into   map[string]float64
	}{{qp, d.p95}, {qh, d.hours}} {
		res, err := promQuery(ctx, prom, q.promQL)
		if err != nil {
			return nil, "metrics: " + err.Error()
		}
		for _, x := range res {
			q.into[x.Metric["job"]] = x.Value
		}
	}
	res, err := promQuery(ctx, prom, qc)
	if err != nil {
		return nil, "metrics: " + err.Error()
	}
	if len(res) > 0 {
		d.cover = res[0].Value / 86400
	}
	return d, ""
}

// idleReport builds the project's report over days (0: its window).
func (s *Server) idleReport(ctx context.Context, p *app.Project, days int, now time.Time) (*idleReport, error) {
	window, notify := p.IdleWindow()
	if days == 0 {
		days = window
	}
	span := time.Duration(days) * 24 * time.Hour
	rep := &idleReport{Project: p.Name, Days: days, From: now.Add(-span), Notify: notify, Apps: []idleApp{}}
	apps, err := s.projectApps(p.Name)
	if err != nil {
		return nil, err
	}
	if len(apps) == 0 {
		rep.Traffic.Reason, rep.Metrics.Reason = "no apps", "no apps"
		return rep, nil
	}
	for _, a := range apps {
		a.Defaults()
	}

	var (
		wg      sync.WaitGroup
		costs   *costReport
		costErr error
		counts  map[string]idleCounts
		tcover  float64
		twhy    string
		terrs   []string
		cpu     *idleCPUData
		cwhy    string
	)
	wg.Add(3)
	go func() { defer wg.Done(); costs, costErr = s.projectCosts(ctx, p.Name, "") }()
	go func() { defer wg.Done(); counts, tcover, twhy, terrs = s.idleTraffic(apps, span) }()
	go func() { defer wg.Done(); cpu, cwhy = s.idleCPU(ctx, p.Name, span) }()
	wg.Wait()
	rep.Errors = append(rep.Errors, terrs...)
	rep.Traffic = idleSource{Available: twhy == "", Reason: twhy, CoveredDays: round1(tcover)}
	rep.Metrics = idleSource{Available: cwhy == "", Reason: cwhy}
	if cpu != nil {
		rep.Metrics.CoveredDays = round1(cpu.cover)
	}
	cost := map[string]costItem{}
	if costErr != nil {
		rep.Errors = append(rep.Errors, "costs: "+costErr.Error())
	} else {
		for _, it := range costs.Items {
			cost[it.ID] = it
		}
		if costs.Pricing != nil {
			rep.Currency = costs.Pricing.Currency
		}
	}

	last, err := s.store.LastDeploys(p.Name + app.Sep)
	if err != nil {
		return nil, err
	}
	// Apps without deploy records (older than them): the job's submit time.
	if stubs, _, err := s.nomad.Jobs().PrefixList(p.Name + app.Sep); err == nil {
		for _, j := range stubs {
			if _, ok := last[j.ID]; !ok && j.SubmitTime > 0 {
				last[j.ID] = time.Unix(0, j.SubmitTime).UTC()
			}
		}
	}
	marks := map[string]*store.IdleMark{}
	if st, err := s.store.GetIdleState(p.Name); err == nil {
		marks = st.Apps
	}

	var idleCost float64
	for _, a := range apps {
		v := idleApp{ID: a.ID, Environment: a.Environment, Name: a.Name, Domains: appDomains(a, "")}
		it, priced := cost[a.ID]
		v.Instances, v.Cost = it.Instances, it.Cost
		var c idleCounts
		if counts != nil {
			c = counts[a.ID]
			if len(v.Domains) > 0 {
				v.Requests, v.Bots = &c.humans, &c.bots
			}
		}
		v.Signals.Traffic = app.IdleTraffic(len(v.Domains) > 0, twhy, tcover, days, c.humans, c.bots)
		if t, ok := last[a.ID]; ok {
			v.LastDeploy = &t
		}
		v.Signals.Deploys = app.IdleDeploys(last[a.ID], now, days)
		reserved := 0
		for _, sv := range a.Services {
			reserved += max(sv.Count, 1) * sv.GroupCPU()
		}
		if cpu != nil {
			if x, ok := cpu.p95[a.ID]; ok {
				v.CPUP95 = &x
			}
			v.Signals.CPU = app.IdleCPU("", cpu.cover, days, v.CPUP95, cpu.hours[a.ID], reserved, v.Instances)
		} else {
			v.Signals.CPU = app.IdleCPU(cwhy, 0, days, nil, 0, reserved, v.Instances)
		}
		v.Status = v.Signals.Status()
		switch {
		case a.IsPaused():
			v.Status = "paused"
		case v.Status == app.IdleYes:
			v.Reasons = v.Signals.Reasons()
			v.Suggestions = app.IdleSuggestions(a)
			if m := marks[a.ID]; m != nil {
				v.IdleSince = &m.Since
			}
			rep.Idle++
			if priced && it.Cost != nil {
				idleCost += it.Cost.Total
			}
		case v.Status == app.IdleUnknown:
			rep.Unknown++
		}
		rep.Apps = append(rep.Apps, v)
	}
	if rep.Currency != "" {
		x := round2(idleCost)
		rep.IdleCost = &x
	}
	order := map[string]int{app.IdleYes: 0, app.IdleUnknown: 1, "paused": 2, app.IdleActive: 3}
	slices.SortStableFunc(rep.Apps, func(a, b idleApp) int {
		var ca, cb float64
		if a.Cost != nil {
			ca = a.Cost.Total
		}
		if b.Cost != nil {
			cb = b.Cost.Total
		}
		return cmp.Or(order[a.Status]-order[b.Status], cmp.Compare(cb, ca), strings.Compare(a.ID, b.ID))
	})
	return rep, nil
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// getIdleApps: GET /api/projects/{project}/idle[?days=].
func (s *Server) getIdleApps(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	days := 0
	if v := r.URL.Query().Get("days"); v != "" {
		if days, err = strconv.Atoi(v); err != nil || days < 1 || days > app.MaxIdleDays {
			httpErr(w, 400, fmt.Errorf("days: 1-%d", app.MaxIdleDays))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rep, err := s.idleReport(ctx, p, days, time.Now().UTC())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, rep)
}

// ---------- loop ----------

// idleEvery is how often a project's idle apps are looked at again.
const idleEvery = time.Hour

// IdleApps keeps each project's idle apps (flotila/idle-apps/<project>)
// for the app_idle event and the digest, under a lease.
func (s *Server) IdleApps(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("idle-apps", func() { s.idleAppsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) idleAppsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeIdleLease(replicaID, now, now.Add(20*time.Minute)); err != nil || !ok {
		return
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return
	}
	for _, p := range projects {
		if ctx.Err() != nil {
			return
		}
		if p.IsArchived() { // nothing runs: no idle report
			continue
		}
		if err := s.idleProject(ctx, p, now); err != nil {
			slog.Warn("idle apps", "project", p.Name, "err", err)
		}
	}
}

// idleProject looks at a project again when idleEvery has passed (or
// its window changed): marks new idle apps, drops those no longer idle,
// and sets Notified when an app_idle is due (the first time, then once
// per window it stays idle; never while idle_days is 0).
func (s *Server) idleProject(ctx context.Context, p *app.Project, now time.Time) error {
	old, err := s.store.GetIdleState(p.Name)
	if err != nil {
		return err
	}
	days, notify := p.IdleWindow()
	if now.Sub(old.Checked) < idleEvery && old.Days == days {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rep, err := s.idleReport(cctx, p, days, now)
	if err != nil {
		return err
	}
	st := idleState(old, rep, notify, now)
	return s.store.PutIdleState(p.Name, st)
}

// idleState is the project's record after a report.
func idleState(old *store.IdleState, rep *idleReport, notify bool, now time.Time) *store.IdleState {
	st := &store.IdleState{Checked: now, Days: rep.Days, Currency: rep.Currency, Apps: map[string]*store.IdleMark{}}
	window := time.Duration(rep.Days) * 24 * time.Hour
	for _, a := range rep.Apps {
		if a.Status != app.IdleYes {
			continue
		}
		m := &store.IdleMark{Since: now}
		if o := old.Apps[a.ID]; o != nil {
			m.Since, m.Notified = o.Since, o.Notified
		}
		m.Reasons, m.Suggestions = a.Reasons, a.Suggestions
		if a.Cost != nil && rep.Currency != "" {
			c := a.Cost.Total
			m.Cost = &c
		}
		if notify && (m.Notified.IsZero() || now.Sub(m.Notified) >= window) {
			m.Notified = now
		}
		st.Apps[a.ID] = m
	}
	return st
}

// idleEvents are the app_idle events sent since from.
func (s *Server) idleEvents(from time.Time) []event {
	states, err := s.store.ListIdleStates()
	if err != nil {
		return nil
	}
	var out []event
	for project, st := range states {
		for id, m := range st.Apps {
			if m.Notified.IsZero() || m.Notified.Before(from) {
				continue
			}
			out = append(out, event{Key: fmt.Sprintf("idle/%s/%d", id, m.Notified.Unix()), Event: "app_idle", Name: id, Project: project,
				Time: m.Notified, Detail: idleDetail(st, m)})
		}
	}
	return out
}

// idleDetail is an idle app's line: why, what it costs, what to do.
func idleDetail(st *store.IdleState, m *store.IdleMark) string {
	d := fmt.Sprintf("unused for %d days: %s", st.Days, strings.Join(m.Reasons, "; "))
	if m.Cost != nil && st.Currency != "" {
		d += fmt.Sprintf("; about %s %s a month", money2(*m.Cost), st.Currency)
	}
	if len(m.Suggestions) > 0 {
		d += "; consider " + strings.Join(suggestionWords(m.Suggestions), ", ")
	}
	return d
}

func suggestionWords(s []string) []string {
	words := map[string]string{"sleep_after": "sleep_after (sleep without requests)", "pause": "pausing it", "delete": "deleting it"}
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = cmp.Or(words[x], x)
	}
	return out
}

// ---------- digest ----------

// digestIdle is an idle app in the digest.
type digestIdle struct {
	App     string   `json:"app"` // p/e/name
	Reasons []string `json:"reasons"`
	Cost    *float64 `json:"monthly_cost,omitempty"`
}

// digestIdleApps lists the project's idle apps from the loop's record,
// the costliest first (nothing while idle_days is 0).
func (s *Server) digestIdleApps(p *app.Project) ([]digestIdle, string, error) {
	if _, notify := p.IdleWindow(); !notify {
		return nil, "", nil
	}
	st, err := s.store.GetIdleState(p.Name)
	if err != nil {
		return nil, "", err
	}
	out := []digestIdle{}
	for id, m := range st.Apps {
		out = append(out, digestIdle{App: strings.ReplaceAll(id, app.Sep, "/"), Reasons: m.Reasons, Cost: m.Cost})
	}
	slices.SortFunc(out, func(a, b digestIdle) int {
		var ca, cb float64
		if a.Cost != nil {
			ca = *a.Cost
		}
		if b.Cost != nil {
			cb = *b.Cost
		}
		return cmp.Or(cmp.Compare(cb, ca), strings.Compare(a.App, b.App))
	})
	return out, st.Currency, nil
}
