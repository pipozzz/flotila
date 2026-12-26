package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// DORA metrics per project and environment, from the event log:
//
//   - deploy frequency: deploy_succeeded of apps;
//   - lead time: commit to healthy deploy, for a git build's first
//     deploy (the event's lead_s, see deployLead);
//   - change failure rate: failed deploys (deploy_failed, verification
//     rollbacks included) and rollbacks by people (audit of
//     POST …/rollback), over all deploy attempts;
//   - time to restore: a service alert firing until it resolves.
//
// Lead time needs the commit's time: builds print it (render.CommitTimeMark),
// the reconciler keeps it per build in flotila/dora/<app> when it deploys
// one, and the app job's meta names the build and image a version runs.

func doraPath(appID string) string { return "flotila/dora/" + appID }

// doraKeep bounds the builds kept per app.
const doraKeep = 30

// recordCommit keeps build's commit time and image for its lead time
// ("<unix> <image>"; the first deployment's ID is appended later).
func (s *Server) recordCommit(appID, build, image, allocID string) {
	al, _, err := s.nomad.Allocations().Info(allocID, sysQ)
	if err != nil {
		return
	}
	out := s.logFiles(al, "build", "stdout", 64<<10)
	if sha := commitLine(out); sha != "" { // the release diff's commits (deploys.go)
		if err := s.store.NoteImageCommit(appID, image, sha, time.Now().UTC()); err != nil {
			slog.Warn("deploys: image commit", "app", appID, "err", err)
		}
	}
	ct, ok := commitTimeLine(out)
	if !ok {
		return
	}
	items, err := s.store.GetVar("default", doraPath(appID))
	if err != nil {
		return
	}
	if items == nil {
		items = map[string]string{}
	}
	if _, ok := items[build]; ok {
		return
	}
	items[build] = fmt.Sprintf("%d %s", ct.Unix(), image)
	for len(items) > doraKeep { // build IDs start with their time: drop the oldest
		keys := slices.Sorted(maps.Keys(items))
		delete(items, keys[0])
	}
	if err := s.store.PutVar("default", doraPath(appID), items); err != nil {
		slog.Warn("dora: commit time", "app", appID, "err", err)
	}
}

// commitLine finds the commit SHA a build printed ("flotila: commit <sha>").
func commitLine(out []byte) string {
	for _, line := range bytes.Split(out, []byte("\n")) {
		if v, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("flotila: commit ")); ok {
			if sha := string(bytes.TrimSpace(v)); len(sha) >= 7 && len(sha) <= 64 && strings.Trim(sha, "0123456789abcdef") == "" {
				return sha
			}
		}
	}
	return ""
}

// commitTimeLine finds the commit time a build printed.
func commitTimeLine(out []byte) (time.Time, bool) {
	var t time.Time
	for _, line := range bytes.Split(out, []byte("\n")) {
		if v, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte(render.CommitTimeMark)); ok {
			if n, err := strconv.ParseInt(string(bytes.TrimSpace(v)), 10, 64); err == nil && n > 0 {
				t = time.Unix(n, 0)
			}
		}
	}
	return t, !t.IsZero()
}

// deployLead is the lead time of a successful deployment: when it is the
// first one of a build whose commit time is known (a rollback, a redeploy
// or a scale change of the same build is not a new change).
func (s *Server) deployLead(d *api.Deployment, at time.Time) (time.Duration, bool) {
	items, err := s.store.GetVar("default", doraPath(d.JobID))
	if err != nil || len(items) == 0 {
		return 0, false
	}
	versions, _, _, err := s.nomad.Jobs().Versions(d.JobID, false, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0, false
	}
	var meta map[string]string
	for _, v := range versions {
		if v.Version != nil && *v.Version == d.JobVersion {
			meta = v.Meta
		}
	}
	build, image := meta["flotila.build"], meta["flotila.image"]
	rec, ok := items[build]
	if build == "" || !ok {
		return 0, false
	}
	f := strings.Fields(rec)
	if len(f) < 2 || f[1] != image {
		return 0, false
	}
	switch {
	case len(f) == 2: // its first successful deployment
		items[build] = rec + " " + d.ID
		if err := s.store.PutVar("default", doraPath(d.JobID), items); err != nil {
			return 0, false
		}
	case f[2] != d.ID:
		return 0, false
	}
	ct, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return 0, false
	}
	lead := at.Sub(time.Unix(ct, 0))
	return lead, lead > 0
}

// ---- the metrics ----

// restoreKinds are the alerts whose firing-to-resolved time counts as
// time to restore (a service down or failing for its users).
var restoreKinds = []string{"service_down", "crash_loop", "error_rate", "latency_high", "check_down", "slo_fast_burn"}

// doraMetrics are one scope's numbers over a window.
type doraMetrics struct {
	Deploys     int     `json:"deploys"`
	PerDay      float64 `json:"deploys_per_day"`
	Failures    int     `json:"failures"`
	Rollbacks   int     `json:"rollbacks"`
	FailureRate float64 `json:"change_failure_rate"` // 0-1; 0 without deploys
	// LeadMedian: seconds from commit to a healthy deploy (median over
	// LeadSamples git builds); 0 without samples.
	LeadMedian  int64 `json:"lead_time_median_s"`
	LeadSamples int   `json:"lead_time_samples"`
	// RestoreMean: seconds from a service alert firing to resolved (mean
	// over Restores incidents); 0 without.
	RestoreMean int64 `json:"time_to_restore_mean_s"`
	Restores    int   `json:"restores"`
	// Ratings per DORA's bands: elite, high, medium, low ("" without data).
	Ratings map[string]string `json:"ratings"`

	leads []int64
	rest  []int64
}

func (m *doraMetrics) finish(days int) {
	m.PerDay = math.Round(float64(m.Deploys)/float64(days)*100) / 100
	if n := m.Deploys + m.Failures; n > 0 {
		m.FailureRate = math.Round(float64(m.Failures+m.Rollbacks)/float64(n)*1000) / 1000
		m.FailureRate = min(m.FailureRate, 1)
	}
	if len(m.leads) > 0 {
		slices.Sort(m.leads)
		m.LeadMedian, m.LeadSamples = m.leads[len(m.leads)/2], len(m.leads)
	}
	if len(m.rest) > 0 {
		var sum int64
		for _, r := range m.rest {
			sum += r
		}
		m.RestoreMean, m.Restores = sum/int64(len(m.rest)), len(m.rest)
	}
	m.Ratings = map[string]string{}
	{
		switch {
		case m.PerDay >= 1:
			m.Ratings["deploy_frequency"] = "elite"
		case m.PerDay >= 1.0/7:
			m.Ratings["deploy_frequency"] = "high"
		case m.PerDay >= 1.0/30:
			m.Ratings["deploy_frequency"] = "medium"
		default:
			m.Ratings["deploy_frequency"] = "low"
		}
	}
	if m.LeadSamples > 0 {
		m.Ratings["lead_time"] = band(m.LeadMedian, 86400, 7*86400, 30*86400)
	}
	if m.Deploys+m.Failures > 0 {
		switch {
		case m.FailureRate <= 0.05:
			m.Ratings["change_failure_rate"] = "elite"
		case m.FailureRate <= 0.10:
			m.Ratings["change_failure_rate"] = "high"
		case m.FailureRate <= 0.15:
			m.Ratings["change_failure_rate"] = "medium"
		default:
			m.Ratings["change_failure_rate"] = "low"
		}
	}
	if m.Restores > 0 {
		m.Ratings["time_to_restore"] = band(m.RestoreMean, 3600, 86400, 7*86400)
	}
}

func band(v, elite, high, medium int64) string {
	switch {
	case v < elite:
		return "elite"
	case v < high:
		return "high"
	case v < medium:
		return "medium"
	}
	return "low"
}

// doraWeek is one week of the window (trend).
type doraWeek struct {
	Start       time.Time `json:"start"`
	Deploys     int       `json:"deploys"`
	Failures    int       `json:"failures"`
	LeadMedian  int64     `json:"lead_time_median_s"`
	RestoreMean int64     `json:"time_to_restore_mean_s"`
}

type doraView struct {
	Project      string                  `json:"project"`
	Days         int                     `json:"days"`
	From         time.Time               `json:"from"`
	To           time.Time               `json:"to"`
	Total        doraMetrics             `json:"total"`
	Previous     doraMetrics             `json:"previous"` // the window before, for the trend
	Environments map[string]*doraMetrics `json:"environments"`
	Weeks        []doraWeek              `json:"weeks"`
}

// doraEvent is what the metrics read of an event.
type doraEvent struct {
	Time     time.Time
	Type     string
	Project  string
	Name     string
	Rule     string
	Resolved bool
	Lead     int64
	Status   int
	Path     string
}

// doraCache holds the events of the last 180 days (two 90-day windows)
// for a minute per replica.
type doraCache struct {
	doraMu   sync.Mutex
	doraEvs  []doraEvent
	doraAt   time.Time
	doraDBs  map[string]bool
	doraFrom time.Time
}

// doraEvents reads the events since from (newest first in the log).
func (s *Server) doraEvents(from time.Time) ([]doraEvent, map[string]bool, error) {
	s.doraMu.Lock()
	defer s.doraMu.Unlock()
	if s.doraEvs != nil && time.Since(s.doraAt) < time.Minute && !from.Before(s.doraFrom) {
		return s.doraEvs, s.doraDBs, nil
	}
	keep := func(e *store.Event) bool {
		switch e.Type {
		case "deploy_succeeded", "deploy_failed", "deploy_rolled_back":
			return true
		case "audit":
			return e.Method == http.MethodPost && strings.HasSuffix(e.Path, "/rollback") && e.Status < 300
		}
		return slices.Contains(restoreKinds, e.Type)
	}
	var out []doraEvent
	var before uint64
	for range 2000 {
		evs, next, err := s.store.EventsBefore(before, 2000, func(e *store.Event) bool { return true })
		if err != nil {
			return nil, nil, err
		}
		done := next == 0
		for _, e := range evs {
			if e.Time.Before(from) {
				done = true
				break
			}
			if keep(&e) {
				out = append(out, doraEvent{Time: e.Time, Type: e.Type, Project: e.Project, Name: e.Name, Rule: e.Rule,
					Resolved: e.Resolved, Lead: e.Lead, Status: e.Status, Path: e.Path})
			}
		}
		if done || len(evs) == 0 {
			break
		}
		before = next
	}
	slices.Reverse(out) // oldest first
	dbs := map[string]bool{}
	if ids, err := s.store.ListDBs(); err == nil {
		for _, id := range ids {
			dbs[id] = true
		}
	}
	s.doraEvs, s.doraAt, s.doraDBs, s.doraFrom = out, time.Now(), dbs, from
	return out, dbs, nil
}

// envOf is the environment of an app ID (or of an alert's name, which
// starts with one).
func envOf(name string) string {
	parts := strings.SplitN(name, "--", 3)
	if len(parts) == 3 {
		return parts[1]
	}
	return ""
}

// computeDORA works out a project's metrics over [from, to) from events
// (oldest first). Exported for tests through doraFor.
func computeDORA(evs []doraEvent, dbs map[string]bool, project string, from, to time.Time) (total doraMetrics, envs map[string]*doraMetrics, weeks []doraWeek) {
	days := max(1, int(math.Round(to.Sub(from).Hours()/24)))
	envs = map[string]*doraMetrics{}
	for w := from; w.Before(to); w = w.Add(7 * 24 * time.Hour) {
		weeks = append(weeks, doraWeek{Start: w})
	}
	weekOf := func(t time.Time) *doraWeek {
		i := int(t.Sub(from) / (7 * 24 * time.Hour))
		if i < 0 || i >= len(weeks) {
			return nil
		}
		return &weeks[i]
	}
	wLeads, wRest := make([][]int64, len(weeks)), make([][]int64, len(weeks))
	scope := func(name string) []*doraMetrics {
		out := []*doraMetrics{&total}
		if e := envOf(name); e != "" {
			if envs[e] == nil {
				envs[e] = &doraMetrics{}
			}
			out = append(out, envs[e])
		}
		return out
	}
	firing := map[string]time.Time{} // alert key → since
	for _, e := range evs {
		if e.Project != project {
			continue
		}
		in := !e.Time.Before(from) && e.Time.Before(to)
		switch e.Type {
		case "deploy_succeeded":
			if !in || dbs[e.Name] {
				continue
			}
			for _, m := range scope(e.Name) {
				m.Deploys++
				if e.Lead > 0 {
					m.leads = append(m.leads, e.Lead)
				}
			}
			if w := weekOf(e.Time); w != nil {
				w.Deploys++
				if e.Lead > 0 {
					i := int(e.Time.Sub(from) / (7 * 24 * time.Hour))
					wLeads[i] = append(wLeads[i], e.Lead)
				}
			}
		case "deploy_failed", "deploy_rolled_back":
			if !in || dbs[e.Name] {
				continue
			}
			for _, m := range scope(e.Name) {
				m.Failures++
			}
			if w := weekOf(e.Time); w != nil {
				w.Failures++
			}
		case "audit": // a rollback by a person
			if !in {
				continue
			}
			for _, m := range scope(e.Name) {
				m.Rollbacks++
			}
			if w := weekOf(e.Time); w != nil {
				w.Failures++
			}
		default: // service alerts
			key := e.Type + "/" + e.Rule + "/" + e.Name
			if !e.Resolved {
				if _, ok := firing[key]; !ok {
					firing[key] = e.Time
				}
				continue
			}
			since, ok := firing[key]
			if !ok {
				continue
			}
			delete(firing, key)
			if !in {
				continue
			}
			d := int64(e.Time.Sub(since).Seconds())
			for _, m := range scope(e.Name) {
				m.rest = append(m.rest, d)
			}
			if i := int(e.Time.Sub(from) / (7 * 24 * time.Hour)); i >= 0 && i < len(weeks) {
				wRest[i] = append(wRest[i], d)
			}
		}
	}
	total.finish(days)
	for _, m := range envs {
		m.finish(days)
	}
	for i := range weeks {
		if l := wLeads[i]; len(l) > 0 {
			slices.Sort(l)
			weeks[i].LeadMedian = l[len(l)/2]
		}
		if r := wRest[i]; len(r) > 0 {
			var sum int64
			for _, v := range r {
				sum += v
			}
			weeks[i].RestoreMean = sum / int64(len(r))
		}
	}
	return total, envs, weeks
}

// getDORA: GET /api/projects/{project}/dora?days=7|30|90.
func (s *Server) getDORA(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !slices.Contains([]int{7, 30, 90}, n) {
			httpErr(w, 422, errors.New("days: 7, 30 or 90"))
			return
		}
		days = n
	}
	to := time.Now().UTC().Truncate(time.Minute)
	from := to.Add(-time.Duration(days) * 24 * time.Hour)
	// The window before too (trend), and time for alerts that fired
	// before it to resolve in it.
	evs, dbs, err := s.doraEvents(to.Add(-2*time.Duration(days)*24*time.Hour - 7*24*time.Hour))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v := doraView{Project: project, Days: days, From: from, To: to}
	v.Total, v.Environments, v.Weeks = computeDORA(evs, dbs, project, from, to)
	v.Previous, _, _ = computeDORA(evs, dbs, project, from.Add(-time.Duration(days)*24*time.Hour), from)
	writeJSON(w, v)
}
