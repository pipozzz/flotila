package store

import (
	"encoding/json"
	"sort"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
)

// Teams live in one variable (an item per team), so a request learns the
// caller's teams with one read.
const teamsPath = "flotila/teams"

// ListTeams returns every team, sorted by name.
func (s *Store) ListTeams() ([]auth.Team, error) { return s.listTeams(Stale) }

// ListTeamsFresh is ListTeams from the leader.
func (s *Store) ListTeamsFresh() ([]auth.Team, error) { return s.listTeams(nil) }

func (s *Store) listTeams(q *api.QueryOptions) ([]auth.Team, error) {
	v, _, err := s.c.Variables().Peek(teamsPath, q)
	if err != nil || v == nil {
		return nil, err
	}
	return decodeTeams(v), nil
}

func decodeTeams(v *api.Variable) []auth.Team {
	var out []auth.Team
	for _, raw := range v.Items {
		var t auth.Team
		if json.Unmarshal([]byte(raw), &t) == nil {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// UpdateTeams changes the teams with fn (a map by name; delete to remove)
// and writes them if nobody wrote meanwhile (ErrConflict-like errors from
// Nomad otherwise).
func (s *Store) UpdateTeams(fn func(map[string]auth.Team) error) error {
	v, _, err := s.c.Variables().Peek(teamsPath, nil)
	if err != nil {
		return err
	}
	teams := map[string]auth.Team{}
	var idx uint64
	if v != nil {
		idx = v.ModifyIndex
		for _, t := range decodeTeams(v) {
			teams[t.Name] = t
		}
	}
	if err := fn(teams); err != nil {
		return err
	}
	if len(teams) == 0 {
		if v == nil {
			return nil
		}
		_, err := s.c.Variables().CheckedDelete(teamsPath, idx, nil)
		return err
	}
	items := api.VariableItems{}
	for name, t := range teams {
		b, _ := json.Marshal(t)
		items[name] = string(b)
	}
	return s.checkedPut(&api.Variable{Path: teamsPath, ModifyIndex: idx, Items: items})
}
