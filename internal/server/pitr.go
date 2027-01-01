package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Point-in-time recovery restores into a new database (never over the
// running one); POST /api/addons/{name}/switch then points the environment's
// apps at it. See render/pitr.go for the jobs.

var defaultW = &api.WriteOptions{Namespace: "default"}

// pitrWindow is what a database's archive allows: targets from the oldest
// base backup to shortly before the latest WAL snapshot.
type pitrWindow struct {
	From        *time.Time `json:"from"` // nil: no base backup yet
	To          *time.Time `json:"to"`
	BaseBackups int        `json:"base_backups"`
	WALAt       *time.Time `json:"wal_at,omitempty"` // the latest WAL snapshot

	bases []snapshot // newest first
}

// walMargin: a target this close to the latest WAL snapshot may have no
// commit after it in the archive yet (the heartbeat commits every 30 s).
const walMargin = 2 * render.HeartbeatSeconds * time.Second

func (s *Server) pitrWindow(id string) (*pitrWindow, int, error) {
	snaps, code, err := s.listSnapshots(id, render.BaseTag(id), render.WALTag(id))
	if err != nil {
		return nil, code, err
	}
	w := &pitrWindow{bases: []snapshot{}}
	for _, sn := range snaps {
		switch {
		case slices.Contains(sn.Tags, render.BaseTag(id)):
			w.bases = append(w.bases, sn)
		case slices.Contains(sn.Tags, render.WALTag(id)) && w.WALAt == nil:
			w.WALAt = &sn.Time
		}
	}
	w.BaseBackups = len(w.bases)
	if len(w.bases) == 0 {
		return w, 200, nil
	}
	from, to := w.bases[len(w.bases)-1].Time, w.bases[0].Time
	if w.WALAt != nil && w.WALAt.Add(-walMargin).After(to) {
		to = w.WALAt.Add(-walMargin)
	}
	w.From, w.To = &from, &to
	return w, 200, nil
}

// getPITR: GET /api/addons/{name}/pitr, the window a restore can target.
func (s *Server) getPITR(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if !d.PITR() {
		httpErr(w, 422, errors.New("point-in-time recovery is off for this database (backup.pitr)"))
		return
	}
	win, code, err := s.pitrWindow(d.ID)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, win)
}

type pitrReq struct {
	Name       string     `json:"name"`        // the new database
	TargetTime *time.Time `json:"target_time"` // omitted: as late as the archive goes
}

// createPITR: POST /api/addons/{name}/pitr restores the database as it was at
// target_time into a new database of the same environment.
func (s *Server) createPITR(w http.ResponseWriter, r *http.Request) {
	src, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body pitrReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, errors.New(`body must be {"name": "<new database>", "target_time": "<RFC 3339, optional>"}`))
		return
	}
	if !src.PITR() {
		httpErr(w, 422, errors.New("point-in-time recovery is off for this database: turn on backup.pitr (the window starts with the first base backup)"))
		return
	}
	if err := app.ValidSegment("database", body.Name); err != nil {
		httpErr(w, 422, fmt.Errorf("name: %w", err))
		return
	}
	if err := app.ReservedDBName(src.Kind, body.Name); err != nil {
		httpErr(w, 422, err)
		return
	}
	id := src.Project + app.Sep + src.Environment + app.Sep + body.Name
	if _, err := s.store.GetDB(id); err == nil {
		httpErr(w, 409, fmt.Errorf("a database named %q exists in this environment", body.Name))
		return
	}
	if _, err := s.store.Get(id); err == nil {
		httpErr(w, 409, fmt.Errorf("an app named %q exists in this environment", body.Name))
		return
	}
	d := &app.Database{ID: id, Project: src.Project, Environment: src.Environment, Name: body.Name,
		Kind: src.Kind, Version: src.Version, CPU: src.CPU, MemoryMB: src.MemoryMB, Placement: src.Placement, Extensions: slices.Clone(src.Extensions), PGExtensions: slices.Clone(src.PGExtensions),
		// The server settings: a recovery with fewer connections or locks than the source stops.
		Params: maps.Clone(src.Params)}
	if v, err := s.findVolume(d.VolumeName()); err != nil {
		httpErr(w, 502, err)
		return
	} else if v != nil {
		httpErr(w, 409, fmt.Errorf("the volume %s is left from a deleted database with this name; pick another name", d.VolumeName()))
		return
	}
	creds, err := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if creds["RESTIC_REPOSITORY"] == "" {
		httpErr(w, 422, errors.New("no backup repository is configured"))
		return
	}
	win, code, err := s.pitrWindow(src.ID)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	if len(win.bases) == 0 {
		httpErr(w, 422, fmt.Errorf("no base backup of %s yet: run a backup (POST /api/addons/%s/backups) or wait for the schedule", src.Name, src.ID))
		return
	}
	base := win.bases[0]
	var target time.Time
	if body.TargetTime != nil {
		target = body.TargetTime.UTC()
		if target.Before(*win.From) || target.After(*win.To) {
			httpErr(w, 422, fmt.Errorf("target_time: the archive covers %s to %s", win.From.Format(time.RFC3339), win.To.Format(time.RFC3339)))
			return
		}
		for _, b := range win.bases { // newest first: the latest one before the target
			if !b.Time.After(target) {
				base = b
				break
			}
		}
	}
	if src.Backup != nil { // the new database keeps the backup settings
		b := *src.Backup
		d.Backup = &b
	}
	d.Origin = &app.DBOrigin{DB: src.ID, Name: src.Name, Time: target, Base: base.ID,
		RestoreID: newBuildID(), Status: "restoring", Created: time.Now().UTC()}
	d.Defaults()
	if err := d.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.dbQuota(d, nil); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutDB(d); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.ensureVolume(d); err != nil {
		httpErr(w, 502, fmt.Errorf("volume: %w", err))
		return
	}
	// The repository credentials, for the restore job only, until it ends.
	if err := s.store.PutVar("default", store.EnvPath(render.PITRJobID(id)), creds); err != nil {
		httpErr(w, 500, err)
		return
	}
	if _, _, err := s.nomad.Jobs().Register(render.PITRJob(d), defaultW); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("point-in-time restore started", "from", src.ID, "db", id, "base", base.ShortID, "target", target)
	res := map[string]any{"addon": id, "restore_id": d.Origin.RestoreID, "base": base.ID}
	if !d.Origin.Time.IsZero() {
		res["target_time"] = d.Origin.Time
	}
	writeJSON(w, res)
}

// pitrStatus reads the restore job of d: queued | running | succeeded |
// failed, and its allocation (for logs). gone: the job does not exist.
func (s *Server) pitrStatus(d *app.Database) (status string, al *api.AllocationListStub, gone bool) {
	jobID := render.PITRJobID(d.ID)
	q := &api.QueryOptions{Namespace: "default"}
	job, _, err := s.nomad.Jobs().Info(jobID, q)
	if err != nil || job.Version == nil || job.Meta["flotila.restore"] != d.Origin.RestoreID {
		return "", nil, isNotFound(err) || err == nil
	}
	allocs, _, _ := s.nomad.Jobs().Allocations(jobID, true, q)
	for _, a := range allocs {
		if a.JobVersion != *job.Version {
			continue
		}
		switch {
		case a.ClientStatus == "pending" || a.ClientStatus == "running":
			return "running", a, false
		case a.ClientStatus == "complete" && !failed(a):
			return "succeeded", a, false
		default:
			return "failed", a, false
		}
	}
	return "queued", nil, false
}

// getOrigin: GET /api/addons/{name}/origin, a restored database's origin and
// the restore job's logs.
func (s *Server) getOrigin(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if d.Origin == nil {
		writeJSON(w, map[string]any{})
		return
	}
	out := map[string]any{"origin": d.Origin}
	if _, al, _ := s.pitrStatus(d); al != nil {
		out["logs"] = s.taskLogs(al, "restore")
	}
	writeJSON(w, out)
}

// taskLogs joins a task's stdout and stderr.
func (s *Server) taskLogs(al *api.AllocationListStub, task string) string {
	var b strings.Builder
	for _, typ := range []string{"stdout", "stderr"} {
		if txt, _ := s.allocLogs(al, task, typ); strings.TrimSpace(txt) != "" {
			fmt.Fprintf(&b, "── %s %s\n%s\n", task, typ, strings.TrimRight(txt, "\n"))
		}
	}
	return b.String()
}

// reconcilePITR finishes restores (idempotent, on every replica): once the
// restore job succeeded, the database starts (Postgres replays the WAL and
// promotes) and gets its backups; a failed one keeps the job for its logs.
func (s *Server) reconcilePITR() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		return
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || !d.Restoring() {
			continue
		}
		status, al, gone := s.pitrStatus(d)
		switch {
		case status == "succeeded":
			d.Origin.Status = "ready"
		case status == "failed":
			d.Origin.Status, d.Origin.Error = "failed", "the restore job failed"
			if al != nil {
				if msg, _ := s.allocLogs(al, "restore", "stderr"); strings.TrimSpace(msg) != "" {
					d.Origin.Error = lastLines(msg, 3)
				}
			}
		case gone && time.Since(d.Origin.Created) > time.Minute:
			d.Origin.Status, d.Origin.Error = "failed", "the restore job is gone"
		default:
			continue
		}
		if err := s.store.PutVar("default", store.EnvPath(render.PITRJobID(d.ID)), nil); err != nil {
			slog.Warn("pitr: remove credentials", "db", d.ID, "err", err)
			continue
		}
		if err := s.store.PutDB(d); err != nil {
			slog.Warn("pitr: store", "db", d.ID, "err", err)
			continue
		}
		if d.Origin.Status != "ready" {
			slog.Warn("point-in-time restore failed", "db", d.ID, "err", d.Origin.Error)
			continue
		}
		if _, _, err := s.nomad.Jobs().Register(render.DBJob(d), nil); err != nil {
			slog.Warn("pitr: start database", "db", d.ID, "err", err)
		} else {
			s.noteJob(defaultNS, d.ID, "db", d.ID)
		}
		if err := s.syncDBBackup(d); err != nil {
			slog.Warn("pitr: backups", "db", d.ID, "err", err)
		}
		slog.Info("point-in-time restore done; database starting", "db", d.ID)
	}
}

// removePITRJob deletes a database's restore job and its credentials.
func (s *Server) removePITRJob(id string) error {
	if err := s.purgeJob(render.PITRJobID(id), defaultW); err != nil {
		return err
	}
	return s.store.PutVar("default", store.EnvPath(render.PITRJobID(id)), nil)
}

// backupDB: POST /api/addons/{name}/backups runs the backup job now.
func (s *Server) backupDB(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if d.Backup == nil {
		httpErr(w, 422, errors.New(`backups of this add-on are off: turn them on on its Backups tab, or with backup: {schedule: "0 3 * * *"} in flotila.yaml`))
		return
	}
	// {"pin": true, "note": "..."}: its snapshots are pinned when it ends.
	body, ok := s.readPinOnStart(w, r, d.ID, d.Project)
	if !ok {
		return
	}
	if body.Pin {
		s.rerenderOwner(d.ID) // the run keeps the pinned tag (--keep-tag)
	}
	s.startBackup(w, r, d.ID, body, d.Backup.Copy)
}

type switchReq struct {
	From string `json:"from"` // the database the apps use now
}

// switchDB: POST /api/addons/{name}/switch points every app of the environment
// that uses the database "from" (links and ${{from.KEY}} references, in the
// app's env and in the environment's env groups) at this one and redeploys
// them. Switching back is the same call the other way round.
func (s *Server) switchDB(w http.ResponseWriter, r *http.Request) {
	dst, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body switchReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.From == "" {
		httpErr(w, 400, errors.New(`body must be {"from": "<database ID>"}`))
		return
	}
	if dst.Origin != nil && dst.Origin.Status != "ready" {
		httpErr(w, 409, fmt.Errorf("the database is a point-in-time restore that is %s", dst.Origin.Status))
		return
	}
	if dst.Upgrading() || dst.Upgrade != nil && dst.Upgrade.Status == "failed" {
		httpErr(w, 409, fmt.Errorf("the database is an upgrade that is %s", dst.Upgrade.Status))
		return
	}
	src, err := s.store.GetDB(body.From)
	if err != nil || !who(r).sees(src.Project) {
		httpErr(w, 422, fmt.Errorf("from: no database %q", body.From))
		return
	}
	if src.ID == dst.ID || src.Project != dst.Project || src.Environment != dst.Environment || src.Kind != dst.Kind {
		httpErr(w, 422, errors.New("from: another database of the same kind in the same environment"))
		return
	}
	res, code, err := s.switchApps(r, src, dst)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	s.upgradeSwitched(dst, src.ID, res.Apps)
	writeJSON(w, res)
}

type switchResult struct {
	Apps          []string          `json:"apps"`           // apps whose links or env changed, deployed
	Groups        []string          `json:"groups"`         // env groups of the environment changed
	SkippedGroups []string          `json:"skipped_groups"` // project-wide groups that reference the database: change them by hand
	Rollout       string            `json:"rollout,omitempty"`
	Errors        map[string]string `json:"errors,omitempty"` // app ID: why its update failed
}

// switchApps rewrites the environment's groups, then updates each app that
// links or references src through the normal app PUT (validation, link
// passwords, cron, deploy), and redeploys the apps that only take a
// changed group in a rollout.
func (s *Server) switchApps(r *http.Request, src, dst *app.Database) (*switchResult, int, error) {
	res := &switchResult{Apps: []string{}, Groups: []string{}, SkippedGroups: []string{}}
	groups, err := s.store.ListEnvGroups(dst.Project)
	if err != nil {
		return nil, 500, err
	}
	for _, g := range groups {
		env := maps.Clone(g.Env)
		mod := false
		for k, v := range env {
			if nv := replaceRef(v, src.Name, dst.Name); nv != v {
				env[k], mod = nv, true
			}
		}
		switch {
		case !mod:
		case g.Environment != dst.Environment: // shared with other environments
			res.SkippedGroups = append(res.SkippedGroups, g.Name)
		default:
			g.Env = env
			if err := s.store.PutEnvGroup(g); err != nil {
				return nil, 500, err
			}
			res.Groups = append(res.Groups, g.Name)
		}
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, 500, err
	}
	for _, aid := range ids {
		a, err := s.store.Get(aid)
		if err != nil || a.Project != dst.Project || a.Environment != dst.Environment {
			continue
		}
		mod := false
		for i, l := range a.Databases {
			if l.DB == src.ID {
				a.Databases[i].DB, a.Databases[i].Name = dst.ID, dst.Name
				mod = true
			}
		}
		if mod {
			a.RenameDependency(app.DBName(src.ID), app.DBName(dst.ID))
		}
		for k, v := range a.Env {
			if nv := replaceRef(v, src.Name, dst.Name); nv != v {
				a.Env[k], mod = nv, true
			}
		}
		for _, sv := range a.Services { // a service's own env too
			for k, v := range sv.Env {
				if nv := replaceRef(v, src.Name, dst.Name); nv != v {
					sv.Env[k], mod = nv, true
				}
			}
		}
		if !mod {
			continue
		}
		if a.Source != nil && a.Source.GitHub == "" && a.Source.Git == "" { // the PUT writes the token back
			a.Source.Token, _ = s.store.GitToken(render.SystemNamespace, render.BuildJobID(a.ID))
		}
		if e := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", a.ID, "", a); e != "" {
			if res.Errors == nil {
				res.Errors = map[string]string{}
			}
			res.Errors[a.ID] = e
			continue
		}
		res.Apps = append(res.Apps, a.ID)
	}
	reason := fmt.Sprintf("database %s replaced by %s", src.Name, dst.Name)
	if len(res.Groups) > 0 {
		if res.Rollout, err = s.refreshEnv(who(r), dst.Project, reason, ""); err != nil {
			return nil, 500, err
		}
	}
	slog.Info("database switched", "from", src.ID, "to", dst.ID, "apps", len(res.Apps), "groups", len(res.Groups), "rollout", res.Rollout)
	return res, 200, nil
}

// replaceRef rewrites ${{from.KEY}} references to ${{to.KEY}}.
func replaceRef(v, from, to string) string {
	if !strings.Contains(v, "${{") {
		return v
	}
	re := regexp.MustCompile(`(\$\{\{\s*)` + regexp.QuoteMeta(from) + `(\.[A-Za-z_][A-Za-z0-9_]*\s*\}\})`)
	return re.ReplaceAllString(v, "${1}"+to+"${2}")
}
