package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Major version upgrades (app.DBUpgrade): POST /api/addons/{name}/upgrade
// creates a new database with the target version next to the old one,
// forces a backup of the old one, then the copy job (render.UpgradeJob)
// dumps the old one into the new one and compares the row counts of every
// table. A passed check makes the new database ready; with "switch" the
// environment's apps move over (the same as POST /api/addons/{new}/switch).
// The old database is never written to and stays until it is deleted; a
// failed upgrade leaves it as it was.

// upgradeTimeout: a step that takes longer fails the upgrade.
const upgradeTimeout = 2 * time.Hour

type upgradeReq struct {
	Name    string `json:"name"`    // the new database
	Version string `json:"version"` // its image tag
	Switch  bool   `json:"switch"`  // move the apps once the check passed
}

// upgradeDB: POST /api/addons/{name}/upgrade.
func (s *Server) upgradeDB(w http.ResponseWriter, r *http.Request) {
	src, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body upgradeReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, errors.New(`body must be {"name": "<new database>", "version": "<image tag>", "switch": false}`))
		return
	}
	body.Version = strings.TrimSpace(body.Version)
	if err := app.CheckUpgrade(src, body.Version); err != nil {
		httpErr(w, 422, err)
		return
	}
	if src.Restoring() || src.Upgrading() {
		httpErr(w, 409, errors.New("the database is still being filled; wait for it"))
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
	if running, err := s.upgradeFrom(src.ID); err != nil {
		httpErr(w, 500, err)
		return
	} else if running != "" {
		httpErr(w, 409, fmt.Errorf("an upgrade of this database into %s is running", running))
		return
	}
	// Same settings, the new version.
	d := &app.Database{ID: id, Project: src.Project, Environment: src.Environment, Name: body.Name, Kind: src.Kind, Version: body.Version,
		CPU: src.CPU, MemoryMB: src.MemoryMB, Placement: src.Placement, Extensions: slices.Clone(src.Extensions), PGExtensions: slices.Clone(src.PGExtensions), Replicas: src.Replicas, Insights: src.Insights, Params: maps.Clone(src.Params)}
	if src.Backup != nil {
		b := *src.Backup
		d.Backup = &b
	}
	if src.Pooler != nil {
		p := *src.Pooler
		d.Pooler = &p
	}
	if src.Failover != nil {
		f := *src.Failover
		d.Failover = &f
	}
	if src.Updates != nil {
		u := *src.Updates
		d.Updates = &u
	}
	d.Defaults()
	if err := d.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if v, err := s.findVolume(d.VolumeName()); err != nil {
		httpErr(w, 502, err)
		return
	} else if v != nil {
		httpErr(w, 409, fmt.Errorf("the volume %s is left from a deleted database with this name; pick another name", d.VolumeName()))
		return
	}
	up := &app.DBUpgrade{From: src.ID, FromVersion: src.Version, RunID: newBuildID(), Status: "starting", Switch: body.Switch,
		Created: time.Now().UTC(), By: who(r).Name}
	if src.Backup != nil {
		if _, _, err := s.nomad.Jobs().PeriodicForce(render.BackupJobID(src.ID), sysW); err != nil {
			httpErr(w, 502, fmt.Errorf("pre-upgrade backup: %w", err))
			return
		}
		up.Status, up.Backup = "backing_up", render.BackupJobID(src.ID)
	}
	// The normal create (validation, quota, volume, role, backups, job).
	if msg := s.internalDB(r, d); msg != "" {
		httpErr(w, 422, errors.New(msg))
		return
	}
	created, err := s.store.GetDB(id)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	created.Upgrade = up
	if err := s.store.PutDB(created); err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("database upgrade started", "from", src.ID, "version", src.Version, "to", id, "target", d.Version)
	s.emit(store.Event{Time: up.Created, Type: "db_upgrade", Project: src.Project, Name: id,
		Detail: fmt.Sprintf("upgrade of %s from %s to %s started", src.Name, src.Version, d.Version)})
	writeJSON(w, map[string]any{"addon": id, "upgrade": up})
}

// internalDB creates d through the normal PUT.
func (s *Server) internalDB(r *http.Request, d *app.Database) string {
	return s.internal(r, http.MethodPut, s.putDB, "/api/addons/", d.ID, "", d)
}

// upgradeFrom names the database an unfinished upgrade of src goes into.
func (s *Server) upgradeFrom(src string) (string, error) {
	names, err := s.store.ListDBs()
	if err != nil {
		return "", err
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err == nil && d.Upgrading() && d.Upgrade.From == src {
			return d.ID, nil
		}
	}
	return "", nil
}

// getDBUpgrade: GET /api/addons/{name}/upgrade, the upgrade that created this
// database and the copy job's output.
func (s *Server) getDBUpgrade(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if d.Upgrade == nil {
		writeJSON(w, map[string]any{})
		return
	}
	out := map[string]any{"upgrade": d.Upgrade}
	if _, al := s.upgradeJob(d); al != nil {
		out["logs"] = s.taskLogs(al, "copy")
	}
	writeJSON(w, out)
}

// upgradeJob reads the copy job of d's upgrade: "" (not started),
// running, succeeded or failed, and its allocation.
func (s *Server) upgradeJob(d *app.Database) (string, *api.AllocationListStub) {
	jobID := render.UpgradeJobID(d.ID)
	job, _, err := s.nomad.Jobs().Info(jobID, sysQ)
	if err != nil || job.Version == nil || job.Meta["flotila.upgrade"] != d.Upgrade.RunID {
		return "", nil
	}
	allocs, _, _ := s.nomad.Jobs().Allocations(jobID, true, sysQ)
	for _, a := range allocs {
		if a.JobVersion != *job.Version {
			continue
		}
		switch {
		case a.ClientStatus == "pending" || a.ClientStatus == "running":
			return "running", a
		case a.ClientStatus == "complete" && !failed(a):
			return "succeeded", a
		default:
			return "failed", a
		}
	}
	return "running", nil
}

// parseUpgradeTables reads the "table <source> <target> <name>" lines.
func parseUpgradeTables(out string) []app.TableCheck {
	var ts []app.TableCheck
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(l), render.UpgradeLine+"table ")
		if !ok {
			continue
		}
		f := strings.SplitN(rest, " ", 3)
		if len(f) != 3 {
			continue
		}
		n := func(s string) int64 {
			v, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return -1
			}
			return v
		}
		ts = append(ts, app.TableCheck{Name: f[2], Source: n(f[0]), Target: n(f[1])})
	}
	return ts
}

// reconcileUpgrades moves upgrades on (idempotent, on every replica;
// called with the build reconcile).
func (s *Server) reconcileUpgrades() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		return
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || !d.Upgrading() {
			continue
		}
		if err := s.stepUpgrade(d); err != nil {
			slog.Warn("upgrade", "db", d.ID, "err", err)
		}
	}
}

func (s *Server) failUpgrade(d *app.Database, msg string) error {
	d.Upgrade.Status, d.Upgrade.Error, d.Upgrade.Finished = "failed", msg, time.Now().UTC()
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.UpgradeJobID(d.ID)), nil); err != nil {
		return err
	}
	slog.Warn("database upgrade failed", "db", d.ID, "from", d.Upgrade.From, "err", msg)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "db_upgrade_failed", Project: d.Project, Name: d.ID,
		Detail: "upgrade from " + d.Upgrade.From + " failed: " + msg})
	return s.store.PutDB(d)
}

// dbCannotStart says why a database that never got healthy will not: the
// newest instance failed (after its restarts) and so did one before it.
// Empty while it may still come up.
func (s *Server) dbCannotStart(id string) string {
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if err != nil {
		return ""
	}
	allocs, _, err := s.nomad.Jobs().Allocations(id, false, nil)
	if err != nil || !startsFailed(allocs) {
		return ""
	}
	e := explainFrom(job, job, *job.Version, nil, nil, allocs)
	if e.Kind == "" {
		return "its instances fail"
	}
	why := e.Reason
	if lines := s.lastLogLines(e.alloc, e.task, 5); e.alloc != "" && len(lines) > 0 {
		why += "; its log ends with: " + strings.Join(lines, " ")
	}
	return why
}

// startsFailed: at least two instances failed and none runs or waits.
func startsFailed(allocs []*api.AllocationListStub) bool {
	failed := 0
	for _, a := range allocs {
		switch a.ClientStatus {
		case api.AllocClientStatusFailed:
			failed++
		case api.AllocClientStatusRunning, api.AllocClientStatusPending:
			return false
		}
	}
	return failed >= 2
}

func (s *Server) stepUpgrade(d *app.Database) error {
	u := d.Upgrade
	if time.Since(u.Created) > upgradeTimeout {
		return s.failUpgrade(d, "did not finish in "+upgradeTimeout.String())
	}
	src, err := s.store.GetDB(u.From)
	if errors.Is(err, store.ErrNotFound) {
		return s.failUpgrade(d, "the source database "+u.From+" is gone")
	} else if err != nil {
		return err
	}
	switch u.Status {
	case "backing_up":
		done, err := s.forcedDone([]string{u.Backup}, u.Created)
		if err != nil {
			return s.failUpgrade(d, "pre-upgrade backup: "+err.Error())
		}
		if !done {
			return nil
		}
		u.Status = "starting"
		return s.store.PutDB(d)
	case "starting":
		if !s.dbHealthy(d.ID) {
			if why := s.dbCannotStart(d.ID); why != "" {
				return s.failUpgrade(d, "the new database does not start: "+why)
			}
			return nil
		}
		if !s.dbHealthy(src.ID) {
			return nil
		}
		creds := map[string]string{}
		for k, id := range map[string]string{"SRC_PASSWORD": src.ID, "DST_PASSWORD": d.ID} {
			v, err := s.store.GetVar("default", store.EnvPath(id))
			if err != nil {
				return err
			}
			if v["PASSWORD"] == "" {
				return s.failUpgrade(d, "no password stored for "+id)
			}
			creds[k] = v["PASSWORD"]
		}
		if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.UpgradeJobID(d.ID)), creds); err != nil {
			return err
		}
		if _, _, err := s.nomad.Jobs().Register(render.UpgradeJob(src, d, u.RunID), sysW); err != nil {
			return err
		}
		u.Status = "copying"
		slog.Info("database upgrade: copying", "from", src.ID, "to", d.ID)
		return s.store.PutDB(d)
	case "copying":
		status, al := s.upgradeJob(d)
		switch status {
		case "succeeded", "failed":
		case "":
			if time.Since(u.Created) > 5*time.Minute {
				// The job is gone (purged by hand): start it again.
				u.Status = "starting"
				return s.store.PutDB(d)
			}
			return nil
		default:
			return nil
		}
		var out, errOut string
		if al != nil {
			out, _ = s.allocLogs(al, "copy", "stdout")
			errOut, _ = s.allocLogs(al, "copy", "stderr")
		}
		u.Tables = parseUpgradeTables(out)
		if status == "failed" {
			msg := strings.TrimSpace(lastLines(errOut, 3))
			if msg == "" {
				msg = "the copy job failed"
			}
			return s.failUpgrade(d, msg)
		}
		if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.UpgradeJobID(d.ID)), nil); err != nil {
			return err
		}
		u.Status, u.Finished = "ready", time.Now().UTC()
		if err := s.store.PutDB(d); err != nil {
			return err
		}
		slog.Info("database upgrade: copy checked", "from", src.ID, "to", d.ID, "tables", len(u.Tables))
		s.emit(store.Event{Time: u.Finished, Type: "db_upgrade", Project: d.Project, Name: d.ID,
			Detail: fmt.Sprintf("%s copied into %s (%s → %s), %d tables checked", src.Name, d.Name, u.FromVersion, d.Version, len(u.Tables))})
		if u.Switch {
			return s.upgradeSwitch(d, src)
		}
	}
	return nil
}

// upgradeSwitch moves the environment's apps from src to d (the upgrade's
// author's switch, run by the platform).
func (s *Server) upgradeSwitch(d, src *app.Database) error {
	id := worker("upgrade:"+d.ID, "upgrade", []string{d.Project})
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(context.Background(), idKey{}, id))
	res, _, err := s.switchApps(r, src, d)
	if err != nil {
		return err
	}
	d.Upgrade.Status, d.Upgrade.Switched = "switched", res.Apps
	if len(res.Errors) > 0 {
		var es []string
		for a, e := range res.Errors {
			es = append(es, a+": "+e)
		}
		slices.Sort(es)
		d.Upgrade.Error = "not switched: " + strings.Join(es, "; ")
	}
	return s.store.PutDB(d)
}

// upgradeSwitched marks a ready upgrade switched when its apps were moved
// with POST /api/addons/{name}/switch.
func (s *Server) upgradeSwitched(d *app.Database, from string, apps []string) {
	if d.Upgrade == nil || d.Upgrade.Status != "ready" || d.Upgrade.From != from {
		return
	}
	d.Upgrade.Status, d.Upgrade.Switched = "switched", apps
	if err := s.store.PutDB(d); err != nil {
		slog.Warn("upgrade: store", "db", d.ID, "err", err)
	}
}
