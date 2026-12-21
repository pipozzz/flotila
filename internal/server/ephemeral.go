package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Ephemeral environments: an environment copied with a TTL (POST
// /api/projects/{p}/environments with "ttl") is deleted, data included,
// when it expires. The record (store.EphemeralEnv) holds the expiry; a
// loop takes a lease on an expired one and removes the environment as
// the worker "ttl". PATCH .../environments/{env} with a new ttl moves the
// expiry (from now), "ttl": "" keeps the environment for good.

const (
	ephemeralLease   = 10 * time.Minute
	ephemeralRetry   = 5 * time.Minute
	ephemeralKeep    = 24 * time.Hour // a removed record stays for the notification
	ephemeralWarning = time.Hour      // env_expiring this long before
)

// Ephemeral removes expired environments every interval until ctx ends.
func (s *Server) Ephemeral(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("ephemeral", func() { s.ephemeralOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) ephemeralOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	recs, err := s.store.ListEphemeral("")
	if err != nil {
		slog.Warn("ephemeral: list", "err", err)
		return
	}
	for _, e := range recs {
		switch {
		case e.Status == "removed":
			if now.Sub(e.Removed) > ephemeralKeep {
				s.store.DeleteEphemeral(e.Project, e.Environment)
			}
		case now.Before(e.Expires):
		case e.Owner != "" && e.Owner != replicaID && now.Before(e.LeaseUntil):
		case e.Status == "failed" && now.Before(e.LeaseUntil):
		default:
			s.expireEnvironment(e, now)
		}
	}
}

// expireEnvironment removes an expired environment under a lease.
func (s *Server) expireEnvironment(e *store.EphemeralEnv, now time.Time) {
	e.Owner, e.LeaseUntil, e.Status = replicaID, now.Add(ephemeralLease), "deleting"
	if err := s.store.PutEphemeral(e); err != nil {
		return // another replica has it
	}
	fail := func(err error) {
		slog.Warn("ephemeral: remove", "project", e.Project, "env", e.Environment, "err", err)
		e.Status, e.Error, e.Owner, e.LeaseUntil = "failed", err.Error(), "", now.Add(ephemeralRetry)
		s.store.PutEphemeral(e)
	}
	p, err := s.store.GetProject(e.Project)
	if errors.Is(err, store.ErrNotFound) {
		s.store.DeleteEphemeral(e.Project, e.Environment)
		return
	} else if err != nil {
		fail(err)
		return
	}
	if !slices.Contains(p.Environments, e.Environment) { // removed by hand
		s.store.DeleteEphemeral(e.Project, e.Environment)
		return
	}
	switch {
	case len(p.Environments) == 1:
		fail(errors.New("the last environment of the project cannot be removed"))
		return
	case p.Previews != nil && p.Previews.From == e.Environment:
		fail(errors.New("previews are copied from it"))
		return
	}
	id := worker("ttl", "ttl", []string{e.Project})
	id.Role, id.base = auth.Admin, auth.Admin
	r := httptest.NewRequest(http.MethodDelete, "/", nil).WithContext(context.WithValue(context.Background(), idKey{}, id))
	out, err := s.removeEnvironment(r, p, e.Environment, true)
	if err == nil {
		for _, x := range out {
			if x.Error != "" {
				err = fmt.Errorf("%s %s: %s", x.Kind, x.ID, x.Error)
				break
			}
		}
	}
	if err != nil {
		fail(err)
		return
	}
	// removeEnvironment dropped the record; keep it as removed for the
	// notification.
	e.Status, e.Error, e.Owner, e.LeaseUntil, e.Removed, e.Index = "removed", "", "", time.Time{}, now, 0
	if cur, err := s.store.GetEphemeral(e.Project, e.Environment); err == nil {
		e.Index = cur.Index
	}
	s.store.PutEphemeral(e)
	slog.Info("ephemeral environment removed", "project", e.Project, "env", e.Environment)
}

// ephemeralView is a record as the API shows it.
type ephemeralView struct {
	From      string    `json:"from,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
}

func viewEphemeral(e *store.EphemeralEnv) ephemeralView {
	return ephemeralView{From: e.From, CreatedBy: e.CreatedBy, Created: e.Created, Expires: e.Expires, Status: e.Status, Error: e.Error}
}

// ephemeralOf maps the project's live ephemeral environments.
func (s *Server) ephemeralOf(project string) map[string]ephemeralView {
	recs, err := s.store.ListEphemeral(project)
	if err != nil || len(recs) == 0 {
		return nil
	}
	out := map[string]ephemeralView{}
	for _, e := range recs {
		if e.Status != "removed" {
			out[e.Environment] = viewEphemeral(e)
		}
	}
	return out
}

// startEphemeral records a new environment's TTL.
func (s *Server) startEphemeral(r *http.Request, p *app.Project, from, env string, ttl time.Duration) (*store.EphemeralEnv, error) {
	now := time.Now().UTC()
	e := &store.EphemeralEnv{Project: p.Name, Environment: env, From: from, CreatedBy: who(r).Name,
		Created: now, Expires: now.Add(ttl).Truncate(time.Second), Status: "active"}
	if old, err := s.store.GetEphemeral(p.Name, env); err == nil { // a removed one of the same name
		e.Index = old.Index
	}
	return e, s.store.PutEphemeral(e)
}

// patchEnvironment: PATCH /api/projects/{project}/environments/{env}
// {"ttl":"8h"} sets the expiry to now + ttl (extend or shorten); {"ttl":
// ""} keeps the environment (no expiry); a permanent environment gets
// one the same way.
func (s *Server) patchEnvironment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TTL *string `json:"ttl"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.TTL == nil {
		httpErr(w, 422, errors.New(`"ttl" is required ("8h", "3d", or "" to keep the environment)`))
		return
	}
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	env := r.PathValue("env")
	if !slices.Contains(p.Environments, env) {
		httpErr(w, 404, fmt.Errorf("project %s has no environment %q", p.Name, env))
		return
	}
	cur, err := s.store.GetEphemeral(p.Name, env)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if cur != nil && cur.Status == "removed" {
		cur = nil
	}
	if *body.TTL == "" {
		if cur != nil {
			if cur.Status == "deleting" && time.Now().Before(cur.LeaseUntil) {
				httpErr(w, 409, errors.New("the environment is being removed"))
				return
			}
			if err := s.store.DeleteEphemeral(p.Name, env); err != nil {
				httpErr(w, 500, err)
				return
			}
		}
		writeJSON(w, map[string]any{"environment": env, "ephemeral": nil})
		return
	}
	ttl, err := app.ParseEnvTTL(*body.TTL)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if p.Previews != nil && p.Previews.From == env {
		httpErr(w, 422, fmt.Errorf("previews are copied from %s; it cannot expire", env))
		return
	}
	if len(p.Environments) == 1 {
		httpErr(w, 422, errors.New("the only environment of the project cannot expire"))
		return
	}
	if cur == nil {
		e, err := s.startEphemeral(r, p, "", env, ttl)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]any{"environment": env, "ephemeral": viewEphemeral(e)})
		return
	}
	if cur.Status == "deleting" && time.Now().Before(cur.LeaseUntil) {
		httpErr(w, 409, errors.New("the environment is being removed"))
		return
	}
	cur.Expires = time.Now().UTC().Add(ttl).Truncate(time.Second)
	cur.Status, cur.Error, cur.LeaseUntil, cur.Owner = "active", "", time.Time{}, ""
	if err := s.store.PutEphemeral(cur); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	writeJSON(w, map[string]any{"environment": env, "ephemeral": viewEphemeral(cur)})
}

// ephemeralEvents: env_expiring (an hour before) and env_expired.
func (s *Server) ephemeralEvents(from time.Time) []event {
	recs, err := s.store.ListEphemeral("")
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []event
	for _, e := range recs {
		name := e.Project + "/" + e.Environment
		switch {
		case e.Status == "removed" && !e.Removed.Before(from):
			out = append(out, event{Key: fmt.Sprintf("ephemeral/%s/%d", name, e.Removed.Unix()), Event: "env_expired", Name: name, Project: e.Project,
				Detail: fmt.Sprintf("environment %s expired and was removed", name), Time: e.Removed})
		case e.Status == "failed" && !e.Expires.Before(from.Add(-ephemeralRetry)):
			out = append(out, event{Key: fmt.Sprintf("ephemeral-failed/%s/%d", name, e.Expires.Unix()), Event: "env_expired", Name: name, Project: e.Project,
				Detail: fmt.Sprintf("environment %s expired but could not be removed: %s", name, e.Error), Time: e.Expires})
		case e.Status == "active":
			warn := e.Expires.Add(-ephemeralWarning)
			if !warn.After(now) && !warn.Before(from) {
				out = append(out, event{Key: fmt.Sprintf("ephemeral-warn/%s/%d", name, e.Expires.Unix()), Event: "env_expiring", Name: name, Project: e.Project,
					Detail: fmt.Sprintf("environment %s expires at %s (extend it on the environment page or with flotila env extend)", name, e.Expires.Format(time.RFC3339)), Time: warn})
			}
		}
	}
	return out
}
