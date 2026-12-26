package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// stampCache puts the edge cache's meta on the Consul service of each web
// service with app.Cache on: flotila_cache ("<ttl> <version>") and
// flotila_cache_exclude (paths). The version is a digest of the rendered
// job (instance counts and autoscaling bounds left out, so scaling keeps the cache): it is part
// of the edge's cache key, so every deploy that makes a new job version
// starts with an empty cache, and rendering the same app again keeps it.
func stampCache(a *app.App, job *api.Job) {
	on := false
	for _, sv := range a.Services {
		on = on || sv.Cache.On()
	}
	if !on {
		return
	}
	counts := make([]*int, len(job.TaskGroups))
	scaling := make([]*api.ScalingPolicy, len(job.TaskGroups))
	for i, tg := range job.TaskGroups {
		counts[i], tg.Count = tg.Count, nil
		scaling[i], tg.Scaling = tg.Scaling, nil
	}
	b, _ := json.Marshal(job) // maps marshal in key order
	for i, tg := range job.TaskGroups {
		tg.Count, tg.Scaling = counts[i], scaling[i]
	}
	sum := sha256.Sum256(b)
	version := hex.EncodeToString(sum[:6])
	for _, sv := range a.Services {
		if !sv.Cache.On() {
			continue
		}
		name := a.ConsulName(sv.Name)
		for _, tg := range job.TaskGroups {
			for _, s := range tg.Services {
				if s.Name != name || s.PortLabel != "http" {
					continue
				}
				if s.Meta == nil {
					s.Meta = map[string]string{}
				}
				s.Meta["flotila_cache"] = sv.Cache.Edge(version)
				if ex := sv.Cache.ExcludeList(); ex != "" {
					s.Meta["flotila_cache_exclude"] = ex
				}
			}
		}
	}
}
