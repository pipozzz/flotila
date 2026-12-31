package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Live resource usage (flotila top, the project page's Usage card): one
// row per app service and per database with instances running/desired,
// CPU and memory used now against what they reserve, and restarts. One
// request reads the records, one job list, one allocation list (instances
// and restarts) and two Prometheus queries summed per running allocation,
// so a dead allocation's last sample never counts.

type usageRow struct {
	Kind        string `json:"kind"` // app | addon
	ID          string `json:"id"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Name        string `json:"name"`
	Service     string `json:"service,omitempty"` // apps: the service (task group)
	DBKind      string `json:"addon_kind,omitempty"`
	Status      string `json:"status"`
	Running     int    `json:"running"`
	Desired     int    `json:"desired"`
	// Unhealthy: running, but failing the health check (or not judged yet
	// in the version being deployed).
	Unhealthy int `json:"unhealthy,omitempty"`
	// CPU (MHz) and MemoryMB are used now; absent without metrics.
	CPU              *int `json:"cpu,omitempty"`
	CPUReserved      int  `json:"cpu_reserved"`
	MemoryMB         *int `json:"memory_mb,omitempty"`
	MemoryReservedMB int  `json:"memory_reserved_mb"`
	// MemoryMaxMB: what the instances may use with memory_max_mb.
	MemoryMaxMB int `json:"memory_max_mb,omitempty"`
	// Restarts of the tasks of the current (running or pending) instances.
	Restarts int `json:"restarts"`
}

type usageList struct {
	At           time.Time  `json:"at"`
	Rows         []usageRow `json:"rows"`
	MetricsError string     `json:"metrics_error,omitempty"`
}

// allocUse is what usage needs of one allocation.
type allocUse struct{ job, group string }

// GET /api/usage?project=&environment=
func (s *Server) getUsage(w http.ResponseWriter, r *http.Request) {
	project, env := r.URL.Query().Get("project"), r.URL.Query().Get("environment")
	id := who(r)
	if project != "" && !id.sees(project) {
		httpErr(w, 404, errors.New("no such project"))
		return
	}
	want := func(p, e string) bool {
		return id.sees(p) && (project == "" || p == project) && (env == "" || e == env)
	}
	out := usageList{At: time.Now().UTC().Truncate(time.Second), Rows: []usageRow{}}

	deps := s.deployments()
	updating, unhealthy := updatingJobs(deps), s.unhealthy(deps)
	status := map[string]string{} // job ID → Nomad's job status
	if jobs, _, err := s.nomad.Jobs().List(store.Stale); err == nil {
		for _, j := range jobs {
			if j.Namespace == "" || j.Namespace == "default" {
				status[j.ID] = j.Status
			}
		}
	} else {
		httpErr(w, 502, err)
		return
	}
	// Instances and restarts per job/group from the current allocations.
	type groupUse struct{ running, restarts int }
	groups := map[allocUse]*groupUse{}
	allocs := map[string]allocUse{} // running allocation → job/group
	if as, _, err := s.nomad.Allocations().List(&api.QueryOptions{AllowStale: true, Params: map[string]string{"task_states": "true"}}); err == nil {
		for _, a := range as {
			if a.ClientStatus != "running" && a.ClientStatus != "pending" {
				continue
			}
			parts := strings.Split(a.JobID, app.Sep)
			if len(parts) != 3 || !want(parts[0], parts[1]) {
				continue
			}
			k := allocUse{a.JobID, a.TaskGroup}
			g := groups[k]
			if g == nil {
				g = &groupUse{}
				groups[k] = g
			}
			if a.ClientStatus == "running" {
				g.running++
				allocs[a.ID] = k
			}
			for _, ts := range a.TaskStates {
				if ts != nil {
					g.restarts += int(ts.Restarts)
				}
			}
		}
	} else {
		httpErr(w, 502, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	used, err := s.groupsRunning(ctx, project, allocs)
	if err != nil {
		out.MetricsError = "metrics: " + err.Error()
	}
	fill := func(row *usageRow, group string) {
		if g := groups[allocUse{row.ID, group}]; g != nil {
			row.Running += g.running
			row.Restarts += g.restarts
			row.Unhealthy += min(unhealthy[[2]string{row.ID, group}], g.running)
		}
		if used == nil {
			return
		}
		u := used[allocUse{row.ID, group}]
		if row.CPU == nil {
			row.CPU, row.MemoryMB = new(int), new(int)
		}
		*row.CPU += u.CPU
		*row.MemoryMB += u.MemoryMB
	}

	ids, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, n := range ids {
		a, err := s.store.Get(n)
		if err != nil || !want(a.Project, a.Environment) {
			continue
		}
		a.Defaults()
		st, ok := status[a.ID]
		if !ok {
			st = "missing"
			if a.Image == "" && a.Source != nil {
				st = "awaiting build"
			}
		}
		s.setGlobalNodes(a)
		live := map[string]int{}
		if st != "missing" && slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Autoscale != nil }) {
			if job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale); err == nil {
				for _, tg := range job.TaskGroups {
					if tg.Scaling != nil && tg.Name != nil && tg.Count != nil {
						live[*tg.Name] = *tg.Count
					}
				}
			}
		}
		for i := range a.Services {
			sv := &a.Services[i]
			row := usageRow{Kind: "app", ID: a.ID, Project: a.Project, Environment: a.Environment, Name: a.Name,
				Service: sv.Name, Status: st, Desired: desiredCount(a, sv, live)}
			if a.IsPaused() {
				row.Status = "paused"
			} else if a.Asleep(sv.Name) {
				row.Status = "sleeping"
			}
			row.CPUReserved = row.Desired * sv.GroupCPU()
			row.MemoryReservedMB = row.Desired * sv.GroupMemoryMB()
			if sv.MemoryMaxMB > sv.MemoryMB {
				row.MemoryMaxMB = row.Desired * (sv.GroupMemoryMB() - sv.MemoryMB + sv.MemoryMaxMB)
			}
			fill(&row, sv.Name)
			row.judge(updating[a.ID])
			out.Rows = append(out.Rows, row)
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		httpErr(w, 500, err)
		return
	}
	dbGroups := map[string]map[string]bool{} // database → its task groups seen
	add := func(k allocUse) {
		if dbGroups[k.job] == nil {
			dbGroups[k.job] = map[string]bool{}
		}
		dbGroups[k.job][k.group] = true
	}
	for k := range groups {
		add(k)
	}
	for k := range used {
		add(k)
	}
	for _, n := range ids {
		d, err := s.store.GetDB(n)
		if err != nil || !want(d.Project, d.Environment) {
			continue
		}
		d.Defaults()
		st, ok := status[d.ID]
		if !ok {
			st = "missing"
			if d.Origin != nil && d.Origin.Status != "ready" {
				st = d.Origin.Status
			}
		}
		u := app.DBUsage(d)
		row := usageRow{Kind: "addon", ID: d.ID, Project: d.Project, Environment: d.Environment, Name: d.Name,
			DBKind: d.Kind, Status: st, Desired: u.Volumes, CPUReserved: u.CPU, MemoryReservedMB: u.MemoryMB}
		if d.Pooler != nil {
			row.Desired++
		}
		for g := range dbGroups[d.ID] {
			fill(&row, g)
		}
		if used != nil && row.CPU == nil {
			row.CPU, row.MemoryMB = new(int), new(int)
		}
		row.judge(updating[d.ID])
		out.Rows = append(out.Rows, row)
	}
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Environment != b.Environment {
			return a.Environment < b.Environment
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind // apps first
		}
		return a.Name < b.Name
	})
	writeJSON(w, out)
}

// groupsRunning sums what the running allocations (allocs) use now per
// job and task group, from the Nomad client metrics in Prometheus
// (project: only its jobs, "" all).
func (s *Server) groupsRunning(ctx context.Context, project string, allocs map[string]allocUse) (map[allocUse]runningUsage, error) {
	prom, err := s.prometheus()
	if err != nil {
		return nil, err
	}
	sel := `namespace="default"`
	if project != "" {
		sel += fmt.Sprintf(`,job=~%q`, "^"+regexp.QuoteMeta(project+app.Sep)+".+")
	}
	out := map[allocUse]runningUsage{}
	for _, q := range []struct {
		promQL string
		set    func(*runningUsage, float64)
	}{
		{`sum by (alloc_id) (nomad_client_allocs_cpu_total_ticks{` + sel + `})`, func(u *runningUsage, v float64) { u.CPU += int(v + 0.5) }},
		{`sum by (alloc_id) (nomad_client_allocs_memory_usage{` + sel + `})`, func(u *runningUsage, v float64) { u.MemoryMB += int(v/(1<<20) + 0.5) }},
	} {
		res, err := promQuery(ctx, prom, q.promQL)
		if err != nil {
			return nil, err
		}
		for _, m := range res {
			k, ok := allocs[m.Metric["alloc_id"]]
			if !ok {
				continue // gone, or not ours
			}
			u := out[k]
			q.set(&u, m.Value)
			out[k] = u
		}
	}
	return out, nil
}

// judge names a service whose job runs with too few healthy instances: Nomad
// calls a job "running" also while every instance of it crashes or fails its
// health check. updating: they are
// being started by a deployment that goes well so far.
func (r *usageRow) judge(updating bool) {
	serving := r.Running - r.Unhealthy
	switch {
	case r.Status != "running" || serving >= r.Desired:
	case updating:
		r.Status = "updating"
	case serving <= 0:
		r.Status = "down"
	default:
		r.Status = "degraded"
	}
}
