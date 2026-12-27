package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
)

// Railpack's images have the entrypoint ["/bin/bash", "-c"]: a command of
// several words would run only its first one, and end well. The render
// makes one string of it (render/command.go) when App.ShellEntrypoint is
// set, which the control plane reads from the image before each render.

// setShellEntrypoint sets a.ShellEntrypoint for the app's own commands
// (its services, sidecars, release and cron) or the extra ones (a run's).
// It reads the image only when the answer matters: a command of several
// words without an entrypoint of its own, and an image of the build
// registry. When the registry does not answer, the app's builder says it;
// an app that leaves that open (auto, or an image promoted from another
// app) is refused rather than run half a command.
func (s *Server) setShellEntrypoint(a *app.App, extra ...[]string) error {
	a.ShellEntrypoint = false
	reg := s.buildOpts().Registry
	if reg == "" || !strings.HasPrefix(a.ImageRef(), reg+"/") || a.Paused != nil && len(extra) == 0 || !needsShellEntrypoint(a, extra) {
		return nil
	}
	cfg, err := s.inspectImage(context.Background(), a.ImageRef())
	if err == nil {
		a.ShellEntrypoint = isShellEntrypoint(cfg.Entrypoint)
		return nil
	}
	if errors.Is(err, registry.ErrNoConfig) {
		return nil
	}
	if a.Source != nil {
		switch a.Source.Builder {
		case app.BuilderRailpack:
			a.ShellEntrypoint = true
			return nil
		case "", app.BuilderAuto:
		default:
			return nil
		}
	}
	return fmt.Errorf("the image %s could not be read to see how its command runs: %w", a.ImageRef(), err)
}

// needsShellEntrypoint: some command that runs in the app's image has
// several words and no entrypoint set.
func needsShellEntrypoint(a *app.App, extra [][]string) bool {
	words := func(entrypoint, command []string) bool { return entrypoint == nil && len(command) > 1 }
	batch := a.BatchEntrypoint()
	if words(batch, a.Release) {
		return true
	}
	for _, c := range extra {
		if words(batch, c) {
			return true
		}
	}
	for _, c := range a.Cron {
		if c.Entrypoint == nil && words(batch, c.Command) {
			return true
		}
	}
	for _, sv := range a.Services {
		if words(sv.Entrypoint, sv.Command) {
			return true
		}
		for _, sc := range sv.Sidecars {
			if sc.Image == "" && words(sc.Entrypoint, sc.Command) {
				return true
			}
		}
	}
	return false
}

// isShellEntrypoint: sh, bash, … with -c.
func isShellEntrypoint(e []string) bool {
	return len(e) == 2 && e[1] == "-c" && slices.Contains([]string{"sh", "bash", "ash", "dash"}, path.Base(e[0]))
}
