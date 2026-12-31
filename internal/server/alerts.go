package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Alerts are conditions rather than events: a condition that lasts its
// time is sent once, and its end ("resolved") once more. They go through
// the notification loop and its state variable, so one replica sends.
//
// Each check gathers observations (a node that is down, the memory use of
// every service, ...) and the rules (built-in, overridable, plus the
// admins' own; store.AlertRule) turn the ones over their threshold, in
// their scope, into conditions.

// alertKind is a kind of alert: what a rule of it measures.
type alertKind struct {
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Unit      string  `json:"unit,omitempty"` // threshold unit: count, percent, ms, s (seconds), ...; "" = no threshold
	Threshold float64 `json:"default_threshold,omitempty"`
	For       int     `json:"default_for_seconds"`
	Scoped    bool    `json:"scoped"`  // apps and databases (project, environment, app)
	Metrics   bool    `json:"metrics"` // from Prometheus (the app autoscaling job)
	Help      string  `json:"help"`
}

var alertKinds = []alertKind{
	{"node_down", "Node down", "", 0, 60, false, false, "A node stops responding (not a drained one: that is a planned removal)."},
	{"service_down", "Service down", "", 0, 180, true, false, "A service of an app or database runs fewer instances than it should."},
	{"crash_loop", "Crash loop", "count", 3, 0, true, false, "Restarts and failed instances of a service in the last 15 minutes."},
	{"memory_high", "Memory high", "percent", 90, 300, true, true, "Memory use of a service's instance, of its reserved memory (above 100% it is killed)."},
	{"disk_high", "Disk high", "percent", 90, 300, false, true, "How full a disk of a node is."},
	{"error_rate", "Error rate", "percent", 5, 300, true, true, "Share of the requests to a service's domains answered with 5xx at the edge, over 5 minutes (at least one request a minute)."},
	{"latency_high", "Latency high", "ms", 2000, 300, true, true, "95th percentile response time of a service at the edge, over 5 minutes."},
	{"check_down", "Check down", "count", 2, 0, true, false, "Consecutive failed runs of an uptime check (scope: its project; app is the check's name)."},
	{"cert_expiring", "Certificate expiring", "", 0, 0, true, false, "A TLS certificate runs out: an https uptime check's within the check's cert_expiry_days (14 by default; once per certificate, resolved when a renewed one is seen; app is the check's name), or an uploaded certificate (the project's Certificates card) within 14 days, which does not renew like the edge's ACME certificates; also once expired."},
	{"slo_fast_burn", "SLO fast burn", "burn", 14.4, 0, true, true, "A service with objectives (slo) uses its error budget this many times as fast as allowed, over both 1 hour and 5 minutes: 14.4 spends 2% of a 30-day budget in an hour."},
	{"slo_slow_burn", "SLO slow burn", "burn", 6, 0, true, true, "Like the fast burn over 6 hours and 30 minutes: 6 spends 5% of a 30-day budget in 6 hours."},
	{"budget", "Cost budget", "", 0, 900, true, false, "A project's or environment's monthly cost forecast reaches a threshold of its budget (the project's budget sets the thresholds, 80% and 100% by default)."},
	{"cost_anomaly", "Cost anomaly", "", 0, 0, true, false, "The cost of a project, app or database in the last 24 hours is more than 1.5 times the median of the 14 days before and at least the project's costs.anomalies.min_daily (1 by default) more, from the hourly cost samples (needs prices and 7 days of samples; checked hourly; app is the app's or database's name; resolved when back to normal)."},
	{"secret_stale", "Stale secret", "", 0, 0, true, false, "An env key of an app or env group that the project's secrets policy counts as a secret (patterns, *_KEY, *_SECRET, *_TOKEN, *PASSWORD* by default) has not changed for its max_age_days; once when it goes stale and again each further period, resolved when the key changes (app is the app's name)."},
	{"volume_high", "Volume high", "GB", 50, 0, true, false, "Size of an app's or database's volume, measured every hour; with growth: what it grew by a day (over up to a week)."},
	{"quota_exceeded", "Quota exceeded", "percent", 100, 0, true, false, "How full a project's volume size quota (volume_gb) is, of the volumes' sizes measured every hour; at 100% new volumes are refused. A rule at 90 warns before."},
	{"db_wraparound", "Transaction ID wraparound", "percent", 50, 0, true, false, "How far a postgres database's oldest unfrozen transaction ID is on the way to wraparound (2^31 transactions), measured every 10 minutes; postgres stops accepting writes near 100%. VACUUM freezes old rows and brings it down."},
	{"db_connections", "Database connections", "percent", 80, 300, true, false, "Client connections of a postgres, mysql or mariadb database, of its max_connections, measured every minute; at 100% new connections are refused."},
	{"db_long_transaction", "Long transaction", "s", 1800, 0, true, false, "Age of the oldest open transaction or running statement of a client in a postgres, mysql or mariadb database (backups' dumps left out), measured every minute; it holds locks and keeps old row versions from being cleaned up."},
	{"db_replication_lag", "Replication lag", "s", 60, 120, true, false, "How far a replica of a postgres, mysql or mariadb database with replicas is behind its primary, measured every minute; a replica that stopped replicating is over any threshold."},
	{"cron_missed", "Cron run missed", "", 0, 0, true, false, "A cron entry with a grace started no run within its grace after a scheduled time (suspended entries and paused apps are not judged; resolved by the next run)."},
	{"cron_slow", "Cron run slow", "", 0, 0, true, false, "The newest run of a cron entry with a max_duration takes, or took, longer than that (resolved by the next run within it)."},
	{"backup_check_failed", "Backup repository check failed", "", 0, 0, false, false, "The newest check of a backup repository (restic check reading a share of the data, weekly by default) failed: backups in it may not restore (resolved by a check that succeeds)."},
	{"backup_anomaly", "Backup anomaly", "", 0, 0, true, false, "A database's or app's newest backup is much smaller (shrink_percent, 50 by default) or slower (slow_factor, 3 times by default) than the median of the 7 before it, or the last backups failed in a row (failures, 3 by default); thresholds in the project's backups.anomaly and a database's backup.anomaly; the first 3 runs and the runs after a restore, refresh or import are not judged for size and time (resolved by a normal backup)."},
	{"dns_record_failed", "DNS record failed", "", 0, 600, true, false, "A domain of a project with managed DNS records has A records flotila did not create (it never touches them), or the DNS provider refused a change for longer than the rule's time (app is the domain's app; resolved when the name is in sync or no longer managed)."},
	{"job_drift", "Job changed outside flotila", "", 0, 0, true, false, "A Nomad job flotila renders (an app's, a cron entry's, a database's, a backup, WAL or drill job, CrowdSec's) was changed by someone with Nomad access: its spec is none of the versions flotila registered (instance counts and stopping left out). The Security page shows the change; Restore registers flotila's version again, Accept keeps it (resolved by either, or by the next save)."},
	{"log_match", "Log lines", "count", 1, 0, true, false, "Log lines of apps and databases matching the rule's text, level and service within its window, in central logs (each rule counts its own lines; no built-in rule)."},
	{"error_new", "New error", "", 0, 0, true, false, "An app printed an error never seen before, or one resolved on its Errors tab came back (error tracking groups the error lines of central logs by service, exception type and top frames); once per group, resolved when the group is resolved or ignored, or after a day (app is the app's name)."},
	{"domain_expiring", "Domain expiring", "", 0, 0, true, false, "The registration of a domain flotila serves (an app's, a status page's, the apps domain, flotila's own) runs out, looked up daily over RDAP: once at each of the cluster's warning days (30, 14, 7 and 1 by default; the Edge page's Domain registrations card) and once expired, resolved when it is renewed (scope: the projects using it, the cluster for the apps domain and flotila's own)."},
	{"domain_status", "Domain on hold", "", 0, 0, true, false, "The registry shows a hold or redemption status (clientHold, serverHold, redemptionPeriod, pendingDelete, pendingRestore) for a domain flotila serves: its names may not resolve (resolved when the status is gone)."},
	{"capacity_low", "Pool capacity low", "percent", 85, 900, false, false, "How much of a node pool's CPU or memory (the higher) its instances reserve, of its ready, eligible nodes; new deploys stop fitting near 100%. A pool an autoscaling group can still grow is left out."},
	{"storage_down", "Shared storage down", "", 0, 60, false, false, "Apps cannot read or save files in their shared volumes: the metadata database has no primary, the S3 bucket does not answer, or a database server's disk is full."},
	{"storage_degraded", "Shared storage degraded", "", 0, 300, false, false, "Shared storage works with less behind it: the standby database is missing, a database server does not report or its disk fills up, a node cannot mount volumes, a volume waits for another node, or the backup or the copy of the files is late."},
	{"metric", "App metric", "value", 0, 300, true, true, "A value of an app's own metrics (a service's metrics endpoint): a metric with a function (rate, avg, sum, max, min, histogram_quantile) over a window, at or above the threshold, or below it (each rule reads its app's series; no built-in rule)."},
}

// customKinds have no built-in rule: each rule says what it looks for.
var customKinds = map[string]bool{"log_match": true, "metric": true}

// alertEvents are the kinds: channels subscribe to them like to events.
var alertEvents = func() []string {
	out := make([]string, len(alertKinds))
	for i, k := range alertKinds {
		out[i] = k.Kind
	}
	return out
}()

func kindOf(kind string) (alertKind, bool) {
	for _, k := range alertKinds {
		if k.Kind == kind {
			return k, true
		}
	}
	return alertKind{}, false
}

// builtinRules are the rules that exist without being stored: one per
// kind, named after it, with the kind's defaults.
func builtinRules() []*store.AlertRule {
	var out []*store.AlertRule
	for _, k := range alertKinds {
		if !customKinds[k.Kind] {
			out = append(out, &store.AlertRule{Name: k.Kind, Kind: k.Kind, Threshold: k.Threshold, For: k.For})
		}
	}
	return out
}

// alertRules returns the rules in force: the stored ones, and the built-in
// rules not overridden. Sorted by name.
func (s *Server) alertRules() ([]*store.AlertRule, error) {
	stored, err := s.store.ListAlertRules()
	if err != nil {
		return nil, err
	}
	out := stored
	for _, b := range builtinRules() {
		if !slices.ContainsFunc(stored, func(r *store.AlertRule) bool { return r.Name == b.Name }) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

const (
	crashWindow = 15 * time.Minute
	edgeWindow  = "5m"
	// PrometheusService is the Nomad service of the Prometheus in
	// jobs/autoscaler.nomad.hcl (memory and disk use, the edge).
	PrometheusService = "flotila-prometheus"
)

// condition is a problem as seen now. Key identifies it across checks.
type condition struct {
	Key, Event, Name, Project, Detail string
	For                               time.Duration // how long before it is sent
	Rule                              string
	Channels                          []string
	Runbook                           string // the rule's runbook link (runbooks.go)
}

// observation is something measured: a kind's value for one target. Node
// down and service down are observed only when they are so (no value).
type observation struct {
	kind, target           string // the alert key is kind/target
	name, project, env, ws string // shown name (job ID, "node x"); scope: project, environment, app or database name
	rule                   string // set: only this rule looks at it (log_match)
	growth                 bool   // volume_high: growth per day (rules with growth), not size
	value                  float64
	detail                 func(threshold float64) string
}

// workloadRef is an app or database's scope, by job ID.
type workloadRef struct{ project, env, name string }

// conditions applies the rules to the observations.
func conditions(rules []*store.AlertRule, obs []observation) []condition {
	var out []condition
	for _, r := range rules {
		k, ok := kindOf(r.Kind)
		if !ok || r.Disabled {
			continue
		}
		for _, o := range obs {
			if o.kind != r.Kind || (o.rule != "" && o.rule != r.Name) || o.growth != r.Growth || (r.Project != "" && o.project != r.Project) ||
				(r.Environment != "" && o.env != r.Environment) || (r.App != "" && o.ws != r.App) {
				continue
			}
			if k.Unit != "" && r.Kind != "metric" && o.value < r.Threshold { // metric: observed only on the rule's side
				continue
			}
			key := o.kind + "/" + o.target
			if r.Name != r.Kind { // the built-in rules keep the keys alerts had before rules
				key += "#" + r.Name
			}
			c := condition{Key: key, Event: o.kind, Name: o.name, Project: o.project, For: time.Duration(r.For) * time.Second,
				Rule: r.Name, Channels: r.Channels}
			if o.detail != nil {
				c.Detail = o.detail(r.Threshold)
			}
			out = append(out, c)
		}
	}
	return out
}

// alertConditions lists the current conditions. unknown holds the key
// prefixes whose source could not be read this time: their state stays as
// it is (an unreachable Prometheus must not "resolve" anything).
func (s *Server) alertConditions(now time.Time) (out []condition, unknown []string) {
	rules, err := s.alertRules()
	if err != nil {
		return nil, []string{""} // everything unknown
	}
	obs, unknown := s.observe(now)
	logObs, logUnknown := s.logObservations(rules, now)
	metricObs, metricUnknown := s.metricObservations(rules)
	conds := conditions(rules, slices.Concat(obs, logObs, metricObs))
	s.resolveRunbooks(rules, conds)
	return conds, slices.Concat(unknown, logUnknown, metricUnknown)
}

// observe gathers what the rules look at.
func (s *Server) observe(now time.Time) (out []observation, unknown []string) {
	stale := &api.QueryOptions{AllowStale: true}
	refs := map[string]workloadRef{} // job ID → scope, apps and databases
	hosts := map[string][2]string{}  // edge host → app ID, service
	// Services that may burst above their reservation: job/group → memory
	// reserved and memory_max_mb (memory_high compares with the limit).
	bursts := map[string][2]int{}
	paused := map[string]bool{} // paused apps (pause.go): scaled to 0 on purpose
	var crons []*app.App        // apps with cron entries (cron_missed, cron_slow)
	var mtls []*app.App         // apps with client_auth (their CAs' cert_expiring)
	if names, err := s.store.List(); err == nil {
		for _, n := range names {
			if a, err := s.store.Get(n); err == nil {
				refs[n] = workloadRef{a.Project, a.Environment, a.Name}
				if a.IsPaused() {
					paused[n] = true
					continue // its domains answer with the maintenance page
				}
				if len(a.Cron) > 0 {
					crons = append(crons, a)
				}
				if slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.ClientAuth != nil }) {
					mtls = append(mtls, a)
				}
				for _, sv := range a.Services {
					if sv.Bursts() {
						bursts[n+"/"+sv.Name] = [2]int{sv.MemoryMB, sv.MemoryMaxMB}
					}
					for _, d := range sv.Domains {
						// A domain shared at paths: the service for the rest of it.
						if h := strings.ToLower(d); sv.Path == "" || hosts[h][0] == "" {
							hosts[h] = [2]string{a.ID, sv.Name}
						}
					}
				}
			}
		}
	} else {
		return nil, []string{""}
	}
	if dbs, err := s.store.ListDBs(); err == nil {
		for _, n := range dbs {
			if d, err := s.store.GetDB(n); err == nil {
				refs[n] = workloadRef{d.Project, d.Environment, d.Name}
			}
		}
	}
	add := func(kind, target, job string, value float64, detail func(float64) string) {
		r := refs[job]
		out = append(out, observation{kind: kind, target: target, name: job, project: r.project, env: r.env, ws: r.name, value: value, detail: detail})
	}

	// Nodes that stopped heartbeating. A drained (ineligible) node going
	// down is a planned removal (cluster autoscaling, maintenance), and so
	// is a node in a maintenance window (nodemaint.go).
	if nodes, _, err := s.nomad.Nodes().List(stale); err != nil {
		unknown = append(unknown, "node_down/")
	} else {
		maintained := s.maintainedNodes() // in a maintenance window: muted
		for _, n := range nodes {
			if nodeDown(n.Status) && n.SchedulingEligibility != "ineligible" && !maintained[n.ID] {
				d := fmt.Sprintf("node %s (%s) stopped responding; its instances move to other nodes", n.Name, n.Address)
				out = append(out, observation{kind: "node_down", target: n.ID, name: "node " + n.Name, detail: func(float64) string { return d }})
			}
		}
	}

	// Services running fewer instances than they should.
	jobs, err := s.jobsWithMeta("", stale) // meta: cron entries (cron_missed)
	cronJobs := jobs                       // nil: unknown (cron_missed)
	if err != nil {
		unknown = append(unknown, "service_down/")
		cronJobs = nil
	}
	for _, j := range jobs {
		_, ours := refs[j.ID]
		if !ours || paused[j.ID] || j.Stop || j.Type != "service" || j.JobSummary == nil {
			continue
		}
		job, _, err := s.nomad.Jobs().Info(j.ID, stale)
		if err != nil {
			unknown = append(unknown, "service_down/"+j.ID+"/")
			continue
		}
		for _, tg := range job.TaskGroups {
			want, run := ptrInt(tg.Count), j.JobSummary.Summary[ptrStr(tg.Name)].Running
			if run < want {
				want = s.stagedCount(j.ID, ptrStr(tg.Name), want)
			}
			if want > 0 && run < want {
				d := fmt.Sprintf("service %s: %d of %d instances running", ptrStr(tg.Name), run, want)
				add("service_down", j.ID+"/"+ptrStr(tg.Name), j.ID, 0, func(float64) string { return d })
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
			if _, ours := refs[a.JobID]; !ours || paused[a.JobID] {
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
			if c := by[k]; c.n > 0 {
				d := fmt.Sprintf("service %s crashed %d times in %s, last %s ago; see its logs",
					k[1], c.n, agoDur(crashWindow), agoDur(now.Sub(c.last)))
				add("crash_loop", k[0]+"/"+k[1], k[0], float64(c.n), func(float64) string { return d })
			}
		}
	}

	// Cron entries that missed a run or run too long (cronruns.go).
	cs, cu := s.cronAlertObservations(crons, cronJobs, now)
	out, unknown = append(out, cs...), append(unknown, cu...)

	// Uptime checks failing now.
	if cs, err := s.checkObservations(); err != nil {
		unknown = append(unknown, "check_down/", "cert_expiring/")
	} else {
		out = append(out, cs...)
	}

	// Projects' cost budgets.
	if bs, err := s.budgetObservations(now); err != nil {
		slog.Debug("alerts: budgets", "err", err)
		unknown = append(unknown, "budget/")
	} else {
		out = append(out, bs...)
	}

	// Projects' costs out of the ordinary (costanomalies.go).
	if cs, err := s.costAnomalyObservations(now); err != nil {
		unknown = append(unknown, "cost_anomaly/")
	} else {
		out = append(out, cs...)
	}

	// Env keys of the projects' secrets policies that are too old.
	if ss, keep, err := s.staleSecretObservations(now); err != nil {
		slog.Debug("alerts: stale secrets", "err", err)
		unknown = append(unknown, "secret_stale/")
	} else {
		out = append(out, ss...)
		unknown = append(unknown, keep...) // earlier periods of a key still stale stay firing
	}

	// Volume sizes and growth (measured every hour).
	if vs, err := s.volumeObservations(refs); err != nil {
		unknown = append(unknown, "volume_high/")
	} else {
		out = append(out, vs...)
	}

	// Projects' volume size quotas (of the same measurements).
	if qs, err := s.quotaObservations(); err != nil {
		unknown = append(unknown, "quota_exceeded/")
	} else {
		out = append(out, qs...)
	}

	// Uploaded certificates running out.
	if cs, err := s.certObservations(now); err != nil {
		unknown = append(unknown, "cert_expiring/")
	} else {
		out = append(out, cs...)
	}
	// Client certificate CAs running out (clientauth.go).
	out = append(out, clientCAObservations(mtls, now)...)

	// Domain registrations running out or on hold (domainexpiry.go).
	if ds, keep, err := s.domainObservations(now); err != nil {
		unknown = append(unknown, "domain_expiring/", "domain_status/")
	} else {
		out = append(out, ds...)
		unknown = append(unknown, keep...) // earlier warning steps stay firing
	}

	// Node pools near their capacity (capacity.go).
	if cs, err := s.capacityObservations(); err != nil {
		unknown = append(unknown, "capacity_low/")
	} else {
		out = append(out, cs...)
	}

	// Shared storage (storagemonitor.go).
	ss, keep := s.storageObservations()
	out, unknown = append(out, ss...), append(unknown, keep...)

	// Backup repositories whose newest check failed.
	if rs, err := s.repoCheckObservations(); err != nil {
		unknown = append(unknown, "backup_check_failed/")
	} else {
		out = append(out, rs...)
	}

	// Backups that shrank, slowed down or keep failing (backupstats.go).
	if bs, err := s.backupAnomalyObservations(); err != nil {
		unknown = append(unknown, "backup_anomaly/")
	} else {
		out = append(out, bs...)
	}

	// Jobs changed outside flotila (jobdrift.go).
	if ds, err := s.driftObservations(refs); err != nil {
		unknown = append(unknown, "job_drift/")
	} else {
		out = append(out, ds...)
	}

	// App domains whose managed DNS records are in conflict or failing.
	if ds, err := s.managedDNSObservations(); err != nil {
		unknown = append(unknown, "dns_record_failed/")
	} else {
		out = append(out, ds...)
	}

	// Error groups that became new (errors.go).
	if es, err := s.errorObservations(now); err != nil {
		unknown = append(unknown, "error_new/")
	} else {
		out = append(out, es...)
	}

	// Postgres transaction ID age (measured by the maintenance loop).
	if recs, err := s.store.ListMaint(); err != nil {
		unknown = append(unknown, "db_wraparound/")
	} else {
		out = append(out, wraparoundObservations(recs, refs, now)...)
	}

	// Database connections, long transactions and replica lag (measured
	// every minute by the health loop).
	if recs, err := s.store.ListDBHealth(); err != nil {
		for _, k := range dbHealthKinds {
			unknown = append(unknown, k+"/")
		}
	} else {
		out = append(out, dbHealthObservations(recs, refs, now)...)
	}

	// Memory, disk and the edge from the Prometheus of the autoscaler job.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	metricKinds := []string{"memory_high/", "disk_high/", "error_rate/", "latency_high/", "slo_fast_burn/", "slo_slow_burn/"}
	prom, err := s.prometheus()
	if err != nil {
		slog.Debug("alerts: no prometheus", "err", err)
		return out, append(unknown, metricKinds...)
	}
	queries := []string{
		`max by (job, task_group) (nomad_client_allocs_memory_usage{namespace="default"} / nomad_client_allocs_memory_allocated{namespace="default"})`,
		`nomad_client_host_disk_used_percent`,
		`sum by (host) (rate(caddy_http_requests_total{handler="subroute"}[` + edgeWindow + `]))`,
		`sum by (host) (rate(caddy_http_request_duration_seconds_count{handler="subroute",code=~"5.."}[` + edgeWindow + `]))`,
		`histogram_quantile(0.95, sum by (host, le) (rate(caddy_http_request_duration_seconds_bucket{handler="subroute"}[` + edgeWindow + `])))`,
	}
	res := make([][]promSample, len(queries))
	for i, q := range queries {
		if res[i], err = promQuery(ctx, prom, q); err != nil {
			slog.Debug("alerts: prometheus query", "err", err)
			return out, append(unknown, metricKinds...)
		}
	}
	for _, m := range res[0] {
		job, group := m.Metric["job"], m.Metric["task_group"]
		if _, ours := refs[job]; ours && !math.IsNaN(m.Value) {
			pct := 100 * m.Value
			// Nomad's allocated memory is the reservation; a service with
			// memory_max_mb is killed only at that limit.
			if b, ok := bursts[job+"/"+group]; ok {
				pct = pct * float64(b[0]) / float64(b[1])
				add("memory_high", job+"/"+group, job, pct, func(th float64) string {
					return fmt.Sprintf("service %s uses %.0f%% of its memory limit of %d MB (alert at %g%%); above 100%% it is killed (raise memory_max_mb)", group, pct, b[1], th)
				})
				continue
			}
			add("memory_high", job+"/"+group, job, pct, func(th float64) string {
				return fmt.Sprintf("service %s uses %.0f%% of its reserved memory (alert at %g%%); above 100%% it is killed (raise memory_mb)", group, pct, th)
			})
		}
	}
	for _, d := range res[1] {
		host, dev, v := d.Metric["host"], d.Metric["disk"], d.Value
		out = append(out, observation{kind: "disk_high", target: host + "/" + dev, name: "node " + host, value: v, detail: func(th float64) string {
			return fmt.Sprintf("disk %s on node %s is %.0f%% full (alert at %g%%)", dev, host, v, th)
		}})
	}
	// The edge, per host, summed per service of the apps.
	type edge struct{ total, errs, p95 float64 }
	per := map[[2]string]*edge{}
	var order [][2]string
	at := func(host string) *edge {
		k, ok := hosts[host]
		if !ok {
			return nil
		}
		if per[k] == nil {
			per[k] = &edge{}
			order = append(order, k)
		}
		return per[k]
	}
	for _, m := range res[2] {
		if e := at(m.Metric["host"]); e != nil {
			e.total += m.Value
		}
	}
	for _, m := range res[3] {
		if e := at(m.Metric["host"]); e != nil {
			e.errs += m.Value
		}
	}
	for _, m := range res[4] {
		if e := at(m.Metric["host"]); e != nil && !math.IsNaN(m.Value) {
			e.p95 = max(e.p95, m.Value)
		}
	}
	for _, k := range order {
		e, job, svc := per[k], k[0], k[1]
		if e.total*60 < 1 { // under a request a minute: nothing to judge
			continue
		}
		pct, ms := 100*e.errs/e.total, 1000*e.p95
		add("error_rate", job+"/"+svc, job, pct, func(th float64) string {
			return fmt.Sprintf("service %s answers %.1f%% of requests with a server error (5xx) at the edge, %.1f/s (alert at %g%%)", svc, pct, e.errs, th)
		})
		add("latency_high", job+"/"+svc, job, ms, func(th float64) string {
			return fmt.Sprintf("service %s responds in %.0f ms at the 95th percentile at the edge (alert at %g ms)", svc, ms, th)
		})
	}
	// Error budgets of the services with objectives.
	if err := s.sloObservations(ctx, prom, add); err != nil {
		slog.Debug("alerts: slo", "err", err)
		unknown = append(unknown, "slo_fast_burn/", "slo_slow_burn/")
	}
	return out, unknown
}

// evalAlerts moves the state on: new conditions start pending, those that
// lasted their time fire (sent once), and those gone resolve. changed says
// whether the state must be written. muted tells whether a rule's alert
// (by key) is silenced: it is tracked and recorded, not sent.
func evalAlerts(st *store.NotifyState, conds []condition, unknown []string, now time.Time, muted func(rule, key string) bool) (changed bool, out []event) {
	if st.Pending == nil {
		st.Pending = map[string]time.Time{}
	}
	if st.Firing == nil {
		st.Firing = map[string]store.Alert{}
	}
	if muted == nil {
		muted = func(string, string) bool { return false }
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
		silenced := muted(c.Rule, c.Key)
		st.Firing[c.Key] = store.Alert{Event: c.Event, Name: c.Name, Project: c.Project, Detail: c.Detail, Since: since,
			Rule: c.Rule, Channels: c.Channels, Silenced: silenced, Runbook: c.Runbook}
		out = append(out, event{Key: "alert/" + c.Key + "/" + since.Format(time.RFC3339), Event: c.Event, Name: c.Name,
			Project: c.Project, Detail: c.Detail, Time: now, Rule: c.Rule, Runbook: c.Runbook, alertKey: c.Key, channels: c.Channels, silenced: silenced})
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
				Project: a.Project, Detail: fmt.Sprintf("%s (for %s)", a.Detail, now.Sub(a.Since).Round(time.Second)), Time: now, Resolved: true,
				Rule: a.Rule, Runbook: a.Runbook, alertKey: k, channels: a.Channels, silenced: a.Silenced || muted(a.Rule, k)})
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
		return "", errors.New("Prometheus is not running (Components → Autoscaler and metrics)")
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
