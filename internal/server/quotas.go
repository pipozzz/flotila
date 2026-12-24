package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Project quotas: a project's limits on what its apps and databases
// reserve (app.Quota), checked when an app or database is saved, and its
// usage per environment: what is reserved and, from the autoscaler's
// Prometheus, what runs.

// projectUsage is what the project's apps and databases reserve, in total
// and per environment, leaving out the record skip (the one being saved).
func (s *Server) projectUsage(project, skip string) (total app.Usage, perEnv map[string]app.Usage, err error) {
	perEnv = map[string]app.Usage{}
	ids, err := s.store.List()
	if err != nil {
		return total, nil, err
	}
	for _, id := range ids {
		if id == skip {
			continue
		}
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			a.Defaults()
			s.setGlobalNodes(a)
			u := app.AppUsage(a)
			total, perEnv[a.Environment] = total.Add(u), perEnv[a.Environment].Add(u)
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return total, nil, err
	}
	for _, id := range ids {
		if id == skip {
			continue
		}
		if d, err := s.store.GetDB(id); err == nil && d.Project == project {
			d.Defaults()
			u := app.DBUsage(d)
			total, perEnv[d.Environment] = total.Add(u), perEnv[d.Environment].Add(u)
		}
	}
	return total, perEnv, nil
}

// checkQuota refuses saving record id with usage after (before: what it
// reserves now, zero when new) when that takes the project past a limit.
func (s *Server) checkQuota(project, id string, before, after app.Usage) error {
	if project == "" {
		return nil
	}
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if p.Quota == nil || p.Quota.Empty() {
		return nil
	}
	others, _, err := s.projectUsage(project, id)
	if err != nil {
		return err
	}
	total := others.Add(after)
	if p.Quota.VolumeGB > 0 && after.Volumes > before.Volumes {
		if total.VolumeBytes, err = s.measuredVolumeBytes(project); err != nil {
			return err
		}
	}
	return p.Quota.Check(total, before, after)
}

// measuredVolumeBytes is the sum of the last measured sizes of the
// project's volumes (apps' and databases'); a volume not measured yet
// counts 0.
func (s *Server) measuredVolumeBytes(project string) (int64, error) {
	rs, err := s.store.ListVolumeUsage(project + app.Sep)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, r := range rs {
		b, _ := r.Bytes()
		total += b
	}
	return total, nil
}

// quotaObservations: each project with a volume_gb quota, how full it is
// in percent (the quota_exceeded rule fires at 100 by default).
func (s *Server) quotaObservations() ([]observation, error) {
	projects, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, p := range projects {
		if p.Quota == nil || p.Quota.VolumeGB <= 0 {
			continue
		}
		used, err := s.measuredVolumeBytes(p.Name)
		if err != nil {
			return nil, err
		}
		pct, limit, name := 100*float64(used)/float64(p.Quota.VolumeBytes()), p.Quota.VolumeGB, p.Name
		out = append(out, observation{kind: "quota_exceeded", target: name + "/volume_gb", name: "project " + name, project: name,
			value: pct, detail: func(th float64) string {
				return fmt.Sprintf("the volumes of project %s hold %s, %.0f%% of its %d GB quota (alert at %g%%); new volumes are refused at 100%%",
					name, app.FmtGB(used), pct, limit, th)
			}})
	}
	return out, nil
}

// appQuota checks an app about to be saved (old: its stored record).
func (s *Server) appQuota(a, old *app.App) error {
	var before app.Usage
	if old != nil {
		o := *old
		o.Defaults()
		s.setGlobalNodes(&o)
		before = app.AppUsage(&o)
	}
	s.setGlobalNodes(a)
	return s.checkQuota(a.Project, a.ID, before, app.AppUsage(a))
}

// dbQuota checks a database about to be saved (old: its stored record).
func (s *Server) dbQuota(d, old *app.Database) error {
	var before app.Usage
	if old != nil {
		o := *old
		o.Defaults()
		before = app.DBUsage(&o)
	}
	return s.checkQuota(d.Project, d.ID, before, app.DBUsage(d))
}

// runningUsage is what the project's tasks use now (CPU MHz, memory MB)
// per environment, from the Nomad client metrics in Prometheus.
type runningUsage struct {
	CPU      int `json:"cpu"`
	MemoryMB int `json:"memory_mb"`
}

func (s *Server) projectRunning(ctx context.Context, project string) (map[string]runningUsage, error) {
	jobs, err := s.projectRunningJobs(ctx, project)
	if err != nil {
		return nil, err
	}
	out := map[string]runningUsage{}
	for job, u := range jobs {
		e := strings.Split(job, app.Sep)[1]
		t := out[e]
		t.CPU, t.MemoryMB = t.CPU+u.CPU, t.MemoryMB+u.MemoryMB
		out[e] = t
	}
	return out, nil
}

// projectRunningJobs is projectRunning per job (app or database ID).
func (s *Server) projectRunningJobs(ctx context.Context, project string) (map[string]runningUsage, error) {
	prom, err := s.prometheus()
	if err != nil {
		return nil, err
	}
	sel := fmt.Sprintf(`namespace="default",job=~%q`, "^"+regexp.QuoteMeta(project+app.Sep)+".+")
	out := map[string]runningUsage{}
	now := time.Now().Truncate(time.Second)
	for _, q := range []struct {
		promQL string
		set    func(*runningUsage, float64)
	}{
		{`sum by (job) (nomad_client_allocs_cpu_total_ticks{` + sel + `})`, func(u *runningUsage, v float64) { u.CPU += int(v + 0.5) }},
		{`sum by (job) (nomad_client_allocs_memory_usage{` + sel + `})`, func(u *runningUsage, v float64) { u.MemoryMB += int(v/(1<<20) + 0.5) }},
	} {
		res, err := promRange(ctx, prom, q.promQL, now, now, time.Minute)
		if err != nil {
			return nil, err
		}
		for _, m := range res {
			job := m.Metric["job"]
			if len(strings.Split(job, app.Sep)) < 3 || len(m.Points) == 0 {
				continue
			}
			u := out[job]
			q.set(&u, m.Points[len(m.Points)-1][1])
			out[job] = u
		}
	}
	return out, nil
}

type usageView struct {
	Project      string                  `json:"project"`
	Quota        *app.Quota              `json:"quota,omitempty"`
	Reserved     app.Usage               `json:"reserved"`
	Environments map[string]envUsageView `json:"environments"`
	// Running: what runs now, from the metrics (absent without them).
	Running      *runningUsage `json:"running,omitempty"`
	RunningError string        `json:"running_error,omitempty"`
	// Volumes: the measured volumes, largest first (reserved.volume_bytes
	// is their sum).
	Volumes []volumeView `json:"volumes"`
}

type envUsageView struct {
	Reserved app.Usage     `json:"reserved"`
	Running  *runningUsage `json:"running,omitempty"`
}

// GET /api/projects/{project}/usage
func (s *Server) getProjectUsage(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(p.Name)) {
		httpErr(w, 404, errors.New("no such project"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	total, perEnv, err := s.projectUsage(p.Name, "")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := usageView{Project: p.Name, Quota: p.Quota, Reserved: total, Environments: map[string]envUsageView{}}
	for _, e := range p.Environments {
		v.Environments[e] = envUsageView{Reserved: perEnv[e]}
	}
	for e, u := range perEnv { // previews and environments no longer listed
		if _, ok := v.Environments[e]; !ok {
			v.Environments[e] = envUsageView{Reserved: u}
		}
	}
	if vols, err := s.projectVolumes(p.Name); err == nil {
		v.Volumes = vols
		for _, vv := range vols {
			if vv.Bytes == nil {
				continue
			}
			v.Reserved.VolumeBytes += *vv.Bytes
			v.Reserved.VolumesSized++
			if parts := strings.Split(vv.Owner, app.Sep); len(parts) == 3 {
				ev := v.Environments[parts[1]]
				ev.Reserved.VolumeBytes += *vv.Bytes
				ev.Reserved.VolumesSized++
				v.Environments[parts[1]] = ev
			}
		}
	} else {
		v.Volumes = []volumeView{}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if run, err := s.projectRunning(ctx, p.Name); err != nil {
		v.RunningError = "metrics: " + err.Error()
	} else {
		v.Running = &runningUsage{}
		for e, u := range run {
			v.Running.CPU += u.CPU
			v.Running.MemoryMB += u.MemoryMB
			ev := v.Environments[e]
			ev.Running = &u
			v.Environments[e] = ev
		}
	}
	writeJSON(w, v)
}
