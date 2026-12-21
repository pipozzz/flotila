package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Watch paths (source.watch_paths): a push builds a git app only when one
// of its changed files matches the app's patterns. The changed files come
// from the push payload (GitHub, GitLab and Gitea list added, modified
// and removed files per commit); when the payload is cut short or lists
// none, the connection's compare API is asked once per event. When the
// files stay unknown the push builds: a missed build is worse than an
// extra one. Manual builds and deploy hooks never look at watch paths.

// githubMaxPushCommits: GitHub's push payload lists at most this many
// commits.
const githubMaxPushCommits = 2048

// pushChanges is what one push event changed.
type pushChanges struct {
	before, after string
	files         []string
	complete      bool // files lists every changed path
	compared      bool // the compare API was asked (once per event)
}

// parsePush reads the changed files of a GitHub, GitLab or Gitea push
// payload.
func parsePush(body []byte) *pushChanges {
	var ev struct {
		Before  string `json:"before"`
		After   string `json:"after"`
		Commits []struct {
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
			Removed  []string `json:"removed"`
		} `json:"commits"`
		GitLabTotal *int `json:"total_commits_count"`
		GiteaTotal  *int `json:"total_commits"`
	}
	json.Unmarshal(body, &ev)
	ch := &pushChanges{before: ev.Before, after: ev.After}
	seen := map[string]bool{}
	for _, c := range ev.Commits {
		for _, l := range [][]string{c.Added, c.Modified, c.Removed} {
			for _, f := range l {
				if f != "" && !seen[f] {
					seen[f] = true
					ch.files = append(ch.files, f)
				}
			}
		}
	}
	n := len(ev.Commits)
	ch.complete = n > 0 && len(ch.files) > 0 && n < githubMaxPushCommits
	for _, t := range []*int{ev.GitLabTotal, ev.GiteaTotal} {
		if t != nil && *t > n {
			ch.complete = false
		}
	}
	return ch
}

// watchSkip decides whether a push skips the app's build: it does when
// the app has watch paths and the changed files are known and none
// matches them. reason says why.
func (s *Server) watchSkip(a *app.App, ch *pushChanges) (skip bool, reason string) {
	if a.Source == nil || len(a.Source.WatchPaths) == 0 {
		return false, ""
	}
	if !ch.complete && !ch.compared {
		ch.compared = true
		if shaRe.MatchString(ch.before) && strings.Trim(ch.before, "0") != "" && shaRe.MatchString(ch.after) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			c, err := s.compare(ctx, a, ch.before, ch.after)
			cancel()
			switch {
			case err != nil:
				slog.Warn("watch paths: compare", "app", a.ID, "err", err)
			case !c.FilesPartial && len(c.Files) > 0:
				ch.files, ch.complete = c.Files, true
			}
		}
	}
	if !ch.complete {
		return false, "" // unknown changes build
	}
	if _, ok := app.WatchMatch(a.Source.WatchPaths, ch.files); ok {
		return false, ""
	}
	return true, fmt.Sprintf("no changed file matches source.watch_paths (%d %s changed)", len(ch.files), plural(len(ch.files), "file"))
}

// skipBuild records a push that did not build, for the Builds tab and
// the event log.
func (s *Server) skipBuild(a *app.App, ref, reason string, ch *pushChanges) {
	files := ch.files
	if len(files) > 10 {
		files = files[:10]
	}
	b := store.SkippedBuild{ID: newBuildID(), Ref: ref, Time: time.Now().UTC(), Reason: reason, Files: files}
	if err := s.store.AddSkippedBuild(a.ID, b); err != nil {
		slog.Warn("watch paths: record skipped build", "app", a.ID, "err", err)
	}
	s.emit(store.Event{Time: b.Time, Type: "build_skipped", Project: a.Project, Name: a.ID,
		Detail: "push of " + shortRef(ref) + " not built: " + reason})
	slog.Info("build skipped", "app", a.ID, "ref", ref, "reason", reason)
}

func shortRef(ref string) string {
	if shaRe.MatchString(ref) {
		return ref[:12]
	}
	return ref
}

// withSkipped merges an app's skipped pushes into its builds, newest
// first (IDs sort by time).
func withSkipped(bs []buildView, skipped []store.SkippedBuild) []buildView {
	if len(skipped) == 0 {
		return bs
	}
	out := make([]buildView, 0, len(bs)+len(skipped))
	i := 0
	for _, b := range bs {
		for i < len(skipped) && skipped[i].ID > b.ID {
			out = append(out, skippedView(skipped[i]))
			i++
		}
		out = append(out, b)
	}
	for ; i < len(skipped); i++ {
		out = append(out, skippedView(skipped[i]))
	}
	return out
}

func skippedView(k store.SkippedBuild) buildView {
	return buildView{ID: k.ID, Ref: k.Ref, Status: "skipped", Reason: k.Reason, Files: k.Files}
}
