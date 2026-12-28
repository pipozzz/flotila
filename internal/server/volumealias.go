package server

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

// Aliases of service volumes (render/volumealias.go): dynamic host volumes
// of the flotila-alias plugin in the system namespace whose directory is a
// service volume's (or a node's volumes directory), so backups, restores
// and volume usage reach the data without bind mounts while the services
// keep their volumes' claims. Made on demand, removed by the volume usage
// loop once their volume is gone.

// aliasAttr is the node attribute of the plugin's version.
const aliasAttr = "plugins.host_volume." + render.AliasPlugin + ".version"

type nodeAliasCache struct {
	mu   sync.Mutex
	seen map[string]nodeAliasEntry
}

type nodeAliasEntry struct {
	ok bool
	at time.Time
}

// nodeHasAlias: the node runs the flotila-alias plugin (bootstrap.sh set it
// up), read from the node's attributes and kept 30 s.
func (s *Server) nodeHasAlias(nodeID string) bool {
	c := &s.aliasNodes
	c.mu.Lock()
	if e, ok := c.seen[nodeID]; ok && time.Since(e.at) < 30*time.Second {
		c.mu.Unlock()
		return e.ok
	}
	c.mu.Unlock()
	ok := false
	if n, _, err := s.nomad.Nodes().Info(nodeID, &api.QueryOptions{AllowStale: true}); err == nil && n != nil {
		ok = n.Attributes[aliasAttr] != ""
	}
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[string]nodeAliasEntry{}
	}
	c.seen[nodeID] = nodeAliasEntry{ok, time.Now()}
	c.mu.Unlock()
	return ok
}

// systemVolumes lists the host volumes of the system namespace by name.
func (s *Server) systemVolumes() (map[string]*api.HostVolumeStub, error) {
	vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, &api.QueryOptions{Namespace: render.SystemNamespace})
	if err != nil {
		return nil, err
	}
	out := map[string]*api.HostVolumeStub{}
	for _, v := range vols {
		if v.Namespace == render.SystemNamespace {
			out[v.Name] = v
		}
	}
	return out, nil
}

// aliasReadyTries: how often ensureAlias reads a new alias (0.5 s apart).
const aliasReadyTries = 60

// ensureAlias makes the alias name on the node for source (a volume ID or
// render.AliasAll) unless it exists, and returns its directory. existing:
// systemVolumes, or nil to read them.
func (s *Server) ensureAlias(existing map[string]*api.HostVolumeStub, name, nodeID, source string) (string, error) {
	if existing == nil {
		var err error
		if existing, err = s.systemVolumes(); err != nil {
			return "", err
		}
	}
	id := ""
	if v := existing[name]; v != nil {
		if v.NodeID != nodeID {
			return "", fmt.Errorf("volume alias %s is on another node", name)
		}
		id = v.ID
	} else {
		resp, _, err := s.nomad.HostVolumes().Create(&api.HostVolumeCreateRequest{Volume: &api.HostVolume{
			Namespace:  render.SystemNamespace,
			Name:       name,
			NodeID:     nodeID,
			PluginID:   render.AliasPlugin,
			Parameters: map[string]string{"source": source},
			RequestedCapabilities: []*api.HostVolumeCapability{
				{AttachmentMode: api.HostVolumeAttachmentModeFilesystem, AccessMode: api.HostVolumeAccessModeSingleNodeReader},
				{AttachmentMode: api.HostVolumeAttachmentModeFilesystem, AccessMode: api.HostVolumeAccessModeSingleNodeMultiWriter},
			},
		}}, &api.WriteOptions{Namespace: render.SystemNamespace})
		if err != nil {
			return "", fmt.Errorf("volume alias %s: %w", name, err)
		}
		if resp.Volume.HostPath != "" && resp.Volume.State == api.HostVolumeStateReady {
			return resp.Volume.HostPath, nil
		}
		id = resp.Volume.ID
	}
	for i := 0; ; i++ {
		hv, _, err := s.nomad.HostVolumes().Get(id, &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil {
			return "", err
		}
		if hv.HostPath != "" && hv.State == api.HostVolumeStateReady {
			return hv.HostPath, nil
		}
		// Up to 30 s: right after bootstrap.sh restarted a node's client
		// (which is when the node gets the plugin and the re-render runs),
		// a new alias stays pending for a while (#639).
		if i == aliasReadyTries {
			return "", fmt.Errorf("volume alias %s is not ready (%s)", name, hv.State)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// volumeAlias returns the alias of the volume with this ID and host path on
// its node, or "" where the node has no alias plugin (bind the host path).
func (s *Server) volumeAlias(existing map[string]*api.HostVolumeStub, volumeID, nodeID, hostPath string) (string, error) {
	if !s.nodeHasAlias(nodeID) {
		return "", nil
	}
	name := render.AliasVolumeName(volumeID)
	dir, err := s.ensureAlias(existing, name, nodeID, volumeID)
	if err != nil {
		return "", err
	}
	if dir != hostPath {
		return "", fmt.Errorf("volume alias %s points at %s, not at its volume's %s", name, dir, hostPath)
	}
	return name, nil
}

// nodeVolumesAlias returns the alias of the node's volumes directory and
// the directory, or "" without the plugin.
func (s *Server) nodeVolumesAlias(existing map[string]*api.HostVolumeStub, nodeID string) (string, string, error) {
	if !s.nodeHasAlias(nodeID) {
		return "", "", nil
	}
	name := render.NodeVolumesName(nodeID)
	dir, err := s.ensureAlias(existing, name, nodeID, render.AliasAll)
	if err != nil {
		return "", "", err
	}
	return name, dir, nil
}

// volumeDir is the directory name of a volume in its node's volumes
// directory dir, or "" when the volume is elsewhere.
func volumeDir(dir, hostPath string) string {
	if dir == "" || path.Dir(hostPath) != path.Clean(dir) {
		return ""
	}
	return path.Base(hostPath)
}

// pruneAliases removes aliases whose volume or node is gone (unclaimed:
// Nomad refuses to delete a claimed one; the next run tries again).
// volumes: the volume IDs of the default namespace.
func (s *Server) pruneAliases(volumes map[string]bool, nodes map[string]bool) error {
	existing, err := s.systemVolumes()
	if err != nil {
		return err
	}
	var errs []error
	for name, v := range existing {
		if v.PluginID != render.AliasPlugin {
			continue
		}
		var keep bool
		switch {
		case strings.HasPrefix(name, render.AliasVolumeName("")):
			keep = volumes[strings.TrimPrefix(name, render.AliasVolumeName(""))]
		case strings.HasPrefix(name, render.NodeVolumesName("")):
			keep = nodes[strings.TrimPrefix(name, render.NodeVolumesName(""))]
		default:
			continue
		}
		if keep {
			continue
		}
		if _, _, err := s.nomad.HostVolumes().Delete(&api.HostVolumeDeleteRequest{ID: v.ID}, &api.WriteOptions{Namespace: render.SystemNamespace}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}
