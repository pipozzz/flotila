package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Alerts are conditions rather than events: a condition that lasts its
// time is sent once, and its end ("resolved") once more. They go through
// the notification loop and its state variable, so one replica sends.
var alertEvents = []string{"node_down", "service_down", "crash_loop", "memory_high", "disk_high"}

// How long a condition lasts before it is sent (variables for tests).
var (
	nodeDownFor    = time.Minute
	serviceDownFor = 3 * time.Minute
	memoryHighFor  = 5 * time.Minute
	diskHighFor    = 5 * time.Minute
)

const (
	crashRestarts   = 3 // restarts + failed instances of a service
	crashWindow     = 15 * time.Minute
	memoryHighRatio = 0.9
	diskHighPercent = 90.0
	// PrometheusService is the Nomad service of the Prometheus in
	// jobs/autoscaler.nomad.hcl (memory and disk use).
	PrometheusService = "flotila-prometheus"
)

// condition is a problem as seen now. Key identifies it across checks.
type condition struct {
	Key, Event, Name, Project, Detail string
	For                               time.Duration // how long before it is sent
}

// alertConditions lists the current conditions. unknown holds the key
// prefixes whose source could not be read this time: their state stays as
// it is (an unreachable Prometheus must not "resolve" anything).
func (s *Server) alertConditions(now time.Time) (out []condition, unknown []string) {
	stale := &api.QueryOptions{AllowStale: true}
	project := map[string]string{} // job ID → project, apps and databases
	if names, err := s.store.List(); err == nil {
		for _, n := range names {
			if a, err := s.store.Get(n); err == nil {
				project[n] = a.Project
			}
		}
	} else {
		return nil, []string{""} // everything unknown
	}
	if dbs, err := s.store.ListDBs(); err == nil {
		for _, n := range dbs {
			if d, err := s.store.GetDB(n); err == nil {
				project[n] = d.Project
			}
		}
	}

	// Nodes that stopped heartbeating. A drained (ineligible) node going
	// down is a planned removal (cluster autoscaling, maintenance).
	if nodes, _, err := s.nomad.Nodes().List(stale); err != nil {
		unknown = append(unknown, "node_down/")
	} else {
		for _, n := range nodes {
			if n.Status == "down" && n.SchedulingEligibility != "ineligible" {
				out = append(out, condition{Key: "node_down/" + n.ID, Event: "node_down", Name: "node " + n.Name,
					Detail: fmt.Sprintf("node %s (%s) stopped responding; its instances move to other nodes", n.Name, n.Address), For: nodeDownFor})
			}
		}
	}

	// Services running fewer instances than they should.
	jobs, _, err := s.nomad.Jobs().List(stale)
	if err != nil {
		unknown = append(unknown, "service_down/")
	}
	for _, j := range jobs {
		p, ours := project[j.ID]
		if !ours || j.Stop || j.Type != "service" || j.JobSummary == nil {
			continue
		}
		job, _, err := s.nomad.Jobs().Info(j.ID, stale)
		if err != nil {
			unknown = append(unknown, "service_down/"+j.ID+"/")
			continue
		}
		for _, tg := range job.TaskGroups {
			want, run := ptrInt(tg.Count), j.JobSummary.Summary[ptrStr(tg.Name)].Running
			if want > 0 && run < want {
				out = append(out, condition{Key: "service_down/" + j.ID + "/" + ptrStr(tg.Name), Event: "service_down", Name: j.ID, Project: p,
					Detail: fmt.Sprintf("service %s: %d of %d instances running", ptrStr(tg.Name), run, want), For: serviceDownFor})
			}
		}
	}

	// Services that keep crashing: task restarts and failed instances
	// (after its restarts Nomad fails an instance and places a new one) in
	// the last crashWindow, per service.
	if allocs, _, err := s.nomad.Allocations().List(&api.QueryOptions{AllowStale: true, Params: map[string]string{"task_states": "true"}}); err != nil {
		unknown = append(unknown, "crash_loop/")
	} else {
		type crashes struct {
			n    int
			last time.Time
		}
		by := map[[2]string]*crashes{}
		var order [][2]string
		for _, a := range allocs {
			if _, ours := project[a.JobID]; !ours {
				continue
			}
			k := [2]string{a.JobID, a.TaskGroup}
			c := by[k]
			if c == nil {
				c = &crashes{}
				by[k] = c
				order = append(order, k)
			}
			// A failed instance counts once more than its restarts (its
			// last exit failed it).
			if t := time.Unix(0, a.ModifyTime); a.ClientStatus == "failed" && now.Sub(t) <= crashWindow {
				c.n++
				c.last = later(c.last, t)
			}
			for _, ts := range a.TaskStates {
				if ts != nil && ts.Restarts > 0 && now.Sub(ts.LastRestart) <= crashWindow {
					c.n += int(ts.Restarts)
					c.last = later(c.last, ts.LastRestart)
				}
			}
		}
		for _, k := range order {
			if c := by[k]; c.n >= crashRestarts {
				out = append(out, condition{Key: "crash_loop/" + k[0] + "/" + k[1], Event: "crash_loop", Name: k[0], Project: project[k[0]],
					Detail: fmt.Sprintf("service %s crashed %d times in %s, last %s ago; see its logs",
						k[1], c.n, crashWindow, now.Sub(c.last).Round(time.Second))})
			}
		}
	}

	// Memory and disk from the Prometheus of the autoscaler job.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prom, err := s.prometheus()
	var mem, disk []promSample
	if err == nil {
		mem, err = promQuery(ctx, prom, `max by (job, task_group) (nomad_client_allocs_memory_usage{namespace="default"} / nomad_client_allocs_memory_allocated{namespace="default"})`)
	}
	if err == nil {
		disk, err = promQuery(ctx, prom, `nomad_client_host_disk_used_percent`)
	}
	if err != nil {
		slog.Debug("alerts: no memory or disk use", "err", err)
		return out, append(unknown, "memory_high/", "disk_high/")
	}
	for _, m := range mem {
		job, group := m.Metric["job"], m.Metric["task_group"]
		p, ours := project[job]
		if ours && m.Value >= memoryHighRatio {
			out = append(out, condition{Key: "memory_high/" + job + "/" + group, Event: "memory_high", Name: job, Project: p,
				Detail: fmt.Sprintf("service %s uses %.0f%% of its reserved memory; above 100%% it is killed (raise memory_mb)", group, 100*m.Value), For: memoryHighFor})
		}
	}
	for _, d := range disk {
		if d.Value >= diskHighPercent {
			host, dev := d.Metric["host"], d.Metric["disk"]
			out = append(out, condition{Key: "disk_high/" + host + "/" + dev, Event: "disk_high", Name: "node " + host,
				Detail: fmt.Sprintf("disk %s on node %s is %.0f%% full", dev, host, d.Value), For: diskHighFor})
		}
	}
	return out, unknown
}

// evalAlerts moves the state on: new conditions start pending, those that
// lasted their time fire (sent once), and those gone resolve. changed says
// whether the state must be written.
func evalAlerts(st *store.NotifyState, conds []condition, unknown []string, now time.Time) (changed bool, out []event) {
	if st.Pending == nil {
		st.Pending = map[string]time.Time{}
	}
	if st.Firing == nil {
		st.Firing = map[string]store.Alert{}
	}
	current := map[string]bool{}
	for _, c := range conds {
		current[c.Key] = true
		since, ok := st.Pending[c.Key]
		if !ok {
			since, st.Pending[c.Key], changed = now, now, true
		}
		if _, firing := st.Firing[c.Key]; firing || now.Sub(since) < c.For {
			continue
		}
		st.Firing[c.Key] = store.Alert{Event: c.Event, Name: c.Name, Project: c.Project, Detail: c.Detail, Since: since}
		out = append(out, event{Key: "alert/" + c.Key + "/" + since.Format(time.RFC3339), Event: c.Event, Name: c.Name,
			Project: c.Project, Detail: c.Detail, Time: now})
		changed = true
	}
	known := func(k string) bool {
		return !slices.ContainsFunc(unknown, func(p string) bool { return strings.HasPrefix(k, p) })
	}
	for k := range st.Pending {
		if current[k] || !known(k) {
			continue
		}
		delete(st.Pending, k)
		changed = true
		if a, firing := st.Firing[k]; firing {
			delete(st.Firing, k)
			out = append(out, event{Key: "resolved/" + k + "/" + a.Since.Format(time.RFC3339), Event: a.Event, Name: a.Name,
				Project: a.Project, Detail: fmt.Sprintf("%s (for %s)", a.Detail, now.Sub(a.Since).Round(time.Second)), Time: now, Resolved: true})
		}
	}
	for k := range st.Firing { // no longer pending (should not happen): drop
		if _, ok := st.Pending[k]; !ok {
			delete(st.Firing, k)
			changed = true
		}
	}
	return changed, out
}

// PrometheusAddr (host:port, FLOTILA_PROMETHEUS) is a Prometheus to use
// instead of the autoscaler's, found as a Nomad service otherwise. It must
// scrape what deploy/jobs/autoscaler.nomad.hcl scrapes.
var PrometheusAddr string

// prometheus returns the address of the autoscaler's Prometheus.
func (s *Server) prometheus() (string, error) {
	if PrometheusAddr != "" {
		return PrometheusAddr, nil
	}
	regs, _, err := s.nomad.Services().Get(PrometheusService, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return "", err
	}
	if len(regs) == 0 {
		return "", errors.New("prometheus not running (APP_AUTOSCALING=false?)")
	}
	return net.JoinHostPort(regs[0].Address, strconv.Itoa(regs[0].Port)), nil
}

type promSample struct {
	Metric map[string]string
	Value  float64
}

var promHTTP = &http.Client{Timeout: 5 * time.Second}

// promQuery runs an instant query and returns its vector.
func promQuery(ctx context.Context, addr, q string) ([]promSample, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/api/v1/query?query="+url.QueryEscape(q), nil)
	resp, err := promHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", r.Error)
	}
	out := make([]promSample, 0, len(r.Data.Result))
	for _, x := range r.Data.Result {
		s, _ := x.Value[1].(string)
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			continue
		}
		out = append(out, promSample{Metric: x.Metric, Value: v})
	}
	return out, nil
}

func ptrInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func ptrStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
