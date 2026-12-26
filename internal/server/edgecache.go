package server

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// HTTP caching at the edge per web service (app.Cache): the control plane
// only renders it into the service's meta (render.stampCache); the edge's
// template reads it. An edge job older than the cache ignores the meta,
// so a save that turns the cache on asks for the edge's update first
// rather than leaving the service uncached without a word.

var errEdgeNoCache = errors.New("cache: the edge job predates HTTP caching and would not cache; update the edge on the Components page first")

// cacheTurnedOn: a's services turn the cache on (a new service with it,
// or one that had it off).
func cacheTurnedOn(a, old *app.App) bool {
	for _, sv := range a.Services {
		if !sv.Cache.On() {
			continue
		}
		if old == nil {
			return true
		}
		if p := old.Service(sv.Name); p == nil || !p.Cache.On() {
			return true
		}
	}
	return false
}

// edgeKnowsCache: the edge job's template reads flotila_cache and its
// image is flotila's 2.11-6 or later (no edge job yet: the one installed
// later is this release's; an image of another name is trusted). An older
// image would refuse the whole Caddyfile with the cache in it.
func (s *Server) edgeKnowsCache() error {
	ok, err := s.edgeTemplateHas("flotila_cache")
	if err != nil {
		return fmt.Errorf("cache: the edge job: %w", err)
	}
	if !ok {
		return errEdgeNoCache
	}
	job, _, err := s.nomad.Jobs().Info(edgeJob, &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return nil // gone meanwhile: the next one is this release's
	}
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if img, _ := t.Config["image"].(string); !edgeImageHasCache(img) {
				return errEdgeNoCache
			}
		}
	}
	return nil
}

var edgeImageRe = regexp.MustCompile(`/flotila-caddy:(\d+)\.(\d+)-(\d+)$`)

// edgeImageHasCache: an image of flotila's edge (flotila-caddy:<caddy>-<n>)
// from 2.11-6 on, or any other image.
func edgeImageHasCache(img string) bool {
	m := edgeImageRe.FindStringSubmatch(img)
	if m == nil {
		return true
	}
	v := [3]int{}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	min := [3]int{2, 11, 6}
	for i := range v {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}
