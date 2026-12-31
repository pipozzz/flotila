package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// The metadata database from its backup. A restored database is a new setup:
// Patroni starts it under another name, so nothing of the old one (its
// members, its log) can mix in, and it backs up to a place of its own. The
// servers see the new setup in their document, put the old data aside, and one
// of them restores the backups of the setup before. After that the control
// plane ends all mounts (sharedfs.Store.Restored), brings back files the older
// metadata needs, and starts the apps again.

const storageRestoreFor = 30 * time.Minute

// POST /api/shared-storage/restore (admin) {"time":""}: RFC 3339, "" the
// latest state in the backup.
func (s *Server) restoreStorageMetadata(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Time string `json:"time"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	rec, conn := s.managedStorage(w)
	if rec == nil {
		return
	}
	now := time.Now().UTC()
	var to time.Time
	if b.Time != "" {
		var err error
		if to, err = time.Parse(time.RFC3339, b.Time); err != nil || to.After(now) {
			httpErr(w, 422, errors.New("time: a moment in the past, like 2026-01-02T15:04:05Z"))
			return
		}
	}
	switch {
	case rec.Backup == nil:
		httpErr(w, 409, errors.New("the metadata has no backup"))
		return
	case len(rec.Hosts) == 0:
		httpErr(w, 409, errors.New("add a database server first: the backup is restored on it"))
		return
	}
	reports, err := s.store.StorageReports()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	backed := false
	for _, h := range rec.Hosts {
		p := reports[h.Name]
		backed = backed || p["backup"] != ""
		if v := releaseVersion(); v != "" && p != nil && p["version"] != v { // its script may not know restores
			httpErr(w, 409, fmt.Errorf("%s still gets the script of flotila %s; try again in a few minutes", h.Name, v))
			return
		}
	}
	from := rec.Setup
	if last := rec.Restore; last != nil && (rec.Restoring() || b.Time != "" && to.Before(last.Started)) {
		from = last.From // of its own there are none, or none that old
	}
	if from == rec.Setup {
		// What works is put aside only for something to restore.
		if n, err := sharedVolumeCount(r.Context(), rec, conn); err == nil && n > 0 && !backed {
			httpErr(w, 409, errors.New("no backup of the metadata is known yet: back it up first"))
			return
		}
	}
	next := *rec
	next.Setup, next.FilesSetup = store.NewPassword()[:8], cmpOrStr(rec.FilesSetup, rec.Setup)
	next.Restore = &store.StorageRestore{From: from, To: to.UTC(), Status: "running", By: who(r).Name, Started: now}
	next.ChangedBy, next.ChangedAt = who(r).Name, now
	if err := s.store.PutSharedStorage(&next); err != nil {
		httpErr(w, 409, fmt.Errorf("the shared storage setting changed meanwhile; try again: %w", err))
		return
	}
	s.shared(true)
	slog.Info("shared storage: restore of the metadata", "from", next.Restore.From, "to", b.Time, "by", who(r).Name)
	if err := s.syncStorageServers(&next, now); err != nil {
		httpErr(w, 502, err) // the storage loop tries again
		return
	}
	w.WriteHeader(202)
}

// finishStorageRestore: once the restored database is there, the nodes, the
// files and the apps. An error: not yet.
func (s *Server) finishStorageRestore(ctx context.Context, rec *store.SharedStorage, c *sharedConn, now time.Time) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.primary.Await(wait); err != nil {
		return err
	}
	if err := c.init(ctx, rec); err != nil {
		return err
	}
	if err := s.syncStorageNodes(ctx, rec, c); err != nil {
		return err
	}
	if copiesFiles(rec) {
		cr, err := s.store.GetStorageCopy()
		if err != nil {
			return err
		}
		if cr.LastOK != nil && !cr.Restoring() && (cr.Restore == nil || cr.Restore.Started.Before(rec.Restore.Started)) {
			cr.Restore = &store.CopyRun{ID: newRunID(), Status: "running", By: rec.Restore.By, Started: now}
			if err := s.store.PutStorageCopy(cr); err != nil {
				return err
			}
		}
	}
	if err := s.restartSharedApps(ctx); err != nil {
		return err
	}
	next, done := *rec, *rec.Restore
	done.Status, done.Finished = "succeeded", now
	next.Restore, next.Used = &done, rec.Setup
	if err := s.store.PutSharedStorage(&next); err != nil {
		return err
	}
	slog.Info("shared storage: the metadata is restored", "from", done.From)
	return nil
}

// restartSharedApps replaces the instances with shared volumes: their mounts
// ended with the database they belonged to.
func (s *Server) restartSharedApps(ctx context.Context) error {
	ids, err := s.store.List()
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		a, err := s.store.Get(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		groups := map[string]bool{}
		for _, sv := range a.Services {
			if slices.ContainsFunc(sv.Volumes, func(v app.Volume) bool { return v.Storage == app.StorageShared }) {
				groups[sv.Name] = true
			}
		}
		if len(groups) == 0 {
			continue
		}
		q := (&api.QueryOptions{}).WithContext(ctx)
		allocs, _, err := s.nomad.Jobs().Allocations(id, false, q)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		stopped := 0
		for _, al := range allocs {
			if groups[al.TaskGroup] && al.DesiredStatus == "run" && (al.ClientStatus == "running" || al.ClientStatus == "pending") {
				if _, err := s.nomad.Allocations().Stop(&api.Allocation{ID: al.ID, NodeID: al.NodeID, Namespace: al.Namespace}, q); err != nil {
					errs = append(errs, err)
				}
				stopped++
			}
		}
		if stopped == 0 { // failed meanwhile: do not wait for the next try
			if _, _, err := s.nomad.Jobs().EvaluateWithOpts(id, api.EvalOptions{ForceReschedule: true}, nil); err != nil && !isNotFound(err) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
