package server

import (
	"context"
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

// API token scope right-sizing.
//
// need() notes for every request of an API token or a CI token the scope
// of its route (routeScopes) and the project it is about; a handler's
// extra scope check (identity.can, like env in an app save) counts too.
// Each replica keeps the uses in memory and merges them check-and-set
// into flotila/token-usage/... every usageFlushEvery (store/tokenusage.go):
// scopes and projects with their first and last use, never paths or
// bodies. A token with at least usageMinHistory of history that used a
// strict subset of what it may gets suggested_scopes / suggested_projects;
// PATCH .../tokens/{id} narrows it (never widens), a CI rule is narrowed
// by saving it with fewer scopes.

const (
	usageFlushEvery = 5 * time.Minute
	usageMinHistory = 14 * 24 * time.Hour
)

// usageKey: the token usage key of an identity ("": not a token).
func usageKey(id identity) string {
	switch {
	case strings.HasPrefix(id.cred, "token:"):
		user, tid, ok := strings.Cut(strings.TrimPrefix(id.cred, "token:"), "/")
		if ok {
			return store.TokenUsageKey(user, tid)
		}
	case id.Via == "ci" && strings.HasPrefix(id.Name, "ci:"):
		project, rule, ok := strings.Cut(strings.TrimPrefix(id.Name, "ci:"), "/")
		if ok {
			return store.CIUsageKey(project, rule)
		}
	}
	return ""
}

// usageNoter returns the function need() puts on a token's identity to
// note the scopes its request uses (nil for anything but a token).
// role is what the route requires: work about no project (or about
// projects named in the body) that a token limited to projects could not
// do anymore counts as outside, which rules out a projects suggestion.
func (s *Server) usageNoter(id identity, project string, known bool, role auth.Role) func(string) {
	key := usageKey(id)
	if key == "" {
		return nil
	}
	if !known {
		project = ""
	}
	return func(scope string) {
		outside := !known && (scope != scopeRead || !auth.Viewer.Allows(role))
		s.noteUsage(key, scope, project, outside, time.Now().UTC().Truncate(time.Minute))
	}
}

func (s *Server) noteUsage(key, scope, project string, outside bool, at time.Time) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	if s.usage == nil {
		s.usage = map[string]*store.TokenUsage{}
	}
	u := s.usage[key]
	if u == nil {
		u = &store.TokenUsage{}
		s.usage[key] = u
	}
	u.Note(scope, project, outside, at)
}

// pendingUsage: this replica's uses of a key not yet flushed (a copy).
func (s *Server) pendingUsage(key string) *store.TokenUsage {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	if u := s.usage[key]; u != nil {
		return u.Clone()
	}
	return nil
}

// TokenUsage flushes this replica's token usage every interval.
func (s *Server) TokenUsage(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	n := 0
	for {
		select {
		case <-ctx.Done():
			s.flushTokenUsage() // best effort on shutdown
			return
		case <-t.C:
			s.loopRun("token-usage", s.flushTokenUsage)
			if n++; n%12 == 0 { // about hourly
				s.loopRun("token-usage", s.sweepTokenUsage)
			}
		}
	}
}

// sweepTokenUsage removes records whose token or rule is gone (a flush
// that raced a revoke on another replica can leave one behind).
func (s *Server) sweepTokenUsage() {
	if s.writable() != nil {
		return
	}
	keys, err := s.store.TokenUsageKeys()
	if err != nil {
		return
	}
	for _, k := range keys {
		if exists, err := s.usageOwnerExists(k); err == nil && !exists {
			if err := s.store.DeleteTokenUsage(k); err != nil {
				slog.Warn("token usage: orphan not removed", "key", k, "err", err)
			}
		}
	}
}

// flushTokenUsage merges what this replica saw into the records. Uses
// of a token or rule removed meanwhile are dropped; a failed merge is
// kept for the next flush.
func (s *Server) flushTokenUsage() {
	if s.writable() != nil {
		return
	}
	s.usageMu.Lock()
	batch := s.usage
	s.usage = nil
	s.usageMu.Unlock()
	for key, u := range batch {
		exists, err := s.usageOwnerExists(key)
		if err == nil && !exists {
			continue // revoked meanwhile
		}
		if err == nil {
			err = s.store.AddTokenUsage(key, u)
		}
		if err != nil {
			slog.Warn("token usage: not recorded", "key", key, "err", err)
			s.usageMu.Lock()
			if s.usage == nil {
				s.usage = map[string]*store.TokenUsage{}
			}
			if cur := s.usage[key]; cur != nil {
				cur.Merge(u)
			} else {
				s.usage[key] = u
			}
			s.usageMu.Unlock()
		}
	}
}

// usageOwnerExists: whether the token or CI rule a usage key belongs to
// exists (an error: unknown, keep the uses).
func (s *Server) usageOwnerExists(key string) (bool, error) {
	kind, rest, _ := strings.Cut(key, "/")
	a, b, ok := strings.Cut(rest, "/")
	if !ok {
		return false, nil
	}
	var err error
	switch kind {
	case "user":
		_, err = s.store.GetToken(a, b)
	case "ci":
		_, err = s.store.GetCITrust(a, b)
	default:
		return false, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// usageOf: a key's stored usage merged with this replica's pending uses.
func (s *Server) usageOf(key string) *store.TokenUsage {
	u, err := s.store.GetTokenUsage(key)
	if err != nil {
		slog.Debug("token usage: not read", "key", key, "err", err)
	}
	if u == nil {
		u = &store.TokenUsage{}
	}
	u.Merge(s.pendingUsage(key))
	if u.First.IsZero() {
		return nil
	}
	return u
}

// tokenUsageReport is a token's (or CI rule's) usage against what it was
// granted, with a suggestion to narrow it.
type tokenUsageReport struct {
	// GrantedScopes: the token's scopes (empty: every scope its role
	// allows); UsedScopes: the scopes it used, in allScopes order.
	GrantedScopes []string `json:"granted_scopes"`
	UsedScopes    []string `json:"used_scopes"`
	// UsedCount of GrantedCount: "uses 2 of 7 scopes" (read counts only
	// when granted on its own or with every scope).
	UsedCount    int `json:"used_count"`
	GrantedCount int `json:"granted_count"`
	// GrantedProjects: the projects it is limited to (empty: all the
	// owner has); UsedProjects: the projects it touched.
	GrantedProjects []string `json:"granted_projects,omitempty"`
	UsedProjects    []string `json:"used_projects,omitempty"`
	// First and last recorded use (null: none yet); HistoryDays: days
	// since the first.
	First       any `json:"first"`
	Last        any `json:"last"`
	HistoryDays int `json:"history_days"`
	// Per scope and project the first and last use; Elsewhere: work
	// about no single project.
	Scopes    map[string]store.UsageSpan `json:"scopes"`
	Projects  map[string]store.UsageSpan `json:"projects,omitempty"`
	Elsewhere *store.UsageSpan           `json:"elsewhere,omitempty"`
	// Suggestions: narrower scopes / projects that cover every use (none:
	// nothing to take away, or too little history).
	SuggestedScopes   []string `json:"suggested_scopes,omitempty"`
	SuggestedProjects []string `json:"suggested_projects,omitempty"`
	// Note: why there is no suggestion, when there is none.
	Note string `json:"note,omitempty"`
}

// usageReport compares a credential's usage with its grant. projects:
// whether it can be limited to projects (API tokens; a CI rule is one
// project's already).
func usageReport(scopes, projects []string, created time.Time, u *store.TokenUsage, withProjects bool, now time.Time) tokenUsageReport {
	rep := tokenUsageReport{GrantedScopes: nonNil(scopes), UsedScopes: []string{}, GrantedProjects: projects, Scopes: map[string]store.UsageSpan{}}
	have := scopes
	if len(have) == 0 {
		have = allScopes
	}
	rep.GrantedCount = len(have)
	rep.First, rep.Last = nil, nil
	if u == nil || u.First.IsZero() {
		rep.Note = "not used since usage is recorded"
		return rep
	}
	rep.First, rep.Last = u.First, u.Last
	rep.HistoryDays = int(now.Sub(u.First) / (24 * time.Hour))
	rep.Scopes, rep.Elsewhere = u.Scopes, u.Elsewhere
	if withProjects {
		rep.Projects = u.Projects
		for p := range u.Projects {
			rep.UsedProjects = append(rep.UsedProjects, p)
		}
		slices.Sort(rep.UsedProjects)
	}
	for _, sc := range allScopes {
		if _, ok := u.Scopes[sc]; ok {
			rep.UsedScopes = append(rep.UsedScopes, sc)
			if slices.Contains(have, sc) {
				rep.UsedCount++
			}
		}
	}
	switch {
	case now.Sub(created) < usageMinHistory:
		rep.Note = "the token is younger than 14 days"
		return rep
	case rep.HistoryDays < int(usageMinHistory/(24*time.Hour)):
		rep.Note = "less than 14 days of recorded use"
		return rep
	}
	rep.SuggestedScopes = suggestScopes(scopes, rep.UsedScopes)
	if withProjects {
		rep.SuggestedProjects = suggestProjects(projects, u)
	}
	if rep.SuggestedScopes == nil && rep.SuggestedProjects == nil {
		rep.Note = "it uses everything it has"
	}
	return rep
}

// suggestScopes: the used scopes when they are a strict subset of the
// granted ones (read comes with any scope, so it is named only alone).
func suggestScopes(granted, used []string) []string {
	have := granted
	if len(have) == 0 {
		have = allScopes
	}
	var want []string
	n := 0
	for _, sc := range have {
		if sc == scopeRead {
			continue
		}
		n++
		if slices.Contains(used, sc) {
			want = append(want, sc)
		}
	}
	if len(want) == n {
		return nil
	}
	if len(want) == 0 {
		return []string{scopeRead}
	}
	return want
}

// suggestProjects: the projects the token's requests were about, when
// they are fewer than it has and it did no work a token limited to
// projects could not do.
func suggestProjects(granted []string, u *store.TokenUsage) []string {
	if u.Elsewhere != nil || len(u.Projects) == 0 {
		return nil
	}
	var want []string
	for p := range u.Projects {
		if len(granted) == 0 || slices.Contains(granted, p) {
			want = append(want, p)
		}
	}
	slices.Sort(want)
	if len(want) == 0 || (len(granted) > 0 && len(want) >= len(granted)) {
		return nil
	}
	return want
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// tokenWithUsage is a token in the lists, with its usage report.
type tokenWithUsage struct {
	auth.Token
	Usage tokenUsageReport `json:"usage"`
}

func (s *Server) tokenUsageReport(user string, t auth.Token, now time.Time) tokenUsageReport {
	return usageReport(t.Scopes, t.Projects, t.Created, s.usageOf(store.TokenUsageKey(user, t.ID)), true, now)
}

// GET /api/tokens/{id}/usage: one of the caller's tokens (an admin: any
// user's) with its usage against its grant.
func (s *Server) getTokenUsage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !auth.ValidTokenID(id) {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	user, t, ok := s.findToken(r, id)
	if !ok {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	t.Hash = ""
	writeJSON(w, map[string]any{"user": user, "token": t, "usage": s.tokenUsageReport(user, t, time.Now().UTC())})
}

// findToken: the caller's own token of that ID, else (admins only)
// another user's.
func (s *Server) findToken(r *http.Request, id string) (string, auth.Token, bool) {
	me := who(r)
	if me.Via != "root" && me.Via != "open" {
		if t, err := s.store.GetToken(me.Name, id); err == nil {
			return me.Name, *t, true
		}
	}
	if !me.global().Allows(auth.Admin) {
		return "", auth.Token{}, false
	}
	all, err := s.store.AllTokens()
	if err != nil {
		return "", auth.Token{}, false
	}
	for _, t := range all {
		if t.ID == id {
			return t.User, t.Token, true
		}
	}
	return "", auth.Token{}, false
}

// narrowToken applies a PATCH's scopes / projects to a token: each must
// lie inside what the token has (never widening). Returns the audit text.
func narrowToken(t *auth.Token, scopes, projects *[]string) (string, error) {
	var notes []string
	if scopes != nil {
		sc, err := normalizeScopes(*scopes)
		if err != nil {
			return "", err
		}
		if len(sc) == 0 {
			return "", errors.New("scopes: name at least one (no scopes means every scope: that would widen the token)")
		}
		for _, x := range sc {
			if len(t.Scopes) > 0 && x != scopeRead && !slices.Contains(t.Scopes, x) {
				return "", fmt.Errorf("scopes: %s is not among the token's (%s); a token is only narrowed", x, strings.Join(t.Scopes, ", "))
			}
		}
		t.Scopes = sc
		notes = append(notes, "scopes "+strings.Join(sc, ","))
	}
	if projects != nil {
		ps := slices.Compact(slices.Sorted(slices.Values(*projects)))
		ps = slices.DeleteFunc(ps, func(p string) bool { return p == "" })
		if len(ps) == 0 {
			return "", errors.New("projects: name at least one (no projects means all of them: that would widen the token)")
		}
		for _, p := range ps {
			if err := app.ValidProject(p); err != nil {
				return "", fmt.Errorf("projects: %w", err)
			}
			if len(t.Projects) > 0 && !slices.Contains(t.Projects, p) {
				return "", fmt.Errorf("projects: %s is not among the token's (%s); a token is only narrowed", p, strings.Join(t.Projects, ", "))
			}
		}
		t.Projects = ps
		notes = append(notes, "projects "+strings.Join(ps, ","))
	}
	return strings.Join(notes, " "), nil
}

// ciTrustWithUsage is a CI trust rule in its list, with its tokens' usage.
type ciTrustWithUsage struct {
	*store.CITrust
	Usage tokenUsageReport `json:"usage"`
}

func (s *Server) ciTrustUsage(ts []*store.CITrust, now time.Time) []ciTrustWithUsage {
	out := make([]ciTrustWithUsage, 0, len(ts))
	for _, t := range ts {
		u := s.usageOf(store.CIUsageKey(t.Project, t.Name))
		out = append(out, ciTrustWithUsage{CITrust: t, Usage: usageReport(t.Scopes, nil, t.Created, u, false, now)})
	}
	return out
}
