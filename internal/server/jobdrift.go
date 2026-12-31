package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Job drift: jobs flotila renders from its records (apps, their cron
// entries, databases, the backup, WAL and drill jobs, CrowdSec) changed
// outside flotila, by someone with Nomad access.
//
// Each time flotila registers such a job it reads the job back and keeps a
// content hash of it (jobHash: the job as Nomad stores it, so Nomad's own
// defaults are in both sides) in the job's record (store/jobdrift.go). What
// Nomad changes by itself is left out of the hash: instance counts (the
// autoscaler, scaling), the stop flag, the version and index fields. An
// auto-revert goes back to a version flotila registered, whose hash is
// still known. A loop under a lease lists the jobs every minute; a job
// whose JobModifyIndex moved is read and hashed, and a hash that is none
// of the known ones (90 s after its submission, so a registration being
// recorded right now is not one) is drift: when, the Nomad token's
// accessor and Nomad's diff against the newest version flotila registered
// are kept, the job_drift alert fires. Restore registers flotila's version
// again through the normal path; Accept keeps the drifted version as
// known. Jobs tracked for the first time are taken as they are.

const (
	driftGrace    = 90 * time.Second
	driftLease    = 3 * time.Minute
	driftMaxDiffs = 60
	driftValueMax = 160
	// driftHashFormat changes when jobHash leaves out other fields; a
	// known hash of another format (or another control-plane version,
	// whose Nomad API module may marshal more fields) is computed again
	// from Nomad's history.
	driftHashFormat = "1"
)

// hashFormat is the format of hashes this control plane computes.
func hashFormat() string { return driftHashFormat + ":" + Version }

// jobHash hashes a job as Nomad returns it, without what Nomad or the
// autoscaler change by themselves.
func jobHash(j *api.Job) string {
	cp := *j
	cp.Stop, cp.Status, cp.StatusDescription, cp.Stable = nil, nil, nil, nil
	cp.Version, cp.SubmitTime, cp.CreateIndex, cp.ModifyIndex, cp.JobModifyIndex = nil, nil, nil, nil, nil
	cp.VersionTag, cp.NomadTokenID = nil, nil
	cp.TaskGroups = make([]*api.TaskGroup, len(j.TaskGroups))
	for i, tg := range j.TaskGroups {
		g := *tg
		g.Count = nil
		if tg.Scaling != nil {
			sc := *tg.Scaling
			sc.ID, sc.Namespace, sc.Target, sc.CreateIndex, sc.ModifyIndex = "", "", nil, 0, 0
			g.Scaling = &sc
		}
		cp.TaskGroups[i] = &g
	}
	b, _ := json.Marshal(&cp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

func u64(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}

// submitted: when the job was registered (0: unknown). Nomad sets it and
// copies it when it goes back to a version by itself.
func submitted(j *api.Job) int64 {
	if j.SubmitTime == nil {
		return 0
	}
	return *j.SubmitTime
}

// knownOf: the known entry of a job as read from Nomad.
func knownOf(j *api.Job, by string, now time.Time) store.KnownSpec {
	return store.KnownSpec{Hash: jobHash(j), Index: u64(j.JobModifyIndex), Version: u64(j.Version), Format: hashFormat(), Submitted: submitted(j), At: now, By: by}
}

// driftTarget is a job flotila renders from a record.
type driftTarget struct{ ns, job, kind, owner string }

const defaultNS = "default"

func appDriftTargets(a *app.App) []driftTarget {
	out := []driftTarget{{defaultNS, a.ID, "app", a.ID}}
	for _, c := range a.Cron {
		out = append(out, driftTarget{defaultNS, app.CronJobID(a.ID, c.Name), "cron", a.ID})
	}
	if a.Backup != nil {
		out = append(out, driftTarget{render.SystemNamespace, render.BackupJobID(a.ID), "platform", a.ID})
		if a.Backup.Kind == app.BackupVolumes && a.Backup.Drill != nil {
			out = append(out, driftTarget{render.SystemNamespace, render.VolumeDrillJobID(a.ID), "platform", a.ID})
		}
	}
	return out
}

func dbDriftTargets(d *app.Database) []driftTarget {
	out := []driftTarget{{defaultNS, d.ID, "db", d.ID}}
	if d.Backup != nil {
		if !app.Kinds[d.Kind].NoBackup {
			out = append(out, driftTarget{render.SystemNamespace, render.BackupJobID(d.ID), "platform", d.ID})
		}
		if d.PITR() {
			out = append(out, driftTarget{render.SystemNamespace, render.WALJobID(d.ID), "platform", d.ID})
		}
		if d.Backup.Drill != nil {
			out = append(out, driftTarget{render.SystemNamespace, render.DrillJobID(d.ID), "platform", d.ID})
		}
	}
	return out
}

// driftTargets lists the tracked jobs from the records.
func (s *Server) driftTargets() ([]driftTarget, error) {
	var out []driftTarget
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		a, err := s.store.GetSpec(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, appDriftTargets(a)...)
	}
	dbs, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, id := range dbs {
		d, err := s.store.GetDB(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, dbDriftTargets(d)...)
	}
	switch c, err := s.store.GetCrowdSec(); {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	case c.Enabled:
		out = append(out, driftTarget{render.SystemNamespace, render.CrowdSecLAPIJob, "platform", "crowdsec"},
			driftTarget{render.SystemNamespace, render.CrowdSecAgentJob, "platform", "crowdsec"})
	}
	if r, err := s.store.GetSharedStorage(store.Stale); err != nil {
		return nil, err
	} else if r != nil {
		out = append(out, driftTarget{render.SystemNamespace, render.StorageCSIJob, "platform", "shared-storage"})
	}
	return out, nil
}

// noteJob records the job flotila just registered as known. Best effort:
// a failure is logged (the loop would report the job as drift once the
// grace is over, and a Restore or the next save records it).
func (s *Server) noteJob(ns, id, kind, owner string) {
	if ns == "" {
		ns = defaultNS
	}
	live, _, err := s.nomad.Jobs().Info(id, &api.QueryOptions{Namespace: ns})
	if err != nil {
		slog.Warn("job drift: read the registered job", "job", id, "err", err)
		return
	}
	k := knownOf(live, "", time.Now().UTC())
	if _, err := s.store.UpdateJobSpec(ns, id, func(j *store.JobSpec) bool {
		j.Kind, j.Owner = kind, owner
		j.AddKnown(k)
		j.Checked, j.Drift = k.Index, nil
		return true
	}); err != nil {
		slog.Warn("job drift: record the registered job", "job", id, "err", err)
	}
}

// JobDrift runs on every replica; the one holding the lease compares.
func (s *Server) JobDrift(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("job-drift", func() {
				if err := s.jobDriftOnce(time.Now().UTC()); err != nil {
					slog.Warn("job drift", "err", err)
				}
			})
		}
	}
}

func (s *Server) jobDriftOnce(now time.Time) error {
	if s.writable() != nil {
		return nil
	}
	if held, err := s.store.TakeJobDriftLease(replicaID, now, now.Add(driftLease)); err != nil || !held {
		return err
	}
	targets, err := s.driftTargets()
	if err != nil {
		return err
	}
	recs, err := s.store.ListJobSpecs()
	if err != nil {
		return err
	}
	byKey := map[string]*store.JobSpec{}
	for _, r := range recs {
		byKey[r.Key] = r
	}
	stubs := map[string]*api.JobListStub{}
	for _, ns := range []string{defaultNS, render.SystemNamespace} {
		list, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: ns, AllowStale: true})
		if err != nil {
			return err
		}
		for _, j := range list {
			stubs[store.JobSpecKey(ns, j.ID)] = j
		}
	}
	wanted := map[string]bool{}
	for _, t := range targets {
		key := store.JobSpecKey(t.ns, t.job)
		wanted[key] = true
		st := stubs[key]
		if st == nil || st.Stop {
			continue // not registered (yet), or stopped (a trashed app)
		}
		rec := byKey[key]
		if rec != nil && rec.Drift == nil && rec.KnowsIndex(st.JobModifyIndex) {
			continue
		}
		if time.Since(now) > driftLease-time.Minute {
			break // the next run goes on
		}
		if err := s.checkDrift(t, rec, now); err != nil {
			slog.Warn("job drift: check", "job", t.job, "err", err)
		}
	}
	// Records of jobs that are gone (an app or database removed).
	for key, r := range byKey {
		if !wanted[key] && stubs[key] == nil {
			if err := s.store.DeleteJobSpec(r); err != nil {
				slog.Warn("job drift: remove the record", "job", r.Job, "err", err)
			}
		}
	}
	return nil
}

// checkDrift reads one job whose index moved and compares it.
func (s *Server) checkDrift(t driftTarget, rec *store.JobSpec, now time.Time) error {
	q := &api.QueryOptions{Namespace: t.ns}
	live, _, err := s.nomad.Jobs().Info(t.job, q)
	if isNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	idx := u64(live.JobModifyIndex)
	if rec == nil {
		// Tracked for the first time: taken as it is.
		k := knownOf(live, "baseline", now)
		_, err := s.store.UpdateJobSpec(t.ns, t.job, func(j *store.JobSpec) bool {
			if len(j.Known) > 0 {
				return false // recorded meanwhile
			}
			j.Kind, j.Owner = t.kind, t.owner
			j.AddKnown(k)
			j.Checked = idx
			return true
		})
		return err
	}
	var versions []*api.Job // Nomad's history, read once when needed
	history := func() ([]*api.Job, error) {
		if versions == nil {
			vs, _, _, err := s.nomad.Jobs().Versions(t.job, false, q)
			if err != nil {
				return nil, err
			}
			versions = vs
		}
		return versions, nil
	}
	known := slices.Clone(rec.Known)
	if slices.ContainsFunc(known, func(k store.KnownSpec) bool { return k.Format != hashFormat() }) {
		// Hashed by another version: again from the versions in Nomad's
		// history; one no longer there is known by its time alone.
		vs, err := history()
		if err != nil {
			return err
		}
		var again []store.KnownSpec
		for _, k := range known {
			if k.Format == hashFormat() {
				again = append(again, k)
				continue
			}
			if i := slices.IndexFunc(vs, func(v *api.Job) bool { return u64(v.JobModifyIndex) == k.Index }); i >= 0 {
				k.Hash, k.Format = jobHash(vs[i]), hashFormat()
				again = append(again, k)
			} else if k.Submitted != 0 {
				again = append(again, k) // still recognized by its time
			}
		}
		if len(again) == 0 {
			again = []store.KnownSpec{knownOf(live, "baseline", now)} // nothing to compare with
		}
		known = again
	}
	h := jobHash(live)
	clean := slices.ContainsFunc(known, func(k store.KnownSpec) bool {
		return k.Hash == h || (k.Submitted != 0 && k.Submitted == submitted(live)) // a revert to it
	})
	if !clean {
		if live.SubmitTime != nil && now.Sub(time.Unix(0, *live.SubmitTime)) < driftGrace {
			return nil // flotila may be recording it right now
		}
		if rec.Drift != nil && rec.Drift.Hash == h && slices.Equal(known, rec.Known) {
			return nil // reported already
		}
	}
	var drift *store.JobDrift
	if !clean {
		if drift, err = s.describeDrift(t, live, known, history); err != nil {
			return err
		}
		drift.Seen = now
		if rec.Drift != nil && rec.Drift.Hash == h {
			drift.Seen = rec.Drift.Seen
		}
	}
	_, err = s.store.UpdateJobSpec(t.ns, t.job, func(j *store.JobSpec) bool {
		j.Kind, j.Owner, j.Known = t.kind, t.owner, known
		if clean {
			j.Checked, j.Drift = idx, nil
		} else {
			j.Drift = drift
		}
		return true
	})
	if err == nil && drift != nil && (rec.Drift == nil || rec.Drift.Hash != h) {
		slog.Warn("job drift: a job changed outside flotila", "job", t.job, "version", drift.Version, "changes", len(drift.Changes))
	}
	return err
}

// describeDrift: who and when (from the job) and Nomad's diff against the
// newest version flotila registered that is still in its history.
func (s *Server) describeDrift(t driftTarget, live *api.Job, known []store.KnownSpec, history func() ([]*api.Job, error)) (*store.JobDrift, error) {
	d := &store.JobDrift{Hash: jobHash(live), Version: u64(live.Version), Index: u64(live.JobModifyIndex), Changes: []store.DriftChange{}}
	if live.SubmitTime != nil {
		d.Submitted = time.Unix(0, *live.SubmitTime).UTC()
	}
	if live.NomadTokenID != nil {
		d.Token = *live.NomadTokenID
	}
	vs, err := history()
	if err != nil {
		return nil, err
	}
	for _, v := range vs { // newest first
		if u64(v.Version) < d.Version && slices.ContainsFunc(known, func(k store.KnownSpec) bool { return k.Hash == jobHash(v) }) {
			base := u64(v.Version)
			d.Base = &base
			break
		}
	}
	if d.Base == nil {
		return d, nil
	}
	q := &api.QueryOptions{Namespace: t.ns}
	jobs, diffs, _, err := s.nomad.Jobs().VersionsOpts(t.job, &api.VersionsOptions{Diffs: true, DiffVersion: d.Base}, q)
	if err != nil {
		return nil, err
	}
	for i, j := range jobs {
		if u64(j.Version) == d.Version && i < len(diffs) && diffs[i] != nil {
			d.Changes = flattenJobDiff(diffs[i])
		}
	}
	return d, nil
}

// flattenJobDiff lists the changed fields of a Nomad job diff, counts left
// out (Nomad and the autoscaler change them).
func flattenJobDiff(jd *api.JobDiff) []store.DriftChange {
	var out []store.DriftChange
	var fields func(path string, fs []*api.FieldDiff, os []*api.ObjectDiff)
	fields = func(path string, fs []*api.FieldDiff, os []*api.ObjectDiff) {
		for _, f := range fs {
			if f.Type == "None" || f.Type == "" {
				continue
			}
			out = append(out, store.DriftChange{Path: joinPath(path, f.Name), Type: f.Type, Old: shorten(f.Old), New: shorten(f.New)})
		}
		for _, o := range os {
			if o.Type == "None" || o.Type == "" {
				continue
			}
			fields(joinPath(path, o.Name), o.Fields, o.Objects)
		}
	}
	fields("", skipFields(jd.Fields, "Version", "Stop", "SubmitTime", "NomadTokenID"), jd.Objects)
	for _, g := range jd.TaskGroups {
		if g.Type == "None" || g.Type == "" {
			continue
		}
		gp := "group " + g.Name
		if g.Type == "Added" || g.Type == "Deleted" {
			out = append(out, store.DriftChange{Path: gp, Type: g.Type})
		}
		fields(gp, skipFields(g.Fields, "Count"), g.Objects)
		for _, t := range g.Tasks {
			if t.Type == "None" || t.Type == "" {
				continue
			}
			tp := gp + " / task " + t.Name
			if t.Type == "Added" || t.Type == "Deleted" {
				out = append(out, store.DriftChange{Path: tp, Type: t.Type})
			}
			fields(tp, t.Fields, t.Objects)
		}
	}
	if len(out) > driftMaxDiffs {
		out = append(out[:driftMaxDiffs], store.DriftChange{Path: fmt.Sprintf("%d more changes", len(out)-driftMaxDiffs)})
	}
	if out == nil {
		out = []store.DriftChange{}
	}
	return out
}

func skipFields(fs []*api.FieldDiff, names ...string) []*api.FieldDiff {
	return slices.DeleteFunc(slices.Clone(fs), func(f *api.FieldDiff) bool { return slices.Contains(names, f.Name) })
}

func joinPath(a, b string) string {
	if a == "" {
		return b
	}
	return a + " / " + b
}

func shorten(v string) string {
	if len(v) <= driftValueMax {
		return v
	}
	return v[:driftValueMax] + "…"
}

// driftObservations: job_drift per drifted job, scoped to the owner's
// project when it is an app or database.
func (s *Server) driftObservations(refs map[string]workloadRef) ([]observation, error) {
	recs, err := s.store.ListJobSpecs()
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, r := range recs {
		if r.Drift == nil {
			continue
		}
		ref := refs[r.Owner]
		d := driftSummary(r)
		out = append(out, observation{kind: "job_drift", target: r.Namespace + "/" + r.Job, name: r.Job,
			project: ref.project, env: ref.env, ws: ref.name, detail: func(float64) string { return d }})
	}
	return out, nil
}

// driftSummary: one line for alerts and events, field names only (values
// may be secrets someone put into the job).
func driftSummary(r *store.JobSpec) string {
	d := r.Drift
	msg := fmt.Sprintf("job %s (namespace %s) changed outside flotila: version %d", r.Job, r.Namespace, d.Version)
	if !d.Submitted.IsZero() {
		msg += " submitted " + d.Submitted.Format(time.DateTime) + " UTC"
	}
	if d.Token != "" {
		msg += " by Nomad token " + shortID(d.Token)
	}
	if len(d.Changes) > 0 {
		var paths []string
		for _, c := range d.Changes {
			paths = append(paths, c.Path)
		}
		msg += "; changed: " + strings.Join(firstN(paths, 8), ", ")
	}
	return msg
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// driftView is a tracked job's state for the API.
type driftView struct {
	ID        string            `json:"id"` // the record's key
	Namespace string            `json:"namespace"`
	Job       string            `json:"job"`
	Kind      string            `json:"kind"`
	Owner     string            `json:"owner"`
	Project   string            `json:"project,omitempty"`
	Drift     *store.JobDrift   `json:"drift"`
	Known     []store.KnownSpec `json:"known"`
}

type driftList struct {
	Tracked int         `json:"tracked"`
	Drifted []driftView `json:"drifted"`
}

// GET /api/job-drift (admin): the tracked jobs changed outside flotila.
func (s *Server) getJobDrift(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListJobSpecs()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := driftList{Tracked: len(recs), Drifted: []driftView{}}
	for _, rec := range recs {
		if rec.Drift != nil {
			out.Drifted = append(out.Drifted, s.driftViewOf(rec))
		}
	}
	sort.Slice(out.Drifted, func(i, j int) bool { return out.Drifted[i].Job < out.Drifted[j].Job })
	writeJSON(w, out)
}

func (s *Server) driftViewOf(r *store.JobSpec) driftView {
	v := driftView{ID: r.Key, Namespace: r.Namespace, Job: r.Job, Kind: app.AddonKind(r.Kind), Owner: r.Owner, Drift: r.Drift, Known: r.Known}
	if a, err := s.store.GetSpec(r.Owner); err == nil {
		v.Project = a.Project
	} else if d, err := s.store.GetDB(r.Owner); err == nil {
		v.Project = d.Project
	}
	return v
}

// driftRecord reads the record of the request's {id} (404 when none or
// not drifted).
func (s *Server) driftRecord(w http.ResponseWriter, r *http.Request) *store.JobSpec {
	key := r.PathValue("id")
	if len(key) != 24 || strings.Trim(key, "0123456789abcdef") != "" {
		httpErr(w, 404, errors.New("no such job"))
		return nil
	}
	rec, err := s.store.GetJobSpec(key)
	if err != nil {
		httpErr(w, 502, err)
		return nil
	}
	if rec == nil || rec.Drift == nil {
		httpErr(w, 404, errors.New("the job has not changed outside flotila"))
		return nil
	}
	return rec
}

// POST /api/job-drift/{id}/restore (admin): register flotila's version of
// the job again, through the save path of what it belongs to.
func (s *Server) restoreJobDrift(w http.ResponseWriter, r *http.Request) {
	rec := s.driftRecord(w, r)
	if rec == nil {
		return
	}
	if err := s.restoreDriftJob(rec); err != nil {
		httpErr(w, 502, fmt.Errorf("restore %s: %w", rec.Job, err))
		return
	}
	// Recorded by the save path; make sure the drift is gone even when
	// the job rendered the same (Nomad keeps the version then).
	s.noteJob(rec.Namespace, rec.Job, rec.Kind, rec.Owner)
	v := s.driftViewOf(rec)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "job_drift_restored", Project: v.Project, Name: rec.Job, User: who(r).Name,
		Detail: fmt.Sprintf("flotila's version of job %s registered again (the drifted version %d replaced)", rec.Job, rec.Drift.Version)})
	writeJSON(w, map[string]any{"job": rec.Job, "restored": true})
}

func (s *Server) restoreDriftJob(rec *store.JobSpec) error {
	switch rec.Kind {
	case "app", "cron":
		a, err := s.store.Get(rec.Owner)
		if err != nil {
			return err
		}
		if rec.Kind == "cron" {
			return s.registerCron(a)
		}
		_, err = s.deployApp(a)
		return err
	case "db":
		d, err := s.store.GetDB(rec.Owner)
		if err != nil {
			return err
		}
		if _, _, err := s.nomad.Jobs().Register(render.DBJob(d), nil); err != nil {
			return err
		}
		return nil
	case "platform":
		jobs, _, err := s.platformJobs()
		if err != nil {
			return err
		}
		for _, pj := range jobs {
			if pj.id == rec.Job {
				return pj.sync()
			}
		}
		return errors.New("flotila renders no such job now (its setting was removed)")
	}
	return fmt.Errorf("unknown kind %q", rec.Kind)
}

// POST /api/job-drift/{id}/accept (admin): keep the drifted version; it
// counts as known from now on.
func (s *Server) acceptJobDrift(w http.ResponseWriter, r *http.Request) {
	rec := s.driftRecord(w, r)
	if rec == nil {
		return
	}
	d := rec.Drift
	by := who(r).Name
	if by == "" {
		by = "admin"
	}
	_, err := s.store.UpdateJobSpec(rec.Namespace, rec.Job, func(j *store.JobSpec) bool {
		if j.Drift == nil || j.Drift.Hash != d.Hash {
			return false
		}
		j.AddKnown(store.KnownSpec{Hash: d.Hash, Index: d.Index, Version: d.Version, Format: hashFormat(), At: time.Now().UTC(), By: by})
		j.Checked, j.Drift = d.Index, nil
		return true
	})
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v := s.driftViewOf(rec)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "job_drift_accepted", Project: v.Project, Name: rec.Job, User: by,
		Detail: fmt.Sprintf("version %d of job %s, changed outside flotila, accepted as known", d.Version, rec.Job)})
	writeJSON(w, map[string]any{"job": rec.Job, "accepted": true})
}

// checkJobDrift: no tracked job changed outside flotila.
func (s *Server) checkJobDrift() healthCheck {
	c := healthCheck{ID: "job_drift", Category: "security", Title: "Jobs changed outside flotila", Status: "ok", Docs: "/guide/hardening#jobs-changed-outside-flotila"}
	recs, err := s.store.ListJobSpecs()
	if err != nil {
		return unknownCheck(c.ID, c.Category, c.Title, err)
	}
	var drifted []string
	for _, r := range recs {
		if r.Drift != nil {
			drifted = append(drifted, r.Job)
		}
	}
	sort.Strings(drifted)
	if len(drifted) == 0 {
		c.Finding = fmt.Sprintf("%d jobs as flotila registered them", len(recs))
		return c
	}
	c.Status = "fail"
	c.Finding = fmt.Sprintf("%d jobs were changed outside flotila", len(drifted))
	c.Items = firstN(drifted, 20)
	c.Hint = "the Security page shows what changed: Restore registers flotila's version again, Accept keeps the change"
	return c
}
