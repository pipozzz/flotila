package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// Template registries: external sources of templates, cached in Nomad
// Variables by a refresh (on save, on demand, and by a background loop
// under a lease). Listing and deploying read only the cache.

const (
	defaultRegistryRefreshHours = 24
	templateRegistryLease       = 2 * time.Minute
)

// templateHTTP fetches registries (a variable for tests).
// Registries are an admin's: private networks allowed (netguard).
var templateHTTP = netguard.Private.Client(20 * time.Second)

// The official registry (github.com/pipozzz/flotila-templates): the built-in
// templates and many more, its index signed by its CI. The UI adds the same
// one (web/src/lib/registries.js, compared by a test).
const (
	officialRegistryName = "official"
	officialRegistryURL  = "https://github.com/pipozzz/flotila-templates"
	officialRegistryRef  = "main"
	officialRegistryKey  = "qhGru9XXLsTEfC0nfHoO2oM6Dyjyk4pvogNY3nQ5iTc="
	// registryRetry: a failed refresh is tried again after this long (or
	// after refresh_hours when that is sooner).
	registryRetry = time.Hour
)

// isOfficialRegistry: the official repository, under any name or ref.
func isOfficialRegistry(r *store.TemplateRegistry) bool {
	u := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(r.URL), "/"), ".git"))
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	return strings.TrimPrefix(u, "www.") == strings.TrimPrefix(officialRegistryURL, "https://")
}

// seedOfficialRegistry gives a cluster that was just installed the official
// registry; the background loop fetches it. Called only for data that never
// had a schema version, so an upgrade neither adds it nor brings a removed
// one back. What bootstrap.sh stores before the first start (the apps
// domain, join keys) does not make a cluster an old one; users, projects,
// apps and add-ons do.
func (s *Server) seedOfficialRegistry() error {
	if s.dev {
		return nil
	}
	has, err := s.store.HasUsers()
	if err != nil || has {
		return err
	}
	for _, list := range []func() ([]string, error){s.store.ProjectPaths, s.store.AppPaths, s.store.DBPaths, s.store.TemplateRegistryPaths} {
		if l, err := list(); err != nil || len(l) > 0 {
			return err
		}
	}
	slog.Info("template registries: new cluster, adding the official one", "url", officialRegistryURL)
	return s.store.PutTemplateRegistry(&store.TemplateRegistry{Name: officialRegistryName, URL: officialRegistryURL, Ref: officialRegistryRef,
		PublicKey: officialRegistryKey, RefreshHours: defaultRegistryRefreshHours})
}

// registryDue: whether the background loop refreshes it now.
func registryDue(r *store.TemplateRegistry, now time.Time) bool {
	if r.RefreshHours <= 0 {
		return false
	}
	every := time.Duration(r.RefreshHours) * time.Hour
	if r.Error != "" {
		every = min(every, registryRetry)
	}
	return now.Sub(r.CheckedAt) >= every
}

var registryRefreshMu sync.Mutex // one refresh at a time on this replica

type tplRegistryBody struct {
	URL          string `json:"url"`
	Ref          string `json:"ref"`
	PublicKey    string `json:"public_key"`
	RefreshHours *int   `json:"refresh_hours"`
}

func (s *Server) listTemplateRegistries(w http.ResponseWriter, r *http.Request) {
	regs, err := s.store.ListTemplateRegistries()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, regs)
}

func (s *Server) getTemplateRegistry(w http.ResponseWriter, r *http.Request) {
	reg, err := s.store.GetTemplateRegistry(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, reg)
}

// putTemplateRegistry adds or changes a registry and refreshes it at once;
// a failed refresh is reported in the record (error), not as a failed save.
func (s *Server) putTemplateRegistry(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := app.ValidSegment("registry", name); err != nil {
		httpErr(w, 422, err)
		return
	}
	var b tplRegistryBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	b.URL, b.Ref, b.PublicKey = strings.TrimSpace(b.URL), strings.TrimSpace(b.Ref), strings.TrimSpace(b.PublicKey)
	if _, err := templates.BaseURL(b.URL, b.Ref); err != nil {
		httpErr(w, 422, err)
		return
	}
	if b.PublicKey != "" {
		if _, err := templates.ParsePublicKey(b.PublicKey); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if b.RefreshHours != nil && (*b.RefreshHours < 0 || *b.RefreshHours > 24*30) {
		httpErr(w, 422, errors.New("refresh_hours: 0 (only on demand) to 720"))
		return
	}
	old, err := s.store.GetTemplateRegistry(name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	reg := &store.TemplateRegistry{Name: name, RefreshHours: defaultRegistryRefreshHours}
	if old != nil {
		reg = old
	}
	if old != nil && (old.URL != b.URL || old.Ref != b.Ref || old.PublicKey != b.PublicKey) {
		// Another source: nothing of the old one may stay cached.
		if err := s.store.DeleteTemplateRegistry(name); err != nil {
			httpErr(w, 500, err)
			return
		}
		*reg = store.TemplateRegistry{Name: name, RefreshHours: old.RefreshHours}
	}
	reg.URL, reg.Ref, reg.PublicKey = b.URL, b.Ref, b.PublicKey
	if b.RefreshHours != nil {
		reg.RefreshHours = *b.RefreshHours
	}
	if err := s.store.PutTemplateRegistry(reg); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.refreshTemplateRegistry(r.Context(), reg))
}

func (s *Server) deleteTemplateRegistry(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	reg, err := s.store.GetTemplateRegistry(name)
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	if err := s.store.DeleteTemplateRegistry(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if isOfficialRegistry(reg) {
		// The admin decided: the setup checklist does not ask for it again.
		mark := store.SetupMark{At: time.Now().UTC(), By: who(r).Name}
		if _, err := s.store.UpdateSetup(func(st *store.Setup) error {
			if st.Skipped == nil {
				st.Skipped = map[string]store.SetupMark{}
			}
			st.Skipped["templates"] = mark
			return nil
		}); err != nil {
			slog.Warn("template registry removed: setup step", "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// postTemplateRegistryRefresh refreshes now; 502 when the refresh failed
// (the last good cache stays).
func (s *Server) postTemplateRegistryRefresh(w http.ResponseWriter, r *http.Request) {
	reg, err := s.store.GetTemplateRegistry(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	reg = s.refreshTemplateRegistry(r.Context(), reg)
	if reg.Error != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]any{"error": reg.Error, "registry": reg})
		return
	}
	writeJSON(w, reg)
}

// refreshTemplateRegistry fetches a registry and brings its cache in line
// with the index: new and changed templates are written, templates the
// index no longer lists are removed. A template that fails its checks keeps
// its last cached copy; a fetch that fails as a whole changes no template.
// The outcome is saved in the registry record, which is returned. It runs
// to its end when the request that asked for it goes away (a closed tab, a
// proxy's timeout): the next look at the registry shows the outcome.
func (s *Server) refreshTemplateRegistry(ctx context.Context, reg *store.TemplateRegistry) *store.TemplateRegistry {
	registryRefreshMu.Lock()
	defer registryRefreshMu.Unlock()
	now := time.Now().UTC()
	reg.CheckedAt = now
	err := func() error {
		base, err := templates.BaseURL(reg.URL, reg.Ref)
		if err != nil {
			return err
		}
		var pub []byte
		if reg.PublicKey != "" {
			if pub, err = templates.ParsePublicKey(reg.PublicKey); err != nil {
				return err
			}
		}
		cached, err := s.store.CachedTemplates(reg.Name)
		if err != nil {
			return err
		}
		have := map[string]string{}
		for _, c := range cached {
			have[c.Name] = c.SHA256
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		f, err := templates.Fetch(ctx, templateHTTP, base, pub, func(name, sum string) bool { return have[name] == sum })
		if err != nil {
			return err
		}
		for _, e := range f.Entries {
			if src, ok := f.Sources[e.Name]; ok {
				if err := s.store.PutCachedTemplate(reg.Name, &store.CachedTemplate{Name: e.Name, Version: e.Version, SHA256: e.SHA256, Source: src}); err != nil {
					return err
				}
				have[e.Name] = e.SHA256
			}
		}
		for _, c := range cached {
			if !slices.ContainsFunc(f.Entries, func(e templates.IndexEntry) bool { return e.Name == c.Name }) {
				if err := s.store.DeleteCachedTemplate(reg.Name, c.Name); err != nil {
					return err
				}
				delete(have, c.Name)
			}
		}
		// Logos and stars are only shown: without them (or when they cannot
		// be read, which keeps the last ones) the templates are as good.
		if up, err := templates.FetchUpstream(ctx, templateHTTP, base); err != nil {
			slog.Warn("template registry refresh: projects", "registry", reg.Name, "err", err)
		} else {
			for n := range up {
				if have[n] == "" {
					delete(up, n)
				}
			}
			if err := s.store.PutTemplateUpstream(reg.Name, up); err != nil {
				slog.Warn("template registry refresh: projects", "registry", reg.Name, "err", err)
			}
		}
		reg.Revision, reg.Signed, reg.RefreshedAt = f.Revision, f.Signed, now
		reg.Templates, reg.Problems = len(have), nil
		if len(f.Problems) > 0 {
			reg.Problems = f.Problems
		}
		return nil
	}()
	reg.Error = ""
	if err != nil {
		reg.Error = err.Error()
		slog.Warn("template registry refresh", "registry", reg.Name, "err", err)
	}
	// Keep what an admin changed meanwhile; only the refresh's fields are ours.
	if cur, gerr := s.store.GetTemplateRegistry(reg.Name); gerr == nil && cur.URL == reg.URL && cur.Ref == reg.Ref && cur.PublicKey == reg.PublicKey {
		reg.RefreshHours = cur.RefreshHours
	} else if gerr == nil || errors.Is(gerr, store.ErrNotFound) {
		return reg // deleted or pointed elsewhere while fetching: write nothing
	}
	if perr := s.store.PutTemplateRegistry(reg); perr != nil {
		slog.Warn("template registry refresh: save", "registry", reg.Name, "err", perr)
	}
	return reg
}

// TemplateRegistries runs on every replica; the lease holder refreshes the
// registries whose refresh_hours have passed since their last attempt.
func (s *Server) TemplateRegistries(ctx context.Context, every time.Duration) {
	// At the start too: a new cluster's gallery fills right away.
	s.loopRun("template-registries", func() { s.templateRegistriesOnce(ctx, time.Now().UTC()) })
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("template-registries", func() { s.templateRegistriesOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) templateRegistriesOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeTemplateRegistryLease(replicaID, now, now.Add(templateRegistryLease)); err != nil || !held {
		return
	}
	regs, err := s.store.ListTemplateRegistries()
	if err != nil {
		slog.Warn("template registries: list", "err", err)
		return
	}
	for _, r := range regs {
		if registryDue(r, now) {
			s.refreshTemplateRegistry(ctx, r)
		}
	}
}
