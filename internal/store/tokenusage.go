package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Token usage, flotila/token-usage/user/<user>/<token id> and
// flotila/token-usage/ci/<project>/<rule>: which scopes (routeScopes
// classes) and projects an API token or a CI trust rule's tokens used,
// with the first and last use of each. Each replica keeps what it saw in
// memory and merges it in check-and-set at most every 5 minutes
// (server/tokenusage.go), so the record is the union of every replica's.
// No request paths or bodies are kept.
const tokenUsagePrefix = "flotila/token-usage/"

// UsageSpan is the first and last use of something.
type UsageSpan struct {
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

// Add widens the span to include at.
func (u *UsageSpan) Add(at time.Time) {
	if u.First.IsZero() || at.Before(u.First) {
		u.First = at
	}
	if at.After(u.Last) {
		u.Last = at
	}
}

// merge widens the span to include o.
func (u *UsageSpan) merge(o UsageSpan) {
	if !o.First.IsZero() {
		u.Add(o.First)
	}
	if !o.Last.IsZero() {
		u.Add(o.Last)
	}
}

// UnmarshalJSON reads the scope "db" of records from before the add-on
// rename as "addons".
func (t *TokenUsage) UnmarshalJSON(b []byte) error {
	type plain TokenUsage
	if err := json.Unmarshal(b, (*plain)(t)); err != nil {
		return err
	}
	if old, ok := t.Scopes["db"]; ok {
		sp := t.Scopes["addons"]
		sp.merge(old)
		t.Scopes["addons"] = sp
		delete(t.Scopes, "db")
	}
	return nil
}

// TokenUsage is what one credential used.
type TokenUsage struct {
	UsageSpan
	// Scopes: per scope the route classes used (and the extra scopes a
	// handler checked, like env in an app save).
	Scopes map[string]UsageSpan `json:"scopes,omitempty"`
	// Projects: per project the requests about it.
	Projects map[string]UsageSpan `json:"projects,omitempty"`
	// Elsewhere: work about no single project that a token limited to
	// projects could not do (cluster routes, admin reads, routes naming
	// projects in the body): while it is set, narrowing to projects is
	// never suggested.
	Elsewhere *UsageSpan `json:"elsewhere,omitempty"`
}

// Note records one use: about project ("": none), or outside any
// project when outside is set.
func (u *TokenUsage) Note(scope, project string, outside bool, at time.Time) {
	u.Add(at)
	if u.Scopes == nil {
		u.Scopes = map[string]UsageSpan{}
	}
	addSpan(u.Scopes, scope, at)
	if project != "" {
		if u.Projects == nil {
			u.Projects = map[string]UsageSpan{}
		}
		addSpan(u.Projects, project, at)
	}
	if outside {
		if u.Elsewhere == nil {
			u.Elsewhere = &UsageSpan{}
		}
		u.Elsewhere.Add(at)
	}
}

func addSpan(m map[string]UsageSpan, k string, at time.Time) {
	sp := m[k]
	sp.Add(at)
	m[k] = sp
}

func mergeSpans(dst *map[string]UsageSpan, src map[string]UsageSpan) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = map[string]UsageSpan{}
	}
	for k, v := range src {
		sp := (*dst)[k]
		sp.merge(v)
		(*dst)[k] = sp
	}
}

// Merge adds o's uses to u.
func (u *TokenUsage) Merge(o *TokenUsage) {
	if o == nil {
		return
	}
	u.merge(o.UsageSpan)
	mergeSpans(&u.Scopes, o.Scopes)
	mergeSpans(&u.Projects, o.Projects)
	if o.Elsewhere != nil {
		if u.Elsewhere == nil {
			u.Elsewhere = &UsageSpan{}
		}
		u.Elsewhere.merge(*o.Elsewhere)
	}
}

// Clone is a deep copy.
func (u *TokenUsage) Clone() *TokenUsage {
	c := &TokenUsage{}
	c.Merge(u)
	return c
}

// TokenUsageKey is an API token's usage key; CIUsageKey a CI rule's.
func TokenUsageKey(user, id string) string   { return "user/" + user + "/" + id }
func CIUsageKey(project, rule string) string { return "ci/" + project + "/" + rule }

func tokenUsagePath(key string) string { return tokenUsagePrefix + key }

// GetTokenUsage reads a credential's usage (none: nil).
func (s *Store) GetTokenUsage(key string) (*TokenUsage, error) {
	v, _, err := s.c.Variables().Peek(tokenUsagePath(key), Stale)
	if err != nil || v == nil {
		return nil, err
	}
	u := &TokenUsage{}
	if err := json.Unmarshal([]byte(v.Items["usage"]), u); err != nil {
		return nil, fmt.Errorf("decode token usage %s: %w", key, err)
	}
	return u, nil
}

// AddTokenUsage merges uses into a credential's record check-and-set,
// retrying a few times when another replica wrote it meanwhile.
func (s *Store) AddTokenUsage(key string, add *TokenUsage) error {
	path := tokenUsagePath(key)
	var err error
	for range 4 {
		var v *api.Variable
		v, _, err = s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		u := &TokenUsage{}
		if v == nil {
			v = &api.Variable{Path: path}
		} else if json.Unmarshal([]byte(v.Items["usage"]), u) != nil {
			u = &TokenUsage{} // unreadable: start again
		}
		u.Merge(add)
		b, merr := json.Marshal(u)
		if merr != nil {
			return merr
		}
		v.Items = api.VariableItems{"usage": string(b)}
		if err = s.checkedPut(v); err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return err
}

// DeleteTokenUsage removes a credential's record.
func (s *Store) DeleteTokenUsage(key string) error {
	_, err := s.c.Variables().Delete(tokenUsagePath(key), nil)
	return err
}

// TokenUsageKeys lists the keys of every usage record (the sweep of
// records whose token or rule is gone).
func (s *Store) TokenUsageKeys() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(tokenUsagePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(metas))
	for _, m := range metas {
		out = append(out, m.Path[len(tokenUsagePrefix):])
	}
	return out, nil
}
