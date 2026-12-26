package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Branch previews (previews.branches): a push to a branch matching the
// project's patterns copies the preview source environment to br-<slug>
// like a pull request's pr-<n> (same data, sleep and domains), later
// pushes rebuild it (respecting source.watch_paths) and deleting the
// branch removes it. Which environment previews which branch is kept in
// flotila/branch-previews/<project>, so the name may carry a hash when
// two branches slug alike.

// branchPush acts on a push to (or the deletion of) branch, delivered for
// app a of the preview source environment. A nil result means branch
// previews do not apply (off, another environment, a's own branch); the
// caller then treats the push as usual.
func (s *Server) branchPush(r *http.Request, a *app.App, branch, after string, deleted bool, ch *pushChanges) (int, map[string]any) {
	if !a.Builds() || a.Source.Upload || branch == "" || branch == a.Source.Ref {
		return 0, nil
	}
	p, err := s.store.GetProject(a.Project)
	if err != nil || p.Previews == nil || len(p.Previews.Branches) == 0 || a.Environment != p.Previews.From || p.IsArchived() {
		return 0, nil
	}
	ignore := func(why string) (int, map[string]any) {
		return http.StatusAccepted, map[string]any{"status": "ignored", "branch": branch, "reason": why}
	}
	recs, err := s.store.BranchPreviews(p.Name)
	if err != nil {
		return 500, map[string]any{"status": "error", "error": err.Error()}
	}
	env := ""
	for e, bp := range recs {
		if bp.Branch == branch && bp.Repo == a.Source.Repo && slices.Contains(p.Environments, e) {
			env = e
		}
	}
	ctx := context.WithValue(r.Context(), idKey{}, worker("webhook:"+a.ID, "webhook", nil))
	r = r.WithContext(ctx)

	if deleted {
		if env == "" {
			return ignore("no preview of branch " + branch)
		}
		res, err := s.closePreview(r, p, env)
		if err != nil {
			return 500, map[string]any{"status": "error", "environment": env, "error": err.Error()}
		}
		res["branch"] = branch
		return 200, res
	}
	ref := branch
	if shaRe.MatchString(after) && strings.Trim(after, "0") != "" {
		ref = after
	}
	if env != "" {
		builds, err := s.rebuildPreview(p.Name, env, a.Source.Repo, ref, ch)
		if err != nil {
			return 500, map[string]any{"status": "error", "environment": env, "error": err.Error()}
		}
		return 200, map[string]any{"status": "building", "environment": env, "branch": branch, "builds": builds}
	}
	if !p.Previews.BranchMatch(branch) {
		return ignore("branch does not match previews.branches")
	}
	if !refRe.MatchString(branch) || strings.Contains(branch, "..") {
		return 400, map[string]any{"status": "error", "error": fmt.Sprintf("invalid branch %q", branch)}
	}
	// A branch an app of the source environment follows is not a preview.
	if apps, _, err := s.contents(p.Name); err == nil {
		for _, id := range apps[a.Environment] {
			if o, err := s.store.Get(id); err == nil && o.Source != nil && o.Source.Repo == a.Source.Repo && o.Source.Ref == branch {
				return 0, nil
			}
		}
	}
	if skip, reason := s.watchSkip(a, ch); skip {
		return ignore(reason)
	}
	n := 0
	for _, e := range p.Environments {
		if app.IsBranchPreviewEnv(e) {
			n++
		}
	}
	if max := p.Previews.BranchLimit(); n >= max {
		return ignore(fmt.Sprintf("%d branch previews running (max %d)", n, max))
	}
	for _, e := range app.BranchEnvs(branch) {
		if !slices.Contains(p.Environments, e) {
			env = e
			break
		}
	}
	if env == "" {
		return ignore("the environment names of branch " + branch + " are taken")
	}
	if err := s.store.SetBranchPreview(p.Name, env, &store.BranchPreview{Branch: branch, Repo: a.Source.Repo, Created: time.Now().UTC()}); err != nil {
		return 500, map[string]any{"status": "error", "error": err.Error()}
	}
	res, status, err := s.openPreview(r, p, env, a.Source.Repo, branch)
	if err != nil {
		if !slices.Contains(p.Environments, env) {
			s.store.SetBranchPreview(p.Name, env, nil)
		}
		return status, map[string]any{"status": "error", "environment": env, "error": err.Error()}
	}
	res["branch"] = branch
	return 200, res
}

// branchPreviewsOf maps the project's live branch preview environments
// to their branches (nil without any).
func (s *Server) branchPreviewsOf(p *app.Project) map[string]store.BranchPreview {
	if !slices.ContainsFunc(p.Environments, app.IsBranchPreviewEnv) {
		return nil
	}
	recs, err := s.store.BranchPreviews(p.Name)
	if err != nil {
		slog.Warn("branch previews", "project", p.Name, "err", err)
		return nil
	}
	for e := range recs {
		if !slices.Contains(p.Environments, e) {
			delete(recs, e)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	return recs
}

// forgetBranchPreview drops a removed environment's branch record.
func (s *Server) forgetBranchPreview(project, env string) {
	if !app.IsBranchPreviewEnv(env) {
		return
	}
	if err := s.store.SetBranchPreview(project, env, nil); err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("branch previews: forget", "project", project, "env", env, "err", err)
	}
}
