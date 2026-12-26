package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Cron run history: Nomad garbage-collects the runs of a cron entry (child
// jobs of its periodic job) after a few hours. A loop under a lease copies
// every run it sees into flotila/cron-runs/<app>/<entry> (store/cronruns.go)
// with its exit code and the last lines of its output, while it is running
// and once more when it has finished, so the Cron tab lists a month of
// runs and the cron_missed and cron_slow alerts have something to judge.

// CronRunsRecord runs the recording loop every interval.
func (s *Server) CronRunsRecord(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("cron-runs", func() { s.cronRunsOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) cronRunsOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeCronRunsLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	jobs, err := s.jobsWithMeta("", &api.QueryOptions{AllowStale: true})
	if err != nil {
		slog.Warn("cron runs: jobs", "err", err)
		return
	}
	parents := map[string]*api.JobListStub{}
	children := map[string][]*api.JobListStub{}
	for _, j := range jobs {
		if j.Meta["flotila"] != "cron" {
			continue
		}
		if j.ParentID == "" {
			parents[j.ID] = j
		} else {
			children[j.ParentID] = append(children[j.ParentID], j)
		}
	}
	hists := map[string]*store.CronHistory{} // app/entry -> its history as written
	for id, p := range parents {
		appID, entry := p.Meta["flotila.app"], p.Meta["flotila.cron"]
		if appID == "" || entry == "" {
			continue
		}
		h, err := s.recordCronRuns(appID, entry, children[id], now)
		if err != nil {
			slog.Warn("cron runs: record", "job", id, "err", err)
			continue
		}
		hists[appID+"/"+entry] = h
	}
	// Cron chains: entries that run after others (cronchain.go), once the
	// upstream runs are recorded.
	for _, p := range parents {
		if p.Meta["flotila.after"] == "" {
			continue
		}
		if err := s.cronChainStep(p, hists, now); err != nil {
			slog.Warn("cron chains", "job", p.ID, "err", err)
		}
	}
}

// recordCronRuns brings an entry's history up to date with the runs Nomad
// knows (kids). It writes only when something changed and returns the
// history as it is now.
func (s *Server) recordCronRuns(appID, entry string, kids []*api.JobListStub, now time.Time) (*store.CronHistory, error) {
	h, err := s.store.CronRuns(appID, entry)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	var updates []store.CronRun
	for _, k := range kids {
		known[k.ID] = true
		old := h.Find(k.ID)
		if old != nil && old.Final() && !logPending(old, now) {
			continue
		}
		run, err := s.childRun(k, true)
		if err != nil {
			return nil, err
		}
		run.After = runUpstream(k, h)
		if run.Status == "pending" || (old != nil && old.Status == run.Status && (run.Log == "" || run.Log == old.Log) && (run.After == nil || old.After != nil)) {
			continue
		}
		updates = append(updates, run)
	}
	// A run recorded as running that Nomad no longer knows (it was
	// collected while no replica was looking): its end is unknown.
	for _, r := range h.Runs {
		if !r.Final() && !known[r.ID] {
			r.Status, r.Error = "lost", "its end was not seen (collected by Nomad)"
			updates = append(updates, r)
		}
	}
	if len(updates) == 0 && !h.Since.IsZero() {
		return h, nil
	}
	err = s.store.UpdateCronRuns(appID, entry, func(nh *store.CronHistory) bool {
		if nh.Since.IsZero() {
			nh.Since = now
		}
		for _, u := range updates {
			if old := nh.Find(u.ID); old != nil && old.Final() && (old.Log != "" || u.Log == "") && (u.After == nil || old.After != nil) {
				continue // another replica's newer write
			}
			nh.Put(u, now)
		}
		h = nh
		return true
	})
	return h, err
}

// logPending: a finished run recorded without its output, which the task's
// log files may not have had yet: read again for two minutes after its end.
func logPending(r *store.CronRun, now time.Time) bool {
	return r.Log == "" && !r.Finished.IsZero() && now.Sub(r.Finished) < 2*time.Minute
}

// runLogTail is the last lines of a finished task's output: up to n lines
// of stdout, then of stderr, at most limit bytes each, read from the end of
// the newest log file (bounded: a run may log gigabytes).
func (s *Server) runLogTail(al *api.Allocation, task string, n int, limit int64) string {
	files, _, err := s.nomad.AllocFS().List(al, "alloc/logs", nil)
	if err != nil {
		return ""
	}
	var parts []string
	for _, typ := range []string{"stdout", "stderr"} {
		prefix := task + "." + typ + "."
		last, size := -1, int64(0)
		for _, f := range files {
			if i, err := strconv.Atoi(strings.TrimPrefix(f.Name, prefix)); err == nil && strings.HasPrefix(f.Name, prefix) && i > last {
				last, size = i, f.Size
			}
		}
		if last < 0 || size == 0 {
			continue
		}
		off := max(size-limit, 0)
		rc, err := s.nomad.AllocFS().ReadAt(al, "alloc/logs/"+prefix+strconv.Itoa(last), off, size-off, nil)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, limit))
		rc.Close()
		if t := tailLines(string(b), n, off > 0); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// tailLines keeps the last n lines of s; cut: s starts within a line,
// which is dropped.
func tailLines(s string, n int, cut bool) string {
	s = strings.TrimRight(s, "\n")
	if cut {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.TrimSpace(strings.Join(l, "\n"))
}

// mergeCronRuns joins the runs Nomad still knows with the recorded ones:
// a recorded finished run wins (it has the log tail), otherwise the live
// state does. Newest first, at most CronRunsKeep old.
func mergeCronRuns(live []store.CronRun, h *store.CronHistory, now time.Time) []store.CronRun {
	out := []store.CronRun{}
	seen := map[string]bool{}
	if h != nil {
		for _, r := range h.Runs {
			if now.Sub(r.Started) > store.CronRunsKeep {
				continue
			}
			if !r.Final() {
				if i := slices.IndexFunc(live, func(x store.CronRun) bool { return x.ID == r.ID }); i >= 0 {
					after := r.After
					r = live[i]
					if r.After == nil {
						r.After = after
					}
				}
			}
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	for _, r := range live {
		if !seen[r.ID] {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b store.CronRun) int { return b.Started.Compare(a.Started) })
	return out
}

// cronStats sums up a list of runs.
type cronStats struct {
	Runs      int     `json:"runs"`
	Succeeded int     `json:"succeeded"`
	Failed    int     `json:"failed"` // failed and lost
	AvgSecs   float64 `json:"avg_seconds,omitempty"`
	MaxSecs   float64 `json:"max_seconds,omitempty"`
	Slow      int     `json:"slow,omitempty"` // over max_duration
}

func statsOf(runs []store.CronRun, maxRun time.Duration) cronStats {
	var st cronStats
	var total float64
	n := 0
	for _, r := range runs {
		st.Runs++
		switch r.Status {
		case "succeeded":
			st.Succeeded++
		case "failed", "lost":
			st.Failed++
		}
		if r.Final() && !r.Finished.IsZero() {
			d := r.Finished.Sub(r.Started)
			total += d.Seconds()
			n++
			st.MaxSecs = max(st.MaxSecs, d.Seconds())
			if maxRun > 0 && d > maxRun {
				st.Slow++
			}
		}
	}
	if n > 0 {
		st.AvgSecs = total / float64(n)
	}
	return st
}

// getCronRuns: GET /api/apps/{name}/cron/{cron}/runs[?limit=N&status=S]:
// an entry's runs of the last 30 days with their exit codes and log tails.
func (s *Server) getCronRuns(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	c := a.CronEntry(r.PathValue("cron"))
	if c == nil {
		httpErr(w, 404, errors.New("no such cron entry"))
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > store.MaxCronRuns {
			httpErr(w, 400, fmt.Errorf("limit: 1-%d", store.MaxCronRuns))
			return
		}
		limit = n
	}
	status := r.URL.Query().Get("status")
	if status != "" && !slices.Contains([]string{"running", "succeeded", "failed", "lost"}, status) {
		httpErr(w, 400, errors.New("status: running, succeeded, failed or lost"))
		return
	}
	h, err := s.store.CronRuns(a.ID, c.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	live, err := s.cronRuns(app.CronJobID(a.ID, c.Name), 20, false)
	if err != nil {
		live = nil // Nomad unreachable: the history alone
	}
	now := time.Now()
	runs := mergeCronRuns(live, h, now)
	st := statsOf(runs, c.MaxRun())
	if status != "" {
		runs = slices.DeleteFunc(runs, func(x store.CronRun) bool { return x.Status != status })
	}
	if len(runs) > limit {
		runs = runs[:limit]
	}
	if m := s.appMask(a.ID); m != nil { // tails of the output (masksecrets.go)
		var all []string
		for i := range runs {
			var keys []string
			runs[i].Log, keys = m.String(runs[i].Log)
			all = append(all, keys...)
		}
		s.maskHit(a.ID, "cron run", slices.Compact(slices.Sorted(slices.Values(all))))
	}
	writeJSON(w, map[string]any{"name": c.Name, "since": h.Since, "max_duration": c.MaxDuration, "grace": c.Grace,
		"stats": st, "runs": runs})
}

// ---------- alerts: cron_missed and cron_slow ----------

// cronObservations judges one entry: cron_slow when its newest run took
// (or so far takes) longer than max_duration, cron_missed when no run has
// started within grace after the first scheduled time following the newest
// run (or following when the entry was registered or first seen).
// registered: the cron job's submit time (a save, a resume, a new image).
func cronObservations(a *app.App, c app.Cron, h *store.CronHistory, registered, now time.Time) []observation {
	var out []observation
	job := app.CronJobID(a.ID, c.Name)
	obs := func(kind, detail string) {
		out = append(out, observation{kind: kind, target: job, name: a.ID, project: a.Project, env: a.Environment, ws: a.Name,
			detail: func(float64) string { return detail }})
	}
	latest := h.Latest()
	if m := c.MaxRun(); m > 0 && latest != nil {
		if d := latest.Duration(now); d > m {
			what := "took"
			if !latest.Final() {
				what = "is running for"
			}
			obs("cron_slow", fmt.Sprintf("cron %s: the run started %s %s %s (max_duration %s)",
				c.Name, latest.Started.Format("2006-01-02 15:04 MST"), what, d.Round(time.Second), c.MaxDuration))
		}
	}
	g := c.GraceTime()
	if g <= 0 || c.Suspended || a.Image == "" || h.Since.IsZero() {
		return out
	}
	ref := later(h.Since, registered)
	if latest != nil {
		ref = later(ref, latest.Started)
	}
	if due := nextRun(c, ref); !due.IsZero() && now.After(due.Add(g)) {
		last := "no run recorded"
		if latest != nil {
			last = "the last started " + latest.Started.Format("2006-01-02 15:04 MST")
		}
		obs("cron_missed", fmt.Sprintf("cron %s: no run started within %s of %s (%s)", c.Name, c.Grace, due.Format("2006-01-02 15:04 MST"), last))
	}
	return out
}

// cronAlertObservations reads the histories of the entries with
// max_duration or grace. jobs: Nomad's job list (submit times); nil when it
// could not be read (cron_missed unknown).
func (s *Server) cronAlertObservations(apps []*app.App, jobs []*api.JobListStub, now time.Time) (out []observation, unknown []string) {
	submitted := map[string]time.Time{}
	for _, j := range jobs {
		if j.ParentID == "" && j.Meta["flotila"] == "cron" {
			submitted[j.ID] = time.Unix(0, j.SubmitTime)
		}
	}
	for _, a := range apps {
		for _, c := range a.Cron {
			if c.MaxDuration == "" && c.Grace == "" {
				continue
			}
			job := app.CronJobID(a.ID, c.Name)
			h, err := s.store.CronRuns(a.ID, c.Name)
			if err != nil {
				unknown = append(unknown, "cron_slow/"+job, "cron_missed/"+job)
				continue
			}
			if jobs == nil {
				c.Grace = "" // without the submit time a resume could look like a miss
				unknown = append(unknown, "cron_missed/"+job)
			} else if _, ok := submitted[job]; !ok {
				c.Grace = "" // not registered (yet): nothing runs it
			}
			out = append(out, cronObservations(a, c, h, submitted[job], now)...)
		}
	}
	return out, unknown
}
