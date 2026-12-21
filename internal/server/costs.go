package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Cost estimates: the cluster's prices (app.Pricing, admin, in
// flotila/pricing) applied to what a project's apps and databases reserve
// now (running instances × their CPU and memory, and their volumes) and
// to what they use (the metrics), per environment and per app, plus what
// the right-sizing suggestions would save. An estimate for planning and
// showback, not a bill: the nodes cost what they cost whether full or not.

// GET /api/pricing (any user: the estimates show these prices anyway).
func (s *Server) getPricing(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetPricing()
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, map[string]any{"pricing": nil})
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"pricing": p})
}

// PUT /api/pricing (admin).
func (s *Server) putPricing(w http.ResponseWriter, r *http.Request) {
	var p app.Pricing
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	p.Normalize()
	if err := p.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	p.UpdatedBy = who(r).Name
	if err := s.store.PutPricing(&p); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"pricing": p})
}

// DELETE /api/pricing (admin).
func (s *Server) deletePricing(w http.ResponseWriter, r *http.Request) {
	if err := s.store.PutPricing(nil); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// costItem is one app or database.
type costItem struct {
	ID          string        `json:"id"`
	Kind        string        `json:"kind"` // app | database
	Environment string        `json:"environment"`
	Instances   int           `json:"instances"` // running now
	Reserved    app.Usage     `json:"reserved"`  // CPU, memory of the running instances; volumes
	Cost        *app.Cost     `json:"cost,omitempty"`
	Running     *runningUsage `json:"running,omitempty"` // what it uses (metrics)
	RunningCost *app.Cost     `json:"running_cost,omitempty"`
}

type costEnv struct {
	Reserved    app.Usage     `json:"reserved"`
	Cost        *app.Cost     `json:"cost,omitempty"`
	Running     *runningUsage `json:"running,omitempty"`
	RunningCost *app.Cost     `json:"running_cost,omitempty"`
}

type costSavings struct {
	Range    string    `json:"range"`
	CPU      int       `json:"cpu"`
	MemoryMB int       `json:"memory_mb"`
	Cost     *app.Cost `json:"cost,omitempty"`
}

// reservedNow is what an app reserves with its running instances (an
// autoscaled, scheduled or sleeping service as it is now), and its
// volumes.
func reservedNow(a *app.App, running map[string]int) (u app.Usage, n int) {
	u.Apps = 1
	for _, sv := range a.Services {
		k := running[sv.Name]
		if a.IsPaused() {
			k = 0 // instances still stopping
		}
		n += k
		u.CPU += k * sv.GroupCPU() // with its sidecars
		u.MemoryMB += k * sv.GroupMemoryMB()
		u.Volumes += len(sv.Volumes)
	}
	return u, n
}

// costReport is a project's cost estimate.
type costReport struct {
	Pricing    *app.Pricing
	Items      []costItem
	Envs       map[string]*costEnv
	Total      *costEnv
	RunningErr error      // the metrics could not be read: no running costs
	Sized      []*app.App // the apps, with defaults (right-sizing)
}

// projectCosts estimates project's costs (env: one environment only).
func (s *Server) projectCosts(ctx context.Context, project, env string) (*costReport, error) {
	pricing, err := s.store.GetPricing()
	if errors.Is(err, store.ErrNotFound) {
		pricing = nil
	} else if err != nil {
		return nil, err
	}
	q := (&api.QueryOptions{AllowStale: true}).WithContext(ctx)
	summary := func(id string) (map[string]int, int) {
		out, total := map[string]int{}, 0
		if js, _, err := s.nomad.Jobs().Summary(id, q); err == nil {
			for g, sum := range js.Summary {
				out[g] = sum.Running
				total += sum.Running
			}
		}
		return out, total
	}
	price := func(u app.Usage) *app.Cost {
		if pricing == nil {
			return nil
		}
		c := pricing.Monthly(u.CPU, u.MemoryMB, pricing.VolumeGB(u))
		return &c
	}
	// Measured volume sizes (when known) price the volumes.
	sizes := s.volumeSizes(project + app.Sep)

	rep := &costReport{Pricing: pricing, Items: []costItem{}}
	apps, err := s.projectApps(project)
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		if env != "" && a.Environment != env {
			continue
		}
		a.Defaults()
		rep.Sized = append(rep.Sized, a)
		run, _ := summary(a.ID)
		u, n := reservedNow(a, run)
		sizes.apply(a.ID, &u)
		rep.Items = append(rep.Items, costItem{ID: a.ID, Kind: "app", Environment: a.Environment, Instances: n, Reserved: u, Cost: price(u)})
	}
	ids, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		d, err := s.store.GetDB(id)
		if err != nil || d.Project != project || (env != "" && d.Environment != env) {
			continue
		}
		d.Defaults()
		u := app.DBUsage(d)
		sizes.apply(d.ID, &u)
		_, n := summary(d.ID)
		if n == 0 { // stopped or not placed: only its volumes
			u.CPU, u.MemoryMB = 0, 0
		}
		rep.Items = append(rep.Items, costItem{ID: d.ID, Kind: "database", Environment: d.Environment, Instances: n, Reserved: u, Cost: price(u)})
	}

	items := rep.Items
	if jobs, err := s.projectRunningJobs(ctx, project); err != nil {
		rep.RunningErr = err
	} else {
		for i := range items {
			ru, ok := jobs[items[i].ID]
			if !ok {
				ru = runningUsage{}
			}
			items[i].Running = &ru
			items[i].RunningCost = price(withCompute(items[i].Reserved, ru))
		}
	}
	slices.SortFunc(items, func(a, b costItem) int {
		var ca, cb float64
		if a.Cost != nil {
			ca, cb = a.Cost.Total, b.Cost.Total
		}
		return cmp.Or(cmp.Compare(cb, ca), b.Reserved.CPU+b.Reserved.MemoryMB-a.Reserved.CPU-a.Reserved.MemoryMB, strings.Compare(a.ID, b.ID))
	})

	envs := map[string]*costEnv{}
	total := &costEnv{}
	for _, it := range items {
		e := envs[it.Environment]
		if e == nil {
			e = &costEnv{}
			envs[it.Environment] = e
		}
		for _, t := range []*costEnv{e, total} {
			t.Reserved = t.Reserved.Add(it.Reserved)
			if it.Running != nil {
				if t.Running == nil {
					t.Running = &runningUsage{}
				}
				t.Running.CPU += it.Running.CPU
				t.Running.MemoryMB += it.Running.MemoryMB
			}
		}
	}
	for _, t := range append(mapValues(envs), total) {
		t.Cost = price(t.Reserved)
		if t.Running != nil {
			t.RunningCost = price(withCompute(t.Reserved, *t.Running))
		}
	}
	rep.Envs, rep.Total = envs, total
	return rep, nil
}

// GET /api/projects/{project}/costs[?environment=]
func (s *Server) getProjectCosts(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rep, err := s.projectCosts(ctx, project, env)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := map[string]any{"project": project, "pricing": rep.Pricing,
		"items": rep.Items, "environments": rep.Envs, "total": rep.Total}
	if rep.RunningErr != nil {
		out["running_error"] = "metrics: " + rep.RunningErr.Error()
	}
	if p, err := s.store.GetProject(project); err == nil && p.Budget != nil && rep.Pricing != nil {
		out["budget"] = budgetStatusOf(p.Budget, rep, env)
	}

	// What applying every right-sizing suggestion (7 days) would change.
	if prom, err := s.prometheus(); err != nil {
		out["savings_error"] = fmt.Sprintf("right-sizing needs the metrics history: %v", err)
	} else {
		sizes, _ := s.projectSizes(ctx, prom, rep.Sized, 7*24*time.Hour)
		sv := savingsOf(sizes)
		cs := costSavings{Range: "7d", CPU: sv.CPU, MemoryMB: sv.MemoryMB}
		if rep.Pricing != nil {
			c := rep.Pricing.Monthly(sv.CPU, sv.MemoryMB, 0)
			cs.Cost = &c
		}
		out["savings"] = cs
	}
	writeJSON(w, out)
}

// withCompute is u (its volumes) with the CPU and memory in use.
func withCompute(u app.Usage, ru runningUsage) app.Usage {
	u.CPU, u.MemoryMB = ru.CPU, ru.MemoryMB
	return u
}

func mapValues[K comparable, V any](m map[K]V) []V {
	out := make([]V, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
