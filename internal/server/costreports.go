package server

// Monthly cost reports: for chargeback, last month's numbers per project.
// A loop under a lease samples each project's cost estimate
// (server/costs.go) every hour and adds it to the month's record in
// flotila/cost-reports/<project>/<YYYY-MM>; a report is the averages of
// those samples applied to the part of the month they cover. At the
// month's end the record is final, and a project whose digest has
// cost_report gets it sent to the digest's channels (email with the CSV
// attached). Records are kept 24 months. The running month's report is a
// partial one; POST adds a sample taken now without storing it.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// costSampleEvery: one sample an hour.
const costSampleEvery = time.Hour

// costLine is one app or database in a report.
type costLine struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Environment  string    `json:"environment"`
	Instances    float64   `json:"instances"` // averages over the samples
	CPU          float64   `json:"cpu"`       // MHz reserved
	MemoryMB     float64   `json:"memory_mb"` //
	Volumes      float64   `json:"volumes"`   //
	Reserved     app.Cost  `json:"reserved"`  // for the report's span
	Used         *app.Cost `json:"used,omitempty"`
	UsedCPU      *float64  `json:"used_cpu,omitempty"`
	UsedMemoryMB *float64  `json:"used_memory_mb,omitempty"`
	monthly      app.Cost  // the average reserved rate for a whole month
}

// costSum is an environment's or the project's total.
type costSum struct {
	Reserved app.Cost  `json:"reserved"`
	Used     *app.Cost `json:"used,omitempty"`
	Monthly  app.Cost  `json:"monthly"` // the average reserved rate for a whole month
	// The budget (app.Budget) against the actual cost on its basis, and
	// the forecast at the month's first sample.
	Budget   *float64 `json:"budget,omitempty"`
	Forecast *float64 `json:"forecast,omitempty"`
	Actual   *float64 `json:"actual,omitempty"`
	Percent  *float64 `json:"percent,omitempty"` // actual of the budget
}

// costMonthReport is a project's month as the API, CSV and email show it.
type costMonthReport struct {
	Project        string              `json:"project"`
	Month          string              `json:"month"`
	Status         string              `json:"status"` // final | partial
	From           time.Time           `json:"from"`
	To             time.Time           `json:"to"`
	Hours          float64             `json:"hours"` // of From-To
	MonthHours     float64             `json:"month_hours"`
	Samples        int                 `json:"samples"`
	UsedSamples    int                 `json:"used_samples"`
	Currency       string              `json:"currency"`
	Pricing        *app.Pricing        `json:"pricing,omitempty"`
	PricingChanged bool                `json:"pricing_changed,omitempty"`
	BudgetBasis    string              `json:"budget_basis,omitempty"`
	Items          []costLine          `json:"items"`
	Environments   map[string]*costSum `json:"environments"`
	Total          costSum             `json:"total"`
	Notes          []string            `json:"notes"`
}

func monthStart(month string) (time.Time, error) {
	return time.Parse("2006-01", month)
}

func samePricing(a, b *app.Pricing) bool {
	return a.Currency == b.Currency && a.CPU == b.CPU && a.Memory == b.Memory && a.Volume == b.Volume && a.VolumeSizeGB == b.VolumeSizeGB && a.GPU == b.GPU
}

// mergeCostSample adds one estimate (with prices) to a month's record.
func mergeCostSample(rec *store.CostRecord, rep *costReport, budget *app.Budget, now time.Time) {
	used := rep.RunningErr == nil
	if rec.Samples == 0 {
		rec.First = now
		if rep.Total != nil && rep.Total.Cost != nil {
			rec.StartReserved = rep.Total.Cost.Total
		}
		if used && rep.Total != nil && rep.Total.RunningCost != nil {
			v := rep.Total.RunningCost.Total
			rec.StartUsed = &v
		}
		for e, c := range rep.Envs {
			var pair [2]*float64
			if c.Cost != nil {
				v := c.Cost.Total
				pair[0] = &v
			}
			if used && c.RunningCost != nil {
				v := c.RunningCost.Total
				pair[1] = &v
			}
			if rec.StartEnvs == nil {
				rec.StartEnvs = map[string][2]*float64{}
			}
			rec.StartEnvs[e] = pair
		}
	}
	rec.Last = now
	rec.Samples++
	if used {
		rec.Used++
	}
	if rec.Pricing != nil && !samePricing(rec.Pricing, rep.Pricing) {
		rec.PricingChanged = true
	}
	p := *rep.Pricing
	p.UpdatedBy = ""
	rec.Pricing = &p
	rec.Budget = budget
	idx := map[string]int{}
	for i, it := range rec.Items {
		idx[it.ID] = i
	}
	for _, it := range rep.Items {
		i, ok := idx[it.ID]
		if !ok {
			rec.Items = append(rec.Items, store.CostRecordItem{ID: it.ID, Kind: it.Kind, Env: it.Environment})
			i = len(rec.Items) - 1
			idx[it.ID] = i
		}
		r := &rec.Items[i]
		r.Instances += float64(it.Instances)
		r.CPU += float64(it.Reserved.CPU)
		r.MemoryMB += float64(it.Reserved.MemoryMB)
		r.Volumes += float64(it.Reserved.Volumes)
		if it.Cost != nil {
			r.Cost = r.Cost.Add(*it.Cost)
		}
		if used && it.Running != nil {
			r.UsedCPU += float64(it.Running.CPU)
			r.UsedMB += float64(it.Running.MemoryMB)
			if it.RunningCost != nil {
				r.UsedCost = r.UsedCost.Add(*it.RunningCost)
			}
		}
	}
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// costMonthOf turns a record into its report.
func costMonthOf(rec *store.CostRecord) *costMonthReport {
	start, _ := monthStart(rec.Month)
	end := start.AddDate(0, 1, 0)
	from, to := rec.First, rec.Last
	if from.Sub(start) <= 2*costSampleEvery {
		from = start
	}
	if rec.Final {
		to = end
	}
	if to.Before(from) {
		to = from
	}
	if to.After(end) {
		to = end
	}
	r := &costMonthReport{Project: rec.Project, Month: rec.Month, Status: "partial", From: from, To: to,
		Hours: round1(to.Sub(from).Hours()), MonthHours: end.Sub(start).Hours(), Samples: rec.Samples, UsedSamples: rec.Used,
		Pricing: rec.Pricing, PricingChanged: rec.PricingChanged, Items: []costLine{}, Environments: map[string]*costSum{}, Notes: []string{}}
	if rec.Final {
		r.Status = "final"
	}
	if rec.Pricing != nil {
		r.Currency = rec.Pricing.Currency
	}
	share := to.Sub(from).Hours() / r.MonthHours
	avg := func(v float64, n int) float64 { return round1(v / float64(n)) }
	for _, it := range rec.Items {
		if rec.Samples == 0 {
			break
		}
		l := costLine{ID: it.ID, Kind: it.Kind, Environment: it.Env,
			Instances: avg(it.Instances, rec.Samples), CPU: avg(it.CPU, rec.Samples), MemoryMB: avg(it.MemoryMB, rec.Samples), Volumes: avg(it.Volumes, rec.Samples),
			Reserved: it.Cost.Scale(share / float64(rec.Samples)), monthly: it.Cost.Scale(1 / float64(rec.Samples))}
		if rec.Used > 0 {
			u := it.UsedCost.Scale(share / float64(rec.Used))
			c, m := avg(it.UsedCPU, rec.Used), avg(it.UsedMB, rec.Used)
			l.Used, l.UsedCPU, l.UsedMemoryMB = &u, &c, &m
		}
		r.Items = append(r.Items, l)
	}
	slices.SortFunc(r.Items, func(a, b costLine) int {
		return cmp.Or(cmp.Compare(b.Reserved.Total, a.Reserved.Total), strings.Compare(a.ID, b.ID))
	})
	for _, l := range r.Items {
		e := r.Environments[l.Environment]
		if e == nil {
			e = &costSum{}
			r.Environments[l.Environment] = e
		}
		for _, s := range []*costSum{e, &r.Total} {
			s.Reserved = s.Reserved.Add(l.Reserved)
			s.Monthly = s.Monthly.Add(l.monthly)
			if l.Used != nil {
				if s.Used == nil {
					s.Used = &app.Cost{}
				}
				*s.Used = s.Used.Add(*l.Used)
			}
		}
	}

	// The budget at the latest sample, against the cost on its basis.
	if b := rec.Budget; b != nil {
		b.Normalize()
		r.BudgetBasis = b.Basis
		set := func(s *costSum, amount float64, start [2]*float64) {
			if s == nil || amount <= 0 {
				return
			}
			s.Budget = &amount
			var actual *app.Cost
			s.Forecast = start[0]
			actual = &s.Reserved
			if b.Basis == app.BudgetRunning {
				s.Forecast, actual = start[1], s.Used
			}
			if actual != nil {
				a := actual.Total
				p := round1(a / amount * 100)
				s.Actual, s.Percent = &a, &p
			}
		}
		set(&r.Total, b.Monthly, [2]*float64{&rec.StartReserved, rec.StartUsed})
		for e, amount := range b.Environments {
			if r.Environments[e] == nil {
				r.Environments[e] = &costSum{}
			}
			set(r.Environments[e], amount, rec.StartEnvs[e])
		}
	}

	if !rec.Final {
		r.Notes = append(r.Notes, fmt.Sprintf("The month is not over: the costs up to %s.", to.Format("Jan 2 15:04 MST")))
	}
	if from.After(start) {
		r.Notes = append(r.Notes, fmt.Sprintf("Sampled from %s: the time before (before the project or its first sample) is not counted.", from.Format("Jan 2 15:04 MST")))
	}
	switch {
	case rec.Used == 0:
		r.Notes = append(r.Notes, "No used costs: the metrics were not there (Components: Autoscaler and metrics).")
	case rec.Used < rec.Samples:
		r.Notes = append(r.Notes, fmt.Sprintf("Used costs from %d of %d samples: the metrics were not always there.", rec.Used, rec.Samples))
	}
	if rec.PricingChanged {
		r.Notes = append(r.Notes, "The prices changed during the month: each hour is priced at the prices of the time; the prices shown are the latest.")
	}
	return r
}

func (r *costMonthReport) title() string {
	t, _ := monthStart(r.Month)
	s := fmt.Sprintf("Cost report: %s, %s", r.Project, t.Format("January 2006"))
	if r.Status != "final" {
		s += " (so far)"
	}
	return s
}

func money2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// csv is the report as CSV: a row per app and database, then a row per
// environment and one for the project.
func (r *costMonthReport) csv() []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"month", "status", "from", "to", "project", "environment", "kind", "id", "instances", "cpu_mhz", "memory_mb", "volumes",
		"reserved_cpu", "reserved_memory", "reserved_volumes", "reserved_total", "used_total", "budget", "currency"})
	f1 := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	opt := func(v *float64) string {
		if v == nil {
			return ""
		}
		return money2(*v)
	}
	usedOf := func(c *app.Cost) *float64 {
		if c == nil {
			return nil
		}
		return &c.Total
	}
	row := func(env, kind, id string, n, cpu, mem, vol string, c app.Cost, used, budget *float64) {
		_ = w.Write([]string{r.Month, r.Status, r.From.Format(time.RFC3339), r.To.Format(time.RFC3339), r.Project, env, kind, id, n, cpu, mem, vol,
			money2(c.CPU), money2(c.Memory), money2(c.Volumes), money2(c.Total), opt(used), opt(budget), r.Currency})
	}
	for _, l := range r.Items {
		row(l.Environment, l.Kind, l.ID, f1(l.Instances), f1(l.CPU), f1(l.MemoryMB), f1(l.Volumes), l.Reserved, usedOf(l.Used), nil)
	}
	for _, e := range slices.Sorted(maps.Keys(r.Environments)) {
		s := r.Environments[e]
		row(e, "environment", "", "", "", "", "", s.Reserved, usedOf(s.Used), s.Budget)
	}
	row("", "project", "", "", "", "", "", r.Total.Reserved, usedOf(r.Total.Used), r.Total.Budget)
	w.Flush()
	return b.Bytes()
}

// lines are the report as short text lines (chat, the email).
func (r *costMonthReport) lines() []string {
	cur := " " + r.Currency
	l := []string{fmt.Sprintf("Period: %s – %s (%s h of %s)", r.From.Format("Jan 2 15:04"), r.To.Format("Jan 2 15:04"), pct(r.Hours), pct(r.MonthHours))}
	t := "Reserved: " + money2(r.Total.Reserved.Total) + cur
	if r.Total.Used != nil {
		t += ", used: " + money2(r.Total.Used.Total) + cur
	}
	l = append(l, t)
	if s := r.Total; s.Budget != nil {
		b := fmt.Sprintf("Budget: %s%s", money2(*s.Budget), cur)
		if s.Percent != nil {
			b += fmt.Sprintf(", %s%% spent (%s)", pct(*s.Percent), r.BudgetBasis)
		}
		if s.Forecast != nil {
			b += fmt.Sprintf("; forecast at the month's start %s%s", money2(*s.Forecast), cur)
		}
		l = append(l, b)
	}
	for _, e := range slices.Sorted(maps.Keys(r.Environments)) {
		s := r.Environments[e]
		el := "Environment " + e + ": " + money2(s.Reserved.Total) + cur + " reserved"
		if s.Used != nil {
			el += ", " + money2(s.Used.Total) + cur + " used"
		}
		if s.Budget != nil && s.Percent != nil {
			el += fmt.Sprintf(" (%s%% of %s)", pct(*s.Percent), money2(*s.Budget))
		}
		l = append(l, el)
	}
	if len(r.Items) > 0 {
		var top []string
		for _, it := range r.Items[:min(5, len(r.Items))] {
			top = append(top, strings.ReplaceAll(it.ID, app.Sep, "/")+" "+money2(it.Reserved.Total))
		}
		l = append(l, "Top: "+strings.Join(top, ", "))
	}
	for _, n := range r.Notes {
		l = append(l, "Note: "+n)
	}
	return l
}

func (r *costMonthReport) html() string {
	type row struct{ K, V string }
	var rows []row
	for _, line := range r.lines() {
		k, v, _ := strings.Cut(line, ": ")
		rows = append(rows, row{k, v})
	}
	var b strings.Builder
	_ = digestHTML.Execute(&b, map[string]any{"Title": r.title(), "From": r.From.Format("Mon Jan 2 15:04"), "To": r.To.Format("Mon Jan 2 15:04"), "Rows": rows})
	return b.String()
}

func (r *costMonthReport) filename() string { return "cost-" + r.Project + "-" + r.Month + ".csv" }

// sendCostReport delivers a report to the digest's channels.
func (s *Server) sendCostReport(d *app.Digest, r *costMonthReport) []error {
	e := event{Event: "digest", Project: r.Project, Name: r.title(), Detail: strings.Join(r.lines(), "\n"), Time: time.Now().UTC(), html: r.html(),
		files: []mailFile{{Name: r.filename(), Type: "text/csv", Data: r.csv()}}}
	var errs []error
	for _, n := range d.Channels {
		c, err := s.store.GetChannel(n)
		if err == nil {
			err = deliver(c, e)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
			slog.Warn("cost report: delivery failed", "project", r.Project, "channel", n, "err", err)
		}
	}
	return errs
}

// ---------- the loop ----------

// CostReports samples the projects' costs every hour, under a lease.
func (s *Server) CostReports(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("cost-reports", func() { s.costReportsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) costReportsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeCostReportLease(replicaID, now, now.Add(15*time.Minute)); err != nil || !ok {
		return
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return
	}
	months, err := s.store.ListCostMonths()
	if err != nil {
		return
	}
	for _, p := range projects {
		if err := s.costReportProject(ctx, p, months[p.Name], now); err != nil {
			slog.Warn("cost report", "project", p.Name, "err", err)
		}
	}
	s.costAnomaliesOnce(projects, now)
	// Keep 24 months (of deleted projects too: the reports outlive them).
	cutoff := store.CostMonth(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -store.CostReportMonths, 0))
	for project, ms := range months {
		for _, m := range ms {
			if m <= cutoff {
				s.store.DeleteCostRecord(project, m)
			}
		}
	}
}

// costReportProject finishes the project's earlier months (months: those
// it has records of) and samples the running one when an hour has passed.
func (s *Server) costReportProject(ctx context.Context, p *app.Project, months []string, now time.Time) error {
	month := store.CostMonth(now)
	thisStart, _ := monthStart(month)
	prev := store.CostMonth(thisStart.AddDate(0, -1, 0))
	for _, m := range months {
		if m >= month {
			continue
		}
		rec, err := s.store.GetCostRecord(p.Name, m)
		if err != nil {
			continue
		}
		// Sent once, on the month's first day (retried hourly that day).
		send := m == prev && p.Digest != nil && p.Digest.CostReport && len(p.Digest.Channels) > 0 && !rec.Delivered && now.Sub(thisStart) < 24*time.Hour
		if rec.Final && !send {
			continue
		}
		rec.Final = true
		if send {
			if errs := s.sendCostReport(p.Digest, costMonthOf(rec)); len(errs) < len(p.Digest.Channels) {
				rec.Delivered = true
			}
		}
		if err := s.store.PutCostRecord(rec); err != nil {
			return err
		}
	}

	rec, err := s.store.GetCostRecord(p.Name, month)
	if errors.Is(err, store.ErrNotFound) {
		rec = &store.CostRecord{Project: p.Name, Month: month}
	} else if err != nil {
		return err
	}
	if rec.Samples > 0 && now.Sub(rec.Last) < costSampleEvery-5*time.Minute {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rep, err := s.projectCosts(cctx, p.Name, "")
	if err != nil {
		return err
	}
	if rep.Pricing == nil {
		return nil // no prices: nothing to report
	}
	mergeCostSample(rec, rep, p.Budget, now)
	if err := s.store.PutCostRecord(rec); err != nil {
		return err
	}
	if err := s.recordCostHour(p.Name, rep, now); err != nil { // cost anomalies (costanomalies.go)
		return fmt.Errorf("cost anomalies: %w", err)
	}
	return nil
}

// lastMonthCost is the previous month's report of the project (digests),
// nil without one.
func (s *Server) lastMonthCost(project string, at time.Time) *costMonthReport {
	start := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
	rec, err := s.store.GetCostRecord(project, store.CostMonth(start.AddDate(0, -1, 0)))
	if err != nil || rec.Samples == 0 {
		return nil
	}
	return costMonthOf(rec)
}

// ---------- API ----------

var monthRe = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

// GET /api/costs/reports[?project=]: the months with a report, per
// project where the caller is an admin.
func (s *Server) listCostReports(w http.ResponseWriter, r *http.Request) {
	months, err := s.store.ListCostMonths()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id := who(r)
	type entry struct {
		Project string   `json:"project"`
		Months  []string `json:"months"`
	}
	out := []entry{}
	for _, p := range slices.Sorted(maps.Keys(months)) {
		if q := r.URL.Query().Get("project"); q != "" && q != p {
			continue
		}
		if !id.sees(p) || !id.roleIn(p).Allows(auth.Admin) {
			continue
		}
		out = append(out, entry{p, months[p]})
	}
	writeJSON(w, map[string]any{"projects": out, "current": store.CostMonth(time.Now())})
}

// writeCostReport answers with the report as JSON or (?format=csv) CSV.
func writeCostReport(w http.ResponseWriter, r *http.Request, rep *costMonthReport) {
	switch r.URL.Query().Get("format") {
	case "", "json":
		writeJSON(w, rep)
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+rep.filename()+`"`)
		_, _ = w.Write(rep.csv())
	default:
		httpErr(w, 422, errors.New("format: json or csv"))
	}
}

// GET /api/projects/{project}/cost-reports/{month}[?format=json|csv]
func (s *Server) getCostReport(w http.ResponseWriter, r *http.Request) {
	month := r.PathValue("month")
	if !monthRe.MatchString(month) {
		httpErr(w, 422, errors.New("month: YYYY-MM"))
		return
	}
	rec, err := s.store.GetCostRecord(r.PathValue("project"), month)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("no cost report of %s for %s", r.PathValue("project"), month))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeCostReport(w, r, costMonthOf(rec))
}

// POST /api/projects/{project}/cost-reports[?format=json|csv]: the running
// month so far, with a sample taken now (not stored).
func (s *Server) generateCostReport(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	month := store.CostMonth(now)
	rec, err := s.store.GetCostRecord(p.Name, month)
	if errors.Is(err, store.ErrNotFound) {
		rec = &store.CostRecord{Project: p.Name, Month: month}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rep, err := s.projectCosts(ctx, p.Name, "")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if rep.Pricing == nil {
		httpErr(w, 422, errors.New("no prices: set the cluster's prices first (PUT /api/pricing)"))
		return
	}
	mergeCostSample(rec, rep, p.Budget, now)
	out := costMonthOf(rec)
	out.Notes = append([]string{"Generated now: includes a sample of this moment, which is not stored."}, out.Notes...)
	writeCostReport(w, r, out)
}
