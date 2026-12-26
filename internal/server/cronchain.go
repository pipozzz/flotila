package server

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Cron chains (app/cronchain.go): an entry with after runs once after each
// run of an upstream entry that ended the way its on asks for. The cron
// runs loop (cronruns.go) records the upstream runs first, then for each
// cron job whose meta names upstream entries (flotila.after) looks for
// final upstream runs it has not handled yet. Each one is marked in the
// downstream entry's history (store.CronChainState) check-and-set before
// anything starts, so a run starts the entry at most once whichever replica
// holds the lease; then the downstream job is dispatched (no schedule: a
// parameterized job, the upstream run in its dispatch meta) or force-run
// (its own schedule as well). A paused or archived app, a lockdown, a
// suspended entry or an app without an image start nothing: the mark says
// why (cron_chain_skipped).

// cronChainWindow: upstream runs that ended longer ago than this (the
// control plane was down) start nothing.
const cronChainWindow = 6 * time.Hour

// parseAfterSpec reads the flotila.after meta ("import:success,load:always").
func parseAfterSpec(spec string) []app.CronAfter {
	var out []app.CronAfter
	for _, p := range strings.Split(spec, ",") {
		e, on, ok := strings.Cut(p, ":")
		if ok && e != "" {
			out = append(out, app.CronAfter{Entry: e, On: on})
		}
	}
	return out
}

// chainCandidate is an upstream run that should start the downstream entry.
type chainCandidate struct {
	entry string
	run   store.CronRun
	at    time.Time
}

// chainCandidates are the final upstream runs that trigger an entry and
// that it has not handled yet, oldest first.
func chainCandidates(after []app.CronAfter, ups map[string]*store.CronHistory, st *store.CronChainState, now time.Time) []chainCandidate {
	var out []chainCandidate
	for _, af := range after {
		h := ups[af.Entry]
		if h == nil {
			continue
		}
		for _, r := range h.Runs {
			if !r.Final() || !af.Triggers(r.Status) {
				continue
			}
			at := r.Finished
			if at.IsZero() {
				at = r.Started // lost: its end was not seen
			}
			if at.Before(st.Since) || now.Sub(at) > cronChainWindow || st.Mark(af.Entry, r.ID) != nil {
				continue
			}
			out = append(out, chainCandidate{entry: af.Entry, run: r, at: at})
		}
	}
	slices.SortStableFunc(out, func(a, b chainCandidate) int { return a.at.Compare(b.at) })
	return out
}

// cronChainSkip says why a run of upstream starts nothing ("" = start it).
func (s *Server) cronChainSkip(a *app.App, entry, upstream string) (reason string, drop bool) {
	c := a.CronEntry(entry)
	if c == nil || c.AfterOf(upstream) == nil {
		return "", true // the job's meta is older than the record
	}
	switch {
	case a.IsPaused():
		return "the app is paused", false
	case c.Suspended:
		return "the entry is suspended", false
	case a.Image == "":
		return "the app has no image yet", false
	}
	if msg := s.lockedFor(a.Project); msg != "" {
		return msg, false
	}
	return "", false
}

// cronChainStep handles one downstream cron job p.
func (s *Server) cronChainStep(p *api.JobListStub, hists map[string]*store.CronHistory, now time.Time) error {
	appID, entry, spec := p.Meta["flotila.app"], p.Meta["flotila.cron"], p.Meta["flotila.after"]
	after := parseAfterSpec(spec)
	if appID == "" || entry == "" || len(after) == 0 {
		return nil
	}
	dh := hists[appID+"/"+entry]
	if dh == nil {
		var err error
		if dh, err = s.store.CronRuns(appID, entry); err != nil {
			return err
		}
	}
	// A new or changed after counts from the job's registration with it.
	if dh.Chain == nil || dh.Chain.Spec != spec {
		since := time.Unix(0, p.SubmitTime).UTC()
		if since.After(now) || p.SubmitTime == 0 {
			since = now
		}
		return s.store.UpdateCronRuns(appID, entry, func(h *store.CronHistory) bool {
			if h.Chain != nil && h.Chain.Spec == spec {
				return false
			}
			if h.Since.IsZero() {
				h.Since = now
			}
			next := &store.CronChainState{Spec: spec, Since: since}
			if h.Chain != nil { // keep the marks of entries it still runs after
				for _, m := range h.Chain.Handled {
					if slices.ContainsFunc(after, func(a app.CronAfter) bool { return a.Entry == m.Entry }) {
						next.Handled = append(next.Handled, m)
					}
				}
			}
			h.Chain = next
			return true
		})
	}
	ups := map[string]*store.CronHistory{}
	for _, af := range after {
		h := hists[appID+"/"+af.Entry]
		if h == nil {
			var err error
			if h, err = s.store.CronRuns(appID, af.Entry); err != nil {
				return err
			}
		}
		ups[af.Entry] = h
	}
	cands := chainCandidates(after, ups, dh.Chain, now)
	if len(cands) == 0 {
		return nil
	}
	a, err := s.store.Get(appID)
	if err != nil {
		return err
	}
	for _, cd := range cands {
		reason, drop := s.cronChainSkip(a, entry, cd.entry)
		if drop {
			continue
		}
		mark := store.CronChainMark{Entry: cd.entry, Run: cd.run.ID, Status: cd.run.Status, Ended: cd.at, At: now, Skipped: reason}
		claimed := false
		if err := s.store.UpdateCronRuns(appID, entry, func(h *store.CronHistory) bool {
			if h.Chain == nil || h.Chain.Spec != spec || h.Chain.Mark(cd.entry, cd.run.ID) != nil {
				return false // changed meanwhile, or another replica's
			}
			h.Chain.Add(mark)
			claimed = true
			return true
		}); err != nil || !claimed {
			return err
		}
		if reason != "" {
			s.emit(store.Event{Time: now, Type: "cron_chain_skipped", Project: a.Project, Name: a.ID,
				Detail: fmt.Sprintf("cron %s did not run after %s (%s): %s", entry, cd.entry, cd.run.Status, reason)})
			continue
		}
		c := a.CronEntry(entry)
		_, job, err := s.startCronRun(c, app.CronJobID(a.ID, entry),
			map[string]string{render.CronAfterEntryMeta: cd.entry, render.CronAfterRunMeta: cd.run.ID})
		if err != nil {
			mark.Skipped = "start failed: " + err.Error()
			s.emit(store.Event{Time: now, Type: "cron_chain_skipped", Project: a.Project, Name: a.ID,
				Detail: fmt.Sprintf("cron %s did not run after %s: %v", entry, cd.entry, err)})
		} else {
			mark.Job = job
			slog.Info("cron chain", "app", a.ID, "cron", entry, "after", cd.entry, "run", cd.run.ID, "job", job)
		}
		if err := s.store.UpdateCronRuns(appID, entry, func(h *store.CronHistory) bool {
			if h.Chain == nil {
				return false
			}
			m := h.Chain.Mark(cd.entry, cd.run.ID)
			if m == nil {
				return false
			}
			m.Job, m.Skipped = mark.Job, mark.Skipped
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

// startCronRun starts a run of a cron entry now: a scheduled entry's
// periodic job is force-run, one without a schedule is dispatched with
// meta (the upstream run, or none for "run now"). It returns the
// evaluation and, when known, the run's job.
func (s *Server) startCronRun(c *app.Cron, id string, meta map[string]string) (eval, job string, err error) {
	if c.Scheduled() {
		eval, _, err = s.nomad.Jobs().PeriodicForce(id, nil)
		if err != nil {
			return "", "", err
		}
		if ev, _, err := s.nomad.Evaluations().Info(eval, nil); err == nil && ev != nil && ev.JobID != id {
			job = ev.JobID
		}
		return eval, job, nil
	}
	resp, _, err := s.nomad.Jobs().Dispatch(id, meta, nil, "", nil)
	if err != nil {
		return "", "", err
	}
	if resp == nil {
		return "", "", errors.New("no dispatch response")
	}
	return resp.EvalID, resp.DispatchedJobID, nil
}

// runUpstream is the upstream run that started the run job k: from its
// dispatch meta, else from the downstream history's marks (a force-run).
func runUpstream(k *api.JobListStub, h *store.CronHistory) *store.CronUpstream {
	if run := k.Meta[render.CronAfterRunMeta]; run != "" {
		return &store.CronUpstream{Entry: k.Meta[render.CronAfterEntryMeta], Run: run}
	}
	if h != nil {
		if m := h.Chain.MarkForJob(k.ID); m != nil {
			return &store.CronUpstream{Entry: m.Entry, Run: m.Run}
		}
	}
	return nil
}
