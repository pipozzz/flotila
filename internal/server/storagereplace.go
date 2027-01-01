package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// A lost database server replaced by itself (the setting replace): a machine
// of the same size is made in the same cloud account and place, then the lost
// one leaves. Only one of a pair, whose other server is the primary, and at
// most one an hour: each costs money. The lost machine is not deleted, it may
// still have what the primary does not.

const (
	storageLostFor      = 15 * time.Minute // a reboot is no loss
	storageReplaceEvery = time.Hour
)

// lostStorageServer is the server to replace, nil: none.
func lostStorageServer(rec *store.SharedStorage, reports map[string]map[string]string, members []sharedfs.Member, now time.Time) *store.StorageHost {
	if !rec.Managed || !rec.Replace || rec.Restoring() || rec.Updating() || len(rec.Hosts) != 2 ||
		rec.Replaced != nil && now.Sub(rec.Replaced.At) < storageReplaceEvery {
		return nil
	}
	seen := func(h store.StorageHost) time.Time {
		t, _ := time.Parse(time.RFC3339, reports[h.Name]["time"])
		return t
	}
	for i, h := range rec.Hosts {
		other := rec.Hosts[1-i]
		// The other reports: else it is the reports that are lost.
		if h.Machine == nil || seen(h).IsZero() || now.Sub(seen(h)) < storageLostFor || now.Sub(seen(other)) > storageReportStale {
			continue
		}
		leads := slices.ContainsFunc(members, func(m sharedfs.Member) bool {
			return m.Name == other.Name && m.Role == "leader" && m.State == "running"
		})
		alive := slices.ContainsFunc(members, func(m sharedfs.Member) bool {
			return m.Name == h.Name && (m.State == "running" || m.State == "streaming")
		})
		if leads && !alive {
			return &h
		}
	}
	return nil
}

// replaceStorageServer starts a replacement when one is due.
func (s *Server) replaceStorageServer(ctx context.Context, rec *store.SharedStorage, c *sharedConn, now time.Time) {
	if !rec.Replace || len(rec.Hosts) != 2 {
		return
	}
	reports, err := s.store.StorageReports()
	if err != nil {
		return
	}
	members, err := c.primary.Members(ctx)
	if err != nil {
		return // no primary: nothing to copy from
	}
	h := lostStorageServer(rec, reports, members, now)
	if h == nil {
		return
	}
	// The record first: whatever happens to this replica, no second machine.
	next := *rec
	next.Replaced = &store.StorageReplaced{Name: h.Name, Machine: h.Machine.Name, Cloud: h.Machine.Cloud, At: now, Status: "running"}
	if err := s.store.PutSharedStorage(&next); err != nil {
		slog.Warn("shared storage: replacing "+h.Name, "err", err)
		return
	}
	slog.Info("shared storage: replacing a lost database server", "name", h.Name)
	go s.replaceStorageHost(context.WithoutCancel(ctx), *h, *next.Replaced)
}

func (s *Server) replaceStorageHost(ctx context.Context, h store.StorageHost, done store.StorageReplaced) {
	call := func(method, path, name string, body any, handler http.HandlerFunc) ([]byte, error) {
		b, _ := json.Marshal(body)
		code, out := s.asHook(ctx, identity{Name: "shared-storage", Role: auth.Admin, Via: "shared-storage", base: auth.Admin}, method, path, name, b, s.need(auth.Admin, handler))
		if code < 300 {
			return out, nil
		}
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(out, &e)
		return nil, errOf(code, e.Error)
	}
	const path = "/api/shared-storage/servers"
	out, err := call(http.MethodPost, path, "", storageCloudChoice{Cloud: h.Machine.Cloud, Location: h.Machine.Location, Type: h.Machine.Type}, s.addStorageServer)
	if err == nil {
		var made struct {
			Name string `json:"name"`
		}
		json.Unmarshal(out, &made)
		done.New = made.Name
		if _, err = call(http.MethodDelete, path+"/"+url.PathEscape(h.Name), h.Name, nil, s.removeStorageServer); err != nil {
			err = fmt.Errorf("%s is made, but %s stays in the list: %w", done.New, h.Name, err)
		}
	}
	if done.Status = "succeeded"; err != nil {
		done.Status, done.Error = "failed", err.Error()
		slog.Error("shared storage: replacing "+h.Name, "err", err)
	}
	for range 5 { // others write the record, too
		rec, _, rerr := s.shared(true)
		if rec == nil {
			err = errors.Join(errors.New("the record"), rerr)
		} else {
			next := *rec
			next.Replaced = &done
			if err = s.store.PutSharedStorage(&next); err == nil {
				s.shared(true)
				return
			}
		}
		time.Sleep(time.Second)
	}
	slog.Warn("shared storage: the end of a replacement", "err", err)
}
