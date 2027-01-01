package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Backups of service volumes (backup kind volumes): a periodic restic job
// per app with a task group per service on its volumes' node, and a
// restore that stops the service, restores its volumes and starts it
// again (the build reconcile loop ends it, finishVolumeRestore).

// volumeLocs finds the node and host path of every service volume, and
// its alias where the node has the alias plugin (made here when missing).
// The volumes exist: putApp creates them before syncing the backup.
func (s *Server) volumeLocs(a *app.App) ([]render.VolumeLoc, error) {
	var out []render.VolumeLoc
	for i := range a.Services {
		l, err := s.serviceLocs(a, &a.Services[i])
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, nil
}

// serviceLocs: volumeLocs of one service.
func (s *Server) serviceLocs(a *app.App, sv *app.Service) ([]render.VolumeLoc, error) {
	var out []render.VolumeLoc
	var aliases map[string]*api.HostVolumeStub // read once, when needed
	for _, v := range sv.OwnVolumes() {        // a shared one is backed up with its owner
		name := a.VolumeName(sv.Name, v.Name)
		if v.Shared() {
			external, err := s.ensureSharedVolume(name, v.UID)
			if err != nil {
				return nil, fmt.Errorf("volume %s of service %s: %w", v.Name, sv.Name, err)
			}
			out = append(out, render.VolumeLoc{Service: sv.Name, Volume: v.Name, Shared: render.SharedVolumeAlias(external)})
			continue
		}
		stub, err := s.findVolume(name)
		if err != nil {
			return nil, err
		}
		if stub == nil {
			return nil, fmt.Errorf("volume %s of service %s does not exist yet", v.Name, sv.Name)
		}
		hv, _, err := s.nomad.HostVolumes().Get(stub.ID, &api.QueryOptions{Namespace: "default"})
		if err != nil {
			return nil, err
		}
		if hv.HostPath == "" {
			return nil, fmt.Errorf("volume %s of service %s is not ready yet (%s)", v.Name, sv.Name, hv.State)
		}
		alias := ""
		if s.nodeHasAlias(hv.NodeID) {
			if aliases == nil {
				if aliases, err = s.systemVolumes(); err != nil {
					return nil, err
				}
			}
			if alias, err = s.volumeAlias(aliases, hv.ID, hv.NodeID, hv.HostPath); err != nil {
				return nil, fmt.Errorf("volume %s of service %s: %w", v.Name, sv.Name, err)
			}
		}
		out = append(out, render.VolumeLoc{Service: sv.Name, Volume: v.Name, NodeID: hv.NodeID, HostPath: hv.HostPath, Alias: alias})
	}
	return out, nil
}

// restoreVolumes starts a restore of one service's volumes from a
// snapshot: the service is stopped (App.Restoring renders it without
// instances), the restore job claims its volumes once the instances are
// gone, and finishVolumeRestore starts the service again.
func (s *Server) restoreVolumes(w http.ResponseWriter, r *http.Request, a *app.App, body restoreReq) {
	sv := a.Service(body.Service)
	if sv == nil || len(sv.OwnVolumes()) == 0 {
		httpErr(w, 422, errors.New(`service: the service whose volumes the snapshot holds (snapshots list it as "service"; a shared volume is its owner's)`))
		return
	}
	if a.Restoring != nil {
		httpErr(w, 409, fmt.Errorf("service %s is being restored", a.Restoring.Service))
		return
	}
	if a.VolumeMove.Active() {
		httpErr(w, 409, fmt.Errorf("the volumes of service %s are being moved", a.VolumeMove.Service))
		return
	}
	secrets := map[string]string{"SOURCE": "-"}
	if body.Repo == "copy" {
		secrets["FLOTILA_REPO_COPY"] = "1"
	}
	restoreID := newBuildID()
	a.Restoring = &app.VolumeRestore{Service: sv.Name, Snapshot: body.Snapshot, Restore: restoreID, Started: time.Now().UTC(), By: who(r).Name}
	if err := s.store.Put(a); err != nil {
		httpErr(w, 500, err)
		return
	}
	undo := func(err error, code int) {
		a.Restoring = nil
		if perr := s.store.Put(a); perr == nil {
			s.registerApp(a)
		}
		httpErr(w, code, err)
	}
	locs, err := s.volumeLocs(a)
	if err != nil {
		undo(err, 502)
		return
	}
	if _, err := s.registerApp(a); err != nil {
		undo(err, 502)
		return
	}
	// The restore writes into the host paths: wait for the instances to go.
	if err := s.waitGroupStopped(a.ID, sv.Name, 2*time.Minute); err != nil {
		undo(err, 504)
		return
	}
	if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+render.RestoreJobID(a.ID), secrets); err != nil {
		undo(err, 500)
		return
	}
	if _, _, err := s.nomad.Jobs().Register(render.VolumeRestoreJob(a, restoreID, body.Snapshot, sv.Name, locs), sysW); err != nil {
		undo(err, 502)
		return
	}
	s.resetBackupStats(a.ID, "restore")
	slog.Info("volume restore started", "app", a.ID, "service", sv.Name, "snapshot", body.Snapshot, "restore", restoreID)
	writeJSON(w, map[string]string{"name": a.ID, "restore_id": restoreID, "service": sv.Name})
}

// finishVolumeRestore starts the service again once its restore job has
// ended (or never started: after an hour without one).
func (s *Server) finishVolumeRestore(a *app.App) {
	rs := a.Restoring
	v, _ := s.restoreState(a.ID)
	status := ""
	switch {
	case v != nil && v.ID == rs.Restore:
		status = v.Status
		if status != "succeeded" && status != "failed" {
			if time.Since(rs.Started) < 6*time.Hour {
				return
			}
			status = "timed out"
		}
	case time.Since(rs.Started) < time.Hour:
		return
	default:
		status = "lost"
	}
	a.Restoring = nil
	if err := s.store.Put(a); err != nil {
		slog.Warn("volume restore: clear", "app", a.ID, "err", err)
		return
	}
	if _, err := s.registerApp(a); err != nil {
		slog.Warn("volume restore: start the service again", "app", a.ID, "err", err)
	}
	slog.Info("volume restore ended", "app", a.ID, "service", rs.Service, "status", status)
}

// backupApp runs the app's backup job now (POST /api/apps/{name}/backups).
func (s *Server) backupApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	if a.Backup == nil {
		httpErr(w, 422, errors.New("the app has no backups yet: turn them on in its settings (backup.schedule)"))
		return
	}
	body, ok := s.readPinOnStart(w, r, a.ID, a.Project)
	if !ok {
		return
	}
	if body.Pin {
		s.rerenderOwner(a.ID) // the run keeps the pinned tag (--keep-tag)
	}
	s.startBackup(w, r, a.ID, body, false)
}

// waitGroupStopped waits until no allocation of the app's task group runs.
func (s *Server) waitGroupStopped(jobID, group string, timeout time.Duration) error {
	for deadline := time.Now().Add(timeout); ; time.Sleep(time.Second) {
		allocs, _, err := s.nomad.Jobs().Allocations(jobID, false, nil)
		if err != nil && !isNotFound(err) {
			return err
		}
		running := false
		for _, al := range allocs {
			if al.TaskGroup == group && (al.ClientStatus == "running" || al.ClientStatus == "pending") {
				running = true
			}
		}
		if !running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("service %s did not stop within %s", group, timeout)
		}
	}
}
