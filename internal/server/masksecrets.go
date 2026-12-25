package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/mask"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Masking secret env values in an app's output (#723): what flotila
// shows of an app's output (its logs, build output, runs, cron run
// tails, explain's log lines, central log search and terminal recording
// playback) passes through a matcher of the app's secret values, built
// here from the variables its tasks read and never sent anywhere: the
// app's env and service env, its links' passwords and the resolved env
// (env groups, ${{db.URL}}, external secrets). A value is secret when its
// key matches the project's stale-secret patterns (or the defaults),
// when it is a build secret, or when it is a URL with a password; a value
// shorter than mask.MinLen, a boolean, a number or one of the app's own
// domains is left alone. A match becomes ••••<KEY> and is recorded as a
// secret_in_logs finding (an event once per app, key and day). A
// project's logs.mask_secrets: false turns it off.

// maskCheckEvery is how long a matcher is used before the variables it
// was built from are checked again (their modify indexes).
const maskCheckEvery = 10 * time.Second

type secretMaskEntry struct {
	m       *mask.Matcher
	sig     string
	checked time.Time
	project string
}

type secretMaskCache struct {
	mu      sync.Mutex
	entries map[string]*secretMaskEntry
	// seen: app + "\x00" + key -> the UTC day it was last reported by
	// this replica (fewer store writes; the store dedupes across replicas).
	seen    map[string]string
	seenDay string
}

// appMask is the matcher of an app's secrets (nil: nothing to mask, the
// project turned masking off, or the app cannot be read).
func (s *Server) appMask(appID string) *mask.Matcher {
	if appID == "" {
		return nil
	}
	c := &s.masks
	c.mu.Lock()
	e := c.entries[appID]
	c.mu.Unlock()
	now := time.Now()
	if e != nil && now.Sub(e.checked) < maskCheckEvery {
		return e.m
	}
	sig, err := s.maskSig(appID)
	if err != nil {
		if e != nil {
			return e.m // Nomad unreachable: the last one
		}
		return nil
	}
	if e != nil && e.sig == sig {
		c.mu.Lock()
		e.checked = now
		c.mu.Unlock()
		return e.m
	}
	m, project, err := s.buildAppMask(appID)
	if errors.Is(err, store.ErrNotFound) {
		m, err = nil, nil // not an app (a database's job): remembered as nothing to mask
	}
	if err != nil {
		slog.Warn("secret masking: building the matcher failed", "app", appID, "error", err)
		if e != nil {
			return e.m
		}
		return nil
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]*secretMaskEntry{}
	}
	if len(c.entries) > 5000 { // bounded: drop the lot rather than grow
		clear(c.entries)
	}
	c.entries[appID] = &secretMaskEntry{m: m, sig: sig, checked: now, project: project}
	c.mu.Unlock()
	return m
}

// maskSig identifies the versions of what an app's matcher is built
// from: its env and link variables, service env, record and project.
func (s *Server) maskSig(appID string) (string, error) {
	q := func() *api.QueryOptions { return &api.QueryOptions{AllowStale: true} }
	var parts []string
	list := func(prefix string, keep func(path string) bool) error {
		metas, _, err := s.nomad.Variables().PrefixList(prefix, q())
		if err != nil {
			return err
		}
		for _, m := range metas {
			if keep(m.Path) {
				parts = append(parts, fmt.Sprintf("%s=%d", m.Path, m.ModifyIndex))
			}
		}
		return nil
	}
	base := store.EnvPath(appID)
	if err := list(base, func(p string) bool {
		rest, ok := strings.CutPrefix(p, base)
		return ok && (rest == "" || strings.HasPrefix(rest, "/") && !strings.Contains(rest[1:], "/"))
	}); err != nil {
		return "", err
	}
	exact := func(path string) func(string) bool { return func(p string) bool { return p == path } }
	for _, path := range []string{app.ServiceEnvPath(appID), "flotila/apps/" + appID} {
		if err := list(path, exact(path)); err != nil {
			return "", err
		}
	}
	if project, _, ok := strings.Cut(appID, app.Sep); ok {
		path := "flotila/projects/" + project
		if err := list(path, exact(path)); err != nil {
			return "", err
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ","), nil
}

// buildAppMask reads the app and the variables its tasks read.
func (s *Server) buildAppMask(appID string) (*mask.Matcher, string, error) {
	a, err := s.store.Get(appID)
	if err != nil {
		return nil, "", err
	}
	sa := &app.SecretAge{}
	if a.Project != "" {
		if p, err := s.store.GetProject(a.Project); err == nil {
			if !p.Logs.MasksSecrets() {
				return nil, a.Project, nil
			}
			if p.Secrets != nil {
				sa.Patterns = append(slices.Clone(app.DefaultSecretPatterns), p.Secrets.Patterns...)
			}
		}
	}
	links := map[string]map[string]string{}
	for _, sv := range a.Services {
		items, err := s.store.GetVar("default", render.LinkPath(a.ID, sv.Name))
		if err != nil {
			return nil, a.Project, err
		}
		links[sv.Name] = items
	}
	return mask.New(appSecrets(a, sa, links)), a.Project, nil
}

// appSecrets lists an app's secret values (links: the items of each
// service's link variable).
func appSecrets(a *app.App, sa *app.SecretAge, links map[string]map[string]string) []mask.Secret {
	var domains []string
	for _, sv := range a.Services {
		domains = append(domains, sv.Domains...)
	}
	build := map[string]bool{}
	if a.Source != nil {
		for _, k := range a.Source.BuildSecrets {
			build[k] = true
		}
	}
	var out []mask.Secret
	add := func(k, v string) {
		if mask.Eligible(v, domains...) {
			out = append(out, mask.Secret{Key: k, Value: v})
		}
	}
	fromEnv := func(env map[string]string, svc string) {
		for _, k := range slices.Sorted(maps.Keys(env)) {
			v := env[k]
			pw := urlPassword(v)
			// a key the patterns name, a credential by its value (#753)
			// or one secret_keys names; not_secret_keys wins over both
			if a.IsSecretEnv(sa, svc, k, app.CredentialKind(v)) || build[k] {
				add(k, v)
			} else if pw != "" {
				add(k, v) // the whole URL, then its password
			}
			if pw != "" {
				add(k, pw)
			}
		}
	}
	fromEnv(a.Env, "")
	for _, sv := range a.Services {
		fromEnv(sv.Env, sv.Name)
	}
	linkEnv := func(db string) string {
		for _, l := range a.Databases {
			if l.DB == db && l.Env != "" {
				return l.Env
			}
		}
		name := db
		if i := strings.LastIndex(db, app.Sep); i >= 0 {
			name = db[i+len(app.Sep):]
		}
		return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name)) + "_PASSWORD"
	}
	for _, svc := range slices.Sorted(maps.Keys(links)) {
		items := links[svc]
		for _, k := range slices.Sorted(maps.Keys(items)) {
			v := items[k]
			switch {
			case k == render.ResolvedEnvKey:
				var env map[string]string
				if json.Unmarshal([]byte(v), &env) == nil {
					fromEnv(env, svc)
				}
			case strings.HasPrefix(k, "_"): // addresses, config files
			case strings.HasPrefix(k, "user--"):
				add(linkEnv(strings.TrimPrefix(k, "user--")), v)
			default: // a linked database's password
				add(linkEnv(k), v)
			}
		}
	}
	return out
}

// urlPassword is the password of a URL value ("" when it has none).
func urlPassword(v string) string {
	if !strings.Contains(v, "://") || !strings.Contains(v, "@") {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || u.User == nil {
		return ""
	}
	pw, _ := u.User.Password()
	return pw
}

// maskHit records the keys found in an app's output: a secret_in_logs
// event once per app, key and day.
func (s *Server) maskHit(appID, source string, keys []string) {
	if len(keys) == 0 {
		return
	}
	c := &s.masks
	day := time.Now().UTC().Format(time.DateOnly)
	var fresh []string
	c.mu.Lock()
	if c.seenDay != day || c.seen == nil {
		c.seen, c.seenDay = map[string]string{}, day
	}
	for _, k := range keys {
		if c.seen[appID+"\x00"+k] != day {
			c.seen[appID+"\x00"+k] = day
			fresh = append(fresh, k)
		}
	}
	c.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	go func() {
		if s.writable() != nil {
			return
		}
		now := time.Now()
		reported, err := s.store.NoteSecretLeaks(appID, source, fresh, now)
		if err != nil {
			slog.Warn("secret masking: recording a finding failed", "app", appID, "error", err)
			c.mu.Lock()
			for _, k := range fresh {
				delete(c.seen, appID+"\x00"+k) // try again next time
			}
			c.mu.Unlock()
			return
		}
		project, _, _ := strings.Cut(appID, app.Sep)
		for _, k := range reported {
			s.emit(store.Event{Time: now.UTC(), Type: "secret_in_logs", Project: project, Name: appID,
				Detail: fmt.Sprintf("the app printed the value of %s (in its %s); flotila masked it, but whoever reads the output elsewhere (log drains, the app's own files) sees it", k, source)})
		}
	}()
}

// maskString masks one text of an app's output.
func (s *Server) maskString(appID, source, text string) string {
	m := s.appMask(appID)
	if m == nil {
		return text
	}
	out, keys := m.String(text)
	s.maskHit(appID, source, keys)
	return out
}

// maskLines masks lines of an app's output in place.
func (s *Server) maskLines(appID, source string, lines []string) []string {
	m := s.appMask(appID)
	if m == nil {
		return lines
	}
	var all []string
	for i, l := range lines {
		out, keys := m.String(l)
		lines[i] = out
		for _, k := range keys {
			if !slices.Contains(all, k) {
				all = append(all, k)
			}
		}
	}
	s.maskHit(appID, source, all)
	return lines
}

// logEntryApp is the app whose output a central log line is ("" when
// none): the app's own job, its cron, run and release jobs, its builds.
func logEntryApp(e logEntry) string {
	if e.Project != "" && e.Environment != "" && e.App != "" {
		return app.MakeID(e.Project, e.Environment, e.App)
	}
	switch e.Namespace {
	case "", "default":
		job, _, _ := strings.Cut(e.Job, "/") // a periodic run's child
		if parts := strings.Split(job, app.Sep); len(parts) > 3 {
			return strings.Join(parts[:3], app.Sep)
		}
	case render.SystemNamespace:
		if id, ok := strings.CutPrefix(e.Job, render.BuildJobID("")); ok && strings.Count(id, app.Sep) == 2 {
			return id
		}
	}
	return ""
}

// logMasker masks central log lines by their app (appMask is a map
// lookup between checks, so a live tail follows env changes).
type logMasker struct{ s *Server }

func (s *Server) newLogMasker() *logMasker { return &logMasker{s: s} }

// entry masks a line and says whether to keep it: a line the text
// search q found only inside a secret (q no longer in it once masked) is
// dropped, so the search cannot be used to guess a value piece by piece.
func (lm *logMasker) entry(e *logEntry, q string) bool {
	id := logEntryApp(*e)
	if id == "" {
		return true
	}
	m := lm.s.appMask(id)
	if m == nil {
		return true
	}
	var keys []string
	e.Message, keys = m.String(e.Message)
	lm.s.maskHit(id, "central logs", keys)
	q = strings.TrimSpace(q)
	return len(keys) == 0 || q == "" || strings.Contains(strings.ToLower(e.Message), strings.ToLower(q))
}

// dismissSecretLeaks: DELETE /api/apps/{name}/security/secret-leaks
// forgets the keys the app printed (after fixing the app); a new leak is
// reported again.
func (s *Server) dismissSecretLeaks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("name")
	if _, err := s.store.GetSpec(id); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteSecretLeaks(id); err != nil {
		httpErr(w, 500, err)
		return
	}
	c := &s.masks
	c.mu.Lock()
	for k := range c.seen {
		if strings.HasPrefix(k, id+"\x00") {
			delete(c.seen, k)
		}
	}
	c.mu.Unlock()
	w.WriteHeader(204)
}
