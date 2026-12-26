package server

// Volume data in copies (app.PreviewData mode volumes): a preview or an
// environment copy can start an app's services with volumes from the
// source app's latest volume backup. The record is queued before the copy
// is created, so putApp creates the copy with those services held without
// instances (App.Filling); the preview-data loop then restores each
// service's newest snapshot into the copy's volumes, one service at a
// time with the normal volume restore job, and releases each service when
// its restore ends. A service without a usable snapshot, or whose restore
// fails, is released empty.

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// volumeDataGrace: how long a queued record waits for its copy app to be
// created before the loop takes it for a copy that failed.
const volumeDataGrace = 10 * time.Minute

// queueVolumeData records the volume fills of env (a copy of from), before
// the copy is made. Returned: one line per app, for the response.
func (s *Server) queueVolumeData(p *app.Project, data []app.PreviewData, from, env string) map[string]string {
	out := map[string]string{}
	now := time.Now().UTC()
	for _, d := range data {
		if d.Mode != app.PreviewDataVolume {
			continue
		}
		rec := &store.PreviewData{DB: app.MakeID(p.Name, env, d.App), Source: app.MakeID(p.Name, from, d.App), Mode: d.Mode,
			Status: "waiting", Started: now, MaxAge: int64(d.Age().Seconds())}
		src, err := s.store.Get(rec.Source)
		switch {
		case err != nil:
			rec.Status, rec.Reason = "failed", fmt.Sprintf("no app %s in %s", d.App, from)
		case src.Backup == nil || src.Backup.Kind != app.BackupVolumes:
			rec.Status, rec.Reason = "failed", fmt.Sprintf("app %s has no volume backups (backup kind volumes)", d.App)
		default:
			for _, sv := range src.Services {
				if len(sv.OwnVolumes()) == 0 { // shared ones fill with their owner
					continue
				}
				if slices.Contains(d.SkipServices, sv.Name) {
					rec.Skipped = append(rec.Skipped, sv.Name+": skipped")
					continue
				}
				rec.Services = append(rec.Services, sv.Name)
			}
			if len(rec.Services) == 0 {
				rec.Status, rec.Reason = "done", "no service with volumes to fill"
			}
		}
		if rec.Status != "waiting" {
			rec.Finished = now
		}
		if old, err := s.store.GetPreviewData(rec.DB); err == nil {
			s.store.DeletePreviewData(old.DB)
		}
		if err := s.store.PutPreviewData(rec); err != nil {
			out[d.App] = "error: " + err.Error()
			continue
		}
		out[d.App] = rec.Status
		slog.Info("volume data queued", "app", rec.DB, "services", rec.Services, "status", rec.Status, "reason", rec.Reason)
	}
	return out
}

// volumeDataHold: the services a new app starts held (a copy whose
// volumes are about to be filled).
func (s *Server) volumeDataHold(a *app.App) []string {
	rec, err := s.store.GetPreviewData(a.ID)
	if err != nil || rec.Mode != app.PreviewDataVolume || !rec.Active() {
		return nil
	}
	var out []string
	for _, sv := range rec.Services {
		if a.Service(sv) != nil {
			out = append(out, sv)
		}
	}
	return out
}

// releaseFilling starts services of the copy held for their data.
func (s *Server) releaseFilling(id string, services ...string) {
	a, err := s.store.Get(id)
	if err != nil {
		return
	}
	n := len(a.Filling)
	a.Filling = slices.DeleteFunc(a.Filling, func(sv string) bool { return len(services) == 0 || slices.Contains(services, sv) })
	if len(a.Filling) == n {
		return
	}
	if len(a.Filling) == 0 {
		a.Filling = nil
	}
	if err := s.store.Put(a); err != nil {
		slog.Warn("volume data: release", "app", id, "err", err)
		return
	}
	if _, err := s.registerApp(a); err != nil {
		slog.Warn("volume data: start the services", "app", id, "err", err)
	}
}

// stepVolumeData advances one volume fill; safe to repeat.
func (s *Server) stepVolumeData(rec *store.PreviewData) {
	now := time.Now().UTC()
	finish := func(status, reason string) {
		rec.Status, rec.Reason, rec.Finished = status, reason, now
		rec.Service, rec.RestoreID = "", ""
		s.releaseFilling(rec.DB) // whatever is still held starts (empty)
		slog.Info("volume data: "+status, "app", rec.DB, "reason", reason, "filled", rec.Filled, "skipped", rec.Skipped)
	}
	done := func() {
		if len(rec.Filled) == 0 && len(rec.Skipped) > 0 && rec.Reason == "" {
			finish("failed", "no service was filled")
			return
		}
		finish("done", "")
	}
	if now.After(rec.Started.Add(previewDataLimit)) {
		finish("failed", "not done within "+previewDataLimit.String())
		return
	}
	a, err := s.store.Get(rec.DB)
	if errors.Is(err, store.ErrNotFound) {
		if now.After(rec.Started.Add(volumeDataGrace)) {
			finish("failed", "the app "+rec.DB+" was not created")
		}
		return
	} else if err != nil {
		return
	}
	late := now.After(rec.Started.Add(previewDataWait))
	switch rec.Status {
	case "waiting":
		// The copy's volumes exist once putApp made them.
		if _, err := s.volumeLocs(a); err != nil {
			rec.Reason = err.Error()
			if late {
				finish("failed", rec.Reason)
			}
			return
		}
		snaps, _, err := s.listSnapshots(rec.Source)
		if err != nil {
			rec.Reason = "listing backups: " + err.Error()
			if late || strings.Contains(err.Error(), "specify repository location") {
				finish("failed", rec.Reason)
			}
			return
		}
		rec.Reason, rec.Snapshots, rec.Size = "", map[string]string{}, 0
		maxAge := time.Duration(rec.MaxAge) * time.Second
		var keep []string
		for _, sv := range rec.Services {
			i := slices.IndexFunc(snaps, func(sn snapshot) bool { return sn.Service == sv }) // newest first
			switch {
			case i < 0:
				rec.Skipped = append(rec.Skipped, sv+": no backup yet")
			case time.Since(snaps[i].Time) > maxAge:
				rec.Skipped = append(rec.Skipped, fmt.Sprintf("%s: the newest backup is from %s, older than %s", sv, snaps[i].Time.UTC().Format(time.RFC3339), maxAge))
			default:
				keep = append(keep, sv)
				rec.Snapshots[sv] = snaps[i].ID
				rec.Size += snaps[i].Size
				continue
			}
			s.releaseFilling(rec.DB, sv)
		}
		rec.Services = keep
		if len(keep) == 0 {
			done()
			return
		}
		rec.Status = "restoring"
		s.startVolumeFill(a, rec, late, finish)
	case "restoring":
		if rec.RestoreID == "" { // the last start failed: again
			s.startVolumeFill(a, rec, late, finish)
			return
		}
		v, _ := s.restoreState(a.ID)
		if v == nil || v.ID != rec.RestoreID {
			return
		}
		switch v.Status {
		case "succeeded":
			rec.Filled = append(rec.Filled, rec.Service)
		case "failed":
			rec.Skipped = append(rec.Skipped, rec.Service+": the restore failed (the app's Backups tab has its log)")
		default:
			return
		}
		s.releaseFilling(rec.DB, rec.Service)
		rec.Services = slices.DeleteFunc(rec.Services, func(sv string) bool { return sv == rec.Service })
		rec.Service, rec.RestoreID = "", ""
		if len(rec.Services) == 0 {
			done()
			return
		}
		s.startVolumeFill(a, rec, late, finish)
	}
}

// startVolumeFill starts the restore of the next service's snapshot into
// the copy's volumes (the service is held, so nothing writes to them).
func (s *Server) startVolumeFill(a *app.App, rec *store.PreviewData, late bool, finish func(status, reason string)) {
	sv := rec.Services[0]
	if cur, _ := s.restoreState(a.ID); cur != nil && (cur.Status == "running" || cur.Status == "queued") {
		return // a restore of this app still runs
	}
	locs, err := s.volumeLocs(a)
	if err != nil {
		rec.Reason = err.Error()
		if late {
			finish("failed", rec.Reason)
		}
		return
	}
	if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+render.RestoreJobID(a.ID), map[string]string{"SOURCE": "-"}); err != nil {
		rec.Reason = err.Error()
		return
	}
	id := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.VolumeRestoreJob(a, id, rec.Snapshots[sv], sv, locs), sysW); err != nil {
		rec.Reason = "starting the restore: " + err.Error()
		if late {
			finish("failed", rec.Reason)
		}
		return
	}
	rec.Service, rec.RestoreID, rec.Reason = sv, id, ""
	s.resetBackupStats(a.ID, "restore")
	slog.Info("volume data: restoring", "app", a.ID, "service", sv, "snapshot", rec.Snapshots[sv])
}
