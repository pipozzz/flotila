package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Registry credentials (admin): pull credentials per registry host. Every
// app task reads its image's credentials from its own workload-identity
// path (render.PullAuthPath); the control plane keeps those copies in step
// with the registry list, so adding, changing or removing credentials needs
// no redeploy (they are used at the next image pull). Image watches list
// tags with them too.

var registryHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?$`)

// registryHost canonicalizes a host the way image references are parsed
// (docker.io and index.docker.io are registry-1.docker.io).
func registryHost(h string) string { return registry.Parse(h + "/x").Host }

type registryView struct {
	Host        string `json:"host"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	Apps        int    `json:"apps"` // apps whose image is on this host
}

func (s *Server) listRegistries(w http.ResponseWriter, r *http.Request) {
	regs, err := s.store.ListRegistries()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	count := map[string]int{}
	if names, err := s.store.List(); err == nil {
		for _, n := range names {
			if a, err := s.store.Get(n); err == nil && a.Image != "" {
				count[registry.Parse(a.Image).Host]++
			}
		}
	}
	out := []registryView{}
	for _, g := range regs {
		out = append(out, registryView{Host: g.Host, Username: g.Username, HasPassword: g.Password != "", Apps: count[g.Host]})
	}
	writeJSON(w, out)
}

func (s *Server) putRegistry(w http.ResponseWriter, r *http.Request) {
	var g store.Registry
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&g); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !registryHostRe.MatchString(r.PathValue("host")) {
		httpErr(w, 422, fmt.Errorf("host %q: a registry host like ghcr.io or registry.example.com:5000", r.PathValue("host")))
		return
	}
	g.Host = registryHost(r.PathValue("host"))
	old, err := s.store.GetRegistry(g.Host)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if g.Password == "" && old != nil {
		g.Password = old.Password // write-only: omitted keeps
	}
	if g.Username == "" || g.Password == "" {
		httpErr(w, 422, errors.New("username and password (or token) are required"))
		return
	}
	if err := s.store.PutRegistry(&g); err != nil {
		httpErr(w, 500, err)
		return
	}
	n, err := s.resyncPullAuth(g.Host)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("saved, but copying to apps failed (retried on their next deploy): %w", err))
		return
	}
	writeJSON(w, registryView{Host: g.Host, Username: g.Username, HasPassword: true, Apps: n})
}

func (s *Server) deleteRegistry(w http.ResponseWriter, r *http.Request) {
	host := registryHost(r.PathValue("host"))
	if _, err := s.store.GetRegistry(host); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if err := s.store.DeleteRegistry(host); err != nil {
		httpErr(w, 500, err)
		return
	}
	if _, err := s.resyncPullAuth(host); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resyncPullAuth refreshes the credential copies of every app with an
// image on host (its own or a sidecar's).
func (s *Server) resyncPullAuth(host string) (int, error) {
	names, err := s.store.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		a, err := s.store.Get(name)
		if err != nil || !slices.ContainsFunc(pullAuthCopies(a), func(c pullCopy) bool { return c.image != "" && registry.Parse(c.image).Host == host }) {
			continue
		}
		n++
		if err := s.syncPullAuth(a, nil); err != nil {
			return n, fmt.Errorf("%s: %w", a.ID, err)
		}
	}
	return n, nil
}

// pullCopy is one task's copy of the pull credentials of its image.
type pullCopy struct{ path, image string }

// pullAuthCopies are the credential copies an app's tasks read: the app
// image's for its services, cron entries and release command, and each
// sidecar's image's (its own or the app's, sidecars.go).
func pullAuthCopies(a *app.App) []pullCopy {
	var ps []pullCopy
	for _, sv := range a.Services {
		ps = append(ps, pullCopy{render.PullAuthPath(a.ID, sv.Name), a.Image})
		for _, sc := range sv.Sidecars {
			ps = append(ps, pullCopy{render.PullAuthTaskPath(a.ID, sv.Name, sc.Name), cmp.Or(sc.Image, a.Image)})
		}
		if len(sv.SeedVolumes()) > 0 {
			ps = append(ps, pullCopy{render.PullAuthTaskPath(a.ID, sv.Name, app.SeedTask), a.Image})
		}
	}
	for _, c := range a.Cron {
		ps = append(ps, pullCopy{render.PullAuthPath(app.CronJobID(a.ID, c.Name), render.CronGroup), a.Image})
	}
	if len(a.Release) > 0 {
		ps = append(ps, pullCopy{render.PullAuthPath(app.ReleaseJobID(a.ID), render.ReleaseGroup), a.Image})
	}
	return ps
}

// pullAuthItems are the stored credentials of image's registry (nil:
// none); an app's tasks get projectPullItems (its project's login in the
// managed registry).
func (s *Server) pullAuthItems(image string) (map[string]string, error) {
	if image == "" {
		return nil, nil
	}
	g, err := s.store.GetRegistry(registry.Parse(image).Host)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return map[string]string{"username": g.Username, "password": g.Password}, nil
}

// syncPullAuth writes the credentials of the registry of each task's
// image to its path (or removes them), and removes the copies of
// services, sidecars and cron entries old had and a has not. Call it
// before registering the jobs: a task started without its copy pulls
// anonymously.
func (s *Server) syncPullAuth(a, old *app.App) error {
	want := map[string]bool{}
	byImage := map[string]map[string]string{}
	mode := s.modeOnce()
	for _, c := range pullAuthCopies(a) {
		items, ok := byImage[c.image]
		if !ok {
			var err error
			if items, err = s.projectPullItems(a.Project, c.image, mode); err != nil {
				return err
			}
			byImage[c.image] = items
		}
		want[c.path] = true
		if err := s.store.PutVar("default", c.path, items); err != nil {
			return err
		}
	}
	if old != nil {
		for _, c := range pullAuthCopies(old) {
			if !want[c.path] {
				if err := s.store.PutVar("default", c.path, nil); err != nil {
					slog.Warn("pull auth: remove copy", "path", c.path, "err", err)
				}
			}
		}
	}
	return nil
}

// registryAuth gives the registry client the stored credentials of a host.
// The managed registry's push login comes first: the stored credentials
// of its host are the read-only pull login.
func (s *Server) registryAuth(host string) (string, string) {
	if u, p, ok := s.registryPushAuth(host); ok {
		return u, p
	}
	g, err := s.store.GetRegistry(host)
	if err != nil {
		return "", ""
	}
	return g.Username, g.Password
}
