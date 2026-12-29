package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Right-sizing (app.Rightsize): each service's reservation against what
// its busiest instance used over the last 7 or 14 days, from the metrics
// history's Prometheus. Instant queries over subqueries (5-minute steps),
// one set per app, by task group; the control plane builds them, so
// scoping holds as in the history.

var rightsizeRanges = map[string]time.Duration{"7d": 7 * 24 * time.Hour, "14d": 14 * 24 * time.Hour}

// serviceSize is one service's recommendation.
type serviceSize struct {
	App       string       `json:"app"`
	Service   string       `json:"service"`
	Count     int          `json:"count"`
	CPU       app.Resource `json:"cpu"`
	Memory    app.Resource `json:"memory"`
	OOMKills  int          `json:"oom_kills"`
	Throttled float64      `json:"throttled"` // share of the window
	Hours     float64      `json:"hours"`     // of data
	Verdict   string       `json:"verdict"`
	// Autoscaled: Count is the current count; the quota counts the max.
	Autoscaled bool `json:"autoscaled,omitempty"`
	// Auto: the service adjusts its size within these bounds; AutoState:
	// its last change (autosize.go).
	Auto      *app.AutoSize       `json:"auto_size,omitempty"`
	AutoState *store.AutoSizeMark `json:"auto_state,omitempty"`
	// CurrentPreset: the size preset the reservation matches ("" none);
	// Preset: the nearest preset that holds the suggestion (#834).
	CurrentPreset string `json:"current_preset,omitempty"`
	Preset        string `json:"preset,omitempty"`
}

// sizeSavings: what applying every suggestion frees (negative: needs), in
// reservations (memory_max_mb is not reserved).
type sizeSavings struct {
	CPU      int `json:"cpu"`
	MemoryMB int `json:"memory_mb"`
}

// rightsizeQueries are the instant queries of an app, keyed by what they
// measure, each a value per task group.
func rightsizeQueries(job string, rng time.Duration) map[string]string {
	sel := allocSel(job, "app")
	w := promDur(rng)
	busiest := func(metric string) string {
		return fmt.Sprintf(`(max by (task_group) (%s{%s}))[%s:5m]`, metric, sel, w)
	}
	return map[string]string{
		"cpu_p95": `quantile_over_time(0.95, ` + busiest("nomad_client_allocs_cpu_total_ticks") + `)`,
		"cpu_max": `max_over_time(` + busiest("nomad_client_allocs_cpu_total_ticks") + `)`,
		"mem_p95": `quantile_over_time(0.95, ` + busiest("nomad_client_allocs_memory_usage") + `) / 1048576`,
		"mem_max": `max_over_time(` + busiest("nomad_client_allocs_memory_usage") + `) / 1048576`,
		// Samples of the 5-minute subquery: 12 an hour.
		"hours": `count_over_time(` + busiest("nomad_client_allocs_memory_usage") + `) / 12`,
		"oom":   fmt.Sprintf(`sum by (task_group) (increase(nomad_client_allocs_oom_killed{%s}[%s]))`, sel, w),
		// Throttled time (nanoseconds) of the busiest instance over the window.
		"throttled": fmt.Sprintf(`max by (task_group) (increase(nomad_client_allocs_cpu_throttled_time{%s}[%s])) / 1e9 / %d`, sel, w, int(rng.Seconds())),
	}
}

// appSizes runs an app's queries and sizes its services.
func (s *Server) appSizes(ctx context.Context, prom string, a *app.App, rng time.Duration) ([]serviceSize, error) {
	qs := rightsizeQueries(a.ID, rng)
	vals := map[string]map[string]float64{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for k, q := range qs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := promQuery(ctx, prom, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			m := map[string]float64{}
			for _, x := range res {
				m[x.Metric["task_group"]] = x.Value
			}
			vals[k] = m
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	out := []serviceSize{}
	presets := s.sizePresetsFor(a.Project)
	var auto *store.AutoSizeState
	if slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.AutoSize != nil }) {
		auto, _ = s.store.GetAutoSize(a.ID)
	}
	for _, sv := range a.Services {
		// As rendered: a record may leave the defaults out.
		sv.CPU, sv.MemoryMB = cmp.Or(sv.CPU, app.DefaultCPU), cmp.Or(sv.MemoryMB, app.DefaultMemoryMB)
		g := sv.Name
		u := app.SizeUsage{CPUP95: vals["cpu_p95"][g], CPUMax: vals["cpu_max"][g], MemP95: vals["mem_p95"][g], MemPeak: vals["mem_max"][g],
			OOMKills: int(vals["oom"][g] + 0.5), Throttled: vals["throttled"][g], Hours: vals["hours"][g]}
		c, m := app.Rightsize(sv.CPU, sv.MemoryMB, u)
		if sv.Bursts() {
			m = app.RightsizeMemoryMax(sv.MemoryMB, sv.MemoryMaxMB, u)
		}
		size := serviceSize{App: a.ID, Service: g, Count: sv.Count, CPU: c, Memory: m, OOMKills: u.OOMKills,
			Throttled: u.Throttled, Hours: u.Hours, Verdict: app.Verdict(c, m), Autoscaled: sv.Autoscale != nil,
			CurrentPreset: app.MatchPreset(presets, sv.CPU, sv.MemoryMB, sv.MemoryMaxMB)}
		if size.Auto = sv.AutoSize; auto != nil && sv.AutoSize != nil {
			size.AutoState = auto.Services[g]
		}
		if size.Verdict != app.SizeUnknown {
			if p, ok := app.NearestPreset(presets, c.Suggested, m.Suggested); ok {
				size.Preset = p.Name
			}
		}
		out = append(out, size)
	}
	return out, nil
}

func rightsizeRange(r *http.Request) (string, time.Duration, error) {
	name := r.URL.Query().Get("range")
	if name == "" {
		name = "7d"
	}
	rng, ok := rightsizeRanges[name]
	if !ok {
		return "", 0, errors.New("range: 7d or 14d")
	}
	return name, rng, nil
}

func savingsOf(sizes []serviceSize) sizeSavings {
	var sv sizeSavings
	for _, x := range sizes {
		if x.Verdict == app.SizeUnknown || x.Verdict == app.SizeOK {
			continue
		}
		n := max(x.Count, 1)
		sv.CPU += (x.CPU.Reserved - x.CPU.Suggested) * n
		sv.MemoryMB += (x.Memory.Reserved - x.Memory.Suggested) * n
	}
	return sv
}

// appRightsizing: GET /api/apps/{name}/rightsizing?range=7d.
func (s *Server) appRightsizing(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	name, rng, err := rightsizeRange(r)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	prom, err := s.prometheus()
	if err != nil {
		httpErr(w, 503, fmt.Errorf("right-sizing needs the metrics history (Prometheus of app autoscaling): %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sizes, err := s.appSizes(ctx, prom, a, rng)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"range": name, "services": sizes, "savings": savingsOf(sizes)})
}

// projectRightsizing: GET /api/projects/{project}/rightsizing?range=7d,
// every app's services, the ones with a suggestion first.
func (s *Server) projectRightsizing(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	name, rng, err := rightsizeRange(r)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	prom, err := s.prometheus()
	if err != nil {
		httpErr(w, 503, fmt.Errorf("right-sizing needs the metrics history (Prometheus of app autoscaling): %w", err))
		return
	}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	all, errs := s.projectSizes(ctx, prom, apps, rng)
	rank := map[string]int{app.SizeUnder: 0, app.SizeOver: 1, app.SizeOK: 2, app.SizeUnknown: 3}
	slices.SortFunc(all, func(a, b serviceSize) int {
		if d := rank[a.Verdict] - rank[b.Verdict]; d != 0 {
			return d
		}
		return strings.Compare(a.App+"/"+a.Service, b.App+"/"+b.Service)
	})
	out := map[string]any{"range": name, "services": all, "savings": savingsOf(all)}
	if p, err := s.store.GetProject(project); err == nil && p.Quota != nil {
		out["quota"] = p.Quota
	}
	if len(errs) > 0 {
		out["errors"] = errs
	}
	writeJSON(w, out)
}

// projectSizes sizes the services of apps (four apps at a time); errs:
// app ID -> why it could not be sized.
func (s *Server) projectSizes(ctx context.Context, prom string, apps []*app.App, rng time.Duration) (all []serviceSize, errs map[string]string) {
	all, errs = []serviceSize{}, map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, a := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			sizes, err := s.appSizes(ctx, prom, a, rng)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[a.ID] = err.Error()
				return
			}
			all = append(all, sizes...)
		}()
	}
	wg.Wait()
	return all, errs
}
