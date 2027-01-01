package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// The second backup repository: one per cluster, set by an admin, kept in
// flotila/backup-copy (the control plane's own variables). A database
// with backup.copy stores each backup there too; the keys are copied as
// COPY_* into the variable of each job that needs them (the backup job,
// a listing of the copy, a restore from it), since a job reads only its
// own variables.

const backupCopyPath = "flotila/backup-copy"

// backupCopyView is GET /api/backups/copy; the secrets are never returned.
type backupCopyView struct {
	Configured  bool     `json:"configured"`
	Repository  string   `json:"repository,omitempty"`
	AccessKeyID string   `json:"access_key_id,omitempty"`
	Region      string   `json:"region,omitempty"`
	Databases   []string `json:"addons"` // databases that copy to it
}

// backupCopyReq is PUT /api/backups/copy: omitted secrets keep the stored
// ones; an empty repository removes the configuration.
type backupCopyReq struct {
	Repository      string  `json:"repository"`
	Password        *string `json:"password"`
	AccessKeyID     string  `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
	Region          string  `json:"region"`
}

// copyKeys are the second repository's keys as the jobs read them (nil
// when none is configured).
func (s *Server) copyKeys() (map[string]string, error) {
	v, err := s.store.GetVar("default", backupCopyPath)
	if err != nil || v["repository"] == "" {
		return nil, err
	}
	keys := map[string]string{"COPY_RESTIC_REPOSITORY": v["repository"], "COPY_RESTIC_PASSWORD": v["password"]}
	for k, env := range map[string]string{"access_key_id": "COPY_AWS_ACCESS_KEY_ID", "secret_access_key": "COPY_AWS_SECRET_ACCESS_KEY", "region": "COPY_AWS_DEFAULT_REGION"} {
		if v[k] != "" {
			keys[env] = v[k]
		}
	}
	return keys, nil
}

// copyingDBs lists the databases whose backups go to the second repository.
func (s *Server) copyingDBs() ([]string, error) {
	names, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range names {
		if d, err := s.store.GetDB(n); err == nil && d.Backup != nil && d.Backup.Copy {
			out = append(out, d.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Server) getBackupCopy(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.GetVar("default", backupCopyPath)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	dbs, err := s.copyingDBs()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, backupCopyView{Configured: v["repository"] != "", Repository: v["repository"], AccessKeyID: v["access_key_id"], Region: v["region"], Databases: dbs})
}

func (s *Server) putBackupCopy(w http.ResponseWriter, r *http.Request) {
	var req backupCopyReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	old, err := s.store.GetVar("default", backupCopyPath)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	dbs, err := s.copyingDBs()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	req.Repository = strings.TrimSpace(req.Repository)
	if req.Repository != old["repository"] || (req.Password != nil && *req.Password != old["password"]) {
		if err := s.copyRotating(); err != nil {
			httpErr(w, 409, err)
			return
		}
	}
	if req.Repository == "" {
		if len(dbs) > 0 {
			httpErr(w, 409, fmt.Errorf("databases copy their backups to it: %s; turn their copy off first", strings.Join(dbs, ", ")))
			return
		}
		if err := s.store.PutVar("default", backupCopyPath, nil); err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.syncRepoCheck(render.RepoCopy); err != nil {
			slog.Warn("backup copy: check job", "err", err)
		}
		writeJSON(w, backupCopyView{Databases: []string{}})
		return
	}
	v := map[string]string{"repository": req.Repository, "access_key_id": strings.TrimSpace(req.AccessKeyID), "region": strings.TrimSpace(req.Region),
		"password": old["password"], "secret_access_key": old["secret_access_key"]}
	if req.Password != nil {
		v["password"] = *req.Password
	}
	if req.SecretAccessKey != nil {
		v["secret_access_key"] = *req.SecretAccessKey
	}
	if v["access_key_id"] == "" {
		v["secret_access_key"] = ""
	}
	var errs []string
	if strings.ContainsAny(req.Repository, " \n\"'`$\\") || len(req.Repository) > 500 {
		errs = append(errs, "repository: a restic repository like s3:https://s3.example.com/bucket/flotila, b2:bucket:path or rest:https://host/repo")
	}
	if !s3HasBucket(req.Repository) {
		errs = append(errs, errNoBucket.Error())
	}
	if v["password"] == "" {
		errs = append(errs, "password: the repository's encryption password")
	}
	if v["access_key_id"] != "" && v["secret_access_key"] == "" {
		errs = append(errs, "secret_access_key: needed with access_key_id")
	}
	if len(errs) > 0 {
		httpErr(w, 422, errors.New(strings.Join(errs, "; ")))
		return
	}
	for k, x := range v {
		if x == "" {
			delete(v, k)
		}
	}
	if err := s.store.PutVar("default", backupCopyPath, v); err != nil {
		httpErr(w, 500, err)
		return
	}
	// The databases that copy get the new keys in their backup jobs.
	for _, id := range dbs {
		if d, err := s.store.GetDB(id); err == nil && !s.dbArchived(d) { // an archive stopped its jobs
			if err := s.syncDBBackup(d); err != nil {
				httpErr(w, 502, fmt.Errorf("%s: %w", id, err))
				return
			}
		}
	}
	if err := s.syncRepoCheck(render.RepoCopy); err != nil { // the loop tries again
		slog.Warn("backup copy: check job", "err", err)
	}
	writeJSON(w, backupCopyView{Configured: true, Repository: v["repository"], AccessKeyID: v["access_key_id"], Region: v["region"], Databases: dbs})
}

// withCopyKeys adds the second repository's keys to a job's variable.
func (s *Server) withCopyKeys(vars map[string]string) (map[string]string, error) {
	keys, err := s.copyKeys()
	if err != nil {
		return nil, err
	}
	if keys == nil {
		return nil, errors.New("no second backup repository is configured (Backups settings)")
	}
	out := map[string]string{}
	for k, v := range vars {
		out[k] = v
	}
	for k, v := range keys {
		out[k] = v
	}
	return out, nil
}

// copySnapshots lists a database's snapshots in the second repository.
func (s *Server) copySnapshots(w http.ResponseWriter, name string) {
	snaps, code, err := s.listCopySnapshots(name, name, render.PreRestoreTag(name))
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, s.withPins(name, "copy", snaps))
}

// listCopySnapshots runs the listing of the second repository; code is
// the HTTP status for err.
func (s *Server) listCopySnapshots(name string, tags ...string) ([]snapshot, int, error) {
	vars, err := s.withCopyKeys(nil)
	if err != nil {
		return nil, 409, err
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.CopySnapshotsJobID(name)), vars); err != nil {
		return nil, 500, err
	}
	return s.listSnapshotsJob(render.CopySnapshotsJobID(name), func(req string) *api.Job { return render.CopySnapshotsJob(name, req, tags...) })
}
