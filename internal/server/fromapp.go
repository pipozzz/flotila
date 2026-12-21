package server

import (
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// Apps that deploy another app's builds (source.from_app): a git app
// builds once; each of its successful builds is deployed to its followers
// by the build reconciler (builds.go) through the path a pushed build
// takes: the follower's freezes, protected environment (approval),
// signatures and scan policy apply. A follower has no builds of its own:
// its builds list is the source's, a manual deploy of one of them works
// like a git app's rollback. Chains are refused (a follower's source
// builds its own image, a source never follows), so there are no cycles.
// Deleting the source detaches its followers: they keep running the image
// they have, as image apps.

// followerError: a follower does not build.
type followerError string

func (e followerError) Error() string {
	return "this app deploys the builds of app " + string(e) + " (source.from_app); build that app"
}

// followersOf lists the apps that follow id's builds.
func (s *Server) followersOf(id string) ([]*app.App, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []*app.App
	for _, n := range names {
		if a, err := s.store.Get(n); err == nil && a.FollowsApp() == id {
			out = append(out, a)
		}
	}
	return out, nil
}

// checkFromApp checks a saved app against the follower rules and returns
// the source app of a follower (nil otherwise).
func (s *Server) checkFromApp(a, old *app.App) (*app.App, error) {
	f := a.FollowsApp()
	if old.Builds() && !a.Builds() {
		// Only a git app has followers, and it must keep building its
		// own image.
		if fs, err := s.followersOf(a.ID); err != nil {
			return nil, err
		} else if len(fs) > 0 {
			ids := make([]string, len(fs))
			for i, o := range fs {
				ids[i] = o.ID
			}
			if f != "" {
				return nil, fmt.Errorf("source.from_app: %s follow this app's builds; a follower cannot have followers (no chains)", strings.Join(ids, ", "))
			}
			return nil, fmt.Errorf("source: %s follow this app's builds (source.from_app); it needs its git source", strings.Join(ids, ", "))
		}
	}
	if f == "" {
		return nil, nil
	}
	src, err := s.store.Get(f)
	if err != nil {
		return nil, fmt.Errorf("source.from_app %s: %w", f, err)
	}
	switch {
	case src.Project != a.Project:
		return nil, fmt.Errorf("source.from_app %s: an app of project %s", f, a.Project)
	case src.FollowsApp() != "":
		return nil, fmt.Errorf("source.from_app %s: that app deploys the builds of %s; name it instead (no chains)", f, src.FollowsApp())
	case !src.Builds():
		return nil, fmt.Errorf("source.from_app %s: not a git app (it builds no images)", f)
	}
	return src, nil
}

// sourceAccepted: whether a follower may take build buildID of its source
// now. A source with a repository config file first applies it: a build
// whose file was refused failed and is not deployed anywhere, so the
// follower waits until the source acted on the build.
func (s *Server) sourceAccepted(from, buildID string) bool {
	src, err := s.store.Get(from)
	if err != nil || !src.Builds() {
		return false
	}
	if src.Source.ConfigPath == "" {
		return true
	}
	if src.Build < buildID { // build IDs sort by time
		return false
	}
	return src.RepoConfig == nil || src.RepoConfig.Build != buildID || src.RepoConfig.Error == ""
}

// detachFollowers turns the followers of a deleted app into image apps
// that keep the image they run. The returned warnings name them.
func (s *Server) detachFollowers(id string) []string {
	fs, err := s.followersOf(id)
	if err != nil {
		slog.Warn("detach followers", "app", id, "err", err)
		return []string{"followers of this app could not be listed: " + err.Error()}
	}
	var warn []string
	for _, a := range fs {
		a.Source = nil
		msg := fmt.Sprintf("app %s deployed this app's builds; it now deploys the image %s and gets no new builds", a.ID, a.Image)
		if a.Image == "" {
			msg = fmt.Sprintf("app %s deployed this app's builds and has none yet: give it an image", a.ID)
		}
		// Images built from source listen on $PORT, which flotila sets
		// for git apps only: keep it in the env.
		if p := onePort(a); p > 0 {
			if _, ok := a.Env["PORT"]; !ok {
				if a.Env == nil {
					a.Env = map[string]string{}
				}
				a.Env["PORT"] = strconv.Itoa(p)
				a.EnvBy = "flotila (source " + id + " deleted)"
			}
		}
		if err := s.store.Put(a); err != nil {
			slog.Warn("detach follower", "app", a.ID, "err", err)
			msg = fmt.Sprintf("app %s follows this app's builds and could not be detached: %v", a.ID, err)
		} else {
			slog.Info("follower detached", "app", a.ID, "source", id)
		}
		warn = append(warn, msg)
	}
	return warn
}

// onePort is the port the app's services share (0: none or several).
func onePort(a *app.App) int {
	var ports []int
	for _, sv := range a.Services {
		if sv.Port > 0 && !slices.Contains(ports, sv.Port) {
			ports = append(ports, sv.Port)
		}
	}
	if len(ports) == 1 {
		return ports[0]
	}
	return 0
}
