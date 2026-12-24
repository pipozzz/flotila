package server

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Bind mounts of host paths: bootstrap.sh turns them off in the Docker
// plugin unless --host-binds; flotila's own jobs use host volumes
// (render/volumealias.go). Only the old app backup kind "volume" (a host
// path) still needs them.

// bindsAttr: the docker driver's fingerprint of plugin config volumes.enabled.
const bindsAttr = "driver.docker.volumes.enabled"

// hostBindNodes lists the nodes whose Docker driver allows bind mounts of
// host paths, and how many nodes run Docker.
func (s *Server) hostBindNodes() (allow []string, docker int, err error) {
	stubs, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, 0, err
	}
	for _, n := range stubs {
		d := n.Drivers["docker"]
		if d == nil || !d.Detected {
			continue
		}
		docker++
		if d.Attributes[bindsAttr] == "true" {
			allow = append(allow, n.Name)
		}
	}
	sort.Strings(allow)
	return allow, docker, nil
}

// hostPathBackupPlaceable: a new or changed backup of kind "volume" needs a
// node whose Docker allows bind mounts.
func (s *Server) hostPathBackupPlaceable(a, old *app.App) error {
	if a.Backup == nil || a.Backup.Kind != "volume" {
		return nil
	}
	if old != nil && old.Backup != nil && old.Backup.Kind == "volume" && old.Backup.Source == a.Backup.Source {
		return nil
	}
	allow, docker, err := s.hostBindNodes()
	if err != nil || docker == 0 || len(allow) > 0 {
		return nil // unknown (tests, Nomad away): let the job say so
	}
	return errors.New(`backup kind "volume" bind-mounts a host path, and no node allows that (bootstrap.sh --host-binds on the node, or kind "volumes" for the services' volumes)`)
}

// checkHostBinds: bind mounts of host paths are off everywhere, or needed
// by host-path backups.
func (s *Server) checkHostBinds() healthCheck {
	const id, cat, title = "host_binds", "security", "Bind mounts of host paths"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/hardening#bind-mounts"}
	allow, docker, err := s.hostBindNodes()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	var legacy []string
	if ids, err := s.store.List(); err == nil {
		for _, a := range s.store.GetSpecs(ids) {
			if a != nil && a.Backup != nil && a.Backup.Kind == "volume" {
				legacy = append(legacy, a.ID)
			}
		}
	}
	sort.Strings(legacy)
	switch {
	case len(legacy) > 0 && len(allow) == 0:
		c.Status, c.Items = "fail", legacy
		c.Finding = fmt.Sprintf("%d apps back up a host path (backup kind \"volume\"), and no node allows bind mounts: %s", len(legacy), strings.Join(legacy, ", "))
		c.Hint = `Move them to kind "volumes" (the services' volumes), or run bootstrap.sh --host-binds on the node with the path.`
	case len(legacy) > 0:
		c.Finding = fmt.Sprintf("%d of %d nodes allow bind mounts of host paths, for %d apps backing up a host path", len(allow), docker, len(legacy))
		c.Items = allow
		c.Hint = `Kind "volumes" backs up the services' volumes without them.`
	case len(allow) > 0:
		c.Status, c.Items = "warn", allow
		c.Finding = fmt.Sprintf("%d of %d nodes let any job bind-mount host paths: %s", len(allow), docker, strings.Join(allow, ", "))
		c.Hint = "Run bootstrap.sh again on them (it turns bind mounts off unless --host-binds)."
	default:
		c.Finding = fmt.Sprintf("no job can bind-mount host paths on the %d nodes", docker)
	}
	return c
}
