package app

import (
	"errors"
	"fmt"
	"strings"
)

// Apps that deploy another app's builds (source.from_app): a git app
// builds once and its followers deploy each successful build's image. A
// follower names a git app of its own project (any environment); it has
// no repository, no builds and no webhook of its own. Chains (a follower
// of a follower) and so cycles are refused by the server, which sees the
// other records.

// FollowsApp is the app whose builds a deploys ("" when it builds its
// own image or deploys an image).
func (a *App) FollowsApp() string {
	if a == nil || a.Source == nil {
		return ""
	}
	return a.Source.FromApp
}

// Builds reports whether the app builds its own image (a git source that
// is not a follower's).
func (a *App) Builds() bool { return a != nil && a.Source != nil && a.Source.FromApp == "" }

// validateFromApp checks a follower's source: from_app only, the ID of
// another app of the same project.
func (a *App) validateFromApp() []error {
	g := a.Source
	var errs []error
	if g.Repo != "" || g.Ref != "" || g.Dockerfile != "" || g.Context != "" || g.Builder != "" || g.Static != nil ||
		g.Token != "" || g.GitHub != "" || g.Git != "" || g.ConfigPath != "" || g.Upload || g.Cache != nil ||
		g.KeepImages != 0 || len(g.WatchPaths) > 0 || len(g.BuildArgs) > 0 || len(g.BuildSecrets) > 0 || len(g.Platforms) > 0 || g.BaseUpdates != "" || g.SecretScan != nil {
		errs = append(errs, errors.New("source.from_app: the app deploys another app's builds; no other source settings (repo, ref, builder, token, github, git, upload, cache, watch_paths, build_args, platforms, base_updates, secret_scan, ...)"))
	}
	parts := strings.Split(g.FromApp, Sep)
	switch {
	case len(parts) != 3 || validIDs(g.FromApp, parts[0], parts[1], parts[2]) != nil:
		errs = append(errs, fmt.Errorf("source.from_app %q: the ID of an app (<project>--<environment>--<name>)", g.FromApp))
	case parts[0] != a.Project:
		errs = append(errs, fmt.Errorf("source.from_app %q: an app of project %s", g.FromApp, a.Project))
	case g.FromApp == a.ID:
		errs = append(errs, errors.New("source.from_app: not the app itself"))
	}
	return errs
}
