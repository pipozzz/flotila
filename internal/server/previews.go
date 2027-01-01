package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// pullRequest is a pull (GitHub) or merge (GitLab) request event, reduced
// to what previews need.
type pullRequest struct {
	Number   int
	Action   string // open | update | close
	Branch   string
	Base     string // the branch it targets
	SHA      string
	SameRepo bool // false for forks: their code must not get the environment's secrets
}

// parsePullRequest reads a GitHub pull_request or a GitLab Merge Request Hook.
// ok is false for other events.
func parsePullRequest(r *http.Request, body []byte) (pr pullRequest, ok bool, err error) {
	switch {
	case r.Header.Get("X-GitHub-Event") == "pull_request":
		var e struct {
			Action      string `json:"action"`
			Number      int    `json:"number"`
			PullRequest struct {
				Head struct {
					Ref  string `json:"ref"`
					SHA  string `json:"sha"`
					Repo struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"head"`
				Base struct {
					Ref  string `json:"ref"`
					Repo struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"base"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			return pr, true, err
		}
		h := e.PullRequest.Head
		pr = pullRequest{Number: e.Number, Branch: h.Ref, Base: e.PullRequest.Base.Ref, SHA: h.SHA,
			SameRepo: h.Repo.FullName != "" && h.Repo.FullName == e.PullRequest.Base.Repo.FullName}
		switch e.Action {
		case "opened", "reopened", "ready_for_review":
			pr.Action = "open"
		case "synchronize":
			pr.Action = "update"
		case "closed":
			pr.Action = "close"
		}
		return pr, true, nil
	case r.Header.Get("X-Gitea-Event") == "pull_request" || r.Header.Get("X-Forgejo-Event") == "pull_request":
		var e struct {
			Action      string `json:"action"`
			Number      int    `json:"number"`
			PullRequest struct {
				Head struct {
					Ref  string `json:"ref"`
					SHA  string `json:"sha"`
					Repo struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"head"`
				Base struct {
					Ref  string `json:"ref"`
					Repo struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"base"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			return pr, true, err
		}
		h := e.PullRequest.Head
		pr = pullRequest{Number: e.Number, Branch: h.Ref, Base: e.PullRequest.Base.Ref, SHA: h.SHA,
			SameRepo: h.Repo.FullName != "" && h.Repo.FullName == e.PullRequest.Base.Repo.FullName}
		switch e.Action {
		case "opened", "reopened":
			pr.Action = "open"
		case "synchronized":
			pr.Action = "update"
		case "closed":
			pr.Action = "close"
		}
		return pr, true, nil
	case r.Header.Get("X-Gitlab-Event") == "Merge Request Hook":
		var e struct {
			Attrs struct {
				IID             int    `json:"iid"`
				Action          string `json:"action"`
				SourceBranch    string `json:"source_branch"`
				TargetBranch    string `json:"target_branch"`
				SourceProjectID int    `json:"source_project_id"`
				TargetProjectID int    `json:"target_project_id"`
				LastCommit      struct {
					ID string `json:"id"`
				} `json:"last_commit"`
			} `json:"object_attributes"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			return pr, true, err
		}
		at := e.Attrs
		pr = pullRequest{Number: at.IID, Branch: at.SourceBranch, Base: at.TargetBranch, SHA: at.LastCommit.ID,
			SameRepo: at.SourceProjectID != 0 && at.SourceProjectID == at.TargetProjectID}
		switch at.Action {
		case "open", "reopen":
			pr.Action = "open"
		case "update":
			pr.Action = "update"
		case "close", "merge":
			pr.Action = "close"
		}
		return pr, true, nil
	}
	return pr, false, nil
}

// preview acts on a pull request event delivered to the webhook of app a:
// open → copy the project's preview source environment to pr-<n>, building
// the apps of a's repository from the request's branch; update → rebuild
// them at the new commit; close/merge → delete the environment and its data.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, a *app.App, pr pullRequest) {
	ignore := func(why string) {
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"status": "ignored", "reason": why})
	}
	p, err := s.store.GetProject(a.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	switch {
	case p.Previews == nil:
		ignore("previews are off for project " + p.Name)
		return
	case p.IsArchived():
		ignore("project " + p.Name + " is archived")
		return
	case !a.Builds() || a.Source.Upload:
		ignore("the app has no repository to build a branch from")
		return
	case a.Environment != p.Previews.From:
		ignore(fmt.Sprintf("previews copy %s; this app is in %s", p.Previews.From, a.Environment))
		return
	case pr.Action == "":
		ignore("action not handled")
		return
	case pr.Number <= 0:
		httpErr(w, 400, fmt.Errorf("no request number"))
		return
	}
	env := app.PreviewEnv(pr.Number)
	exists := slices.Contains(p.Environments, env)
	// Act as a deployer of the project: creation runs through the normal
	// handlers, which read the identity for scoping and the audit log.
	ctx := context.WithValue(r.Context(), idKey{}, worker("webhook:"+a.ID, "webhook", nil))
	r = r.WithContext(ctx)

	if pr.Action == "close" {
		if !exists {
			ignore("no preview " + env)
			return
		}
		res, err := s.closePreview(r, p, env)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, res)
		return
	}
	if !pr.SameRepo {
		ignore("request from a fork: previews get the environment's secrets, so only branches of the same repository are deployed")
		return
	}
	if !refRe.MatchString(pr.Branch) || strings.Contains(pr.Branch, "..") {
		httpErr(w, 400, fmt.Errorf("invalid branch %q", pr.Branch))
		return
	}
	ref := pr.Branch
	if shaRe.MatchString(pr.SHA) {
		ref = pr.SHA
	}
	if !exists {
		n := 0
		for _, e := range p.Environments {
			if app.IsPRPreviewEnv(e) {
				n++
			}
		}
		if n >= p.Previews.Max {
			ignore(fmt.Sprintf("%d previews running (max %d)", n, p.Previews.Max))
			return
		}
		res, status, err := s.openPreview(r, p, env, a.Source.Repo, pr.Branch)
		if err != nil {
			httpErr(w, status, err)
			return
		}
		writeJSON(w, res)
		return
	}
	// update (or a reopen of an existing preview): rebuild this repository's apps.
	builds, err := s.rebuildPreview(p.Name, env, a.Source.Repo, ref, nil)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"status": "building", "environment": env, "builds": builds})
}

// openPreview copies the project's preview source environment to env,
// building the apps of repo from branch, and queues the previews' data.
// The result is the webhook's answer.
func (s *Server) openPreview(r *http.Request, p *app.Project, env, repo, branch string) (map[string]any, int, error) {
	pv := p.Previews
	vdata := s.queueVolumeData(p, pv.Data, pv.From, env) // before the copy: its apps start held
	opts := copyOpts{Refs: map[string]string{repo: branch}, SleepAfter: pv.SleepAfter}
	if pv.Domain != "" {
		opts.Domains = func(an, svc string) []string { return []string{pv.EnvDomain(env, an, svc)} }
	} else {
		opts.AutoDomains = s.appsDomain() != ""
	}
	out, status, err := s.copyEnvironment(r, p, pv.From, env, opts)
	if err != nil {
		return nil, status, err
	}
	data := s.queuePreviewData(p, pv.From, env)
	for k, v := range vdata {
		if data == nil {
			data = map[string]string{}
		}
		data[k] = v
	}
	slog.Info("preview opened", "project", p.Name, "env", env, "branch", branch)
	res := map[string]any{"status": "created", "environment": env, "created": out}
	if len(data) > 0 {
		res["data"] = data
	}
	return res, 200, nil
}

// closePreview deletes a preview environment and its data, the same
// teardown as DELETE …/environments/{env}?purge_data=true.
func (s *Server) closePreview(r *http.Request, p *app.Project, env string) (map[string]any, error) {
	if apps, _, err := s.contents(p.Name); err == nil {
		s.inactivateGitHub(apps[env]) // before the apps (and their records) go
	}
	out, err := s.removeEnvironment(r, p, env, true)
	if err != nil {
		return nil, err
	}
	status := "deleted"
	for _, x := range out {
		if x.Error != "" {
			status = "partial" // the next close event (or DELETE) retries
		}
	}
	slog.Info("preview closed", "project", p.Name, "env", env, "status", status)
	return map[string]any{"status": status, "environment": env, "deleted": out}, nil
}

// rebuildPreview builds the apps of repo in a preview environment at ref.
// With the push's changes (ch), apps with source.watch_paths skip it like
// any push.
func (s *Server) rebuildPreview(project, env, repo, ref string, ch *pushChanges) (map[string]string, error) {
	apps, _, err := s.contents(project)
	if err != nil {
		return nil, err
	}
	builds := map[string]string{}
	for _, id := range apps[env] {
		pa, err := s.store.Get(id)
		if err != nil || pa.Source == nil || pa.Source.Repo != repo {
			continue
		}
		if ch != nil {
			if skip, reason := s.watchSkip(pa, ch); skip {
				s.skipBuild(pa, ref, reason, ch)
				builds[id] = "skipped: " + reason
				continue
			}
		}
		if b, err := s.startPushedBuild(pa, ref); err != nil {
			builds[id] = "error: " + err.Error()
		} else {
			builds[id] = b
		}
	}
	return builds, nil
}
