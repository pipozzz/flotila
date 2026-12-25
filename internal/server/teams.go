package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Teams group users and give them roles in projects (bindings), on top
// of each member's account role. All teams live in one variable
// (store/teams.go), read on every request that authenticates a user.

func (s *Server) listTeams(w http.ResponseWriter, _ *http.Request) {
	ts, err := s.store.ListTeams()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []auth.Team{}
	for _, t := range ts {
		out = append(out, teamView(t))
	}
	writeJSON(w, out)
}

func teamView(t auth.Team) auth.Team {
	if t.Members == nil {
		t.Members = []string{}
	}
	if t.Bindings == nil {
		t.Bindings = []auth.Binding{}
	}
	return t
}

// putTeam creates or replaces a team (admin): members must be existing
// users, bindings name projects and roles. Teams from SCIM keep their
// description and members.
func (s *Server) putTeam(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("team")
	var t auth.Team
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&t); err != nil {
		httpErr(w, 400, err)
		return
	}
	t.Name = name
	if err := auth.ValidTeamName(name); err != nil {
		httpErr(w, 422, err)
		return
	}
	t.Description = strings.TrimSpace(t.Description)
	if len(t.Description) > 200 {
		httpErr(w, 422, errors.New("description: at most 200 characters"))
		return
	}
	bs, err := validBindings(t.Bindings)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	t.Bindings = bs
	t.Members = slices.Compact(slices.Sorted(slices.Values(t.Members)))
	if len(t.Members) > 500 {
		httpErr(w, 422, errors.New("members: at most 500"))
		return
	}
	for _, m := range t.Members {
		if _, err := s.store.GetUser(m); errors.Is(err, store.ErrNotFound) {
			httpErr(w, 422, fmt.Errorf("members: no user %q", m))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	var membersChanged, bindingsChanged bool
	err = s.store.UpdateTeams(func(m map[string]auth.Team) error {
		old, ok := m[name]
		if !ok && len(m) >= 200 {
			return errTooManyTeams
		}
		// A team from SCIM keeps what the identity provider sets (name,
		// members); admins give it bindings.
		t.SCIM, t.SCIMExternal = old.SCIM, old.SCIMExternal
		if old.SCIM != "" {
			t.Description, t.Members = old.Description, old.Members
		}
		membersChanged, bindingsChanged = !slices.Equal(old.Members, t.Members), !slices.Equal(old.Bindings, t.Bindings)
		m[name] = t
		return nil
	})
	if errors.Is(err, errTooManyTeams) {
		httpErr(w, 422, err)
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	// For the audit log (role escalation, anomalies.go).
	if membersChanged {
		addAuditNote(r, "members changed")
	}
	if bindingsChanged {
		addAuditNote(r, "bindings changed")
	}
	if slices.Contains(t.Members, who(r).Name) && (membersChanged || bindingsChanged) {
		addAuditNote(r, "includes the caller")
	}
	writeJSON(w, teamView(t))
}

var errTooManyTeams = errors.New("team limit reached (200)")

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("team")
	found := false
	err := s.store.UpdateTeams(func(m map[string]auth.Team) error {
		_, found = m[name]
		delete(m, name)
		return nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !found {
		httpErr(w, 404, errors.New("no such team"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// dropMember removes a deleted user from every team, so a new account
// with the same name does not inherit the old one's teams.
func (s *Server) dropMember(user string) error {
	return s.store.UpdateTeams(func(m map[string]auth.Team) error {
		for n, t := range m {
			if i := slices.Index(t.Members, user); i >= 0 {
				t.Members = slices.Delete(t.Members, i, i+1)
				m[n] = t
			}
		}
		return nil
	})
}
