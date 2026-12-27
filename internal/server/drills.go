package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Restore drills: render.DrillJob runs on the database's drill schedule;
// reconcileDrills records each finished run in flotila/drills/<db> (the
// child jobs are garbage collected), and notify reports the records.

// syncDrill registers the drill job of a database with a drill schedule,
// or removes it. The job reads a copy of the database's secrets (the
// throwaway database starts with the same password).
func (s *Server) syncDrill(d *app.Database) error {
	id := render.DrillJobID(d.ID)
	if d.Backup == nil || d.Backup.Drill == nil {
		// Its runs too: a database re-created under the name must not
		// record them as its own.
		kids, _, _ := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: id + "/"})
		for _, j := range kids {
			if j.ParentID == id {
				if err := s.purgeJob(j.ID, sysW); err != nil {
					return err
				}
			}
		}
		if err := s.purgeJob(id, sysW); err != nil {
			return err
		}
		return s.store.PutVar(render.SystemNamespace, store.EnvPath(id), nil)
	}
	secrets, err := s.store.GetVar("default", store.EnvPath(d.ID))
	if err != nil {
		return err
	}
	copied := map[string]string{"PASSWORD": secrets["PASSWORD"]}
	for _, k := range []string{"JWT_KEY", "RPC_SECRET", "ADMIN_TOKEN"} { // libsql, s3
		if v, ok := secrets[k]; ok {
			copied[k] = v
		}
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), copied); err != nil {
		return err
	}
	if _, _, err = s.nomad.Jobs().Register(render.Stamp(render.DrillJob(d)), sysW); err == nil {
		s.noteJob(render.SystemNamespace, id, "platform", d.ID)
	}
	return err
}

type drillsView struct {
	Schedule string           `json:"schedule,omitempty"`
	Check    string           `json:"check"` // the check that runs (default if none is set)
	Running  bool             `json:"running"`
	Runs     []store.DrillRun `json:"runs"`
}

// getDrills: GET /api/addons/{name}/drills.
func (s *Server) getDrills(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	v := drillsView{Check: render.DefaultCheck[d.Kind], Runs: []store.DrillRun{}}
	if d.Backup != nil && d.Backup.Drill != nil {
		v.Schedule = d.Backup.Drill.Schedule
		if strings.TrimSpace(d.Backup.Drill.Check) != "" {
			v.Check = d.Backup.Drill.Check
		}
	}
	if rec, err := s.store.GetDrills(d.ID); err == nil {
		v.Runs = append(v.Runs, rec.Runs...)
	}
	kids, _, _ := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: render.DrillJobID(d.ID) + "/", AllowStale: true})
	for _, j := range kids {
		if j.ParentID == render.DrillJobID(d.ID) && j.Status != "dead" {
			v.Running = true
		}
	}
	writeJSON(w, v)
}

// runDrill: POST /api/addons/{name}/drills starts a drill now.
func (s *Server) runDrill(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if d.Backup == nil || d.Backup.Drill == nil {
		httpErr(w, 422, errors.New("the database has no restore drill schedule (backup.drill)"))
		return
	}
	eval, _, err := s.nomad.Jobs().PeriodicForce(render.DrillJobID(d.ID), sysW)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"eval_id": eval})
}

// reconcileDrills records finished drill runs. Replicas racing on one
// database lose the check-and-set and try again on the next tick.
func (s *Server) reconcileDrills() {
	if s.writable() != nil {
		return
	}
	jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-drill-", AllowStale: true})
	if err != nil {
		return
	}
	byDB := map[string][]*api.JobListStub{}
	for _, j := range jobs {
		db, ok := strings.CutPrefix(j.ParentID, "flotila-drill-")
		if ok && j.Status == "dead" {
			byDB[db] = append(byDB[db], j)
		}
	}
	for db, kids := range byDB {
		rec, err := s.store.GetDrills(db)
		if err != nil {
			continue
		}
		changed := false
		for _, j := range kids {
			if rec.Has(j.ID) {
				continue
			}
			if run, ok := s.drillRun(j); ok {
				rec.Add(run)
				changed = true
			}
		}
		if !changed {
			continue
		}
		if _, err := s.store.GetDB(db); err != nil {
			continue // deleted meanwhile
		}
		if err := s.store.PutDrills(rec); err != nil {
			slog.Debug("drills: record", "db", db, "err", err)
		}
	}
}

// drillRun reads a finished drill job's outcome from its allocation.
func (s *Server) drillRun(j *api.JobListStub) (store.DrillRun, bool) {
	run := store.DrillRun{Job: j.ID, Status: "failed", Started: time.Unix(0, j.SubmitTime).UTC()}
	allocs, _, err := s.nomad.Jobs().Allocations(j.ID, true, sysQ)
	if err != nil {
		return run, false
	}
	if len(allocs) == 0 {
		run.Finished, run.Error = run.Started, "the drill was not placed on any node"
		return run, true
	}
	al := allocs[0]
	run.Finished = time.Unix(0, al.ModifyTime).UTC()
	if al.ClientStatus == "complete" && !failed(al) {
		run.Status = "succeeded"
	}
	if out, _ := s.allocLogs(al, "fetch", "stdout"); out != "" {
		run.Snapshot, run.Taken = drillSnapshot(out)
	}
	if out, _ := s.allocLogs(al, "drill", "stdout"); out != "" {
		for _, l := range strings.Split(out, "\n") {
			if c, ok := strings.CutPrefix(l, render.DrillLine+"check: "); ok {
				run.Check = strings.TrimSpace(c)
			}
		}
	}
	if run.Status == "failed" {
		run.Error = s.drillError(al)
	}
	return run, true
}

// drillSnapshot finds the snapshot line the fetch task prints.
func drillSnapshot(out string) (string, time.Time) {
	for _, l := range strings.Split(out, "\n") {
		if js, ok := strings.CutPrefix(l, render.DrillLine+"snapshot "); ok {
			var snaps []snapshot
			if err := json.Unmarshal([]byte(strings.TrimSpace(js)), &snaps); err == nil && len(snaps) > 0 {
				return snaps[0].ShortID, snaps[0].Time.UTC()
			}
		}
	}
	return "", time.Time{}
}

// drillError is the end of the failed task's output.
func (s *Server) drillError(al *api.AllocationListStub) string {
	for _, task := range []string{"fetch", "drill"} {
		ts := al.TaskStates[task]
		if ts == nil || !ts.Failed {
			continue
		}
		var msg string
		for _, typ := range []string{"stdout", "stderr"} {
			if out, _ := s.allocLogs(al, task, typ); strings.TrimSpace(out) != "" {
				msg += out + "\n"
			}
		}
		if msg = lastLines(msg, 5); msg != "" {
			return lastChars(msg, 1500)
		}
		for _, e := range slices.Backward(ts.Events) {
			if e.DisplayMessage != "" {
				return task + ": " + e.DisplayMessage
			}
		}
		return task + " failed"
	}
	return "the drill did not finish"
}

// lastChars keeps the end of s (errors come last).
func lastChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-n:], "")
}

// drillEvents are the recorded runs that finished since from.
func (s *Server) drillEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListDrills()
	if err != nil {
		slog.Warn("notify: drills", "err", err)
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
				e.Detail = "the latest backup restored"
				if r.Snapshot != "" {
					e.Detail += " (snapshot " + r.Snapshot + ")"
				}
				if r.Check != "" {
					e.Detail += "; check: " + r.Check
				}
			} else {
				e.Detail = "the restore drill failed: " + r.Error
			}
			out = append(out, e)
		}
	}
	return out
}
