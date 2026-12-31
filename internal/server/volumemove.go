package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3client"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// App volumes on shared storage (app/volumestorage.go): made and registered
// in Nomad here, deleted with the app, and moved from and to a node's disk.

const (
	volumeMoveLimit = 24 * time.Hour
	// sharedDataFor: how long the files of a deleted volume stay in the
	// bucket: a mount that was cut off may still be uploading.
	sharedDataFor = time.Hour
	sharedPurgeIn = 10 * time.Second
)

// sharedUsable: shared storage is set up and mounts on at least one node.
func (s *Server) sharedUsable() bool {
	if rec, c, _ := s.shared(false); rec == nil || c == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nodes, err := s.storagePluginNodes(ctx)
	if err != nil {
		return false
	}
	for _, ok := range nodes {
		if ok {
			return true
		}
	}
	return false
}

// sharedNow is sharedUsable for new volumes; late: it is set up, but no node
// mounts it yet.
func (s *Server) sharedNow(late *bool) bool {
	ok := s.sharedUsable()
	if !ok {
		rec, _, _ := s.shared(false)
		*late = rec != nil
	}
	return ok
}

// sharedReady is the connection to the metadata database, once it answers.
func (s *Server) sharedReady(ctx context.Context) (*store.SharedStorage, *sharedConn, error) {
	rec, c, err := s.shared(false)
	if c == nil {
		if rec == nil && err == nil {
			err = errors.New("shared storage is not set up (the Storage page)")
		}
		return nil, nil, err
	}
	if err := c.primary.Await(ctx); err != nil {
		return nil, nil, fmt.Errorf("shared storage: the metadata database: %w", err)
	}
	return rec, c, c.init(ctx, rec)
}

func (s *Server) csiVolume(namespace, id string) (*api.CSIVolume, error) {
	v, _, err := s.nomad.CSIVolumes().Info(id, &api.QueryOptions{Namespace: namespace})
	if isNotFound(err) {
		return nil, nil
	}
	return v, err
}

// ensureSharedVolume makes the volume and registers it in both namespaces. An
// existing one needs no database, so deploys go on without it.
func (s *Server) ensureSharedVolume(name string, uid int) (external string, err error) {
	cur, err := s.csiVolume("default", name)
	if err != nil {
		return "", err
	}
	if cur != nil {
		external = cur.ExternalID
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, c, err := s.sharedReady(ctx)
		if err != nil {
			return "", err
		}
		if external, err = c.store.Ensure(ctx, name); err != nil {
			return "", err
		}
	}
	alias := render.SharedVolumeAlias(external)
	if sys, err := s.csiVolume(render.SystemNamespace, alias); err != nil {
		return "", err
	} else if sys == nil {
		if _, err := s.nomad.CSIVolumes().Register(render.SharedVolume(render.SystemNamespace, alias, external, uid), sysW); err != nil {
			return "", err
		}
	}
	if cur == nil { // last: the volume is whole once it is there
		_, err = s.nomad.CSIVolumes().Register(render.SharedVolume("default", name, external, uid), nil)
	}
	return external, err
}

// deleteSharedVolumeNamed deletes a volume by its name in Nomad (no error when
// it does not exist). The database first: what is left in Nomad finds the
// volume again when this is repeated.
func (s *Server) deleteSharedVolumeNamed(name string) error {
	cur, err := s.csiVolume("default", name)
	if err != nil || cur == nil {
		return err
	}
	return s.deleteSharedVolumeID(cur.ExternalID, name)
}

func (s *Server) deleteSharedVolumeID(external, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, c, err := s.sharedReady(ctx)
	if err != nil {
		return err
	}
	if err := c.store.Delete(ctx, external); err != nil && !errors.Is(err, sharedfs.ErrNoVolume) {
		return err
	}
	for _, v := range []struct{ ns, id string }{{render.SystemNamespace, render.SharedVolumeAlias(external)}, {"default", name}} {
		if v.id == "" {
			continue
		}
		if err := s.nomad.CSIVolumes().Deregister(v.id, true, &api.WriteOptions{Namespace: v.ns}); err != nil && !isNotFound(err) {
			return fmt.Errorf("deregister volume %s: %w", v.id, err)
		}
	}
	slog.Info("shared volume deleted", "volume", external, "name", name)
	return nil
}

// deleteAppSharedVolumes removes every shared volume of the app.
func (s *Server) deleteAppSharedVolumes(id string) error {
	vols, _, err := s.nomad.CSIVolumes().List(&api.QueryOptions{Namespace: "default", Prefix: id + "."})
	if err != nil {
		return err
	}
	for _, v := range vols {
		if v.PluginID == sharedfs.PluginID && strings.HasPrefix(v.ID, id+".") {
			if err := s.deleteSharedVolumeID(v.ExternalID, v.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// purgeSharedVolumes removes the files of volumes deleted a while ago from the
// bucket, as many as fit in the time, then what is left of the volume.
func (s *Server) purgeSharedVolumes(ctx context.Context, rec *store.SharedStorage, c *sharedConn) error {
	old, err := c.store.Deleted(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sharedPurgeIn)
	defer cancel()
	for v, age := range old {
		if age < sharedDataFor {
			continue
		}
		if !sharedfs.ValidName(v) {
			return fmt.Errorf("volume %q: not a volume's name", v) // never a prefix of others' files
		}
		if err := emptyPrefix(ctx, sharedBucket(rec), rec.Bucket, v+"/"); err != nil {
			if ctx.Err() != nil {
				return nil // the next round goes on
			}
			return fmt.Errorf("files of the deleted volume %s: %w", v, err)
		}
		if err := c.store.Destroy(ctx, v); err != nil {
			return fmt.Errorf("deleted volume %s: %w", v, err)
		}
		slog.Info("shared volume: files removed from the bucket", "volume", v)
	}
	return nil
}

func sharedBucket(rec *store.SharedStorage) *s3client.Client {
	return &s3client.Client{Endpoint: strings.TrimSuffix(sharedS3(rec).Bucket, "/"+rec.Bucket), Region: rec.Region, AccessKey: rec.AccessKey, SecretKey: rec.SecretKey,
		HTTP: netguard.Private.Client(20 * time.Second)}
}

// emptyPrefix deletes every object under prefix, 16 at a time.
func emptyPrefix(ctx context.Context, c *s3client.Client, bucket, prefix string) error {
	for {
		l, err := c.List(ctx, bucket, prefix, "", "", 0) // always the first page: the ones before are gone
		if err != nil || len(l.Objects) == 0 {
			return err
		}
		keys := make(chan string)
		errs := make(chan error, 16)
		for range 16 {
			go func() {
				var first error
				for k := range keys {
					if err := c.Delete(ctx, bucket, k); err != nil && first == nil {
						first = err
					}
				}
				errs <- first
			}()
		}
		for _, o := range l.Objects {
			keys <- o.Key
		}
		close(keys)
		for range 16 {
			err = cmp.Or(err, <-errs)
		}
		if err != nil {
			return err
		}
	}
}

type volumeMoveBody struct {
	Service string `json:"service"`
	To      string `json:"to"` // shared, node
	// Empty: start on new, empty volumes and copy nothing (the node with the
	// data is lost). What was there stays where it is. Project admins only.
	Empty bool `json:"empty"`
	// Replace: overwrite volumes left on the target from earlier.
	Replace bool `json:"replace"`
}

// withStorage is a copy of the app with the service's volumes on storage to.
func withStorage(a *app.App, svc, to string) *app.App {
	next := *a
	next.Services = slices.Clone(a.Services)
	for i := range next.Services {
		if sv := &next.Services[i]; sv.Name == svc {
			sv.Volumes = slices.Clone(sv.Volumes)
			if to == app.StorageNode {
				sv.ConcurrentVolumes = false // Validate names what needs several instances
			}
			for j := range sv.Volumes {
				sv.Volumes[j].Storage = to
				if to == app.StorageNode { // a node's disk has no size limit
					sv.Volumes[j].Storage, sv.Volumes[j].SizeGB = "", 0
				}
			}
		}
	}
	return &next
}

// moveAppVolumes: POST /api/apps/{name}/volumes/move.
func (s *Server) moveAppVolumes(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var b volumeMoveBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	b.Service = cmp.Or(b.Service, "web")
	sv := a.Service(b.Service)
	switch {
	case b.To != app.StorageShared && b.To != app.StorageNode:
		httpErr(w, 422, errors.New("to: shared or node"))
		return
	case sv == nil || len(sv.OwnVolumes()) == 0:
		httpErr(w, 422, fmt.Errorf("service %s has no volumes of its own", b.Service))
		return
	case sv.SharedStorage() == (b.To == app.StorageShared):
		httpErr(w, 409, fmt.Errorf("the volumes of service %s are already there", b.Service))
		return
	case a.VolumeMove.Active():
		httpErr(w, 409, fmt.Errorf("the volumes of service %s are being moved", a.VolumeMove.Service))
		return
	case a.VolumeMove != nil && len(a.VolumeMove.Delete) > 0:
		httpErr(w, 409, errors.New("what the last move left is still being deleted; try again in a minute"))
		return
	case a.Restoring != nil || len(a.Filling) > 0:
		httpErr(w, 409, errors.New("volumes of this app are being restored"))
		return
	case (b.Empty || b.Replace) && !who(r).roleIn(a.Project).Allows(auth.Admin):
		httpErr(w, 403, errors.New("empty and replace take the project's admin: data is left behind or overwritten"))
		return
	}
	next := withStorage(a, sv.Name, b.To)
	if err := next.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if b.To == app.StorageShared && !s.sharedUsable() {
		httpErr(w, 409, errors.New("shared storage is not set up, or mounts on no node (the Storage page)"))
		return
	}
	if !b.Empty {
		if err := s.volumeNodeReady(a, sv); err != nil {
			httpErr(w, 409, err)
			return
		}
	}
	if b.To == app.StorageNode {
		if err := s.checkVolumeHome(sv.Placement); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	for _, v := range sv.OwnVolumes() {
		there, err := s.volumeThere(a.VolumeName(sv.Name, v.Name), b.To)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		if there && !b.Replace {
			httpErr(w, 409, fmt.Errorf("volume %s: there is one from earlier on the target, with its data; replace overwrites it", v.Name))
			return
		}
	}
	m := &app.VolumeMove{Service: sv.Name, To: b.To, ID: newBuildID(), Status: "copying", Started: time.Now().UTC(), By: who(r).Name}
	a.VolumeMove = m
	if err := s.store.Put(a); err != nil {
		httpErr(w, 500, err)
		return
	}
	out := *m // the copy goes on without the request: a service may take long to stop
	go func() {
		if err := s.startVolumeMove(a, next, sv, b.Empty); err != nil {
			if cur := s.movingApp(a); cur != nil {
				s.failVolumeMove(cur, err.Error())
			}
		}
	}()
	slog.Info("volume move started", "app", a.ID, "service", sv.Name, "to", b.To, "move", m.ID, "empty", b.Empty)
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"app": a.ID, "volume_move": out})
}

func (s *Server) volumeThere(name, storage string) (bool, error) {
	if storage == app.StorageShared {
		v, err := s.csiVolume("default", name)
		return v != nil, err
	}
	v, err := s.findVolume(name)
	return v != nil, err
}

// volumeNodeReady: a copy needs the node with the data.
func (s *Server) volumeNodeReady(a *app.App, sv *app.Service) error {
	if sv.SharedStorage() {
		return nil
	}
	for _, v := range sv.OwnVolumes() {
		hv, err := s.findVolume(a.VolumeName(sv.Name, v.Name))
		if err != nil {
			return err
		}
		if hv == nil {
			return fmt.Errorf("volume %s does not exist yet: deploy the app first", v.Name)
		}
		n, _, err := s.nomad.Nodes().Info(hv.NodeID, &api.QueryOptions{AllowStale: true})
		if err != nil && !isNotFound(err) {
			return err
		}
		if n == nil || err != nil || n.Status != api.NodeStatusReady {
			return fmt.Errorf("the node with volume %s is not ready, so there is nothing to copy from: with empty the service starts on new volumes, for a restore from a backup", v.Name)
		}
	}
	return nil
}

// movingApp is the app as it is stored now, nil unless the same move still
// runs.
func (s *Server) movingApp(a *app.App) *app.App {
	cur, err := s.store.GetFresh(a.ID)
	if err != nil || !cur.VolumeMove.Active() || cur.VolumeMove.ID != a.VolumeMove.ID {
		return nil // stepVolumeMove ends a move that never started
	}
	return cur
}

// moveStopLimit: how long a service may take to stop.
func moveStopLimit(sv *app.Service) time.Duration {
	return 2*time.Minute + sv.Shutdown.TimeoutDuration() + sv.Shutdown.DelayDuration()
}

func (s *Server) startVolumeMove(a, next *app.App, sv *app.Service, empty bool) error {
	from := []render.VolumeLoc{}
	if !empty {
		var err error
		if from, err = s.serviceLocs(a, sv); err != nil {
			return err
		}
	}
	nsv := next.Service(sv.Name)
	if err := s.ensureServiceVolumes(next, *nsv); err != nil {
		return err
	}
	if _, err := s.registerApp(a); err != nil {
		return err
	}
	if err := s.waitGroupStopped(a.ID, sv.Name, moveStopLimit(sv)); err != nil {
		return err
	}
	// The app may have been saved while the service stopped.
	if a = s.movingApp(a); a == nil {
		return nil
	}
	if empty {
		s.endVolumeMove(a, false)
		return nil
	}
	to, err := s.serviceLocs(next, nsv)
	if err != nil {
		return err
	}
	_, _, err = s.nomad.Jobs().Register(render.VolumeMoveJob(a, a.VolumeMove.ID, sv.Name, from, to), sysW)
	return err
}

// stepVolumeMove ends a move whose job is over and deletes what it leaves.
func (s *Server) stepVolumeMove(a *app.App) {
	m := a.VolumeMove
	if !m.Active() {
		s.cleanVolumeMove(a)
		return
	}
	old := time.Since(m.Started)
	job, _, err := s.nomad.Jobs().Info(render.VolumeMoveJobID(a.ID), sysQ)
	if err != nil && !isNotFound(err) {
		return
	}
	if err != nil || job.Meta["flotila.move"] != m.ID {
		limit := 10 * time.Minute
		if sv := a.Service(m.Service); sv != nil {
			limit += moveStopLimit(sv)
		}
		if old > limit { // the replica that started it is gone
			s.failVolumeMove(a, "the copy never started")
		}
		return
	}
	allocs, _, err := s.nomad.Jobs().Allocations(render.VolumeMoveJobID(a.ID), false, sysQ)
	if err != nil {
		return
	}
	for _, al := range allocs {
		if job.Version == nil || al.JobVersion != *job.Version {
			continue
		}
		switch al.ClientStatus {
		case api.AllocClientStatusComplete:
			s.endVolumeMove(a, true)
			return
		case api.AllocClientStatusFailed, api.AllocClientStatusLost:
			why := ""
			if txt, _ := s.allocLogs(al, "copy", "stderr"); strings.TrimSpace(txt) != "" {
				why = truncate(strings.TrimSpace(txt), 600)
			} else if ts := al.TaskStates["copy"]; ts != nil {
				for _, e := range ts.Events { // the last one only says it is not restarted
					if e.Type != api.TaskNotRestarting && e.DisplayMessage != "" {
						why = e.DisplayMessage
					}
				}
			}
			s.failVolumeMove(a, "the copy failed: "+cmp.Or(why, al.ClientDescription, "no output"))
			return
		}
	}
	if old > volumeMoveLimit {
		s.failVolumeMove(a, "the copy was not done within "+volumeMoveLimit.String())
	}
}

// endVolumeMove starts the service on the new volumes. The source is deleted
// once they are in the record, not before.
func (s *Server) endVolumeMove(a *app.App, copied bool) {
	m := *a.VolumeMove
	next := withStorage(a, m.Service, m.To)
	m.Status, m.Finished = "done", time.Now().UTC()
	if sv := a.Service(m.Service); sv != nil && copied {
		for _, v := range sv.OwnVolumes() {
			m.Delete = append(m.Delete, a.VolumeName(sv.Name, v.Name))
		}
		m.DeleteOn = app.StorageNode
		if m.To == app.StorageNode {
			m.DeleteOn = app.StorageShared
		}
	}
	next.VolumeMove = &m
	if err := s.store.Put(next); err != nil {
		slog.Warn("volume move: store", "app", a.ID, "err", err)
		return // the next round ends it
	}
	*a = *next
	s.afterVolumeMove(a)
	slog.Info("volume move done", "app", a.ID, "service", m.Service, "to", m.To)
}

func (s *Server) failVolumeMove(a *app.App, why string) {
	m := *a.VolumeMove
	m.Status, m.Error, m.Finished, m.DeleteOn = "failed", why, time.Now().UTC(), m.To
	if sv := a.Service(m.Service); sv != nil {
		for _, v := range sv.OwnVolumes() {
			m.Delete = append(m.Delete, a.VolumeName(sv.Name, v.Name))
		}
	}
	a.VolumeMove = &m
	if err := s.store.Put(a); err != nil {
		slog.Warn("volume move: store", "app", a.ID, "err", err)
		return
	}
	s.afterVolumeMove(a)
	slog.Warn("volume move failed", "app", a.ID, "service", m.Service, "to", m.To, "why", why)
}

func (s *Server) afterVolumeMove(a *app.App) {
	s.purgeJob(render.VolumeMoveJobID(a.ID), sysW) // it has the volumes
	if err := s.syncBackup(a); err != nil {
		slog.Warn("volume move: backup job", "app", a.ID, "err", err)
	}
	if _, err := s.registerApp(a); err != nil {
		slog.Warn("volume move: start the service again", "app", a.ID, "err", err)
	}
}

// cleanVolumeMove deletes the volumes an ended move left. Never one the app
// uses: its storage in the record is checked again.
func (s *Server) cleanVolumeMove(a *app.App) {
	m := a.VolumeMove
	if m == nil || len(m.Delete) == 0 {
		return
	}
	used := map[string]bool{}
	for _, sv := range a.Services {
		for _, v := range sv.OwnVolumes() {
			if v.Shared() == (m.DeleteOn == app.StorageShared) {
				used[a.VolumeName(sv.Name, v.Name)] = true
			}
		}
	}
	for _, name := range m.Delete {
		if used[name] {
			continue
		}
		var err error
		if m.DeleteOn == app.StorageShared {
			err = s.deleteSharedVolumeNamed(name)
		} else {
			err = s.deleteHostVolumeOnce(name)
		}
		if err != nil {
			slog.Warn("volume move: delete what it left", "app", a.ID, "volume", name, "on", m.DeleteOn, "err", err)
			return // again on the next round
		}
	}
	next := *m
	next.Delete, next.DeleteOn = nil, ""
	a.VolumeMove = &next
	if err := s.store.Put(a); err != nil {
		slog.Warn("volume move: store", "app", a.ID, "err", err)
	}
}

func (s *Server) deleteHostVolumeOnce(name string) error {
	v, err := s.findVolume(name)
	if err != nil || v == nil {
		return err
	}
	_, _, err = s.nomad.HostVolumes().Delete(&api.HostVolumeDeleteRequest{ID: v.ID}, nil)
	return err
}

// volumeMoveEvents are the moves that ended since from.
func (s *Server) volumeMoveEvents(from time.Time) []event {
	names, err := s.store.List()
	if err != nil {
		return nil
	}
	var out []event
	for _, a := range s.store.GetSpecs(names) {
		if a == nil || a.VolumeMove == nil || a.VolumeMove.Active() || a.VolumeMove.Finished.Before(from) {
			continue
		}
		m := a.VolumeMove
		where := map[string]string{app.StorageShared: "shared storage", app.StorageNode: "a node"}[m.To]
		e := event{Key: "volmove/" + a.ID + "/" + m.ID, Event: "volume_moved", Name: a.ID, Project: a.Project, Time: m.Finished,
			Detail: "the volumes of service " + m.Service + " are on " + where + " now (started by " + m.By + ")"}
		if m.Status == "failed" {
			e.Event, e.Detail = "volume_move_failed", "the volumes of service "+m.Service+" stay where they were, the move to "+where+" failed: "+m.Error
		}
		out = append(out, e)
	}
	return out
}

func errStorageChange(svc, vol, to string) error {
	return fmt.Errorf("service %s: volume %s has its data on the other kind of storage: moving it to %s is an action of its own (Move volumes on the app's page, flotila apps move-volumes)", svc, vol, to)
}

// checkVolumeStorage: a save does not move data, and leaves volumes alone
// that are being moved.
func (s *Server) checkVolumeStorage(a, old *app.App) (int, error) {
	if svc, vol, to := a.StorageChanged(old); svc != "" {
		return 422, errStorageChange(svc, vol, to)
	}
	if old == nil || !old.VolumeMove.Active() {
		return 0, nil
	}
	was, is := old.Service(old.VolumeMove.Service), a.Service(old.VolumeMove.Service)
	if was != nil && (is == nil || !slices.Equal(was.Volumes, is.Volumes)) {
		return 409, fmt.Errorf("the volumes of service %s are being moved: change them once that is done", was.Name)
	}
	return 0, nil
}

// sharedVolumesUsed: the shared volumes of all apps, those in the trash too,
// with their size limits in bytes (0: none).
func (s *Server) sharedVolumesUsed() (map[string]int64, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	apps := s.store.GetSpecs(names)
	if slices.Contains(apps, nil) {
		return nil, errors.New("an app's record could not be read")
	}
	trash, err := s.store.ListTrash("")
	if err != nil {
		return nil, err
	}
	for _, e := range trash {
		if e.Kind != store.TrashApp {
			continue
		}
		a, err := e.App()
		if err != nil {
			return nil, fmt.Errorf("%s in the trash: %w", e.ID, err)
		}
		apps = append(apps, a)
	}
	used := map[string]int64{}
	for _, a := range apps {
		for _, sv := range a.Services {
			for _, v := range sv.OwnVolumes() {
				if v.Shared() || a.VolumeMove.Active() && a.VolumeMove.Service == sv.Name {
					used[a.VolumeName(sv.Name, v.Name)] = int64(v.SizeGB) << 30
				}
			}
		}
	}
	return used, nil
}

// limitSharedVolumes gives the volumes the size limits of their apps.
func (s *Server) limitSharedVolumes(ctx context.Context, c *sharedConn) error {
	if vols, err := c.store.Volumes(ctx); err != nil || len(vols) == 0 {
		return err
	}
	used, err := s.sharedVolumesUsed()
	if err != nil {
		return err
	}
	return c.store.Limit(ctx, used)
}

// deleteSharedVolume: DELETE /api/shared-storage/volumes/{name}: one that no
// app has (kept when its app or the volume was removed), with its data.
func (s *Server) deleteSharedVolume(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	_, c, err := s.sharedReady(ctx)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	vols, err := c.store.Volumes(ctx)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	i := slices.IndexFunc(vols, func(v sharedfs.Volume) bool { return v.Name == r.PathValue("name") && v.State != "deleting" })
	if i < 0 {
		httpErr(w, 404, sharedfs.ErrNoVolume)
		return
	}
	used, err := s.sharedVolumesUsed()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v := vols[i]
	if _, has := used[v.Label]; has {
		httpErr(w, 409, fmt.Errorf("volume %s belongs to an app (%s): remove it there", v.Name, v.Label))
		return
	}
	if err := s.deleteSharedVolumeID(vols[i].Name, vols[i].Label); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
