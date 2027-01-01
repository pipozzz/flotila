package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// Updating the packages of shared storage's database servers, one server at a
// time: a standby updates itself (storage-server.sh, upgrade) and restarts its
// database or machine; when it follows again the next one is due, the primary
// last, after a standby took over from it. Whatever goes wrong stops the
// update, with one updated server at most behind.

// How long a server may take, and a standby to catch up.
const storageUpdateFor = 30 * time.Minute

// storageUpdateStep is what an update does next: nothing (all empty) while it
// waits.
type storageUpdateStep struct {
	start    string // ask this server
	done     string // this one has finished
	switchTo string // make this one the primary
	finished bool
	fail     string
}

func nextStorageUpdate(rec *store.SharedStorage, reports map[string]map[string]string, members []sharedfs.Member, now time.Time) (st storageUpdateStep) {
	u := rec.Update
	late := now.Sub(u.Since) > storageUpdateFor
	leader, standby := "", ""
	streams := map[string]bool{}
	for _, m := range members {
		switch {
		case m.Role == "leader" && m.State == "running":
			leader = m.Name
		case m.State == "streaming":
			streams[m.Name] = true
			if m.Role == "sync_standby" {
				standby = m.Name
			}
		}
	}
	if rec.Restoring() {
		st.fail = "a restore of the metadata was started"
		return st
	}
	if u.Now != "" {
		r := reports[u.Now]
		switch {
		case !slices.ContainsFunc(rec.Hosts, func(h store.StorageHost) bool { return h.Name == u.Now }):
			st.fail = u.Now + " was removed"
		case r["update_tried"] == u.ID && r["update_error"] != "":
			st.fail = u.Now + ": " + r["update_error"]
		case r["updated"] == u.ID && (streams[u.Now] || leader == u.Now):
			st.done = u.Now
		case late:
			st.fail = fmt.Sprintf("%s did not come back as a standby within %d minutes", u.Now, int(storageUpdateFor.Minutes()))
		}
		return st
	}
	left := false
	for _, h := range rec.Hosts {
		if slices.Contains(u.Done, h.Name) {
			continue
		}
		left = true
		if h.Name != leader && leader != "" && streams[h.Name] {
			st.start = h.Name
			return st
		}
	}
	switch {
	case !left:
		st.finished = true
	case standby != "" && leader != "" && !slices.Contains(u.Done, leader) && slices.Contains(u.Done, standby):
		st.switchTo = standby
	case late:
		st.fail = "no standby has every change of the primary"
	}
	return st
}

// updateStorageOnce moves a running update on; under the lease of the loop.
func (s *Server) updateStorageOnce(ctx context.Context, now time.Time) error {
	rec, c, err := s.shared(true)
	if rec == nil || c == nil || !rec.Updating() {
		return err
	}
	reports, err := s.store.StorageReports()
	if err != nil {
		return err
	}
	members, _ := c.primary.Members(ctx) // none: wait
	st := nextStorageUpdate(rec, reports, members, now)
	if st == (storageUpdateStep{}) {
		return nil
	}
	if st.switchTo != "" {
		if err := switchStorage(ctx, rec, c, st.switchTo); err != nil {
			return fmt.Errorf("update of the database servers: %w", err) // again, until it is late
		}
		slog.Info("shared storage: primary changed for the update", "to", st.switchTo)
		return nil
	}
	next, u := *rec, *rec.Update
	next.Update, next.Hosts = &u, slices.Clone(rec.Hosts)
	u.Since = now
	switch {
	case st.start != "":
		u.Now = st.start
		for i := range next.Hosts {
			if next.Hosts[i].Name == st.start {
				next.Hosts[i].UpdateID = u.ID
			}
		}
	case st.done != "":
		u.Now, u.Done = "", append(slices.Clone(u.Done), st.done)
	case st.finished:
		u.Status, u.Finished = "succeeded", now
	default:
		u.Status, u.Error, u.Finished, u.Now = "failed", st.fail, now, ""
	}
	if err := s.store.PutSharedStorage(&next); err != nil {
		return fmt.Errorf("update of the database servers: %w", err)
	}
	slog.Info("shared storage: update of the database servers", "status", u.Status, "now", u.Now, "done", u.Done, "err", u.Error)
	rec, _, err = s.shared(true)
	if rec == nil {
		return err
	}
	return s.syncStorageServers(rec, now)
}

// POST /api/shared-storage/update (admin): updates the packages of the
// database servers, one server at a time.
func (s *Server) startStorageUpdate(w http.ResponseWriter, r *http.Request) {
	rec, c := s.managedStorage(w)
	if rec == nil {
		return
	}
	refuse := func(f string, a ...any) { httpErr(w, 409, fmt.Errorf(f, a...)) }
	switch {
	case rec.Updating():
		refuse("the database servers are being updated already")
		return
	case rec.Restoring():
		refuse("the metadata is being restored from its backup")
		return
	case len(rec.Hosts) < 2:
		refuse("one server cannot be updated without stopping every shared volume: add a second one first")
		return
	}
	reports, err := s.store.StorageReports()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, h := range rec.Hosts {
		if _, ok := reports[h.Name]["updated"]; !ok {
			refuse("%s still runs the script of an older release, which cannot update; it follows this release within minutes", h.Name)
			return
		}
	}
	var members []sharedfs.Member
	if c == nil {
		err = errors.New("no primary database server")
	} else {
		members, err = c.primary.Members(r.Context())
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, h := range rec.Hosts {
		if !slices.ContainsFunc(members, func(m sharedfs.Member) bool {
			return m.Name == h.Name && (m.Role == "leader" && m.State == "running" || m.State == "streaming")
		}) {
			refuse("%s does not follow the primary: nothing is updated while a server is missing", h.Name)
			return
		}
	}
	now := time.Now().UTC()
	next := *rec
	next.Update = &store.StorageUpdate{ID: now.Format("20060102T150405Z"), By: who(r).Name, At: now, Since: now, Status: "running"}
	if err := s.store.PutSharedStorage(&next); err != nil {
		httpErr(w, 409, fmt.Errorf("the shared storage setting changed meanwhile; try again: %w", err))
		return
	}
	s.shared(true)
	w.WriteHeader(202)
}
