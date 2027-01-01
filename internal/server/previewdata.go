package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Preview data (app.PreviewData): a preview's databases start as copies
// without data. For a database with mode backup or seed, opening the
// preview leaves a record (store.PreviewData) that a loop advances under a
// lease: wait for the database to be healthy, then restore the source
// database's latest backup (the normal restore job) or start the seed
// command as a one-off run of the preview's app, and follow it to done or
// failed. Closing the preview deletes the database, and the loop then
// drops its record.

const (
	previewDataWait  = 20 * time.Minute // for the database (and the seed app's image)
	previewDataLimit = 2 * time.Hour    // for the whole fill
	previewDataLease = 2 * time.Minute
)

// queuePreviewData records the fills of a new preview environment env,
// copied from from. Returned: one line per database, for the webhook's
// response.
func (s *Server) queuePreviewData(p *app.Project, from, env string) map[string]string {
	if p.Previews == nil {
		return nil
	}
	return s.queueEnvData(p, p.Previews.Data, from, env)
}

// queueEnvData records fills for the databases of env (a copy of from)
// as data says (previews, ephemeral environments).
func (s *Server) queueEnvData(p *app.Project, data []app.PreviewData, from, env string) map[string]string {
	out := map[string]string{}
	now := time.Now().UTC()
	for _, d := range data {
		if d.Mode == "" || d.Mode == app.PreviewDataEmpty || d.Mode == app.PreviewDataVolume {
			continue // volumes: queueVolumeData, before the copy
		}
		rec := &store.PreviewData{DB: app.MakeID(p.Name, env, d.DB), Source: app.MakeID(p.Name, from, d.DB), Mode: d.Mode,
			Status: "waiting", Started: now, MaxAge: int64(d.Age().Seconds())}
		if d.Mode == app.PreviewDataSeed {
			rec.App, rec.Command = app.MakeID(p.Name, env, d.App), d.Command
		}
		src, err := s.store.GetDB(rec.Source)
		switch {
		case err != nil:
			rec.Status, rec.Reason = "failed", fmt.Sprintf("no database %s in %s", d.DB, from)
		case d.Mode == app.PreviewDataBackup && app.Kinds[src.Kind].NoBackup:
			rec.Status, rec.Reason = "failed", src.Kind+" has no backups"
		}
		if rec.Status == "failed" {
			rec.Finished = now
		}
		if old, err := s.store.GetPreviewData(rec.DB); err == nil { // an earlier preview with this number
			s.store.DeletePreviewData(old.DB)
		}
		if err := s.store.PutPreviewData(rec); err != nil {
			out[d.DB] = "error: " + err.Error()
			continue
		}
		out[d.DB] = rec.Status
		slog.Info("preview data queued", "db", rec.DB, "mode", rec.Mode, "status", rec.Status, "reason", rec.Reason)
	}
	return out
}

// PreviewData advances the fills every interval until ctx ends.
func (s *Server) PreviewData(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("preview-data", func() { s.previewDataOnce() })
		}
	}
}

func (s *Server) previewDataOnce() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListPreviewData()
	if err != nil {
		slog.Warn("preview data: list", "err", err)
		return
	}
	now := time.Now().UTC()
	for _, n := range names {
		rec, err := s.store.GetPreviewData(n)
		if err != nil {
			continue
		}
		if rec.Mode == app.PreviewDataVolume {
			// The copy app (created just after the record was queued).
			if _, err := s.store.Get(rec.DB); errors.Is(err, store.ErrNotFound) && (!rec.Active() || now.After(rec.Started.Add(volumeDataGrace))) {
				s.store.DeletePreviewData(rec.DB) // the preview was closed
				continue
			}
		} else if _, err := s.store.GetDB(rec.DB); errors.Is(err, store.ErrNotFound) {
			s.store.DeletePreviewData(rec.DB) // the preview was closed
			continue
		}
		if !rec.Active() || (rec.Owner != replicaID && now.Before(rec.LeaseUntil)) {
			continue
		}
		rec.Owner, rec.LeaseUntil = replicaID, now.Add(previewDataLease)
		if err := s.store.PutPreviewData(rec); err != nil {
			continue // another replica took it
		}
		if rec.Mode == app.PreviewDataVolume {
			s.stepVolumeData(rec)
		} else {
			s.stepPreviewData(rec)
		}
		rec.LeaseUntil = time.Time{}
		if err := s.store.PutPreviewData(rec); err != nil {
			slog.Info("preview data: state not written", "db", n, "err", err)
		}
	}
}

// stepPreviewData advances one fill; safe to repeat.
func (s *Server) stepPreviewData(rec *store.PreviewData) {
	now := time.Now().UTC()
	finish := func(status, reason string) {
		rec.Status, rec.Reason, rec.Finished = status, reason, now
		slog.Info("preview data: "+status, "db", rec.DB, "mode", rec.Mode, "reason", reason)
	}
	if now.After(rec.Started.Add(previewDataLimit)) {
		finish("failed", "not done within "+previewDataLimit.String())
		return
	}
	switch rec.Status {
	case "waiting":
		late := now.After(rec.Started.Add(previewDataWait))
		if !s.dbHealthy(rec.DB) {
			if late {
				finish("failed", "the database was not healthy within "+previewDataWait.String())
			}
			return
		}
		if rec.Mode == app.PreviewDataBackup {
			s.previewRestore(rec, late, finish)
		} else {
			s.previewSeed(rec, late, finish)
		}
	case "restoring":
		v, _ := s.restoreState(rec.DB)
		if v == nil || v.ID != rec.RestoreID {
			return
		}
		switch v.Status {
		case "succeeded", "failed":
			// The source's masking rules run before it counts as done
			// (after a failure too: what it wrote is real data).
			rec.Status, rec.Reason = "masking", v.Status
		}
		if rec.Status == "masking" {
			s.maskStep(rec, finish)
		}
	case "masking":
		s.maskStep(rec, finish)
	case "seeding":
		j, err := s.runJob(rec.App, rec.Run)
		if errors.Is(err, store.ErrNotFound) {
			finish("failed", "the seed run "+rec.Run+" is gone")
			return
		} else if err != nil {
			return
		}
		switch v := s.runState(j); v.Status {
		case "succeeded":
			finish("done", "")
		case "failed", "stopped":
			why := "the seed run " + rec.Run + " " + v.Status
			if v.ExitCode != nil {
				why += fmt.Sprintf(" (exit code %d)", *v.ExitCode)
			}
			if out := s.runOutput(v.Alloc); out != "" {
				why += ": " + out
			}
			finish("failed", why)
		}
	}
}

// maskStep runs the source's masking rules on the copy; rec.Reason holds
// how the restore ended. The lease covers the longest masking.
func (s *Server) maskStep(rec *store.PreviewData, finish func(status, reason string)) {
	restored := rec.Reason
	rec.LeaseUntil = time.Now().UTC().Add(maskLease)
	if err := s.store.PutPreviewData(rec); err != nil {
		return // another replica has it
	}
	n, err := s.maskCopy(rec)
	switch {
	case err != nil:
		finish("failed", "masking failed: "+firstLine(err.Error()))
	case restored == "failed":
		rec.Masked = n
		finish("failed", "the restore failed (the database's Backups tab has its log)")
	default:
		rec.Masked = n
		finish("done", "")
	}
}

// previewRestore restores the source's newest backup into the preview
// database.
func (s *Server) previewRestore(rec *store.PreviewData, late bool, finish func(status, reason string)) {
	d, err := s.store.GetDB(rec.DB)
	if err != nil {
		return
	}
	snaps, _, err := s.listSnapshots(rec.Source)
	if err != nil {
		// A prune holding the repository's lock passes: try again.
		rec.Reason = "listing backups: " + err.Error()
		if strings.Contains(err.Error(), "specify repository location") {
			finish("failed", "no backup repository is configured, so there is no backup of "+rec.Source)
			return
		}
		if late {
			finish("failed", rec.Reason)
		}
		return
	}
	if len(snaps) == 0 {
		finish("failed", "no backup of "+rec.Source+" yet")
		return
	}
	newest := snaps[0]
	if age := time.Since(newest.Time); age > time.Duration(rec.MaxAge)*time.Second {
		finish("failed", fmt.Sprintf("the newest backup of %s is from %s, older than %s", rec.Source,
			newest.Time.UTC().Format(time.RFC3339), time.Duration(rec.MaxAge)*time.Second))
		return
	}
	if cur, _ := s.restoreState(rec.DB); cur != nil && (cur.Status == "running" || cur.Status == "queued") {
		return
	}
	pw, err := s.store.DBPassword(rec.DB)
	if err != nil {
		return
	}
	// A masked copy takes the main database only (the rules are its).
	src, err := s.store.GetDB(rec.Source)
	if err != nil {
		return
	}
	id, _, err := s.beginRestore(rec.DB, newest.ID, map[string]string{"PASSWORD": pw},
		func(id string) *api.Job { return render.RestoreJob(d, id, newest.ID, len(src.Masking) > 0, false) })
	if err != nil {
		rec.Reason = "starting the restore: " + err.Error()
		if late {
			finish("failed", rec.Reason)
		}
		return
	}
	rec.Status, rec.Reason, rec.RestoreID = "restoring", "", id
	rec.Snapshot, rec.SnapshotTime = newest.ShortID, newest.Time.UTC()
}

// previewSeed starts the seed command as a one-off run of the preview's
// app, once the app has an image (a git app's first build may still run).
func (s *Server) previewSeed(rec *store.PreviewData, late bool, finish func(status, reason string)) {
	a, err := s.store.Get(rec.App)
	if errors.Is(err, store.ErrNotFound) {
		finish("failed", "no app "+rec.App+" in the preview")
		return
	} else if err != nil {
		return
	}
	if a.Image == "" {
		rec.Reason = "waiting for the app's first build"
		if late {
			finish("failed", "the app had no image within "+previewDataWait.String())
		}
		return
	}
	body, _ := json.Marshal(map[string]any{"command": rec.Command})
	id := worker("preview-data:"+rec.DB, "preview", []string{a.Project})
	req := httptest.NewRequest(http.MethodPost, "/api/apps/"+a.ID+"/runs", strings.NewReader(string(body)))
	req = req.WithContext(context.WithValue(context.Background(), idKey{}, id))
	req.SetPathValue("name", a.ID)
	w := httptest.NewRecorder()
	s.startRun(w, req)
	if w.Code >= 300 {
		rec.Reason = "starting the seed run: " + strings.TrimSpace(w.Body.String())
		if w.Code != http.StatusConflict || late { // 409: too many active runs; try again
			finish("failed", rec.Reason)
		}
		return
	}
	var v runView
	json.Unmarshal(w.Body.Bytes(), &v)
	rec.Status, rec.Reason, rec.Run = "seeding", "", v.ID
}

// previewDataView is a record as the API shows it.
type previewDataView struct {
	DB           string    `json:"addon"`
	Source       string    `json:"source"`
	Mode         string    `json:"mode"`
	Status       string    `json:"status"`
	Reason       string    `json:"reason,omitempty"`
	Started      time.Time `json:"started"`
	Finished     time.Time `json:"finished,omitzero"`
	Snapshot     string    `json:"snapshot,omitempty"`
	SnapshotTime time.Time `json:"snapshot_time,omitzero"`
	App          string    `json:"app,omitempty"`
	Command      []string  `json:"command,omitempty"`
	Run          string    `json:"run,omitempty"`
	Masked       int       `json:"masked,omitempty"` // masking rules of the source that ran
	Clone        bool      `json:"clone,omitempty"`  // a restore with mask
	// Mode volumes: services left, the one being restored, filled and
	// skipped ones, and the snapshots' size.
	Services []string `json:"services,omitempty"`
	Service  string   `json:"service,omitempty"`
	Filled   []string `json:"filled,omitempty"`
	Skipped  []string `json:"skipped,omitempty"`
	Size     int64    `json:"size,omitempty"`
}

func viewPreviewData(rec *store.PreviewData) previewDataView {
	return previewDataView{DB: rec.DB, Source: rec.Source, Mode: rec.Mode, Status: rec.Status, Reason: rec.Reason,
		Started: rec.Started, Finished: rec.Finished, Snapshot: rec.Snapshot, SnapshotTime: rec.SnapshotTime,
		App: rec.App, Command: rec.Command, Run: rec.Run,
		Masked: rec.Masked, Clone: rec.Clone,
		Services: rec.Services, Service: rec.Service, Filled: rec.Filled, Skipped: rec.Skipped, Size: rec.Size}
}

// getAppPreviewData: GET /api/apps/{name}/preview-data, how a copy's
// volumes were filled ({} when they were not).
func (s *Server) getAppPreviewData(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.loadApp(w, r.PathValue("name")); !ok {
		return
	}
	rec, err := s.store.GetPreviewData(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) || err == nil && rec.Mode != app.PreviewDataVolume {
		writeJSON(w, map[string]any{})
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewPreviewData(rec))
}

// getPreviewData: GET /api/addons/{name}/preview-data, how a preview
// database was filled ({} when it was not).
func (s *Server) getPreviewData(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.loadDB(w, r.PathValue("name")); !ok {
		return
	}
	rec, err := s.store.GetPreviewData(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, map[string]any{})
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewPreviewData(rec))
}

// runOutput is the end of a run's stderr (else stdout), for a reason.
func (s *Server) runOutput(allocID string) string {
	if allocID == "" {
		return ""
	}
	al, _, err := s.nomad.Allocations().Info(allocID, nil)
	if err != nil {
		return ""
	}
	for _, typ := range []string{"stderr", "stdout"} {
		rc, err := s.nomad.AllocFS().Cat(al, "alloc/logs/app."+typ+".0", nil)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, 64<<10))
		rc.Close()
		if out := lastLines(string(b), 3); out != "" && !strings.HasPrefix(out, "stat ") {
			return out
		}
	}
	return ""
}
