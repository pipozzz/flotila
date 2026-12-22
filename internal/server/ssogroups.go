package server

// SSO group mappings: a provider's group_mappings give people in a group
// (an OIDC "groups" claim value, a SAML groups attribute value, a GitHub
// organisation) a team and/or a role in a project. They are applied at
// every sign-in through the provider, and again from the groups of each
// user's last sign-in when an admin changes the mappings, removes the
// provider or unlinks the user.
//
// Ownership: what a provider gave is recorded on the user
// (auth.User.SSOGroups[provider]). Project roles stay there, apart from
// the user's own bindings, and count on top of them, so a sync never
// raises or lowers a role an admin set and a role is never more than the
// matching mappings grant. Team memberships go into the team (so teams
// work as before), and a sync removes only those its provider added
// (a membership an admin made earlier is never taken away; one another
// provider of the same user also gave stays while that one does).

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	maxGroupMappings = 100
	maxGroupLen      = 256
	maxStoredGroups  = 100 // groups of the last sign-in kept for the preview
	maxHistoryGroups = 10  // matched groups in a sign-in history entry
)

// validGroupMappings checks and normalizes a provider's mappings (no
// store access: the teams are checked by checkMappingTeams).
func validGroupMappings(ms []store.GroupMapping) ([]store.GroupMapping, error) {
	if len(ms) > maxGroupMappings {
		return nil, fmt.Errorf("group_mappings: at most %d", maxGroupMappings)
	}
	seen := map[store.GroupMapping]bool{}
	out := []store.GroupMapping{}
	for i, m := range ms {
		m.Group, m.Team, m.Project, m.Role = strings.TrimSpace(m.Group), strings.TrimSpace(m.Team), strings.TrimSpace(m.Project), strings.TrimSpace(m.Role)
		at := fmt.Sprintf("group_mappings[%d]", i)
		if m.Group == "" || len(m.Group) > maxGroupLen {
			return nil, fmt.Errorf("%s.group: 1-%d characters", at, maxGroupLen)
		}
		if m.Team == "" && m.Project == "" {
			return nil, fmt.Errorf("%s: a team, a project role or both", at)
		}
		if m.Team != "" {
			if err := auth.ValidTeamName(m.Team); err != nil {
				return nil, fmt.Errorf("%s.team: %w", at, err)
			}
		}
		if m.Project != "" || m.Role != "" {
			if m.Project == "" {
				return nil, fmt.Errorf("%s.project: required with a role", at)
			}
			if err := app.ValidProject(m.Project); err != nil {
				return nil, fmt.Errorf("%s.project: %w", at, err)
			}
			if !auth.Role(m.Role).Valid() {
				return nil, fmt.Errorf("%s.role %q: one of admin, deployer, viewer", at, m.Role)
			}
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out, nil
}

// checkMappingTeams: the mappings' teams exist and are not managed by
// SCIM (whose client sets their members).
func checkMappingTeams(ms []store.GroupMapping, teams []auth.Team) error {
	byName := map[string]auth.Team{}
	for _, t := range teams {
		byName[t.Name] = t
	}
	for i, m := range ms {
		if m.Team == "" {
			continue
		}
		t, ok := byName[m.Team]
		if !ok {
			return fmt.Errorf("group_mappings[%d].team: no team %q", i, m.Team)
		}
		if t.SCIM != "" {
			return fmt.Errorf("group_mappings[%d].team: %q is managed by SCIM (provider %s)", i, m.Team, t.SCIM)
		}
	}
	return nil
}

// groupMatches compares a mapping's group with one the provider sent;
// GitHub organisation logins are case-insensitive, others exact.
func groupMatches(kind, mapping, group string) bool {
	if kind == "github" {
		return strings.EqualFold(mapping, group)
	}
	return mapping == group
}

// mappedGrants: the groups that matched a mapping, the teams they give
// and the highest role per project they give.
func mappedGrants(p *store.SSOProvider, groups []string) (matched, teams []string, bindings []auth.Binding) {
	roles := map[string]auth.Role{}
	for _, m := range p.GroupMappings {
		i := slices.IndexFunc(groups, func(g string) bool { return groupMatches(p.Kind, m.Group, g) })
		if i < 0 {
			continue
		}
		matched = append(matched, groups[i])
		if m.Team != "" {
			teams = append(teams, m.Team)
		}
		if m.Project != "" {
			roles[m.Project] = auth.Max(roles[m.Project], auth.Role(m.Role))
		}
	}
	for proj, r := range roles {
		bindings = append(bindings, auth.Binding{Project: proj, Role: r})
	}
	slices.SortFunc(bindings, func(a, b auth.Binding) int { return strings.Compare(a.Project, b.Project) })
	return slices.Compact(slices.Sorted(slices.Values(matched))), slices.Compact(slices.Sorted(slices.Values(teams))), bindings
}

// applyTeams adds user to the wanted teams and removes them from the
// teams this provider added before (prevOwned) and no longer wants,
// unless another of the user's providers also gave that one (elsewhere).
// It returns the memberships the provider now owns, the changes, and
// whether teams changed. Missing and SCIM-managed teams are left alone.
func applyTeams(teams map[string]auth.Team, user string, want, prevOwned []string, elsewhere func(string) bool) (owned, changes []string, changed bool) {
	for _, n := range want {
		t, ok := teams[n]
		if !ok || t.SCIM != "" {
			continue
		}
		switch {
		case !slices.Contains(t.Members, user):
			if len(t.Members) >= 500 {
				continue
			}
			t.Members = slices.Sorted(slices.Values(append(slices.Clone(t.Members), user)))
			teams[n] = t
			owned, changes, changed = append(owned, n), append(changes, "+team "+n), true
		case slices.Contains(prevOwned, n) || elsewhere(n):
			owned = append(owned, n)
		}
		// else: a member already by an admin's hand: not the provider's.
	}
	for _, n := range prevOwned {
		if slices.Contains(want, n) || elsewhere(n) {
			continue
		}
		t, ok := teams[n]
		if !ok || t.SCIM != "" {
			continue
		}
		if i := slices.Index(t.Members, user); i >= 0 {
			t.Members = slices.Delete(slices.Clone(t.Members), i, i+1)
			teams[n] = t
			changes, changed = append(changes, "-team "+n), true
		}
	}
	return owned, changes, changed
}

// bindingChanges describes going from prev to next project roles.
func bindingChanges(prev, next []auth.Binding) []string {
	var out []string
	role := func(bs []auth.Binding, p string) auth.Role {
		for _, b := range bs {
			if b.Project == p {
				return b.Role
			}
		}
		return ""
	}
	for _, b := range next {
		switch old := role(prev, b.Project); {
		case old == "":
			out = append(out, fmt.Sprintf("+%s in %s", b.Role, b.Project))
		case old != b.Role:
			out = append(out, fmt.Sprintf("%s→%s in %s", old, b.Role, b.Project))
		}
	}
	for _, b := range prev {
		if role(next, b.Project) == "" {
			out = append(out, fmt.Sprintf("-%s in %s", b.Role, b.Project))
		}
	}
	return out
}

var errNoTeamChange = errors.New("no team change")

// applySSOGroups brings what provider p gave u in line with groups: team
// memberships are written at once, u is changed in memory (the caller
// stores it when dirty). p nil (or remove) takes back everything the
// provider gave and forgets its entry. signIn: groups are the ones just
// sent (recorded for the preview, with the time).
func (s *Server) applySSOGroups(name string, p *store.SSOProvider, u *auth.User, groups []string, signIn, remove bool) (matched, changes []string, dirty bool, err error) {
	prev := u.SSOGroups[name]
	if prev == nil && (remove || p == nil || (len(p.GroupMappings) == 0 && !signIn)) {
		return nil, nil, false, nil
	}
	if prev == nil {
		prev = &auth.SSOGroupSync{}
	}
	var wantTeams []string
	var binds []auth.Binding
	if p != nil && !remove {
		matched, wantTeams, binds = mappedGrants(p, groups)
	}
	elsewhere := func(team string) bool {
		for prov, g := range u.SSOGroups {
			if prov != name && g != nil && slices.Contains(g.Teams, team) {
				return true
			}
		}
		return false
	}
	var owned, teamChanges []string
	if len(wantTeams)+len(prev.Teams) > 0 {
		if err := s.writable(); err != nil {
			return nil, nil, false, err
		}
		for try := 0; ; try++ {
			err = s.store.UpdateTeams(func(m map[string]auth.Team) error {
				var changed bool
				owned, teamChanges, changed = applyTeams(m, u.Name, wantTeams, prev.Teams, elsewhere)
				if !changed {
					return errNoTeamChange
				}
				return nil
			})
			if errors.Is(err, errNoTeamChange) {
				err = nil
			}
			if err == nil || try == 2 {
				break
			}
		}
		if err != nil {
			return nil, nil, false, fmt.Errorf("teams: %w", err)
		}
	}
	changes = append(teamChanges, bindingChanges(prev.Bindings, binds)...)
	if remove || p == nil {
		delete(u.SSOGroups, name)
		return nil, changes, true, nil
	}
	next := &auth.SSOGroupSync{Groups: prev.Groups, Teams: owned, Bindings: binds, At: prev.At}
	if signIn {
		next.Groups, next.At = keepGroups(groups), time.Now().UTC().Truncate(time.Second)
	}
	if next.Groups == nil {
		next.Groups = []string{}
	}
	dirty = signIn || !slices.Equal(owned, prev.Teams) || !slices.Equal(binds, prev.Bindings)
	if u.SSOGroups == nil {
		u.SSOGroups = map[string]*auth.SSOGroupSync{}
	}
	u.SSOGroups[name] = next
	return matched, changes, dirty, nil
}

// keepGroups: the groups recorded for the preview (sorted, bounded).
func keepGroups(groups []string) []string {
	out := []string{}
	for _, g := range slices.Compact(slices.Sorted(slices.Values(groups))) {
		if g != "" && len(g) <= maxGroupLen && len(out) < maxStoredGroups {
			out = append(out, g)
		}
	}
	return out
}

// syncSSOSignIn applies p's mappings to u at a sign-in and stores u.
func (s *Server) syncSSOSignIn(p *store.SSOProvider, u *auth.User, groups []string) (matched, changes []string, err error) {
	matched, changes, dirty, err := s.applySSOGroups(p.Name, p, u, groups, true, false)
	if err != nil {
		return nil, nil, err
	}
	if dirty {
		if err := s.writable(); err != nil {
			return nil, nil, err
		}
		if err := s.store.PutUser(u); err != nil {
			return nil, nil, err
		}
	}
	if len(changes) > 0 {
		s.ssoSyncEvent(u.Name, u.Name, p.Name, "sign-in", changes)
	}
	if len(matched) > maxHistoryGroups {
		matched = matched[:maxHistoryGroups]
	}
	return matched, changes, nil
}

// resyncSSOGroups applies a provider's (new) mappings to every user who
// signed in through it, from the groups of their last sign-in; p nil
// takes back everything the provider name gave (it is being removed).
func (s *Server) resyncSSOGroups(name string, p *store.SSOProvider, by string) error {
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	us, err := s.store.ListUsers()
	if err != nil {
		return err
	}
	var errs []error
	for _, listed := range us {
		if listed.SSOGroups[name] == nil {
			continue
		}
		u, err := s.store.GetUser(listed.Name) // fresh: the list may be stale
		if err != nil {
			continue
		}
		var groups []string
		if g := u.SSOGroups[name]; g != nil {
			groups = g.Groups
		}
		_, changes, dirty, err := s.applySSOGroups(name, p, u, groups, false, p == nil)
		if err == nil && dirty {
			err = s.store.PutUser(u)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", u.Name, err))
			continue
		}
		if len(changes) > 0 {
			why := "mappings changed"
			if p == nil {
				why = "provider removed"
			}
			s.ssoSyncEvent(u.Name, by, name, why, changes)
		}
	}
	return errors.Join(errs...)
}

func (s *Server) ssoSyncEvent(user, by, provider, why string, changes []string) {
	slog.Info("audit", "user", user, "via", "sso:"+provider, "method", "SSO-GROUPS", "changes", strings.Join(changes, ", "))
	s.emit(store.Event{Time: time.Now().UTC(), Type: "sso_groups_synced", Name: user, User: by,
		Detail: fmt.Sprintf("%s (sso:%s, %s): %s", user, provider, why, strings.Join(changes, ", "))})
}

// ssoGroupsView is one user's entry in the provider's groups preview.
type ssoGroupsView struct {
	User     string         `json:"user"`
	Key      string         `json:"key,omitempty"` // the linked email or login
	Groups   []string       `json:"groups"`
	At       time.Time      `json:"at,omitzero"`
	Teams    []string       `json:"teams"`
	Bindings []auth.Binding `json:"bindings"`
}

// ssoProviderGroups: GET /api/sso/providers/{name}/groups (admin), the
// groups each linked user had at their last sign-in through the provider
// and what its mappings gave them, newest sign-in first.
func (s *Server) ssoProviderGroups(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.GetSSO(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	us, err := s.store.ListUsers()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []ssoGroupsView{}
	for _, u := range us {
		g := u.SSOGroups[name]
		if g == nil && u.SSO[name] == "" {
			continue
		}
		v := ssoGroupsView{User: u.Name, Key: u.SSO[name], Groups: []string{}, Teams: []string{}, Bindings: []auth.Binding{}}
		if g != nil {
			v.Groups, v.At = append(v.Groups, g.Groups...), g.At
			v.Teams = append(v.Teams, g.Teams...)
			v.Bindings = append(v.Bindings, g.Bindings...)
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b ssoGroupsView) int { return b.At.Compare(a.At) })
	writeJSON(w, out)
}

// ssoBinding is a project role an SSO provider's group mappings gave.
type ssoBinding struct {
	auth.Binding
	Provider string `json:"provider"`
}

// ssoBindings: the project roles the user's SSO providers' group mappings
// gave, by provider.
func ssoBindings(u *auth.User) []ssoBinding {
	var out []ssoBinding
	for _, prov := range slices.Sorted(maps.Keys(u.SSOGroups)) {
		if g := u.SSOGroups[prov]; g != nil {
			for _, b := range g.Bindings {
				out = append(out, ssoBinding{b, prov})
			}
		}
	}
	return out
}
