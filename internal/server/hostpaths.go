package server

import (
	"errors"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

// hostPathBackupAllowed: an app backup of kind "volume" (a host path of
// the node, from before service volumes) bind-mounts that path into its
// backup and restore jobs, so it reaches the node's files. Only a global
// admin, who runs the cluster anyway, sets or changes one; an app that
// keeps its stored one saves as before.
func hostPathBackupAllowed(id identity, a, old *app.App) error {
	if a.Backup == nil || a.Backup.Kind != "volume" {
		return nil
	}
	if old != nil && old.Backup != nil && old.Backup.Kind == "volume" && old.Backup.Source == a.Backup.Source {
		return nil
	}
	if id.global() == auth.Admin {
		return nil
	}
	return errors.New(`backup kind "volume" mounts a host path of the node: only a global admin sets or changes one (use kind "volumes" for the services' volumes)`)
}
