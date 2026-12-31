package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// Logos of registry templates. The control plane reads them from the
// registry when a browser first asks and keeps them in memory, so the
// browser talks to flotila alone and Nomad stores no images.

const (
	logoTTL     = 24 * time.Hour
	logoRetry   = 10 * time.Minute // after a failed read
	logoTimeout = 10 * time.Second
	logoEntries = 1000 // of at most 64 KiB; one of the official registry is ~4 KiB
)

type logoEntry struct {
	data  []byte // nil: could not be read
	until time.Time
}

type logoCache struct {
	mu  sync.Mutex
	m   map[string]logoEntry
	sem chan struct{} // reads from registries at once
}

var templateLogos = &logoCache{m: map[string]logoEntry{}, sem: make(chan struct{}, 8)}

// get returns the logo at base for name, nil when there is none to show. An
// old copy serves on when the registry does not answer.
func (c *logoCache) get(ctx context.Context, base, name string) []byte {
	key := base + " " + name
	look := func() (logoEntry, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		e, ok := c.m[key]
		return e, ok && time.Now().Before(e.until)
	}
	if e, fresh := look(); fresh {
		return e.data
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return nil
	}
	old, fresh := look() // another request may have read it meanwhile
	if fresh {
		return old.data
	}
	// A browser that scrolls away does not make a failure to remember.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logoTimeout)
	defer cancel()
	e := logoEntry{until: time.Now().Add(logoTTL)}
	var err error
	if e.data, err = templates.FetchLogo(fctx, templateHTTP, base, name); err != nil {
		slog.Debug("template logo", "template", name, "err", err)
		e = logoEntry{data: old.data, until: time.Now().Add(logoRetry)}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= logoEntries {
		clear(c.m)
	}
	c.m[key] = e
	return e.data
}

// templateUpstream: what a registry says about its templates' projects,
// with the logos' addresses here. Only shown, so a failed read is none.
func (s *Server) templateUpstream(registry string) map[string]*templates.Upstream {
	up, err := s.store.TemplateUpstream(registry)
	if err != nil {
		slog.Warn("template projects", "registry", registry, "err", err)
		return nil
	}
	for name, u := range up {
		if u.HasLogo {
			u.Logo = "/api/template-logos/" + url.PathEscape(registry) + "/" + url.PathEscape(name)
		}
	}
	return up
}

// getTemplateLogo serves a registry template's logo. Only templates the
// registry lists with one are read from it.
func (s *Server) getTemplateLogo(w http.ResponseWriter, r *http.Request) {
	reg, name := r.PathValue("name"), r.PathValue("template")
	if app.ValidSegment("registry", reg) != nil || app.ValidSegment("template", name) != nil {
		httpErr(w, 404, store.ErrNotFound)
		return
	}
	rec, err := s.store.GetTemplateRegistry(reg)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	up, err := s.store.TemplateUpstream(reg)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	base, err := templates.BaseURL(rec.URL, rec.Ref)
	if u := up[name]; err != nil || u == nil || !u.HasLogo {
		httpErr(w, 404, store.ErrNotFound)
		return
	}
	b := templateLogos.get(r.Context(), base, name)
	if b == nil {
		httpErr(w, 404, errors.New("the registry's logo could not be read"))
		return
	}
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(b)
}
