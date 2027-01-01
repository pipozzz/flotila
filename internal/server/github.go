package server

// GitHub App connections: flotila creates a GitHub App from a manifest (the
// browser posts it to GitHub, GitHub sends it back with a code that flotila
// trades for the app's key and webhook secret), the user installs it on
// accounts and repositories, and apps whose source names the connection
// pick a repository and branch from a list. Builds get a token for just
// that repository, pushes and pull requests arrive at one webhook per
// connection, and build results go back to GitHub as commit statuses.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hashicorp/nomad/api"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

var (
	githubNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	githubOrgRe  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	fullNameRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

func ghClient() *http.Client { return &http.Client{Timeout: 20 * time.Second} }

type githubView struct {
	*store.GitHubApp
	Pending       bool                  `json:"pending"`
	InstallURL    string                `json:"install_url,omitempty"`
	Installations []github.Installation `json:"installations"`
	Apps          []string              `json:"apps"` // flotila apps using it
	Error         string                `json:"error,omitempty"`
}

func (s *Server) githubView(ctx context.Context, g *store.GitHubApp, using map[string][]string) githubView {
	v := githubView{GitHubApp: g, Pending: g.AppID == 0, Installations: []github.Installation{}, Apps: using[g.Name]}
	if v.Apps == nil {
		v.Apps = []string{}
	}
	if v.Pending {
		return v
	}
	v.InstallURL = strings.TrimRight(g.HTMLURL, "/") + "/installations/new"
	insts, err := ghApp(g).Installations(ctx)
	if err != nil {
		v.Error = err.Error()
	} else {
		v.Installations = insts
	}
	return v
}

func ghApp(g *store.GitHubApp) *github.App {
	return &github.App{ID: g.AppID, PrivateKey: g.PrivateKey, HTTP: ghClient()}
}

// githubUsers maps connection name → apps whose source uses it.
func (s *Server) githubUsers() map[string][]string {
	out := map[string][]string{}
	names, err := s.store.List()
	if err != nil {
		return out
	}
	for _, n := range names {
		if a, err := s.store.Get(n); err == nil && a.Source != nil && a.Source.GitHub != "" {
			out[a.Source.GitHub] = append(out[a.Source.GitHub], a.ID)
		}
	}
	return out
}

func (s *Server) listGitHubApps(w http.ResponseWriter, r *http.Request) {
	gs, err := s.store.ListGitHubApps()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	using := s.githubUsers()
	out := []githubView{}
	for _, g := range gs {
		out = append(out, s.githubView(r.Context(), g, using))
	}
	writeJSON(w, out)
}

func (s *Server) getGitHubApp(w http.ResponseWriter, r *http.Request) {
	g, err := s.store.GetGitHubApp(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.githubView(r.Context(), g, s.githubUsers()))
}

// createGitHubApp starts the manifest flow: the browser posts the returned
// manifest to post_url (a form field "manifest"), GitHub asks the user to
// confirm, then redirects to .../created with a code.
func (s *Server) createGitHubApp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string `json:"name"`
		Org     string `json:"org"`
		AppName string `json:"app_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !githubNameRe.MatchString(body.Name) {
		httpErr(w, 422, errors.New("name: lowercase letters, digits and dashes, e.g. github or acme"))
		return
	}
	if body.Org != "" && !githubOrgRe.MatchString(body.Org) {
		httpErr(w, 422, errors.New("org: a GitHub organization's login"))
		return
	}
	if old, err := s.store.GetGitHubApp(body.Name); err == nil && old.AppID != 0 {
		httpErr(w, 409, fmt.Errorf("a GitHub App named %s is already connected", body.Name))
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	g := &store.GitHubApp{Name: body.Name, Org: body.Org, Base: publicBase(r), State: hex.EncodeToString(b),
		Created: time.Now().UTC(), CreatedBy: who(r).Name}
	if err := s.store.PutGitHubApp(g); err != nil {
		httpErr(w, 500, err)
		return
	}
	appName := body.AppName
	if appName == "" { // GitHub App names are global: a suffix keeps it free
		appName = "flotila-" + body.Name + "-" + g.State[:6]
	}
	if len(appName) > 34 {
		appName = appName[:34]
	}
	m, _ := json.Marshal(github.Manifest(appName, g.Base, g.Name))
	writeJSON(w, map[string]string{"post_url": github.NewAppURL(body.Org, g.State), "manifest": string(m)})
}

// githubAppCreated is where GitHub sends the browser with the code. The
// session cookie does not come along (SameSite=Strict), so the one-time
// random state the admin started the flow with is the authentication.
func (s *Server) githubAppCreated(w http.ResponseWriter, r *http.Request) {
	if err := s.writable(); err != nil {
		httpErr(w, http.StatusServiceUnavailable, err)
		return
	}
	g, err := s.store.GetGitHubApp(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, errors.New("no GitHub App connection being created under this name"))
		return
	}
	q := r.URL.Query()
	if g.AppID != 0 {
		http.Redirect(w, r, strings.TrimRight(g.HTMLURL, "/")+"/installations/new", http.StatusFound)
		return
	}
	if g.State == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(g.State)) != 1 || q.Get("code") == "" || time.Since(g.Created) > time.Hour {
		httpErr(w, 400, errors.New("state does not match: start again from flotila"))
		return
	}
	conv, err := github.Convert(r.Context(), ghClient(), q.Get("code"))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	g.AppID, g.Slug, g.HTMLURL, g.Owner = conv.ID, conv.Slug, conv.HTMLURL, conv.Owner.Login
	g.PrivateKey, g.WebhookSecret, g.State = conv.PEM, conv.WebhookSecret, ""
	if err := s.store.PutGitHubApp(g); err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("github app created", "name", g.Name, "app", g.Slug)
	// Next: install it on an account and pick repositories.
	http.Redirect(w, r, strings.TrimRight(g.HTMLURL, "/")+"/installations/new", http.StatusFound)
}

func (s *Server) deleteGitHubApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.GetGitHubApp(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if apps := s.githubUsers()[name]; len(apps) > 0 {
		httpErr(w, 409, fmt.Errorf("used by %s: change their source first", strings.Join(apps, ", ")))
		return
	}
	if err := s.store.DeleteGitHubApp(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// connected is a connection that finished the manifest flow.
func (s *Server) connected(name string) (*store.GitHubApp, error) {
	g, err := s.store.GetGitHubApp(name)
	if err != nil {
		return nil, fmt.Errorf("GitHub App connection %q not found", name)
	}
	if g.AppID == 0 {
		return nil, fmt.Errorf("GitHub App connection %q is not finished: create the app on GitHub first", name)
	}
	return g, nil
}

func (s *Server) githubRepos(w http.ResponseWriter, r *http.Request) {
	g, err := s.connected(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	repos, err := ghApp(g).Repos(r.Context())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, repos)
}

func (s *Server) githubBranches(w http.ResponseWriter, r *http.Request) {
	g, err := s.connected(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	full := r.URL.Query().Get("repo")
	if !fullNameRe.MatchString(full) {
		httpErr(w, 422, errors.New("repo: owner/name"))
		return
	}
	owner, repo, _ := strings.Cut(full, "/")
	t, err := ghApp(g).RepoToken(r.Context(), owner, repo, map[string]string{"contents": "read"})
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	bs, err := github.Branches(r.Context(), ghClient(), t.Token, owner, repo)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, bs)
}

// checkGitHubSource is for app PUTs: the connection exists and can read the
// repository.
func (s *Server) checkGitHubSource(ctx context.Context, src *app.GitSource) error {
	g, err := s.connected(src.GitHub)
	if err != nil {
		return err
	}
	owner, repo, ok := github.ParseRepo(src.Repo)
	if !ok {
		return errors.New("source.repo: https://github.com/<owner>/<repo>")
	}
	if _, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"contents": "read"}); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	return nil
}

// githubBuild prepares a build of a GitHub App source: a token for just
// that repository (read, about an hour) in the build job's variable, and the
// ref resolved to a commit, so the build is exactly what statuses report.
func (s *Server) githubBuild(a *app.App, ref string) (string, error) {
	g, err := s.connected(a.Source.GitHub)
	if err != nil {
		return "", err
	}
	owner, repo, ok := github.ParseRepo(a.Source.Repo)
	if !ok {
		return "", fmt.Errorf("source.repo %q is not a GitHub repository URL", a.Source.Repo)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"contents": "read"})
	if err != nil {
		return "", err
	}
	if err := s.store.PutGitToken(render.SystemNamespace, render.BuildJobID(a.ID), t.Token); err != nil {
		return "", err
	}
	if shaRe.MatchString(ref) {
		return ref, nil
	}
	sha, err := github.Commit(ctx, ghClient(), t.Token, owner, repo, ref)
	if err != nil {
		return "", fmt.Errorf("ref %s: %w", ref, err)
	}
	return sha, nil
}

// githubWebhook receives a connection's events: push builds the apps that
// follow the pushed branch, pull_request opens, updates and closes
// previews (once per project).
func (s *Server) githubWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.writable(); err != nil {
		w.Header().Set("Retry-After", "30")
		httpErr(w, http.StatusServiceUnavailable, err)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	g, err := s.store.GetGitHubApp(r.PathValue("name"))
	if err != nil || g.WebhookSecret == "" || !verifyHook(r, body, g.WebhookSecret) {
		httpErr(w, 401, errors.New("invalid signature"))
		return
	}
	var ev struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	json.Unmarshal(body, &ev)
	kind := r.Header.Get("X-GitHub-Event")
	if kind == "ping" || kind == "installation" || kind == "installation_repositories" {
		writeJSON(w, map[string]string{"status": "ok"})
		return
	}
	// The apps of this connection that build this repository.
	var apps []*app.App
	names, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || a.Source == nil || a.Source.GitHub != g.Name {
			continue
		}
		if o, rp, ok := github.ParseRepo(a.Source.Repo); ok && strings.EqualFold(o+"/"+rp, ev.Repository.FullName) {
			apps = append(apps, a)
		}
	}
	if kind == "push" && !ev.Deleted {
		s.gitopsPushed("github", g.Name, ev.Repository.FullName, ev.Ref)
	}
	if kind == "pull_request" {
		s.gitopsPullRequest(r, body, "github", g.Name, ev.Repository.FullName)
	}
	s.repoEvent(w, r, body, kind, ev.Ref, ev.After, ev.Deleted, apps, func(project string, number int) {
		s.commentPreview(g, ev.Repository.FullName, number, project, app.PreviewEnv(number))
	})
}

// repoEvent acts on a push or pull/merge request event of a repository
// for the apps that build it (any connection kind): pushes build the apps
// following the pushed branch or tag, requests open, update and close
// previews (once per project); comment is told about new previews.
func (s *Server) repoEvent(w http.ResponseWriter, r *http.Request, body []byte, kind, ref, after string, deleted bool, apps []*app.App, comment func(project string, number int)) {
	switch kind {
	case "push":
		ch := parsePush(body)
		// Branch previews, once per project.
		previews := map[string]any{}
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			for _, a := range apps {
				if _, done := previews[a.Project]; done {
					continue
				}
				if _, res := s.branchPush(r, a, branch, after, deleted, ch); res != nil {
					previews[a.Project] = res
				}
			}
		}
		if deleted {
			out := map[string]any{"status": "ignored", "reason": "branch deleted"}
			if len(previews) > 0 {
				out = map[string]any{"status": "ok", "previews": previews}
			}
			writeJSON(w, out)
			return
		}
		builds := map[string]string{}
		for _, a := range apps {
			if app.IsPreviewEnv(a.Environment) {
				continue // previews rebuild on pull request events and through branchPush
			}
			if ref != "refs/heads/"+a.Source.Ref && ref != "refs/tags/"+a.Source.Ref {
				continue
			}
			bref := a.Source.Ref
			if shaRe.MatchString(after) {
				bref = after
			}
			if skip, reason := s.watchSkip(a, ch); skip {
				s.skipBuild(a, bref, reason, ch)
				builds[a.ID] = "skipped: " + reason
				continue
			}
			if id, err := s.startPushedBuild(a, bref); err != nil {
				builds[a.ID] = "error: " + err.Error()
			} else {
				builds[a.ID] = id
			}
		}
		out := map[string]any{"status": "ok", "builds": builds}
		if len(previews) > 0 {
			out["previews"] = previews
		}
		writeJSON(w, out)
	case "pull_request":
		pr, _, err := parsePullRequest(r, body)
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		results := map[string]any{}
		for _, a := range apps {
			if _, done := results[a.Project]; done {
				continue
			}
			p, err := s.store.GetProject(a.Project)
			if err != nil || p.Previews == nil || a.Environment != p.Previews.From {
				continue
			}
			rec := httptest.NewRecorder()
			s.preview(rec, r, a, pr)
			var res map[string]any
			json.Unmarshal(rec.Body.Bytes(), &res)
			results[a.Project] = res
			if res["status"] == "created" {
				comment(a.Project, pr.Number)
			}
		}
		writeJSON(w, map[string]any{"status": "ok", "previews": results})
	default:
		writeJSON(w, map[string]string{"status": "ignored", "reason": "event " + kind})
	}
}

// commentPreview tells the pull request where its preview is.
func (s *Server) commentPreview(g *store.GitHubApp, fullName string, number int, project, env string) {
	body := s.previewComment(g.Base, project, env)
	owner, repo, _ := strings.Cut(fullName, "/")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"pull_requests": "write"})
	if err == nil {
		err = github.Comment(ctx, ghClient(), t.Token, owner, repo, number, body)
	}
	if err != nil {
		slog.Warn("github: preview comment", "repo", fullName, "pr", number, "err", err)
	}
}

// previewComment is the text of a preview's comment: its environment and
// the URLs of its apps.
func (s *Server) previewComment(base, project, env string) string {
	apps, _, _ := s.contents(project)
	var lines []string
	for _, id := range apps[env] {
		a, err := s.store.Get(id)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			for _, d := range sv.Domains {
				lines = append(lines, fmt.Sprintf("| %s | https://%s |", a.Name, d))
			}
		}
	}
	body := fmt.Sprintf("**flotila** is building a preview of this request: environment `%s` in project `%s`.\n", env, project)
	if len(lines) > 0 {
		body += "\n| App | URL |\n|---|---|\n" + strings.Join(lines, "\n") + "\n"
	}
	if base != "" {
		body += fmt.Sprintf("\n[Open in flotila](%s/#/p/%s/%s) · build progress shows as commit statuses. The environment is deleted when the request is closed.\n", base, url.PathEscape(project), url.PathEscape(env))
	}
	return body
}

// reportGitHub sends the state of an app's newest build to its git host
// (a GitHub App or a git connection) as a commit status: pending while
// building or deploying, success when deployed, failure. Runs in the
// reconciler; a check-and-set record keeps replicas from repeating it.
func (s *Server) reportGitHub(a *app.App) {
	if a.Source == nil || (a.Source.GitHub == "" && a.Source.Git == "") {
		return
	}
	bs, err := s.builds(a.ID)
	if err != nil || len(bs) == 0 || !shaRe.MatchString(bs[0].Ref) {
		return
	}
	b := bs[0]
	last, index := s.store.GitHubReported(a.ID)
	if last == b.ID+":Deployed" || last == b.ID+":Deploy failed" || last == b.ID+":Build failed" {
		return // final for this build
	}
	state, desc := "pending", "Building"
	switch {
	case b.Status == "failed":
		state, desc = "failure", "Build failed"
	case b.Status == "succeeded" && b.Image == a.Image:
		switch s.rolloutState(a.ID) {
		case "running":
			state, desc = "pending", "Rolling out"
		case "failed":
			state, desc = "failure", "Deploy failed"
		default:
			state, desc = "success", "Deployed"
		}
	case b.Status == "succeeded":
		state, desc = "pending", "Deploying"
	}
	key := b.ID + ":" + desc
	if last == key {
		return
	}
	// send is set once the host and repository are known.
	var send func(ctx context.Context, target string) error
	var base string
	if a.Source.GitHub != "" {
		g, err := s.connected(a.Source.GitHub)
		if err != nil {
			return
		}
		owner, repo, ok := github.ParseRepo(a.Source.Repo)
		if !ok {
			return
		}
		base = g.Base
		send = func(ctx context.Context, target string) error {
			t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"statuses": "write"})
			if err != nil {
				return err
			}
			if err := github.Status(ctx, ghClient(), t.Token, owner, repo, b.Ref, state, "flotila/"+a.Environment+"/"+a.Name, desc, target); err != nil {
				return err
			}
			s.githubDeploy(ctx, g, owner, repo, a, b.ID, b.Ref, desc, target, g.Base)
			return nil
		}
	} else {
		g, err := s.gitConn(a.Source.Git)
		if err != nil {
			return
		}
		f := forgeOf(g)
		full, ok := f.ParseRepo(a.Source.Repo)
		if !ok {
			return
		}
		base = g.Base
		send = func(ctx context.Context, target string) error {
			return f.Status(ctx, full, b.Ref, state, "flotila/"+a.Environment+"/"+a.Name, desc, target)
		}
	}
	if !s.store.SetGitHubReported(a.ID, key, index) {
		return // another replica reports it
	}
	target := ""
	if base != "" {
		target = base + "/" + "#/apps/" + url.PathEscape(a.ID) + "/builds"
	}
	if state == "success" {
		for _, sv := range a.Services {
			if len(sv.Domains) > 0 {
				target, desc = "https://"+sv.Domains[0]+sv.Path, "Deployed to "+sv.Domains[0]+sv.Path
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := send(ctx, target); err != nil {
		slog.Warn("git: commit status", "app", a.ID, "err", err)
	}
}

// rolloutState is the state of the app job's newest Nomad deployment:
// running, failed (also when Nomad went back to the version before), or
// done (also when it has none).
func (s *Server) rolloutState(id string) string {
	deps, _, err := s.nomad.Jobs().Deployments(id, false, nil)
	d := latestDeployment(deps)
	if err != nil || d == nil {
		return "done"
	}
	if revertedFrom(deps, d.JobVersion) != nil { // the version before runs again
		return "failed"
	}
	switch d.Status {
	case api.DeploymentStatusRunning, api.DeploymentStatusPending, api.DeploymentStatusPaused, api.DeploymentStatusBlocked, api.DeploymentStatusUnblocking:
		return "running"
	case api.DeploymentStatusFailed:
		return "failed"
	}
	return "done"
}

// githubDeploy mirrors a build's deploy as a GitHub deployment of its
// commit to the app's environment: created when the deploy starts, then
// in_progress, success (with the service's URL) or failure. A token with
// the deployments permission is asked for separately: a GitHub App
// installed before flotila asked for it still gets commit statuses.
func (s *Server) githubDeploy(ctx context.Context, g *store.GitHubApp, owner, repo string, a *app.App, build, sha, desc, target, base string) {
	state := map[string]string{"Deploying": "in_progress", "Rolling out": "in_progress", "Deployed": "success", "Deploy failed": "failure"}[desc]
	if state == "" {
		return // building, or the build failed: nothing was deployed
	}
	t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"deployments": "write"})
	if err != nil {
		slog.Warn("github: deployment token (does the app have the deployments permission?)", "app", a.ID, "err", err)
		return
	}
	cur, err := s.store.GetGitHubDeployment(a.ID)
	if err != nil || cur.Build != build {
		id, err := github.CreateDeployment(ctx, ghClient(), t.Token, owner, repo, github.DeploymentRequest{Ref: sha, Environment: a.Environment,
			Description: "flotila: " + a.ID, Transient: app.IsPreviewEnv(a.Environment), Production: a.Environment == "production"})
		if err != nil {
			slog.Warn("github: create deployment", "app", a.ID, "err", err)
			return
		}
		cur = &store.GitHubDeployment{Build: build, ID: id, Repo: owner + "/" + repo}
	}
	envURL, logURL := "", ""
	if strings.HasPrefix(target, "https://") && desc == "Deployed" {
		envURL = target
	}
	if base != "" {
		logURL = base + "/#/apps/" + url.PathEscape(a.ID) + "/builds"
	}
	if err := github.DeploymentStatus(ctx, ghClient(), t.Token, owner, repo, cur.ID, state, envURL, logURL, desc); err != nil {
		slog.Warn("github: deployment status", "app", a.ID, "err", err)
		return
	}
	cur.State = state
	if err := s.store.PutGitHubDeployment(a.ID, cur); err != nil {
		slog.Warn("github: store deployment", "app", a.ID, "err", err)
	}
}

// inactivateGitHub marks the GitHub deployments of apps inactive (a preview
// closing: its environment is gone).
func (s *Server) inactivateGitHub(ids []string) {
	for _, id := range ids {
		a, err := s.store.Get(id)
		if err != nil || a.Source == nil || a.Source.GitHub == "" {
			continue
		}
		d, err := s.store.GetGitHubDeployment(id)
		if err != nil || d.State == "inactive" {
			continue
		}
		g, err := s.connected(a.Source.GitHub)
		if err != nil {
			continue
		}
		owner, repo, ok := strings.Cut(d.Repo, "/")
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"deployments": "write"})
		if err == nil {
			err = github.DeploymentStatus(ctx, ghClient(), t.Token, owner, repo, d.ID, "inactive", "", "", "The preview was closed")
		}
		cancel()
		if err != nil {
			slog.Warn("github: inactive deployment", "app", id, "err", err)
		}
	}
}
