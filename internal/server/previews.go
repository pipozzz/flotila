package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

var previewEnvRe = regexp.MustCompile(`^pr-[0-9]+$`)

// pullRequest is a pull (GitHub) or merge (GitLab) request event, reduced
// to what previews need.
type pullRequest struct {
	Number   int
	Action   string // open | update | close
	Branch   string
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
		pr = pullRequest{Number: e.Number, Branch: h.Ref, SHA: h.SHA,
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
		pr = pullRequest{Number: e.Number, Branch: h.Ref, SHA: h.SHA,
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
		pr = pullRequest{Number: at.IID, Branch: at.SourceBranch, SHA: at.LastCommit.ID,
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
	case a.Source == nil || a.Source.Upload:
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
		if apps, _, err := s.contents(p.Name); err == nil {
			s.inactivateGitHub(apps[env]) // before the apps (and their records) go
		}
		out, err := s.removeEnvironment(r, p, env, true)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		status := "deleted"
		for _, x := range out {
			if x.Error != "" {
				status = "partial" // the next close event (or DELETE) retries
			}
		}
		slog.Info("preview closed", "project", p.Name, "env", env, "status", status)
		writeJSON(w, map[string]any{"status": status, "environment": env, "deleted": out})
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
			if previewEnvRe.MatchString(e) {
				n++
			}
		}
		if n >= p.Previews.Max {
			ignore(fmt.Sprintf("%d previews running (max %d)", n, p.Previews.Max))
			return
		}
		pv := p.Previews
		vdata := s.queueVolumeData(p, pv.Data, pv.From, env)
		out, status, err := s.copyEnvironment(r, p, pv.From, env, copyOpts{
			Refs:       map[string]string{a.Source.Repo: pr.Branch},
			Domains:    func(an, svc string) []string { return []string{pv.PreviewDomain(pr.Number, an, svc)} },
			SleepAfter: pv.SleepAfter,
		})
		if err != nil {
			httpErr(w, status, err)
			return
		}
		data := s.queuePreviewData(p, pv.From, env)
		for k, v := range vdata {
			if data == nil {
				data = map[string]string{}
			}
			data[k] = v
		}
		slog.Info("preview opened", "project", p.Name, "env", env, "branch", pr.Branch)
		res := map[string]any{"status": "created", "environment": env, "created": out}
		if len(data) > 0 {
			res["data"] = data
		}
		writeJSON(w, res)
		return
	}
	// update (or a reopen of an existing preview): rebuild this repository's apps.
	apps, _, err := s.contents(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	builds := map[string]string{}
	for _, id := range apps[env] {
		pa, err := s.store.Get(id)
		if err != nil || pa.Source == nil || pa.Source.Repo != a.Source.Repo {
			continue
		}
		if b, err := s.startBuild(pa, ref); err != nil {
			builds[id] = "error: " + err.Error()
		} else {
			builds[id] = b
		}
	}
	writeJSON(w, map[string]any{"status": "building", "environment": env, "builds": builds})
}
