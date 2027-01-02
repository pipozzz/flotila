package server

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Clusters of ARM and x86 machines, for apps without source.platforms: an
// image runs only on nodes of the architectures it was built for, and a
// build runs where its image will be of use.

// nodeArchs are the nodes' pools and architectures by node ID (cached as
// poolArchs; empty when they cannot be read).
func (s *Server) nodeArchs() map[string]nodeArch {
	if _, err := s.poolArchs(false); err != nil {
		slog.Warn("nodes' architectures not read", "err", err)
		return nil
	}
	s.archs.mu.Lock()
	defer s.archs.mu.Unlock()
	return s.archs.nodes
}

func archsOfNodes(nodes map[string]nodeArch) []string {
	var out []string
	for _, n := range nodes {
		if !slices.Contains(out, n.arch) {
			out = append(out, n.arch)
		}
	}
	slices.Sort(out)
	return out
}

// setImageArchs reads which architectures a's image runs on (a.ImageArchs),
// so its jobs stay on such nodes. Images built here are always read, also
// while every node is of one architecture: the job is then right when a
// node of another one joins. Other images only matter in a mixed cluster.
// An image that cannot be read leaves the app on any node, as before.
func (s *Server) setImageArchs(a *app.App) {
	a.ImageArchs = nil
	if a.Image == "" || a.Paused != nil || len(a.BuildPlatforms()) > 0 {
		return
	}
	reg := s.buildOpts().Registry
	built := reg != "" && strings.HasPrefix(a.ImageRef(), strings.TrimSuffix(reg, "/")+"/")
	var have []string
	if !built {
		if have = archsOfNodes(s.nodeArchs()); len(have) < 2 {
			return
		}
	}
	cfg, err := s.inspectImage(context.Background(), a.ImageRef())
	if err != nil {
		slog.Warn("image's architecture not read: the app may start on any node", "app", a.ID, "image", a.ImageRef(), "err", err)
		return
	}
	archs := app.ArchsOf(cfg.Platforms)
	if !built && !slices.ContainsFunc(have, func(ar string) bool { return !slices.Contains(archs, ar) }) {
		return // runs everywhere
	}
	a.ImageArchs = archs
}

// placeBuild says where a build without source.platforms runs in a cluster
// of several architectures: on one the app's pools and volumes have, and
// rather on the one most of those nodes are, so its image has the most
// nodes to run on and stays of one architecture from build to build.
func (s *Server) placeBuild(a *app.App, o *render.BuildOpts) error {
	if len(a.BuildPlatforms()) > 0 {
		return nil
	}
	nodes := s.nodeArchs()
	if len(archsOfNodes(nodes)) < 2 {
		return nil
	}
	volumes := map[string]string{} // service -> the node of its volumes
	for _, sv := range a.Services {
		for _, v := range sv.Volumes {
			hv, err := s.findVolume(a.VolumeSource(sv.Name, v))
			if err != nil {
				return err
			}
			if hv != nil {
				volumes[sv.Name] = hv.NodeID
			}
		}
	}
	var err error
	o.Archs, o.PreferArch, err = buildArchs(a, nodes, volumes, cmp.Or(o.Pool, app.DefaultPool))
	return err
}

// buildArchs are the architectures a's build must run on (nil: any) and
// the one it rather runs on.
func buildArchs(a *app.App, nodes map[string]nodeArch, volumes map[string]string, pool string) (must []string, prefer string, err error) {
	all := archsOfNodes(nodes)
	allowed := slices.Clone(all)
	count := map[string]int{}
	for _, sv := range a.Services {
		var runs []string
		pools := servicePools(sv)
		for id, n := range nodes {
			if on := volumes[sv.Name]; on != "" && on != id || !slices.Contains(pools, n.pool) {
				continue
			}
			runs = append(runs, n.arch)
			if n.ready {
				count[n.arch]++
			}
		}
		if len(runs) > 0 { // else a pool without nodes yet, or a node that is gone
			allowed = slices.DeleteFunc(allowed, func(ar string) bool { return !slices.Contains(runs, ar) })
		}
	}
	if len(allowed) == 0 {
		return nil, "", fmt.Errorf("the app's services run on nodes of different architectures: list them in source.platforms, so that the build makes an image for each")
	}
	can := slices.DeleteFunc(slices.Clone(allowed), func(ar string) bool {
		known := false
		for _, n := range nodes {
			if n.pool == pool && n.arch == ar {
				return false
			}
			known = known || n.pool == pool
		}
		return known // a pool without nodes yet may get any
	})
	if len(can) == 0 {
		return nil, "", fmt.Errorf("the app runs on %s nodes only, and no node that builds (pool %s) is one: set source.platforms to %s", strings.Join(allowed, " or "), pool, app.PlatformOf(allowed[0]))
	}
	if len(can) < len(all) {
		must = can
	}
	if len(can) > 1 {
		prefer = can[0]
		for _, ar := range can[1:] {
			if count[ar] > count[prefer] {
				prefer = ar
			}
		}
	}
	return must, prefer, nil
}
