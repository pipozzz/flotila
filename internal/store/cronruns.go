package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Cron run history: Nomad keeps a cron entry's runs (child jobs of the
// periodic job) only until its job garbage collection, a few hours. The
// cron loop (server/cronruns.go) copies each run into
// flotila/cron-runs/<app>/<entry> (item "runs"), newest first, so the Cron
// tab and the cron_missed/cron_slow alerts see a month.

const cronRunsPrefix = "flotila/cron-runs/"

// Bounds of an entry's history: runs older than CronRunsKeep go, at most
// MaxCronRuns runs, the log tail kept only on the newest CronRunsWithLog
// runs and at most MaxCronLog bytes each. That keeps the variable near
// 40 KiB in the worst case (Nomad refuses variables over 64 KiB);
// CronRunsBudget is checked on top and drops the oldest runs.
const (
	CronRunsKeep    = 30 * 24 * time.Hour
	MaxCronRuns     = 150
	CronRunsWithLog = 20
	MaxCronLog      = 1024
	MaxCronError    = 200
	CronRunsBudget  = 48 << 10
)

// CronRun is one run of a cron entry.
type CronRun struct {
	ID       string    `json:"id"` // the child job (?run= of the logs endpoint)
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	// Status: running, succeeded, failed or lost.
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Alloc    string `json:"alloc,omitempty"`
	Error    string `json:"error,omitempty"`
	// Log: the last lines of the run's output (stdout, then stderr).
	Log string `json:"log,omitempty"`
	// After: the upstream entry's run that started this one (cron chains).
	After *CronUpstream `json:"after,omitempty"`
}

// CronUpstream names a run of another entry of the app.
type CronUpstream struct {
	Entry string `json:"entry"`
	Run   string `json:"run"`
}

// Final: the run ended (nothing about it changes any more).
func (r *CronRun) Final() bool { return r.Status != "running" && r.Status != "pending" }

// Duration of a finished run, or so far at now.
func (r *CronRun) Duration(now time.Time) time.Duration {
	end := r.Finished
	if end.IsZero() {
		if r.Final() {
			return 0
		}
		end = now
	}
	return end.Sub(r.Started)
}

// CronHistory is an entry's record. Since: when the loop first saw the
// entry; before it nothing is known (cron_missed counts from it).
type CronHistory struct {
	Since time.Time `json:"since"`
	Runs  []CronRun `json:"runs"`
	// Chain: the upstream runs this entry has handled (cron chains).
	Chain *CronChainState `json:"chain,omitempty"`
}

// CronChainState is a downstream entry's record of its upstream runs.
// Spec is the entry's after (app.Cron.AfterSpec) when Since was set:
// upstream runs that ended before Since never start it (an after added
// to an existing entry does not replay old runs). Handled: one mark per
// upstream run, written before the dispatch, so each upstream run starts
// the entry at most once whichever replica looks.
type CronChainState struct {
	Spec    string          `json:"spec"`
	Since   time.Time       `json:"since"`
	Handled []CronChainMark `json:"handled,omitempty"`
}

// CronChainMark is one upstream run and what it did: Job is the run it
// started, Skipped why it started none.
type CronChainMark struct {
	Entry  string `json:"entry"`
	Run    string `json:"run"`
	Status string `json:"status"` // the upstream run's end
	// Ended: when the upstream run ended (Since moves past it when the
	// mark is dropped, so a dropped mark's run never starts it again).
	Ended   time.Time `json:"ended,omitzero"`
	At      time.Time `json:"at"`
	Job     string    `json:"job,omitempty"`
	Skipped string    `json:"skipped,omitempty"`
}

// MaxCronChainMarks bounds Handled (newest kept).
const MaxCronChainMarks = 60

// Mark returns the mark of an upstream run.
func (c *CronChainState) Mark(entry, run string) *CronChainMark {
	for i := range c.Handled {
		if c.Handled[i].Entry == entry && c.Handled[i].Run == run {
			return &c.Handled[i]
		}
	}
	return nil
}

// MarkForJob returns the mark whose dispatch started the run job.
func (c *CronChainState) MarkForJob(job string) *CronChainMark {
	if c == nil {
		return nil
	}
	for i := range c.Handled {
		if c.Handled[i].Job == job {
			return &c.Handled[i]
		}
	}
	return nil
}

// Add records a mark, keeping the newest MaxCronChainMarks; Since moves
// past the upstream runs of the marks it drops.
func (c *CronChainState) Add(m CronChainMark) {
	c.Handled = append(c.Handled, m)
	slices.SortStableFunc(c.Handled, func(a, b CronChainMark) int { return b.At.Compare(a.At) })
	if len(c.Handled) > MaxCronChainMarks {
		for _, d := range c.Handled[MaxCronChainMarks:] {
			if d.Ended.After(c.Since) {
				c.Since = d.Ended.Add(time.Nanosecond)
			}
		}
		c.Handled = c.Handled[:MaxCronChainMarks]
	}
}

// Latest is the newest run (nil: none).
func (h *CronHistory) Latest() *CronRun {
	if len(h.Runs) == 0 {
		return nil
	}
	return &h.Runs[0]
}

// Find returns the run with this ID.
func (h *CronHistory) Find(id string) *CronRun {
	for i := range h.Runs {
		if h.Runs[i].ID == id {
			return &h.Runs[i]
		}
	}
	return nil
}

// Put records r (replacing a run of the same ID), keeps the runs newest
// first and drops what is out of bounds.
func (h *CronHistory) Put(r CronRun, now time.Time) {
	if len(r.Log) > MaxCronLog {
		r.Log = r.Log[len(r.Log)-MaxCronLog:]
	}
	if len(r.Error) > MaxCronError {
		r.Error = r.Error[:MaxCronError]
	}
	if old := h.Find(r.ID); old != nil && r.After == nil {
		r.After = old.After
	}
	if old := h.Find(r.ID); old != nil {
		*old = r
	} else {
		h.Runs = append(h.Runs, r)
	}
	h.Trim(now)
}

// Trim drops runs older than CronRunsKeep and over the bounds.
func (h *CronHistory) Trim(now time.Time) {
	cut := now.Add(-CronRunsKeep)
	h.Runs = slices.DeleteFunc(h.Runs, func(x CronRun) bool { return x.Started.Before(cut) })
	slices.SortStableFunc(h.Runs, func(a, b CronRun) int { return b.Started.Compare(a.Started) })
	if len(h.Runs) > MaxCronRuns {
		h.Runs = h.Runs[:MaxCronRuns]
	}
	for i := CronRunsWithLog; i < len(h.Runs); i++ {
		h.Runs[i].Log = ""
	}
	for len(h.Runs) > 1 {
		if b, _ := json.Marshal(h); len(b) <= CronRunsBudget {
			break
		}
		h.Runs = h.Runs[:len(h.Runs)-1]
	}
}

// cronRunsPath is the entry's variable; a path over Nomad's 128 characters
// (long project, environment and app names) uses a hash of the app's ID.
func cronRunsPath(appID, entry string) string {
	p := cronRunsPrefix + appID + "/" + entry
	if len(p) <= 128 {
		return p
	}
	h := sha256.Sum256([]byte(appID))
	return cronRunsPrefix + hex.EncodeToString(h[:16]) + "/" + entry
}

// CronRuns returns an entry's history (none: an empty one, zero Since),
// read from any server.
func (s *Store) CronRuns(appID, entry string) (*CronHistory, error) {
	h, _, err := s.cronRuns(appID, entry, Stale)
	return h, err
}

func (s *Store) cronRuns(appID, entry string, q *api.QueryOptions) (*CronHistory, uint64, error) {
	var opts *api.QueryOptions
	if q != nil {
		c := *q
		opts = &c
	}
	v, _, err := s.c.Variables().Peek(cronRunsPath(appID, entry), opts)
	h := &CronHistory{}
	if err != nil || v == nil {
		return h, 0, err
	}
	if err := json.Unmarshal([]byte(v.Items["runs"]), h); err != nil {
		return &CronHistory{}, v.ModifyIndex, nil // unreadable: start over
	}
	return h, v.ModifyIndex, nil
}

// UpdateCronRuns changes an entry's history with check-and-set, retrying
// on a concurrent write. fn returns false to write nothing.
func (s *Store) UpdateCronRuns(appID, entry string, fn func(*CronHistory) bool) error {
	for range 5 {
		h, idx, err := s.cronRuns(appID, entry, nil)
		if err != nil {
			return err
		}
		if !fn(h) {
			return nil
		}
		b, _ := json.Marshal(h)
		err = s.checkedPut(&api.Variable{Path: cronRunsPath(appID, entry), ModifyIndex: idx, Items: api.VariableItems{"runs": string(b)}})
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("cron runs: too many concurrent writes")
}

// DeleteCronRuns removes an entry's history (the entry or its app was
// removed).
func (s *Store) DeleteCronRuns(appID, entry string) error {
	_, err := s.c.Variables().Delete(cronRunsPath(appID, entry), nil)
	return err
}

// TakeCronRunsLease is the lease of the loop that records cron runs.
func (s *Store) TakeCronRunsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/cron-record/lease", owner, now, until)
}
