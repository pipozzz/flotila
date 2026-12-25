package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Service level objectives (app.SLO), measured from the edge's metrics in
// the autoscaler's Prometheus: requests and 5xx answers per host, and the
// response time histogram. Hosts are summed per service (its domains).
// The burn rates over two windows each become observations of the alert
// kinds slo_fast_burn and slo_slow_burn, so rules, scopes, channels and
// silences work as for any alert.

// sloTarget is one service with objectives.
type sloTarget struct {
	app     *app.App
	service string
	slo     *app.SLO
	hosts   []string
}

func (s *Server) sloTargets() ([]sloTarget, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []sloTarget
	for _, id := range ids {
		a, err := s.store.Get(id)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			if sv.SLO == nil || len(sv.Domains) == 0 {
				continue
			}
			t := sloTarget{app: a, service: sv.Name, slo: sv.SLO}
			for _, d := range sv.Domains {
				t.hosts = append(t.hosts, strings.ToLower(d))
			}
			out = append(out, t)
		}
	}
	return out, nil
}

// sloCounts are a service's requests in one window.
type sloCounts struct {
	Total, Errors float64
	Under         map[int]float64 // requests faster than ms (histogram bucket)
	Hist          float64         // requests in the histogram (its +Inf bucket)
}

// leLabel is a bucket bound in ms as Prometheus labels it (seconds).
func leLabel(ms int) string { return strconv.FormatFloat(float64(ms)/1000, 'g', -1, 64) }

// sloMeasure reads the counts of each window for the targets.
func sloMeasure(ctx context.Context, prom string, targets []sloTarget, windows []string) (map[string]map[string]*sloCounts, error) {
	host := map[string]string{} // host → app/service
	var les []string
	for _, t := range targets {
		for _, h := range t.hosts {
			host[h] = t.app.ID + "/" + t.service
		}
		if l := t.slo.Latency; l != nil && !slices.Contains(les, leLabel(l.Ms)) {
			les = append(les, leLabel(l.Ms))
		}
	}
	out := map[string]map[string]*sloCounts{}
	for _, w := range windows {
		per := map[string]*sloCounts{}
		at := func(h string) *sloCounts {
			k, ok := host[h]
			if !ok {
				return nil
			}
			if per[k] == nil {
				per[k] = &sloCounts{Under: map[int]float64{}}
			}
			return per[k]
		}
		qs := []string{
			`sum by (host) (increase(caddy_http_requests_total{handler="subroute"}[` + w + `]))`,
			`sum by (host) (increase(caddy_http_request_duration_seconds_count{handler="subroute",code=~"5.."}[` + w + `]))`,
		}
		if len(les) > 0 {
			qs = append(qs, `sum by (host, le) (increase(caddy_http_request_duration_seconds_bucket{handler="subroute",le=~"`+strings.Join(append(slices.Clone(les), `\\+Inf`), "|")+`"}[`+w+`]))`)
		}
		for i, q := range qs {
			res, err := promQuery(ctx, prom, q)
			if err != nil {
				return nil, err
			}
			for _, m := range res {
				c := at(strings.ToLower(m.Metric["host"]))
				if c == nil || math.IsNaN(m.Value) {
					continue
				}
				switch i {
				case 0:
					c.Total += m.Value
				case 1:
					c.Errors += m.Value
				case 2:
					if m.Metric["le"] == "+Inf" {
						c.Hist += m.Value
					} else if f, err := strconv.ParseFloat(m.Metric["le"], 64); err == nil {
						c.Under[int(math.Round(f*1000))] += m.Value
					}
				}
			}
		}
		out[w] = per
	}
	return out, nil
}

// objective is one objective of a target with its bad and total counts in
// a window.
func objectiveCounts(t sloTarget, c *sloCounts, kind string) (bad, total, target float64) {
	if c == nil {
		return 0, 0, 0
	}
	switch kind {
	case "availability":
		return c.Errors, c.Total, t.slo.Availability
	default:
		l := t.slo.Latency
		return math.Max(0, c.Hist-c.Under[l.Ms]), c.Hist, l.Percentile
	}
}

func objectiveKinds(o *app.SLO) []string {
	var out []string
	if o.Availability > 0 {
		out = append(out, "availability")
	}
	if o.Latency != nil {
		out = append(out, "latency")
	}
	return out
}

func objectiveText(o *app.SLO, kind string) string {
	if kind == "availability" {
		return fmt.Sprintf("availability %g%%", o.Availability)
	}
	return fmt.Sprintf("p%g under %d ms", o.Latency.Percentile, o.Latency.Ms)
}

// sloObservations are the burn rates for the alert rules.
func (s *Server) sloObservations(ctx context.Context, prom string, add func(kind, target, job string, value float64, detail func(float64) string)) error {
	targets, err := s.sloTargets()
	if err != nil || len(targets) == 0 {
		return err
	}
	counts, err := sloMeasure(ctx, prom, targets, []string{"5m", "30m", "1h", "6h"})
	if err != nil {
		return err
	}
	for _, t := range targets {
		k := t.app.ID + "/" + t.service
		for _, kind := range objectiveKinds(t.slo) {
			for _, speed := range []string{"fast", "slow"} {
				ws := app.BurnWindows[speed]
				lb, lt, target := objectiveCounts(t, counts[ws[0]][k], kind)
				sb, st, _ := objectiveCounts(t, counts[ws[1]][k], kind)
				burn := app.MultiBurn(app.Burn(lb, lt, target), app.Burn(sb, st, target))
				if math.IsNaN(burn) {
					continue
				}
				svc, what, long := t.service, objectiveText(t.slo, kind), ws[0]
				add("slo_"+speed+"_burn", k+"/"+kind, t.app.ID, burn, func(th float64) string {
					return fmt.Sprintf("service %s burns its error budget (%s) %.1fx as fast as the objective allows over %s and %s (alert at %gx); at this rate the %s budget lasts %s",
						svc, what, burn, long, ws[1], th, t.slo.WindowName(), lasts(t.slo.WindowDuration(), burn))
				})
			}
		}
	}
	return nil
}

// lasts is how long a whole budget lasts at a burn rate.
func lasts(window time.Duration, burn float64) string {
	if burn <= 0 {
		return "forever"
	}
	d := time.Duration(float64(window) / burn)
	if d >= 48*time.Hour {
		return fmt.Sprintf("%.0f days", d.Hours()/24)
	}
	return d.Round(time.Minute).String()
}

// sloView is one service's objectives as the API shows them.
type sloView struct {
	App        string          `json:"app"`
	Project    string          `json:"project"`
	Env        string          `json:"environment"`
	Service    string          `json:"service"`
	Window     string          `json:"window"`
	Objectives []objectiveView `json:"objectives"`
	History    []burnPoint     `json:"history,omitempty"`
	Error      string          `json:"error,omitempty"`
	SLO        *app.SLO        `json:"slo"`
}

type objectiveView struct {
	Kind        string             `json:"kind"` // availability, latency
	Objective   string             `json:"objective"`
	Target      float64            `json:"target"` // percent
	Good        *float64           `json:"good"`   // percent good in the window (null: no requests)
	Requests    float64            `json:"requests"`
	BudgetLeft  float64            `json:"budget_left"` // 1 = all of it
	Burn        map[string]float64 `json:"burn"`        // window → burn rate (absent: no requests)
	Exhausted   bool               `json:"exhausted"`
	Fast        bool               `json:"fast_burn"` // over the default fast threshold now
	Slow        bool               `json:"slow_burn"`
	BudgetLasts string             `json:"budget_lasts,omitempty"` // at the 1h burn rate
}

type burnPoint struct {
	Time  int64   `json:"t"`
	Kind  string  `json:"kind"`
	Value float64 `json:"burn"` // the 1h burn rate
}

// measureSLOs fills the views of targets (one Prometheus round per window).
func (s *Server) measureSLOs(ctx context.Context, targets []sloTarget) ([]sloView, error) {
	views := make([]sloView, len(targets))
	for i, t := range targets {
		views[i] = sloView{App: t.app.ID, Project: t.app.Project, Env: t.app.Environment, Service: t.service, Window: t.slo.WindowName(), SLO: t.slo, Objectives: []objectiveView{}}
	}
	if len(targets) == 0 {
		return views, nil
	}
	prom, err := s.prometheus()
	if err != nil {
		for i := range views {
			views[i].Error = "no metrics: " + err.Error()
		}
		return views, nil
	}
	wins := []string{"5m", "30m", "1h", "6h"}
	byWin := map[string][]sloTarget{}
	for _, t := range targets {
		byWin[t.slo.WindowName()] = append(byWin[t.slo.WindowName()], t)
	}
	counts, err := sloMeasure(ctx, prom, targets, wins)
	if err != nil {
		return nil, err
	}
	for w, ts := range byWin {
		c, err := sloMeasure(ctx, prom, ts, []string{w})
		if err != nil {
			return nil, err
		}
		counts[w] = c[w]
	}
	for i, t := range targets {
		k := t.app.ID + "/" + t.service
		for _, kind := range objectiveKinds(t.slo) {
			bad, total, target := objectiveCounts(t, counts[t.slo.WindowName()][k], kind)
			ov := objectiveView{Kind: kind, Objective: objectiveText(t.slo, kind), Target: target, Requests: total,
				BudgetLeft: app.BudgetLeft(bad, total, target), Burn: map[string]float64{}}
			if total > 0 {
				g := 100 * (1 - bad/total)
				ov.Good = &g
			}
			for _, w := range wins {
				b, tt, _ := objectiveCounts(t, counts[w][k], kind)
				if v := app.Burn(b, tt, target); !math.IsNaN(v) {
					ov.Burn[w] = v
				}
			}
			ov.Exhausted = ov.BudgetLeft <= 0
			fast := app.MultiBurn(burnOr(ov.Burn, "1h"), burnOr(ov.Burn, "5m"))
			slow := app.MultiBurn(burnOr(ov.Burn, "6h"), burnOr(ov.Burn, "30m"))
			ov.Fast, ov.Slow = fast >= app.FastBurn, slow >= app.SlowBurn
			if b, ok := ov.Burn["1h"]; ok && b > 0 {
				ov.BudgetLasts = lasts(t.slo.WindowDuration(), b)
			}
			views[i].Objectives = append(views[i].Objectives, ov)
		}
	}
	return views, nil
}

func burnOr(m map[string]float64, w string) float64 {
	if v, ok := m[w]; ok {
		return v
	}
	return math.NaN()
}

// sloHistory is the 1h burn rate of each objective over the SLO window
// (hourly points), for the chart.
func (s *Server) sloHistory(ctx context.Context, t sloTarget) ([]burnPoint, error) {
	prom, err := s.prometheus()
	if err != nil {
		return nil, err
	}
	hosts := strings.Join(t.hosts, "|")
	end := time.Now()
	start := end.Add(-t.slo.WindowDuration())
	var out []burnPoint
	for _, kind := range objectiveKinds(t.slo) {
		var q string
		var target float64
		if kind == "availability" {
			target = t.slo.Availability
			q = `sum(increase(caddy_http_request_duration_seconds_count{handler="subroute",code=~"5..",host=~"` + hosts + `"}[1h])) / sum(increase(caddy_http_requests_total{handler="subroute",host=~"` + hosts + `"}[1h]))`
		} else {
			target = t.slo.Latency.Percentile
			q = `1 - sum(increase(caddy_http_request_duration_seconds_bucket{handler="subroute",le="` + leLabel(t.slo.Latency.Ms) + `",host=~"` + hosts + `"}[1h])) / sum(increase(caddy_http_request_duration_seconds_bucket{handler="subroute",le="+Inf",host=~"` + hosts + `"}[1h]))`
		}
		series, err := promRange(ctx, prom, q, start, end, time.Hour)
		if err != nil {
			return nil, err
		}
		for _, sr := range series {
			for _, p := range sr.Points {
				out = append(out, burnPoint{Time: int64(p[0]), Kind: kind, Value: p[1] / (1 - target/100)})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// getAppSLO: GET /api/apps/{name}/slo: each service's objectives, budget
// and burn, and the burn history.
// appSLOTargets: an app's services with objectives and domains.
func appSLOTargets(a *app.App) []sloTarget {
	var targets []sloTarget
	for _, sv := range a.Services {
		if sv.SLO != nil && len(sv.Domains) > 0 {
			t := sloTarget{app: a, service: sv.Name, slo: sv.SLO}
			for _, d := range sv.Domains {
				t.hosts = append(t.hosts, strings.ToLower(d))
			}
			targets = append(targets, t)
		}
	}
	return targets
}

func (s *Server) getAppSLO(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	targets := appSLOTargets(a)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	views, err := s.measureSLOs(ctx, targets)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for i, t := range targets {
		if views[i].Error != "" {
			continue
		}
		if h, err := s.sloHistory(ctx, t); err != nil {
			slog.Debug("slo history", "app", a.ID, "err", err)
		} else {
			views[i].History = h
		}
	}
	writeJSON(w, map[string]any{"services": views})
}

// listSLOs: GET /api/slos?project=: every service with objectives the
// caller sees, worst budget first.
func (s *Server) listSLOs(w http.ResponseWriter, r *http.Request) {
	id, project := who(r), r.URL.Query().Get("project")
	all, err := s.sloTargets()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var targets []sloTarget
	for _, t := range all {
		if id.sees(t.app.Project) && (project == "" || t.app.Project == project) {
			targets = append(targets, t)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	views, err := s.measureSLOs(ctx, targets)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	worst := func(v sloView) float64 {
		m := math.Inf(1)
		for _, o := range v.Objectives {
			m = math.Min(m, o.BudgetLeft)
		}
		return m
	}
	sort.SliceStable(views, func(i, j int) bool { return worst(views[i]) < worst(views[j]) })
	writeJSON(w, map[string]any{"services": views})
}
