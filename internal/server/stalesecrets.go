package server

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Stale secret reminders: a project's `secrets` policy (app.SecretAge)
// names the env keys that are secrets (patterns) and how long they may go
// unchanged (max_age_days). When each key of an app or env group last
// changed comes from the key times kept next to the env history
// (store.EnvKeyChange); keys older than any record carry the env's
// creation as an estimate. Stale keys are listed per app and group, shown
// with their age on the app's env card (a service's own keys as
// "<service>:<KEY>"), observed as the alert kind
// secret_stale and summed up in the digest. A key the patterns do not
// name is a secret too when its value looks like a credential (#753,
// app.CredentialKind, worked out by the store: values are never read
// here), and an app's secret_keys / not_secret_keys override both.

// secretKeyAge is one env key's age; never its value.
type secretKeyAge struct {
	Key     string    `json:"key"`
	Changed time.Time `json:"changed"`
	AgeDays int       `json:"age_days"`
	// Estimated: no record of the key's last change (an env older than
	// the history): Changed is when the env was created, the key is at
	// least that old.
	Estimated bool `json:"estimated,omitempty"`
	Secret    bool `json:"secret"` // matches the project's patterns, a credential or secret_keys
	// Credential: the kind of credential the value looks like (never
	// the value), when the patterns do not name the key.
	Credential string `json:"credential,omitempty"`
	Stale      bool   `json:"stale"` // a secret older than max_age_days
	// Scheduled rotation (secretrotations.go): when the key rotates next,
	// or why a rule that covers it cannot rotate it.
	AutoRotate   bool      `json:"auto_rotate,omitempty"`
	NextRotation time.Time `json:"next_rotation,omitzero"`
	RotateSkip   string    `json:"rotate_skip,omitempty"`
	RotateStatus string    `json:"rotate_status,omitempty"`
}

// withRotations notes each key's scheduled rotation (by flat key).
func withRotations(ks []secretKeyAge, next map[string]rotationItem) []secretKeyAge {
	for i := range ks {
		if it, ok := next[ks[i].Key]; ok {
			ks[i].AutoRotate, ks[i].NextRotation, ks[i].RotateSkip, ks[i].RotateStatus = true, it.Next, it.Skip, it.Status
		}
	}
	return ks
}

// staleOwner is an app or env group with its secret keys.
type staleOwner struct {
	ID          string         `json:"id,omitempty"` // an app's ID
	Environment string         `json:"environment,omitempty"`
	Name        string         `json:"name"`
	Keys        []secretKeyAge `json:"keys"`
}

type staleReport struct {
	Project    string       `json:"project"`
	Configured bool         `json:"configured"` // the project has a policy
	MaxAgeDays int          `json:"max_age_days,omitempty"`
	Patterns   []string     `json:"patterns"`
	Stale      int          `json:"stale"` // stale keys in all
	Apps       []staleOwner `json:"apps"`
	Groups     []staleOwner `json:"groups"`
}

// keyAges turns key times into ages under the policy (nil: none), sorted
// by key; secretsOnly drops keys that are no secret. owner: the app (its
// secret_keys / not_secret_keys), nil for an env group.
func keyAges(pol *app.SecretAge, owner *app.App, changes map[string]store.EnvKeyChange, now time.Time, secretsOnly bool) []secretKeyAge {
	out := []secretKeyAge{}
	for _, k := range slices.Sorted(maps.Keys(changes)) {
		c := changes[k]
		svc, bare := app.SplitServiceEnvKey(k) // a service's key: "<service>:<KEY>"
		a := secretKeyAge{Key: k, Changed: c.Time, Estimated: c.Estimated, Secret: owner.IsSecretEnv(pol, svc, bare, c.Credential)}
		if !pol.Matches(bare) {
			a.Credential = c.Credential
		}
		if !c.Time.IsZero() && now.After(c.Time) {
			a.AgeDays = int(now.Sub(c.Time) / (24 * time.Hour))
		}
		a.Stale = a.Secret && pol != nil && pol.MaxAgeDays > 0 && a.AgeDays >= pol.MaxAgeDays
		if secretsOnly && !a.Secret {
			continue
		}
		out = append(out, a)
	}
	return out
}

// staleSecrets is the project's report: the stale keys of its apps and
// env groups (all: every secret key with its age).
func (s *Server) staleSecrets(p *app.Project, now time.Time, all bool) (*staleReport, error) {
	pol := p.Secrets
	rep := &staleReport{Project: p.Name, Configured: pol != nil && pol.MaxAgeDays > 0, Patterns: pol.KeyPatterns(), Apps: []staleOwner{}, Groups: []staleOwner{}}
	if pol != nil {
		rep.MaxAgeDays = pol.MaxAgeDays
	}
	keep := func(ks []secretKeyAge) []secretKeyAge {
		if all {
			return ks
		}
		return slices.DeleteFunc(ks, func(k secretKeyAge) bool { return !k.Stale })
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	slices.Sort(ids)
	for _, id := range ids {
		if !inProject(p.Name, id) {
			continue
		}
		changes, err := s.store.EnvKeyChanges(id)
		if err != nil {
			return nil, err
		}
		var owner *app.App
		if len(changes) > 0 {
			if owner, err = s.store.GetSpec(id); errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
		}
		ks := keep(keyAges(pol, owner, changes, now, true))
		if len(ks) == 0 {
			continue
		}
		parts := strings.SplitN(id, app.Sep, 3)
		o := staleOwner{ID: id, Name: parts[len(parts)-1], Keys: ks}
		if len(parts) == 3 {
			o.Environment = parts[1]
		}
		rep.Apps = append(rep.Apps, o)
	}
	groups, err := s.store.ListEnvGroups(p.Name)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		changes, err := s.store.EnvGroupKeyChanges(g.Project, g.Environment, g.Name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if ks := keep(keyAges(pol, nil, changes, now, true)); len(ks) > 0 {
			rep.Groups = append(rep.Groups, staleOwner{Environment: g.Environment, Name: g.Name, Keys: ks})
		}
	}
	for _, o := range slices.Concat(rep.Apps, rep.Groups) {
		for _, k := range o.Keys {
			if k.Stale {
				rep.Stale++
			}
		}
	}
	return rep, nil
}

// getStaleSecrets: GET /api/projects/{project}/stale-secrets[?all=true].
func (s *Server) getStaleSecrets(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	rep, err := s.staleSecrets(p, time.Now().UTC(), r.URL.Query().Get("all") == "true")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for i := range rep.Apps { // each key's scheduled rotation (secretrotations.go)
		rep.Apps[i].Keys = withRotations(rep.Apps[i].Keys, s.nextRotations(p, rep.Apps[i].ID))
	}
	writeJSON(w, rep)
}

// envAges: GET /api/apps/{name}/env/ages: every key of the app's own env
// with when it last changed, and whether the project counts it a stale
// secret.
func (s *Server) envAges(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var pol *app.SecretAge
	var proj *app.Project
	if a.Project != "" {
		if p, err := s.store.GetProject(a.Project); err == nil {
			pol, proj = p.Secrets, p
		}
	}
	changes, err := s.store.EnvKeyChanges(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := map[string]any{"patterns": pol.KeyPatterns(), "keys": withRotations(keyAges(pol, a, changes, time.Now().UTC(), false), s.nextRotations(proj, a.ID))}
	if pol != nil {
		out["max_age_days"] = pol.MaxAgeDays
	}
	writeJSON(w, out)
}

// ---------- alerts ----------

// staleSecretCache keeps the observations a while: ages move in days.
type staleSecretCache struct {
	staleMu      sync.Mutex
	staleAt      time.Time
	staleObs     []observation
	staleUnknown []string
	staleErr     error
}

const staleSecretEvery = 10 * time.Minute

// staleSecretObservations: one per stale key and period. The target is
// <owner>/<KEY>@<n>, n = the key's age in whole max_age_days: a key
// alerts when it goes stale and again each further period it stays
// unchanged. keep are the alert key prefixes of the keys still stale:
// their earlier periods stay firing (not resolved) until the key changes.
func (s *Server) staleSecretObservations(now time.Time) (obs []observation, keep []string, err error) {
	s.staleMu.Lock()
	defer s.staleMu.Unlock()
	if !s.staleAt.IsZero() && now.Sub(s.staleAt) < staleSecretEvery {
		return s.staleObs, s.staleUnknown, s.staleErr
	}
	s.staleObs, s.staleUnknown, s.staleErr = s.computeStaleSecretObservations(now)
	s.staleAt = now
	return s.staleObs, s.staleUnknown, s.staleErr
}

func (s *Server) computeStaleSecretObservations(now time.Time) ([]observation, []string, error) {
	projects, err := s.store.ListProjects()
	if err != nil {
		return nil, nil, err
	}
	var out []observation
	var keep []string
	for _, p := range projects {
		pol := p.Secrets
		if pol == nil || pol.MaxAgeDays < 1 || p.IsArchived() {
			continue
		}
		rep, err := s.staleSecrets(p, now, false)
		if err != nil {
			return nil, nil, err
		}
		add := func(owner, what, env, ws string, k secretKeyAge) {
			n := k.AgeDays / pol.MaxAgeDays
			prefix := owner + "/" + k.Key + "@"
			keep = append(keep, "secret_stale/"+prefix)
			age, est := k.AgeDays, ""
			if k.Estimated {
				est = " at least"
			}
			out = append(out, observation{kind: "secret_stale", target: fmt.Sprintf("%s%d", prefix, n), name: what, project: p.Name, env: env, ws: ws,
				value: float64(age), detail: func(float64) string {
					return fmt.Sprintf("env key %s of %s has not changed for%s %d days (the project's limit is %d days); rotate it and set the new value",
						k.Key, what, est, age, pol.MaxAgeDays)
				}})
		}
		for _, o := range rep.Apps {
			for _, k := range o.Keys {
				add(o.ID, "app "+strings.ReplaceAll(o.ID, app.Sep, "/"), o.Environment, o.Name, k)
			}
		}
		for _, g := range rep.Groups {
			env := g.Environment
			if env == "" {
				env = "_"
			}
			what := "env group " + p.Name + "/" + g.Name
			if g.Environment != "" {
				what = "env group " + p.Name + "/" + g.Environment + "/" + g.Name
			}
			for _, k := range g.Keys {
				add("group:"+p.Name+"/"+env+"/"+g.Name, what, g.Environment, "", k)
			}
		}
	}
	return out, keep, nil
}

// ---------- digest ----------

// digestStale is a stale key in the digest.
type digestStale struct {
	Owner     string `json:"owner"` // app p/e/name or group:<name>
	Key       string `json:"key"`
	AgeDays   int    `json:"age_days"`
	Estimated bool   `json:"estimated,omitempty"`
}

// digestStaleSecrets lists the project's stale keys, oldest first.
func digestStaleSecrets(rep *staleReport) []digestStale {
	out := []digestStale{}
	for _, o := range rep.Apps {
		for _, k := range o.Keys {
			out = append(out, digestStale{Owner: strings.ReplaceAll(o.ID, app.Sep, "/"), Key: k.Key, AgeDays: k.AgeDays, Estimated: k.Estimated})
		}
	}
	for _, g := range rep.Groups {
		name := "group " + g.Name
		if g.Environment != "" {
			name = "group " + g.Environment + "/" + g.Name
		}
		for _, k := range g.Keys {
			out = append(out, digestStale{Owner: name, Key: k.Key, AgeDays: k.AgeDays, Estimated: k.Estimated})
		}
	}
	slices.SortStableFunc(out, func(a, b digestStale) int { return b.AgeDays - a.AgeDays })
	return out
}
