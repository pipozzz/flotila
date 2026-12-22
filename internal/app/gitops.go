package app

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

// GitOps makes a project follow a flotila.yaml kept in git: flotila reads
// the file on each push (or every Interval), plans it against the project
// and, in mode "apply", applies it like `flotila apply`. The file comes
// from a repository of a GitHub App or GitLab/Gitea connection, or from a
// plain URL.
type GitOps struct {
	// Repo is the repository's https URL (with GitHub or Git).
	Repo string `json:"repo,omitempty"`
	// Branch to follow; default "main".
	Branch string `json:"branch,omitempty"`
	// Path of the file in the repository; default "flotila.yaml".
	Path string `json:"path,omitempty"`
	// GitHub or Git names the connection that reads the repository.
	GitHub string `json:"github,omitempty"`
	Git    string `json:"git,omitempty"`
	// URL is the file itself over http(s) instead of a repository (no
	// pushes: it is read every Interval).
	URL string `json:"url,omitempty"`
	// Mode: "plan" (default) only reports what differs; "apply" applies
	// each new version of the file.
	Mode string `json:"mode,omitempty"`
	// Prune deletes apps, databases and env groups the file does not
	// name (in the environments it names), like apply ?prune=true.
	Prune bool `json:"prune,omitempty"`
	// SelfHeal (mode apply) also applies when the file did not change but
	// the project drifted from it (a change made in the UI, say).
	SelfHeal bool `json:"self_heal,omitempty"`
	// Role the changes are made with: "deployer" (default: protected
	// environments wait for approvals, project settings stay as they
	// are) or "admin".
	Role string `json:"role,omitempty"`
	// Interval between checks without a push; default 5m, at least 1m.
	Interval string `json:"interval,omitempty"`
	// Paused stops checking and applying.
	Paused bool `json:"paused,omitempty"`
	// PRComments: pull/merge requests to Branch that change the file get
	// its plan as a comment (one per request, updated on each push) and
	// a commit status (server/gitopsprs.go). nil (the default) is on;
	// repositories only.
	PRComments *bool `json:"pr_comments,omitempty"`
}

// PlansRequests: pull/merge requests get plan comments.
func (g *GitOps) PlansRequests() bool {
	return g.URL == "" && (g.PRComments == nil || *g.PRComments)
}

const (
	GitOpsPlan  = "plan"
	GitOpsApply = "apply"
)

// Normalize fills the defaults.
func (g *GitOps) Normalize() {
	g.Repo = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(g.Repo), "/"), ".git")
	g.URL = strings.TrimSpace(g.URL)
	if g.URL == "" {
		if g.Branch == "" {
			g.Branch = "main"
		}
		if g.Path == "" {
			g.Path = "flotila.yaml"
		}
		g.Path = strings.TrimPrefix(g.Path, "/")
	} else {
		g.Branch, g.Path = "", ""
	}
	g.Mode = strings.ToLower(g.Mode)
	if g.Mode == "" {
		g.Mode = GitOpsPlan
	}
	g.Role = strings.ToLower(g.Role)
	if g.Role == "" {
		g.Role = "deployer"
	}
	if g.Interval == "" {
		g.Interval = "5m"
	}
}

// Every is the check interval.
func (g *GitOps) Every() time.Duration {
	d, err := time.ParseDuration(g.Interval)
	if err != nil || d < time.Minute {
		return 5 * time.Minute
	}
	return d
}

// Validate checks a normalized config.
func (g *GitOps) Validate() error {
	var errs []error
	sources := 0
	for _, v := range []string{g.GitHub, g.Git, g.URL} {
		if v != "" {
			sources++
		}
	}
	switch {
	case sources != 1:
		errs = append(errs, errors.New("gitops: one of github (a GitHub App connection), git (a GitLab or Gitea connection) or url"))
	case g.URL != "":
		u, err := url.Parse(g.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			errs = append(errs, errors.New("gitops.url: an http(s) URL of the file"))
		}
		if g.Repo != "" {
			errs = append(errs, errors.New("gitops: repo or url, not both"))
		}
	default:
		if u, err := url.Parse(g.Repo); err != nil || u.Scheme != "https" || u.Host == "" || strings.Count(strings.Trim(u.Path, "/"), "/") < 1 {
			errs = append(errs, errors.New("gitops.repo: the repository's https URL, e.g. https://github.com/acme/infra"))
		}
		if strings.ContainsAny(g.Branch, " ~^:?*[\\") || strings.HasPrefix(g.Branch, "-") {
			errs = append(errs, fmt.Errorf("gitops.branch: %q is not a branch name", g.Branch))
		}
		if c := path.Clean(g.Path); c != g.Path || strings.HasPrefix(c, "../") || c == ".." || len(g.Path) > 300 {
			errs = append(errs, fmt.Errorf("gitops.path: a file in the repository, e.g. deploy/flotila.yaml"))
		}
	}
	if g.Mode != GitOpsPlan && g.Mode != GitOpsApply {
		errs = append(errs, errors.New("gitops.mode: plan or apply"))
	}
	if g.Role != "deployer" && g.Role != "admin" {
		errs = append(errs, errors.New("gitops.role: deployer or admin"))
	}
	if d, err := time.ParseDuration(g.Interval); err != nil || d < time.Minute || d > 24*time.Hour {
		errs = append(errs, errors.New("gitops.interval: a duration from 1m to 24h, e.g. 5m"))
	}
	if g.URL != "" && g.PRComments != nil && *g.PRComments {
		errs = append(errs, errors.New("gitops.pr_comments: only for a repository (github or git)"))
	}
	if g.SelfHeal && g.Mode != GitOpsApply {
		errs = append(errs, errors.New("gitops.self_heal: only with mode apply"))
	}
	return errors.Join(errs...)
}
