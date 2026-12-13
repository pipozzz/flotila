package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"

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

// resyncPullAuth refreshes the credential copies of every app on host.
func (s *Server) resyncPullAuth(host string) (int, error) {
	names, err := s.store.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		a, err := s.store.Get(name)
		if err != nil || a.Image == "" || registry.Parse(a.Image).Host != host {
			continue
		}
		n++
		if err := s.syncPullAuth(a, nil); err != nil {
			return n, fmt.Errorf("%s: %w", a.ID, err)
		}
	}
	return n, nil
}

// pullAuthPaths are the credential copies an app's tasks read.
func pullAuthPaths(a *app.App) []string {
	var ps []string
	for _, sv := range a.Services {
		ps = append(ps, render.PullAuthPath(a.ID, sv.Name))
	}
	for _, c := range a.Cron {
		ps = append(ps, render.PullAuthPath(app.CronJobID(a.ID, c.Name), render.CronGroup))
	}
	if len(a.Release) > 0 {
		ps = append(ps, render.PullAuthPath(app.ReleaseJobID(a.ID), render.ReleaseGroup))
	}
	return ps
}

// pullAuthItems are the credentials of image's registry (nil: none).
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

// syncPullAuth writes the credentials of a's image registry to its tasks'
// paths (or removes them), and removes the copies of services and cron
// entries old had and a has not. Call it before registering the jobs: a
// task started without its copy pulls anonymously.
func (s *Server) syncPullAuth(a, old *app.App) error {
	items, err := s.pullAuthItems(a.Image)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, p := range pullAuthPaths(a) {
		want[p] = true
		if err := s.store.PutVar("default", p, items); err != nil {
			return err
		}
	}
	if old != nil {
		for _, p := range pullAuthPaths(old) {
			if !want[p] {
				if err := s.store.PutVar("default", p, nil); err != nil {
					slog.Warn("pull auth: remove copy", "path", p, "err", err)
				}
			}
		}
	}
	return nil
}

// registryAuth gives the registry client the stored credentials of a host.
func (s *Server) registryAuth(host string) (string, string) {
	g, err := s.store.GetRegistry(host)
	if err != nil {
		return "", ""
	}
	return g.Username, g.Password
}
