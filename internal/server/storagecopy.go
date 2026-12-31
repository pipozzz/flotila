package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// The files of shared storage are copied every hour to the bucket with the
// backups of the metadata (render.StorageCopy). JuiceFS writes a file's blocks
// before it records them, so the copy together with a backup of the metadata
// from before it is whole. What leaves the bucket stays in the copy for
// render.StorageCopyKeepDays, so older metadata still finds its blocks, and a
// bucket emptied by mistake does not empty the copy.
//
// A restore brings the blocks that are missing back into the bucket. No copy
// runs meanwhile, nor after a restore that failed: it would take the bucket
// with half of its files for the truth.

const (
	storageCopyLate = 3 * time.Hour
	storageCopySlow = 26 * time.Hour // one that runs this long after the last
)

func copiesFiles(rec *store.SharedStorage) bool { return rec.Backup != nil && rec.Backup.Files }

func storageCopyPrefix(rec *store.SharedStorage) string {
	return rec.Backup.Bucket + "/" + rec.Backup.Path + "-files/" + cmpOrStr(rec.FilesSetup, rec.Setup)
}

// storageCopyEnv configures rclone's remotes "files" and "copy".
func storageCopyEnv(rec *store.SharedStorage) map[string]string {
	env := map[string]string{"BUCKET": rec.Bucket, "COPY": storageCopyPrefix(rec)}
	for name, x := range map[string][4]string{
		"FILES": {s3Endpoint(rec.Endpoint, rec.Region), rec.Region, rec.AccessKey, rec.SecretKey},
		"COPY":  {s3Endpoint(rec.Backup.Endpoint, rec.Backup.Region), rec.Backup.Region, rec.BackupAccessKey, rec.BackupSecretKey},
	} {
		p := "RCLONE_CONFIG_" + name + "_"
		maps.Copy(env, map[string]string{p + "TYPE": "s3", p + "PROVIDER": "Other", p + "ENDPOINT": x[0], p + "REGION": cmpOrStr(x[1], "us-east-1"),
			p + "ACCESS_KEY_ID": x[2], p + "SECRET_ACCESS_KEY": x[3], p + "FORCE_PATH_STYLE": "true", p + "NO_CHECK_BUCKET": "true"})
	}
	return env
}

// putJobVar gives a platform job its variable, when it changed.
func (s *Server) putJobVar(id string, items map[string]string) error {
	cur, err := s.store.GetVar(render.SystemNamespace, store.EnvPath(id))
	if err != nil || maps.Equal(cur, items) {
		return err
	}
	return s.store.PutVar(render.SystemNamespace, store.EnvPath(id), items)
}

// syncStorageCopy keeps the hourly job in line with the setting, moves a
// restore on and records finished runs. Under the storage lease.
func (s *Server) syncStorageCopy(ctx context.Context, rec *store.SharedStorage, c *sharedConn) error {
	cr, err := s.store.GetStorageCopy()
	if err != nil {
		return err
	}
	if !copiesFiles(rec) {
		if cr.Index == 0 {
			return nil
		}
		return s.removeStorageCopy()
	}
	if cr.Index == 0 {
		cr.Since = time.Now().UTC()
	}
	if cr.Restoring() {
		return s.stepStorageRestore(ctx, rec, c, cr)
	}
	if err := s.recordStorageCopies(cr); err != nil {
		return err
	}
	if cr.Restore != nil && cr.Restore.Status == "failed" {
		return s.stopStorageCopy()
	}
	if err := s.putJobVar(render.StorageCopyJob, storageCopyEnv(rec)); err != nil {
		return err
	}
	job := render.Stamp(render.StorageCopy())
	live, _, err := s.nomad.Jobs().Info(render.StorageCopyJob, sysQ)
	if err == nil && (live.Stop == nil || !*live.Stop) && live.Meta[render.SpecMeta] == job.Meta[render.SpecMeta] {
		return nil
	} else if err != nil && !isNotFound(err) {
		return err
	}
	if _, _, err := s.nomad.Jobs().Register(job, sysW); err != nil {
		return fmt.Errorf("run %s: %w", render.StorageCopyJob, err)
	}
	if live == nil { // new: do not wait for the hour
		_, _, err = s.nomad.Jobs().PeriodicForce(render.StorageCopyJob, sysW)
	}
	return err
}

func (s *Server) stopStorageCopy() error {
	if _, _, err := s.nomad.Jobs().Info(render.StorageCopyJob, sysQ); isNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	return s.purgeWithRuns(render.StorageCopyJob, sysW)
}

// removeStorageCopy: copying is off. The copy itself stays.
func (s *Server) removeStorageCopy() error {
	if err := errors.Join(s.stopStorageCopy(), s.purgeJob(render.StorageRestoreJob, sysW),
		s.store.PutVar(render.SystemNamespace, store.EnvPath(render.StorageCopyJob), nil),
		s.store.PutVar(render.SystemNamespace, store.EnvPath(render.StorageRestoreJob), nil)); err != nil {
		return err
	}
	return s.store.DeleteStorageCopy()
}

func (s *Server) storageCopyRuns() ([]*api.JobListStub, error) {
	jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: render.StorageCopyJob + "/", AllowStale: true})
	jobs = slices.DeleteFunc(jobs, func(j *api.JobListStub) bool { return j.ParentID != render.StorageCopyJob })
	slices.SortFunc(jobs, func(a, b *api.JobListStub) int { return int(a.SubmitTime/1e9 - b.SubmitTime/1e9) })
	return jobs, err
}

// recordStorageCopies writes down the runs that ended since the last one known.
func (s *Server) recordStorageCopies(cr *store.StorageCopy) error {
	jobs, err := s.storageCopyRuns()
	if err != nil {
		return err
	}
	changed := cr.Index == 0
	for _, j := range jobs {
		started := time.Unix(0, j.SubmitTime).UTC()
		if j.Status != "dead" || cr.LastRun != nil && !started.After(cr.LastRun.Started) {
			continue
		}
		allocs, _, err := s.nomad.Jobs().Allocations(j.ID, true, sysQ)
		if err != nil {
			return err
		}
		run := &store.CopyRun{ID: j.ID, Started: started}
		if len(allocs) == 0 {
			run.Status, run.Finished, run.Error = "failed", started, "the copy was not placed on any node"
		} else {
			s.endCopyRun(run, slices.MaxFunc(allocs, func(a, b *api.AllocationListStub) int { return int(a.CreateIndex) - int(b.CreateIndex) }))
		}
		if cr.LastRun = run; run.Status == "succeeded" {
			cr.LastOK = run
		} else {
			slog.Warn("shared storage: copying the files failed", "run", run.ID, "err", run.Error)
		}
		changed = true
	}
	if !changed {
		return nil
	}
	if err := s.store.PutStorageCopy(cr); err != nil {
		return err
	}
	got, err := s.store.GetStorageCopy()
	if err == nil {
		cr.Index = got.Index
	}
	return err
}

// endCopyRun fills in how the run's allocation ended.
func (s *Server) endCopyRun(run *store.CopyRun, al *api.AllocationListStub) {
	run.Finished = time.Unix(0, al.ModifyTime).UTC()
	if al.ClientStatus != "complete" || failed(al) {
		run.Status, run.Error = "failed", s.taskError(al, render.StorageCopyTask, "the copy did not finish")
		// rclone says the same several times; its last line sums it up.
		if i := strings.LastIndex(run.Error, "NOTICE: Failed to "); i >= 0 {
			run.Error = run.Error[i+len("NOTICE: "):]
		}
		return
	}
	run.Status = "succeeded"
	out, _ := s.allocLogs(al, render.StorageCopyTask, "stdout")
	for _, l := range strings.Split(out, "\n") {
		if js, ok := strings.CutPrefix(strings.TrimSpace(l), render.RepoLine); ok {
			var n struct{ Count, Bytes int64 }
			if json.Unmarshal([]byte(js), &n) == nil {
				run.Files, run.Bytes = n.Count, n.Bytes
			}
		}
	}
}

// stepStorageRestore starts the restore's job once no copy runs, and records
// its end.
func (s *Server) stepStorageRestore(ctx context.Context, rec *store.SharedStorage, c *sharedConn, cr *store.StorageCopy) error {
	al, gone, err := s.oneShotResult(render.StorageRestoreJob, cr.Restore.ID)
	if err != nil {
		return err
	}
	if gone {
		if err := s.stopStorageCopy(); err != nil {
			return err
		}
		vols, err := c.store.Volumes(ctx)
		if err != nil {
			return err
		}
		env := storageCopyEnv(rec)
		var names []string
		for _, v := range vols {
			if v.State != "deleting" && sharedfs.ValidName(v.Name) {
				names = append(names, v.Name)
			}
		}
		env["VOLUMES"] = strings.Join(names, " ")
		if err := s.putJobVar(render.StorageRestoreJob, env); err != nil {
			return err
		}
		_, _, err = s.nomad.Jobs().Register(render.StorageCopyRestore(cr.Restore.ID), sysW)
		return err
	}
	if al == nil {
		return nil
	}
	s.endCopyRun(cr.Restore, al)
	if err := s.store.PutStorageCopy(cr); err != nil {
		return err
	}
	slog.Info("shared storage: restore of the files ended", "status", cr.Restore.Status, "files", cr.Restore.Files, "err", cr.Restore.Error)
	return s.store.PutVar(render.SystemNamespace, store.EnvPath(render.StorageRestoreJob), nil)
}

// filesMissing: the last copy found next to nothing in the bucket although the
// volumes hold data (held bytes). Sparse files make a volume look larger than
// its blocks, hence the wide margin.
func filesMissing(cr *store.StorageCopy, held int64) bool {
	return cr.LastOK != nil && cr.LastRun.Status == "succeeded" && held > 1<<20 && cr.LastOK.Bytes < held/20 &&
		(cr.Restore == nil || cr.Restore.Finished.Before(cr.LastOK.Started))
}

// storageCopyView is what GET /api/shared-storage says of the copy.
type storageCopyView struct {
	*store.StorageCopy
	Bucket   string `json:"bucket"` // with the prefix
	Running  bool   `json:"running"`
	KeepDays int    `json:"keep_days"`
}

func (s *Server) storageCopyView(rec *store.SharedStorage, held int64, warn problemFunc) *storageCopyView {
	if !copiesFiles(rec) {
		return nil
	}
	cr, err := s.store.GetStorageCopy()
	if err != nil {
		warn("copy", "the copy of the files: %v", err)
		return nil
	}
	v := &storageCopyView{StorageCopy: cr, Bucket: storageCopyPrefix(rec), KeepDays: render.StorageCopyKeepDays}
	jobs, err := s.storageCopyRuns()
	if err != nil {
		warn("copy", "the copy of the files: %v", err)
		return v
	}
	v.Running = slices.ContainsFunc(jobs, func(j *api.JobListStub) bool { return j.Status != "dead" })
	last := cr.Since
	if cr.LastOK != nil {
		last = cr.LastOK.Finished
	}
	switch {
	case cr.Restoring():
		warn("", "files are being restored from the copy")
	case cr.Restore != nil && cr.Restore.Status == "failed":
		warn("copy", "the restore of the files failed and copying is stopped until one succeeds: %s", cr.Restore.Error)
	case cr.LastRun != nil && cr.LastRun.Status == "failed":
		warn("copy", "the last copy of the files to the second bucket failed: %s", cr.LastRun.Error)
	case !v.Running && filesMissing(cr, held):
		warn("copy", "files are missing in the bucket: it holds %s, the volumes %s; restore them from the copy", humanBytes(cr.LastOK.Bytes), humanBytes(held))
	case !v.Running && !last.IsZero() && time.Since(last) > storageCopyLate, cr.LastOK != nil && time.Since(last) > storageCopySlow:
		warn("copy", "the files have not been copied to the second bucket since %s", last.Format(time.RFC3339))
	}
	return v
}

func (s *Server) storageWithCopy(w http.ResponseWriter) (*store.SharedStorage, *sharedConn, *store.StorageCopy) {
	rec, c, err := s.shared(true)
	switch {
	case err != nil:
		httpErr(w, 502, err)
	case rec == nil:
		httpErr(w, 404, errors.New("shared storage is not set up"))
	case !copiesFiles(rec):
		httpErr(w, 409, errors.New("the files are not copied (backup.files in PUT /api/shared-storage)"))
	default:
		cr, err := s.store.GetStorageCopy()
		if err != nil {
			httpErr(w, 502, err)
			return nil, nil, nil
		}
		if cr.Restoring() {
			httpErr(w, 409, errors.New("files are being restored from the copy"))
			return nil, nil, nil
		}
		return rec, c, cr
	}
	return nil, nil, nil
}

// POST /api/shared-storage/copy (admin): copy the files now.
func (s *Server) copySharedStorage(w http.ResponseWriter, r *http.Request) {
	rec, _, _ := s.storageWithCopy(w)
	if rec == nil {
		return
	}
	jobs, err := s.storageCopyRuns()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if slices.ContainsFunc(jobs, func(j *api.JobListStub) bool { return j.Status != "dead" }) {
		w.WriteHeader(202) // one runs already
		return
	}
	if _, _, err := s.nomad.Jobs().PeriodicForce(render.StorageCopyJob, sysW); isNotFound(err) {
		httpErr(w, 409, errors.New("copying is not running: it starts within a minute after it is turned on, and after a failed restore only once one succeeds"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(202)
}

// POST /api/shared-storage/copy/restore (admin): bring the files that are
// missing in the bucket back from the copy.
func (s *Server) restoreSharedStorage(w http.ResponseWriter, r *http.Request) {
	rec, c, cr := s.storageWithCopy(w)
	if rec == nil {
		return
	}
	if cr.LastOK == nil {
		httpErr(w, 409, errors.New("there is no finished copy to restore from"))
		return
	}
	if n, err := sharedVolumeCount(r.Context(), rec, c); err != nil {
		httpErr(w, 409, fmt.Errorf("it is not known which volumes there are; restore the metadata first: %w", err))
		return
	} else if n == 0 {
		httpErr(w, 409, errors.New("there are no shared volumes whose files could be restored; restore the metadata first"))
		return
	}
	cr.Restore = &store.CopyRun{ID: newRunID(), Status: "running", By: who(r).Name, Started: time.Now().UTC()}
	if err := s.store.PutStorageCopy(cr); err != nil {
		if errors.As(err, new(api.ErrCASConflict)) {
			httpErr(w, 409, errors.New("the copy's record changed meanwhile; try again"))
			return
		}
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared storage: restore of the files", "by", cr.Restore.By)
	w.WriteHeader(202) // the storage loop starts it
}
