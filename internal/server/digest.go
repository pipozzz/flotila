package server

// Project digests: a weekly or daily summary of a project (deploys,
// builds, alerts and incidents, uptime, SLOs, cost, vulnerabilities, what
// expires, approvals waiting) to the channels in its `digest`. A loop under
// a lease sends each one at its hour in its time zone; GET
// /api/projects/{p}/digest previews it, POST …/digest/send sends it now.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

type digestCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type digestReport struct {
	Project string    `json:"project"`
	Period  string    `json:"period"` // week | day
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Deploys struct {
		Count       int     `json:"count"`
		Failed      int     `json:"failed"`
		Rollbacks   int     `json:"rollbacks"`
		FailureRate float64 `json:"change_failure_rate"`
		RestoreMean int64   `json:"time_to_restore_mean_s"`
	} `json:"deploys"`
	Builds struct {
		Count  int `json:"count"`
		Failed int `json:"failed"`
	} `json:"builds"`
	Alerts struct {
		Fired       int           `json:"fired"`
		Resolved    int           `json:"resolved"`
		ResolveMean int64         `json:"resolve_mean_s"` // firing to resolved, over Resolved
		Top         []digestCount `json:"top"`
	} `json:"alerts"`
	Incidents struct {
		Opened   int `json:"opened"`
		Resolved int `json:"resolved"`
		// Of the incidents opened in the period: mean seconds to the
		// first acknowledgement and to the resolution (0: none).
		MTTA int64 `json:"mtta_s,omitempty"`
		MTTR int64 `json:"mttr_s,omitempty"`
	} `json:"incidents"`
	Uptime          []digestUptime `json:"uptime"`
	SLOs            []digestSLO    `json:"slos"`
	Cost            *digestCost    `json:"cost,omitempty"`
	LastMonth       *digestMonth   `json:"last_month_cost,omitempty"` // the previous month's cost report
	Vulnerabilities []string       `json:"vulnerabilities"`           // the scans' findings in the period
	Expiring        []digestExpiry `json:"expiring"`                  // environments and certificates in the next 7 days
	Approvals       int            `json:"approvals_waiting"`
	// StaleSecrets: env keys older than the project's secrets policy allows.
	StaleSecrets []digestStale `json:"stale_secrets,omitempty"`
	// SecretRotations: what the rotation schedule did (secretrotations.go).
	SecretRotations *digestRotations `json:"secret_rotations,omitempty"`
	// IdleApps: apps unused over the project's idle window (idle.go).
	IdleApps     []digestIdle `json:"idle_apps,omitempty"`
	IdleCurrency string       `json:"idle_currency,omitempty"`
	// NewErrors: error groups that became new in the period and are open
	// (errors.go).
	NewErrors []digestError `json:"new_errors,omitempty"`
	// AccessReview: the project's access review is overdue (accessreview.go).
	AccessReview *digestAccessReview `json:"access_review,omitempty"`
	// Partial: waiting changes some (not all) of their approvers approved.
	Partial []digestPartial `json:"approvals_partial,omitempty"`
	Errors  []string        `json:"errors,omitempty"` // parts that could not be read
}

// digestAccessReview: an overdue access review.
type digestAccessReview struct {
	EveryDays int        `json:"every_days"`
	DueAt     time.Time  `json:"due_at"`
	LastAt    *time.Time `json:"last_at,omitempty"`
	LastBy    string     `json:"last_by,omitempty"`
}

func digestAccessReviewOf(rec *store.AccessReviews, now time.Time) *digestAccessReview {
	due := reviewDue(rec)
	if due == nil || now.Before(*due) {
		return nil
	}
	d := &digestAccessReview{EveryDays: rec.EveryDays, DueAt: *due}
	if l := rec.Last(); l != nil {
		at := l.At
		d.LastAt, d.LastBy = &at, l.By
	}
	return d
}

// digestPartial: a waiting change with some of its approvals.
type digestPartial struct {
	ID          string   `json:"id"`
	Environment string   `json:"environment"`
	Summary     string   `json:"summary"`
	ApprovedBy  []string `json:"approved_by"`
	Required    int      `json:"required"`
}

type digestUptime struct {
	Check  string   `json:"check"`
	Uptime *float64 `json:"uptime"` // percent over the period; null: no data
	Status string   `json:"status"`
}

type digestSLO struct {
	App        string  `json:"app"`
	Service    string  `json:"service"`
	Objective  string  `json:"objective"`
	BudgetLeft float64 `json:"budget_left"` // 1 = all of it
}

type digestCost struct {
	Currency string   `json:"currency"`
	Forecast float64  `json:"forecast"` // monthly
	Budget   *float64 `json:"budget,omitempty"`
	Percent  float64  `json:"percent,omitempty"`
}

// digestMonth is the previous month's cost report in short.
type digestMonth struct {
	Month    string   `json:"month"`
	Status   string   `json:"status"`
	Currency string   `json:"currency"`
	Reserved float64  `json:"reserved"`
	Used     *float64 `json:"used,omitempty"`
}

type digestExpiry struct {
	Kind string    `json:"kind"` // environment | certificate
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

const digestTimeout = 45 * time.Second

func inProject(project, name string) bool {
	return strings.HasPrefix(name, project+app.Sep)
}

// projectDigest gathers the project's summary over [from, to).
func (s *Server) projectDigest(ctx context.Context, p *app.Project, from, to time.Time) *digestReport {
	project := p.Name
	r := &digestReport{Project: project, Period: "week", From: from, To: to, Uptime: []digestUptime{}, SLOs: []digestSLO{},
		Vulnerabilities: []string{}, Expiring: []digestExpiry{}}
	if to.Sub(from) <= 24*time.Hour {
		r.Period = "day"
	}
	fail := func(what string, err error) { r.Errors = append(r.Errors, what+": "+err.Error()) }

	// Deploys, failure rate and time to restore: the DORA numbers.
	if evs, dbs, err := s.doraEvents(from.Add(-7 * 24 * time.Hour)); err != nil {
		fail("deploys", err)
	} else {
		m, _, _ := computeDORA(evs, dbs, project, from, to)
		r.Deploys.Count, r.Deploys.Failed, r.Deploys.Rollbacks = m.Deploys, m.Failures, m.Rollbacks
		r.Deploys.FailureRate, r.Deploys.RestoreMean = m.FailureRate, m.RestoreMean
	}

	// Builds, alerts, incidents and scans from the event log.
	firing := map[string]time.Time{}
	top := map[string]int{}
	var resolveSum int64
	var before uint64
scan:
	for range 2000 {
		evs, next, err := s.store.EventsBefore(before, 2000, func(e *store.Event) bool { return true })
		if err != nil {
			fail("events", err)
			break
		}
		for _, e := range evs { // newest first
			if e.Time.Before(from.Add(-7 * 24 * time.Hour)) {
				break scan
			}
			if e.Project != project && !inProject(project, e.Name) || !e.Time.Before(to) {
				continue
			}
			in := !e.Time.Before(from)
			key := e.Type + "/" + e.Rule + "/" + e.Name
			switch {
			case e.Type == "build_succeeded" && in:
				r.Builds.Count++
			case e.Type == "build_failed" && in:
				r.Builds.Count++
				r.Builds.Failed++
			case e.Type == "incident_opened" && in:
				r.Incidents.Opened++
			case e.Type == "incident_resolved" && in:
				r.Incidents.Resolved++
			case e.Type == "vulnerabilities_found" && in:
				r.Vulnerabilities = append(r.Vulnerabilities, strings.TrimSpace(strings.ReplaceAll(e.Name, app.Sep, "/")+": "+firstLine(e.Detail)))
			case slices.Contains(alertEvents, e.Type) && e.Resolved:
				if in {
					firing[key] = e.Time // newest first: the resolve is seen before its firing
				}
			case slices.Contains(alertEvents, e.Type):
				if res, ok := firing[key]; ok {
					delete(firing, key)
					r.Alerts.Resolved++
					resolveSum += int64(res.Sub(e.Time).Seconds())
				}
				if in {
					r.Alerts.Fired++
					top[e.Type+" "+strings.ReplaceAll(e.Name, app.Sep, "/")]++
				}
			}
		}
		if next == 0 || len(evs) == 0 {
			break
		}
		before = next
	}
	if r.Alerts.Resolved > 0 {
		r.Alerts.ResolveMean = resolveSum / int64(r.Alerts.Resolved)
	}
	for n, c := range top {
		r.Alerts.Top = append(r.Alerts.Top, digestCount{n, c})
	}
	slices.SortFunc(r.Alerts.Top, func(a, b digestCount) int { return cmp.Or(b.Count-a.Count, strings.Compare(a.Name, b.Name)) })
	if len(r.Alerts.Top) > 5 {
		r.Alerts.Top = r.Alerts.Top[:5]
	}
	if r.Alerts.Top == nil {
		r.Alerts.Top = []digestCount{}
	}
	slices.Reverse(r.Vulnerabilities)
	if ins, err := s.store.ListOncallIncidents(); err == nil {
		for _, st := range incidentStats(ins, from, to, func(p string) bool { return p == project }) {
			r.Incidents.MTTA, r.Incidents.MTTR = st.MTTA, st.MTTR
		}
	}

	// Uptime checks over the period (24h or 7d of their sums).
	window := map[string]string{"day": "24h", "week": "7d"}[r.Period]
	if cs, err := s.store.ListChecks(); err != nil {
		fail("uptime", err)
	} else {
		now := time.Now().UTC()
		for _, c := range cs {
			if c.Project != project {
				continue
			}
			v := newCheckView(c, s.locStatesOr(c), now, false)
			u := digestUptime{Check: c.Name, Status: v.Status}
			if p, ok := v.Uptime[window]; ok {
				u.Uptime = &p
			}
			r.Uptime = append(r.Uptime, u)
		}
		sort.Slice(r.Uptime, func(i, j int) bool { return r.Uptime[i].Check < r.Uptime[j].Check })
	}

	// SLOs: the error budget left in each objective's window.
	if all, err := s.sloTargets(); err != nil {
		fail("slos", err)
	} else {
		var targets []sloTarget
		for _, t := range all {
			if t.app.Project == project {
				targets = append(targets, t)
			}
		}
		if len(targets) > 0 {
			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			views, err := s.measureSLOs(sctx, targets)
			cancel()
			if err != nil {
				fail("slos", err)
			}
			for _, v := range views {
				for _, o := range v.Objectives {
					r.SLOs = append(r.SLOs, digestSLO{App: strings.ReplaceAll(v.App, app.Sep, "/"), Service: v.Service, Objective: o.Objective, BudgetLeft: o.BudgetLeft})
				}
			}
			sort.SliceStable(r.SLOs, func(i, j int) bool { return r.SLOs[i].BudgetLeft < r.SLOs[j].BudgetLeft })
		}
	}

	// Cost: this month's forecast against the budget.
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	if rep, err := s.projectCosts(cctx, project, ""); err != nil {
		fail("cost", err)
	} else if rep.Pricing != nil && rep.Total != nil && rep.Total.Cost != nil {
		c := &digestCost{Currency: rep.Pricing.Currency, Forecast: math.Round(rep.Total.Cost.Total*100) / 100}
		if p.Budget != nil {
			if bs := budgetStatusOf(p.Budget, rep, ""); bs != nil && bs.Project != nil {
				b := bs.Project.Budget
				c.Budget, c.Percent = &b, bs.Project.Percent
			}
		}
		r.Cost = c
	}
	cancel()
	if m := s.lastMonthCost(project, to); m != nil {
		r.LastMonth = &digestMonth{Month: m.Month, Status: m.Status, Currency: m.Currency, Reserved: m.Total.Reserved.Total}
		if m.Total.Used != nil {
			u := m.Total.Used.Total
			r.LastMonth.Used = &u
		}
	}

	// What expires in the next 7 days: environment copies and the
	// certificates of the project's domains (from the last check).
	soon := to.Add(7 * 24 * time.Hour)
	if es, err := s.store.ListEphemeral(project); err == nil {
		for _, e := range es {
			if e.Status != "removed" && !e.Expires.IsZero() && e.Expires.Before(soon) {
				r.Expiring = append(r.Expiring, digestExpiry{Kind: "environment", Name: e.Environment, At: e.Expires})
			}
		}
	}
	if routes, _, err := s.edgeRoutes(ctx); err == nil {
		mine := map[string]bool{}
		for _, rt := range routes {
			if rt.Project == project {
				mine[rt.Domain] = true
			}
		}
		s.certMu.Lock()
		certs, _ := s.certs["certificates"].([]certView)
		s.certMu.Unlock()
		for _, c := range certs {
			if mine[c.Domain] && !c.NotAfter.IsZero() && c.NotAfter.Before(soon) {
				r.Expiring = append(r.Expiring, digestExpiry{Kind: "certificate", Name: c.Domain, At: c.NotAfter})
			}
		}
	}
	slices.SortFunc(r.Expiring, func(a, b digestExpiry) int { return a.At.Compare(b.At) })

	if p.Secrets != nil {
		if rep, err := s.staleSecrets(p, to, false); err != nil {
			fail("stale secrets", err)
		} else {
			r.StaleSecrets = digestStaleSecrets(rep)
		}
	}

	if p.Secrets != nil && len(p.Secrets.AutoRotate) > 0 {
		if st, err := s.store.GetSecretRotations(p.Name); err != nil {
			fail("secret rotations", err)
		} else {
			r.SecretRotations = digestSecretRotations(st, from, to)
		}
	}

	if idle, cur, err := s.digestIdleApps(p); err != nil {
		fail("idle apps", err)
	} else if len(idle) > 0 {
		r.IdleApps, r.IdleCurrency = idle, cur
	}

	if errs, err := s.digestErrors(project, from); err != nil {
		fail("error tracking", err)
	} else if len(errs) > 0 {
		r.NewErrors = errs
	}

	if rec, err := s.store.GetAccessReviews(project); err != nil {
		fail("access review", err)
	} else {
		r.AccessReview = digestAccessReviewOf(rec, to)
	}

	if as, err := s.store.ListApprovals(); err == nil {
		for _, a := range as {
			if a.Project == project && a.Status == "pending" {
				r.Approvals++
				if len(a.Approvals) > 0 {
					p := digestPartial{ID: a.ID, Environment: a.Environment, Summary: a.Summary, ApprovedBy: a.ApproverNames(), Required: a.Required}
					if pe := s.protectionFor(a); pe != nil {
						p.Required = pe.RequiredApprovals()
					}
					r.Partial = append(r.Partial, p)
				}
			}
		}
	}
	return r
}

// ---------- rendering ----------

func pct(f float64) string {
	return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.2f", f), "0"), ".0")
}

func human(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	case d >= time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%d s", sec)
}

func (r *digestReport) title() string {
	what := map[string]string{"week": "Weekly", "day": "Daily"}[r.Period]
	return fmt.Sprintf("%s digest: %s (%s – %s)", what, r.Project, r.From.Format("Jan 2"), r.To.Add(-time.Second).Format("Jan 2"))
}

// lines are the digest as short text lines (chat channels, the email's
// plain part).
func (r *digestReport) lines() []string {
	var l []string
	d := r.Deploys
	dl := fmt.Sprintf("Deploys: %d", d.Count)
	if d.Count > 0 {
		dl += fmt.Sprintf(", %d failed (change failure rate %s%%)", d.Failed, pct(100*d.FailureRate))
	}
	if d.Rollbacks > 0 {
		dl += fmt.Sprintf(", %d rollback(s)", d.Rollbacks)
	}
	l = append(l, dl)
	if r.Builds.Count > 0 {
		l = append(l, fmt.Sprintf("Builds: %d, %d failed", r.Builds.Count, r.Builds.Failed))
	}
	al := fmt.Sprintf("Alerts: %d fired", r.Alerts.Fired)
	if r.Alerts.Resolved > 0 {
		al += fmt.Sprintf(", %d resolved in %s on average", r.Alerts.Resolved, human(r.Alerts.ResolveMean))
	}
	if len(r.Alerts.Top) > 0 {
		var t []string
		for _, c := range r.Alerts.Top {
			t = append(t, fmt.Sprintf("%s ×%d", c.Name, c.Count))
		}
		al += " (" + strings.Join(t, ", ") + ")"
	}
	l = append(l, al)
	if r.Incidents.Opened+r.Incidents.Resolved > 0 {
		il := fmt.Sprintf("Incidents: %d opened, %d resolved", r.Incidents.Opened, r.Incidents.Resolved)
		if r.Incidents.MTTA > 0 {
			il += ", acknowledged in " + human(r.Incidents.MTTA) + " on average (MTTA)"
		}
		if r.Incidents.MTTR > 0 {
			il += ", resolved in " + human(r.Incidents.MTTR) + " on average (MTTR)"
		}
		l = append(l, il)
	}
	if d.RestoreMean > 0 {
		l = append(l, "Time to restore: "+human(d.RestoreMean)+" on average")
	}
	if len(r.Uptime) > 0 {
		var u []string
		for _, c := range r.Uptime {
			v := "no data"
			if c.Uptime != nil {
				v = pct(*c.Uptime) + "%"
			}
			u = append(u, c.Check+" "+v)
		}
		l = append(l, "Uptime: "+strings.Join(u, ", "))
	}
	if len(r.SLOs) > 0 {
		var u []string
		for i, o := range r.SLOs {
			if i == 4 {
				u = append(u, fmt.Sprintf("and %d more", len(r.SLOs)-4))
				break
			}
			u = append(u, fmt.Sprintf("%s/%s %s: %s%% budget left", o.App, o.Service, o.Objective, pct(math.Max(0, 100*o.BudgetLeft))))
		}
		l = append(l, "SLOs: "+strings.Join(u, "; "))
	}
	if c := r.Cost; c != nil {
		cl := fmt.Sprintf("Cost: %.2f %s a month", c.Forecast, c.Currency)
		if c.Budget != nil {
			cl += fmt.Sprintf(" (%s%% of the %.2f budget)", pct(c.Percent), *c.Budget)
		}
		l = append(l, cl)
	}
	if m := r.LastMonth; m != nil {
		t, _ := monthStart(m.Month)
		ml := fmt.Sprintf("Last month's cost (%s): %.2f %s reserved", t.Format("January 2006"), m.Reserved, m.Currency)
		if m.Used != nil {
			ml += fmt.Sprintf(", %.2f %s used", *m.Used, m.Currency)
		}
		if m.Status != "final" {
			ml += " (not final yet)"
		}
		l = append(l, ml)
	}
	if len(r.Vulnerabilities) > 0 {
		l = append(l, fmt.Sprintf("Vulnerabilities: %d new finding(s): %s", len(r.Vulnerabilities), strings.Join(r.Vulnerabilities[:min(3, len(r.Vulnerabilities))], "; ")))
	}
	for _, e := range r.Expiring {
		l = append(l, fmt.Sprintf("Expires: %s %s on %s", e.Kind, e.Name, e.At.Format("Mon Jan 2 15:04 MST")))
	}
	if n := len(r.StaleSecrets); n > 0 {
		var u []string
		for i, k := range r.StaleSecrets {
			if i == 5 {
				u = append(u, fmt.Sprintf("and %d more", n-5))
				break
			}
			at := ""
			if k.Estimated {
				at = ">"
			}
			u = append(u, fmt.Sprintf("%s %s (%s%d d)", k.Owner, k.Key, at, k.AgeDays))
		}
		l = append(l, fmt.Sprintf("Stale secrets: %d key(s) not rotated in time: %s", n, strings.Join(u, ", ")))
	}
	if sr := r.SecretRotations; sr != nil {
		line := fmt.Sprintf("Secret rotation: %d key(s) rotated on schedule", sr.Rotated)
		if sr.Waiting > 0 {
			line += fmt.Sprintf(", %d waiting (approval or hold)", sr.Waiting)
		}
		if len(sr.Failed) > 0 {
			line += fmt.Sprintf(", %d failing: %s", len(sr.Failed), strings.Join(sr.Failed[:min(5, len(sr.Failed))], ", "))
		}
		l = append(l, line)
	}
	if n := len(r.IdleApps); n > 0 {
		var u []string
		var total float64
		priced := false
		for i, a := range r.IdleApps {
			if a.Cost != nil {
				total += *a.Cost
				priced = true
			}
			if i == 5 {
				u = append(u, fmt.Sprintf("and %d more", n-5))
				continue
			}
			if i < 5 {
				u = append(u, fmt.Sprintf("%s (%s)", a.App, strings.Join(a.Reasons, "; ")))
			}
		}
		cost := ""
		if priced && r.IdleCurrency != "" {
			cost = fmt.Sprintf(", about %s %s a month", money2(total), r.IdleCurrency)
		}
		l = append(l, fmt.Sprintf("Idle apps: %d unused%s: %s", n, cost, strings.Join(u, ", ")))
	}
	if n := len(r.NewErrors); n > 0 {
		var u []string
		back := 0
		for i, e := range r.NewErrors {
			if e.Regression {
				back++
			}
			if i < 5 {
				u = append(u, fmt.Sprintf("%s %s: %s (%d)", e.App, e.Service, truncate(e.Title, 80), e.Count))
			} else if i == 5 {
				u = append(u, fmt.Sprintf("and %d more", n-5))
			}
		}
		again := ""
		if back > 0 {
			again = fmt.Sprintf(" (%d came back)", back)
		}
		l = append(l, fmt.Sprintf("New errors: %d%s: %s", n, again, strings.Join(u, ", ")))
	}
	if a := r.AccessReview; a != nil {
		last := "never reviewed"
		if a.LastAt != nil {
			last = fmt.Sprintf("last reviewed %s by %s", a.LastAt.UTC().Format("2006-01-02"), a.LastBy)
		}
		l = append(l, fmt.Sprintf("Access review: overdue (every %d days), %s", a.EveryDays, last))
	}
	if r.Approvals > 0 {
		l = append(l, fmt.Sprintf("Approvals waiting: %d", r.Approvals))
	}
	for _, p := range r.Partial {
		l = append(l, fmt.Sprintf("Partly approved: %s in %s, %d of %d (%s)", p.Summary, p.Environment, len(p.ApprovedBy), p.Required, strings.Join(p.ApprovedBy, ", ")))
	}
	for _, e := range r.Errors {
		l = append(l, "(not included: "+e+")")
	}
	return l
}

func (r *digestReport) text() string {
	return strings.Join(r.lines(), "\n")
}

var digestHTML = template.Must(template.New("digest").Parse(`<!DOCTYPE html>
<html><body style="font-family:-apple-system,Segoe UI,Helvetica,Arial,sans-serif;color:#1f2328;max-width:640px;margin:0 auto;padding:16px">
<h2 style="font-size:18px;margin:0 0 4px">{{.Title}}</h2>
<p style="color:#59636e;font-size:13px;margin:0 0 16px">{{.From}} – {{.To}} (UTC)</p>
<table style="border-collapse:collapse;width:100%;font-size:14px">
{{range .Rows}}<tr><td style="padding:6px 12px 6px 0;border-top:1px solid #d1d9e0;color:#59636e;vertical-align:top;white-space:nowrap">{{.K}}</td><td style="padding:6px 0;border-top:1px solid #d1d9e0">{{.V}}</td></tr>
{{end}}</table>
<p style="color:#59636e;font-size:12px;margin-top:16px">Sent by flotila. The project's settings choose when and where.</p>
</body></html>`))

func (r *digestReport) html() string {
	type row struct{ K, V string }
	var rows []row
	for _, line := range r.lines() {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			k, v = "", line
		}
		rows = append(rows, row{k, v})
	}
	var b strings.Builder
	_ = digestHTML.Execute(&b, map[string]any{"Title": r.title(), "From": r.From.Format("Mon Jan 2 15:04"), "To": r.To.Format("Mon Jan 2 15:04"), "Rows": rows})
	return b.String()
}

// ---------- sending ----------

// digestChannels checks the digest's channels: they exist, take the
// project, and are not PagerDuty or Opsgenie (a digest is no incident).
func (s *Server) digestChannels(project string, names []string) error {
	for _, n := range names {
		c, err := s.store.GetChannel(n)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("digest.channels: no channel %q", n)
		} else if err != nil {
			return err
		}
		if c.Kind == "pagerduty" || c.Kind == "opsgenie" {
			return fmt.Errorf("digest.channels: %q is a %s channel (incidents only)", n, map[string]string{"pagerduty": "PagerDuty", "opsgenie": "Opsgenie"}[c.Kind])
		}
		if len(c.Projects) > 0 && !slices.Contains(c.Projects, project) {
			return fmt.Errorf("digest.channels: channel %q is limited to other projects", n)
		}
	}
	return nil
}

// sendDigest delivers the report to the digest's channels.
func (s *Server) sendDigest(d *app.Digest, r *digestReport) []error {
	e := event{Event: "digest", Project: r.Project, Name: r.title(), Detail: r.text(), Time: time.Now().UTC(), html: r.html()}
	var errs []error
	for _, n := range d.Channels {
		c, err := s.store.GetChannel(n)
		if err == nil {
			err = deliver(c, e)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
			slog.Warn("digest: delivery failed", "project", r.Project, "channel", n, "err", err)
		}
	}
	return errs
}

// Digests sends each project's digest when due, under a lease.
func (s *Server) Digests(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("digests", func() { s.digestsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) digestsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeDigestLease(replicaID, now, now.Add(10*time.Minute)); err != nil || !ok {
		return
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return
	}
	for _, p := range projects {
		if p.Digest == nil || p.IsArchived() { // an archived project sends none
			continue
		}
		due := p.Digest.LastDue(now)
		st, err := s.store.GetDigestState(p.Name)
		if err != nil {
			continue
		}
		// Due and not sent for it; a digest missed by more than half its
		// period (the control plane was down) waits for the next one.
		if !st.Due.Before(due) || now.Sub(due) > p.Digest.Period()/2 {
			continue
		}
		dctx, cancel := context.WithTimeout(ctx, digestTimeout)
		rep := s.projectDigest(dctx, p, due.Add(-p.Digest.Period()), due)
		cancel()
		errs := s.sendDigest(p.Digest, rep)
		st.Due, st.Sent, st.Error = due, time.Now().UTC(), ""
		if err := errors.Join(errs...); err != nil {
			st.Error = err.Error()
		}
		if err := s.store.PutDigestState(p.Name, st); err != nil {
			slog.Warn("digest: state", "project", p.Name, "err", err)
		}
	}
}

// ---------- API ----------

// GET /api/projects/{project}/digest[?period=day|week]: the digest of the
// period that ends now, with its text and HTML, and when it was last sent.
func (s *Server) getDigest(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	period := 7 * 24 * time.Hour
	switch r.URL.Query().Get("period") {
	case "day":
		period = 24 * time.Hour
	case "", "week":
		if q := r.URL.Query().Get("period"); q == "" && p.Digest != nil {
			period = p.Digest.Period()
		}
	default:
		httpErr(w, 422, errors.New("period: day or week"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), digestTimeout)
	defer cancel()
	to := time.Now().UTC().Truncate(time.Minute)
	rep := s.projectDigest(ctx, p, to.Add(-period), to)
	out := map[string]any{"report": rep, "title": rep.title(), "text": rep.text(), "html": rep.html(), "digest": p.Digest}
	if st, err := s.store.GetDigestState(p.Name); err == nil && !st.Sent.IsZero() {
		out["last_sent"] = st.Sent
		if st.Error != "" {
			out["last_error"] = st.Error
		}
	}
	writeJSON(w, out)
}

// POST /api/projects/{project}/digest/send: send the digest of the period
// that ends now to its channels.
func (s *Server) sendDigestNow(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if p.Digest == nil {
		httpErr(w, 422, errors.New("the project has no digest; set its frequency and channels first"))
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), digestTimeout)
	defer cancel()
	to := time.Now().UTC().Truncate(time.Minute)
	rep := s.projectDigest(ctx, p, to.Add(-p.Digest.Period()), to)
	errs := s.sendDigest(p.Digest, rep)
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	if len(errs) == len(p.Digest.Channels) {
		httpErr(w, 502, errors.New(strings.Join(msgs, "; ")))
		return
	}
	writeJSON(w, map[string]any{"sent": len(p.Digest.Channels) - len(errs), "errors": msgs})
}
