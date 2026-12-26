package server

import (
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Restore drills of app volume backups (backup kind volumes,
// backup.drill): render.VolumeDrillJob runs on the drill schedule with a
// task group per service; reconcileVolumeDrills records each finished run
// in flotila/volume-drills/<app> like the database drills, and notify
// reports them as drill_succeeded / drill_failed.

// volumeDrillMark starts the detail of a volume drill's events (the inbox
// links them to the app's Backups tab, not a database).
const volumeDrillMark = "volume backups: "

// volumeDrillCheck describes what a volume drill checks.
const volumeDrillCheck = "restic restore succeeds; restored files and bytes within 50% of the snapshot's"

// syncVolumeDrill registers the drill job of an app with volume backups
// and a drill schedule, or removes it and its runs' jobs.
func (s *Server) syncVolumeDrill(a *app.App) error {
	id := render.VolumeDrillJobID(a.ID)
	if a.Backup == nil || a.Backup.Kind != app.BackupVolumes || a.Backup.Drill == nil {
		kids, _, _ := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: id + "/"})
		for _, j := range kids {
			if j.ParentID == id {
				if err := s.purgeJob(j.ID, sysW); err != nil {
					return err
				}
			}
		}
		return s.purgeJob(id, sysW)
	}
	_, _, err := s.nomad.Jobs().Register(render.Stamp(render.VolumeDrillJob(a)), sysW)
	if err == nil {
		s.noteJob(render.SystemNamespace, id, "platform", a.ID)
	}
	return err
}

// getAppDrills: GET /api/apps/{name}/drills.
func (s *Server) getAppDrills(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	v := drillsView{Check: volumeDrillCheck, Runs: []store.DrillRun{}}
	if a.Backup != nil && a.Backup.Drill != nil {
		v.Schedule = a.Backup.Drill.Schedule
	}
	if rec, err := s.store.GetVolumeDrills(a.ID); err == nil {
		v.Runs = append(v.Runs, rec.Runs...)
	}
	id := render.VolumeDrillJobID(a.ID)
	kids, _, _ := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: id + "/", AllowStale: true})
	for _, j := range kids {
		if j.ParentID == id && j.Status != "dead" {
			v.Running = true
		}
	}
	writeJSON(w, v)
}

// runAppDrill: POST /api/apps/{name}/drills starts a drill now.
func (s *Server) runAppDrill(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	if a.Backup == nil || a.Backup.Kind != app.BackupVolumes || a.Backup.Drill == nil {
		httpErr(w, 422, errors.New("the app has no restore drill schedule (backup.drill on volume backups)"))
		return
	}
	eval, _, err := s.nomad.Jobs().PeriodicForce(render.VolumeDrillJobID(a.ID), sysW)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"eval_id": eval})
}

// reconcileVolumeDrills records finished volume drill runs. Replicas
// racing on one app lose the check-and-set and try again on the next tick.
func (s *Server) reconcileVolumeDrills() {
	if s.writable() != nil {
		return
	}
	const prefix = "flotila-voldrill-"
	jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: prefix, AllowStale: true})
	if err != nil {
		return
	}
	byApp := map[string][]*api.JobListStub{}
	for _, j := range jobs {
		a, ok := strings.CutPrefix(j.ParentID, prefix)
		if ok && j.Status == "dead" {
			byApp[a] = append(byApp[a], j)
		}
	}
	for a, kids := range byApp {
		rec, err := s.store.GetVolumeDrills(a)
		if err != nil {
			continue
		}
		changed := false
		for _, j := range kids {
			if rec.Has(j.ID) {
				continue
			}
			if run, ok := s.volumeDrillRun(j); ok {
				rec.Add(run)
				changed = true
			}
		}
		if !changed {
			continue
		}
		if _, err := s.store.Get(a); err != nil {
			continue // deleted meanwhile
		}
		if err := s.store.PutDrills(rec); err != nil {
			slog.Debug("volume drills: record", "app", a, "err", err)
		}
	}
}

// volumeDrillRun reads a finished volume drill from its allocations, one
// per service: it succeeded when every service's did.
func (s *Server) volumeDrillRun(j *api.JobListStub) (store.DrillRun, bool) {
	run := store.DrillRun{Job: j.ID, Status: "failed", Started: time.Unix(0, j.SubmitTime).UTC()}
	allocs, _, err := s.nomad.Jobs().Allocations(j.ID, true, sysQ)
	if err != nil {
		return run, false
	}
	if len(allocs) == 0 {
		run.Finished, run.Error = run.Started, "the drill was not placed on any node"
		return run, true
	}
	sort.Slice(allocs, func(i, k int) bool { return allocs[i].TaskGroup < allocs[k].TaskGroup })
	ok := true
	var snaps, checks, errs []string
	for _, al := range allocs {
		svc := al.TaskGroup
		if t := time.Unix(0, al.ModifyTime).UTC(); t.After(run.Finished) {
			run.Finished = t
		}
		passed := al.ClientStatus == "complete" && !failed(al)
		ok = ok && passed
		if out, _ := s.allocLogs(al, "drill", "stdout"); out != "" {
			if id, taken := drillSnapshot(out); id != "" {
				snaps = append(snaps, svc+": "+id)
				if run.Taken.IsZero() || taken.Before(run.Taken) {
					run.Taken = taken
				}
			}
			for _, l := range strings.Split(out, "\n") {
				if c, found := strings.CutPrefix(l, render.DrillLine+"check: "); found {
					checks = append(checks, svc+": "+strings.TrimSpace(c))
				}
			}
		}
		if !passed {
			errs = append(errs, svc+": "+s.drillError(al))
		}
	}
	run.Snapshot, run.Check = strings.Join(snaps, ", "), strings.Join(checks, "; ")
	if ok {
		run.Status = "succeeded"
	} else {
		run.Error = lastChars(strings.Join(errs, "\n"), 1500)
	}
	return run, true
}

// volumeDrillEvents are the recorded volume drill runs that finished
// since from.
func (s *Server) volumeDrillEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListVolumeDrills()
	if err != nil {
		slog.Warn("notify: volume drills", "err", err)
		return nil
	}
	var out []event
	for _, rec := range recs {
		for _, r := range rec.Runs {
			if r.Finished.Before(from) {
				continue
			}
			e := event{Key: "drill/" + r.Job, Event: "drill_" + r.Status, Name: rec.DB, Project: project[rec.DB], Time: r.Finished}
			if r.Status == "succeeded" {
				e.Detail = volumeDrillMark + "the latest snapshots restored"
				if r.Check != "" {
					e.Detail += " (" + r.Check + ")"
				}
			} else {
				e.Detail = volumeDrillMark + "the restore drill failed: " + r.Error
			}
			out = append(out, e)
		}
	}
	return out
}
