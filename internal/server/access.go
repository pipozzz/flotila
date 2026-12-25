package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Just-in-time access (app.AccessPolicy): a user asks for a higher role in
// a project for some hours with a reason; an admin of the project (by
// account or binding, not by an elevation of their own) or a member of the
// policy's approvers team approves; identityFor adds approved requests
// until they end. Break glass approves one's own request where the
// policy allows it and is notified. Requests live in flotila/access.

// elevation is an approved request in force, as the identity has it.
type elevation struct {
	ID      string    `json:"id"`
	Project string    `json:"project"`
	Role    auth.Role `json:"role"`
	Until   time.Time `json:"until"`
}

// activeGrants are the user's elevations in force.
func (s *Server) activeGrants(user string) []elevation {
	all, err := s.store.ListAccess()
	if err != nil {
		slog.Warn("auth: access requests not read", "err", err)
		return nil
	}
	now := time.Now()
	var out []elevation
	for _, r := range all {
		if r.User == user && !r.Session() && r.Active(now) {
			out = append(out, elevation{ID: r.ID, Project: r.Project, Role: r.Role, Until: r.Until})
		}
	}
	slices.SortFunc(out, func(a, b elevation) int { return strings.Compare(a.Project, b.Project) })
	return out
}

func newAccessID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return "ac-" + hex.EncodeToString(b)
}

// accessView is a request as the API shows it.
type accessView struct {
	*store.AccessRequest
	State string `json:"state"` // status, or expired
	// CanDecide: the caller may approve or reject it (pending), or revoke
	// it (active).
	CanDecide bool `json:"can_decide"`
}

func (s *Server) accessPolicy(project string) (*app.AccessPolicy, error) {
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("no project %q", project)
	} else if err != nil {
		return nil, err
	}
	if p.Access == nil {
		return nil, fmt.Errorf("project %s takes no access requests (set access in its settings)", project)
	}
	return p.Access, nil
}

// mayDecide: id may approve, reject or revoke r: an admin of the project
// without counting elevations, or a member of the approvers team; never
// the requester (break glass is decided at the request).
func (s *Server) mayDecide(id identity, r *store.AccessRequest) error {
	if id.Name == r.User && id.Via != "root" {
		return errors.New("your own request: someone else decides it")
	}
	if id.boundRoleIn(r.Project).Allows(auth.Admin) {
		return nil
	}
	if p, err := s.store.GetProject(r.Project); err == nil {
		if p.Access != nil && p.Access.Approvers != "" && slices.Contains(id.Teams, p.Access.Approvers) {
			return nil
		}
		// Sessions: the protected environment's approvers too.
		if pe := p.ProtectionOf(r.Environment); r.Session() && pe != nil && pe.Approvers != "" && slices.Contains(id.Teams, pe.Approvers) {
			return nil
		}
	}
	return fmt.Errorf("access to %s: admins of the project decide", r.Project)
}

// listAccess: GET /api/access. The caller's own requests and those they
// may decide (every request for admins).
func (s *Server) listAccess(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	all, err := s.store.ListAccess()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	out := []accessView{}
	for _, a := range all {
		can := s.mayDecide(id, a) == nil
		if a.User != id.Name && !can {
			continue
		}
		out = append(out, accessView{AccessRequest: a, State: a.State(now), CanDecide: can && (a.Open(now) || a.Active(now))})
	}
	slices.SortFunc(out, func(a, b accessView) int { return b.Created.Compare(a.Created) })
	writeJSON(w, map[string]any{"requests": out, "elevations": id.Elevations})
}

// requestAccess: POST /api/access {"project","role","hours","reason",
// "break_glass"}, or for sessions in an app or database of a protected
// environment {"kind":"session","target","minutes","reason"}.
func (s *Server) requestAccess(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		httpErr(w, 403, errors.New("access is asked for by a user (sign in, or a user's API token)"))
		return
	}
	var body accessBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.Kind == store.AccessSession {
		s.requestSession(w, id, body)
		return
	} else if body.Kind != "" {
		httpErr(w, 422, errors.New(`kind: "session", or none for a role`))
		return
	}
	if !id.sees(body.Project) {
		httpErr(w, 404, fmt.Errorf("no project %q", body.Project))
		return
	}
	pol, err := s.accessPolicy(body.Project)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	body.Reason = strings.TrimSpace(body.Reason)
	switch {
	case body.Role != auth.Deployer && body.Role != auth.Admin:
		err = errors.New("role: deployer or admin")
	case body.Hours < 1 || body.Hours > pol.MaxHours:
		err = fmt.Errorf("hours: 1-%d in project %s", pol.MaxHours, body.Project)
	case body.Reason == "" || len(body.Reason) > 500:
		err = errors.New("reason: why, in up to 500 characters")
	case body.BreakGlass && !pol.BreakGlass:
		err = fmt.Errorf("project %s does not allow break glass", body.Project)
	case id.roleIn(body.Project).Allows(body.Role):
		err = fmt.Errorf("you are %s in %s already", id.roleIn(body.Project), body.Project)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now().UTC()
	req := &store.AccessRequest{ID: newAccessID(), User: id.Name, Project: body.Project, Role: body.Role, Hours: body.Hours,
		Reason: body.Reason, Status: store.AccessPending, Created: now}
	if body.BreakGlass {
		req.BreakGlass, req.Status, req.DecidedBy, req.Decided, req.Until = true, store.AccessApproved, id.Name, now, now.Add(req.Duration())
	}
	s.storeAccess(w, id, req, func(o *store.AccessRequest) bool {
		return !o.Session() && o.Project == body.Project && (o.Open(now) || (o.Active(now) && o.Role == body.Role))
	})
}

type accessBody struct {
	Kind       string    `json:"kind"`
	Project    string    `json:"project"`
	Role       auth.Role `json:"role"`
	Hours      int       `json:"hours"`
	Target     string    `json:"target"`
	Minutes    int       `json:"minutes"`
	Reason     string    `json:"reason"`
	BreakGlass bool      `json:"break_glass"`
}

// storeAccess adds a new request unless the user has one that clashes
// (409), and answers 201.
func (s *Server) storeAccess(w http.ResponseWriter, id identity, req *store.AccessRequest, clashes func(*store.AccessRequest) bool) {
	now := time.Now().UTC()
	err := s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
		for _, o := range all {
			if o.User == id.Name && clashes(o) {
				return fmt.Errorf("%w: request %s is %s", errConflict, o.ID, o.State(now))
			}
		}
		all[req.ID] = req
		return nil
	})
	if errors.Is(err, errConflict) {
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("access requested", "id", req.ID, "user", id.Name, "project", req.Project, "kind", req.Kind, "target", req.Target, "role", req.Role, "break_glass", req.BreakGlass)
	w.WriteHeader(201)
	writeJSON(w, accessView{AccessRequest: req, State: req.State(now)})
}

var errConflict = errors.New("conflict")

// decideAccess: POST /api/access/{id}/{action}: approve or reject
// (pending, {"note"}), revoke (an active one: the requester or a
// decider), cancel (the requester's pending one).
func (s *Server) decideAccess(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	action := r.PathValue("action")
	if !slices.Contains([]string{"approve", "reject", "revoke", "cancel"}, action) {
		httpErr(w, 404, errors.New("unknown action"))
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	if len(body.Note) > 500 {
		httpErr(w, 422, errors.New("note: up to 500 characters"))
		return
	}
	now := time.Now().UTC()
	var out *store.AccessRequest
	code := 0
	err := s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
		a := all[r.PathValue("id")]
		if a == nil || (a.User != id.Name && s.mayDecide(id, a) != nil && !id.sees(a.Project)) {
			code = 404
			return errors.New("no such request")
		}
		switch action {
		case "approve", "reject":
			if err := s.mayDecide(id, a); err != nil {
				code = 403
				return err
			}
			if !a.Open(now) {
				code = 409
				return fmt.Errorf("the request is %s", a.State(now))
			}
			a.DecidedBy, a.Decided, a.Note = id.Name, now, strings.TrimSpace(body.Note)
			if action == "approve" {
				a.Status, a.Until = store.AccessApproved, now.Add(a.Duration())
			} else {
				a.Status = store.AccessRejected
			}
		case "revoke":
			if a.User != id.Name {
				if err := s.mayDecide(id, a); err != nil {
					code = 403
					return err
				}
			}
			if !a.Active(now) {
				code = 409
				return fmt.Errorf("the request is %s, not in force", a.State(now))
			}
			a.Status, a.RevokedBy, a.Revoked = store.AccessRevoked, id.Name, now
		case "cancel":
			if a.User != id.Name {
				code = 403
				return errors.New("only the requester cancels a request")
			}
			if !a.Open(now) {
				code = 409
				return fmt.Errorf("the request is %s", a.State(now))
			}
			a.Status, a.Revoked = store.AccessCancelled, now
		}
		out = a
		return nil
	})
	if err != nil {
		if code == 0 {
			code = 500
		}
		httpErr(w, code, err)
		return
	}
	slog.Info("access "+action, "id", out.ID, "by", id.Name, "user", out.User, "project", out.Project)
	writeJSON(w, accessView{AccessRequest: out, State: out.State(now), CanDecide: s.mayDecide(id, out) == nil && (out.Open(now) || out.Active(now))})
}

// accessEvents: requests asked for (access_requested), decided
// (access_decided) and break glass (access_break_glass) since from.
func (s *Server) accessEvents(from time.Time) []event {
	all, err := s.store.ListAccess()
	if err != nil {
		return nil
	}
	var out []event
	for _, a := range all {
		what := accessWhat(a)
		if a.BreakGlass {
			if !a.Created.Before(from) {
				out = append(out, event{Key: "access/" + a.ID, Event: "access_break_glass", Name: a.Project, Project: a.Project, Time: a.Created,
					Detail: "break glass: " + what + ": " + a.Reason})
			}
			continue
		}
		if !a.Created.Before(from) {
			out = append(out, event{Key: "access/" + a.ID, Event: "access_requested", Name: a.Project, Project: a.Project, Time: a.Created,
				Detail: what + " asked for: " + a.Reason})
		}
		if !a.Decided.IsZero() && !a.Decided.Before(from) {
			d := what + " " + a.Status + " by " + a.DecidedBy
			if a.Note != "" {
				d += ": " + a.Note
			}
			out = append(out, event{Key: "access/" + a.ID + "/decided", Event: "access_decided", Name: a.Project, Project: a.Project, Time: a.Decided, Detail: d, subject: a.User})
		}
	}
	return out
}

// accessWhat says what a request asks for, for events and the inbox.
func accessWhat(a *store.AccessRequest) string {
	if a.Session() {
		return fmt.Sprintf("%s: sessions in %s for %dm", a.User, a.Target, a.Minutes)
	}
	return fmt.Sprintf("%s as %s for %dh", a.User, a.Role, a.Hours)
}
