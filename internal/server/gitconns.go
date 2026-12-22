package server

// Git connections: a GitLab or Gitea/Forgejo instance with an access token.
// Apps whose source names a connection pick a repository and branch from a
// list; saving such an app adds the repository's webhook
// (/hooks/git/<connection>), builds clone with the connection's token,
// pushes build, merge/pull requests open previews, and build results go
// back as commit statuses. GitHub uses GitHub Apps instead (github.go).

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

type gitConnView struct {
	*store.GitConn
	HookURL string   `json:"hook_url"`
	Apps    []string `json:"apps"` // flotila apps using it
	Error   string   `json:"error,omitempty"`
}

func forgeOf(g *store.GitConn) *gitforge.Forge { return gitforge.New(g.Kind, g.URL, g.Token) }

func (g *gitConnView) init(using map[string][]string) {
	g.HookURL = strings.TrimRight(g.Base, "/") + "/hooks/git/" + g.Name
	g.Apps = using[g.Name]
	if g.Apps == nil {
		g.Apps = []string{}
	}
}

// gitConnUsers maps connection name → apps whose source uses it.
func (s *Server) gitConnUsers() map[string][]string {
	out := map[string][]string{}
	names, err := s.store.List()
	if err != nil {
		return out
	}
	for _, n := range names {
		if a, err := s.store.Get(n); err == nil && a.Source != nil && a.Source.Git != "" {
			out[a.Source.Git] = append(out[a.Source.Git], a.ID)
		}
	}
	return out
}

func (s *Server) listGitConns(w http.ResponseWriter, _ *http.Request) {
	gs, err := s.store.ListGitConns()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	using := s.gitConnUsers()
	out := []gitConnView{}
	for _, g := range gs {
		v := gitConnView{GitConn: g}
		v.init(using)
		out = append(out, v)
	}
	writeJSON(w, out)
}

// getGitConn also checks the token (error says why it does not work).
func (s *Server) getGitConn(w http.ResponseWriter, r *http.Request) {
	g, err := s.store.GetGitConn(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := gitConnView{GitConn: g}
	v.init(s.gitConnUsers())
	if _, err := forgeOf(g).User(r.Context()); err != nil {
		v.Error = err.Error()
	}
	writeJSON(w, v)
}

// putGitConn creates or changes a connection (admin). The token is checked
// against the instance; omitted, the stored one stays.
func (s *Server) putGitConn(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var b struct {
		Kind  string `json:"kind"`
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !githubNameRe.MatchString(name) {
		httpErr(w, 422, errors.New("name: lowercase letters, digits and dashes, e.g. gitlab"))
		return
	}
	if !slices.Contains(gitforge.Kinds, b.Kind) {
		httpErr(w, 422, errors.New("kind: gitlab or gitea (also for Forgejo)"))
		return
	}
	b.URL = strings.TrimRight(strings.TrimSpace(b.URL), "/")
	if u, err := url.Parse(b.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		httpErr(w, 422, errors.New("url: the instance's address, e.g. https://gitlab.com"))
		return
	}
	old, err := s.store.GetGitConn(name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		old = nil
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	g := &store.GitConn{Name: name, Kind: b.Kind, URL: b.URL, Token: strings.TrimSpace(b.Token),
		Base: publicBase(r), Created: time.Now().UTC(), CreatedBy: who(r).Name}
	if old != nil {
		if old.Kind != b.Kind {
			httpErr(w, 422, errors.New("kind: cannot change; remove the connection and add it again"))
			return
		}
		g.Created, g.CreatedBy, g.WebhookSecret = old.Created, old.CreatedBy, old.WebhookSecret
		if g.Token == "" {
			g.Token = old.Token
		}
	}
	if g.Token == "" {
		httpErr(w, 422, errors.New("token: an access token (GitLab: api scope; Gitea: repository and user read/write)"))
		return
	}
	if g.WebhookSecret == "" {
		sec := make([]byte, 24)
		rand.Read(sec)
		g.WebhookSecret = hex.EncodeToString(sec)
	}
	login, err := forgeOf(g).User(r.Context())
	if err != nil {
		httpErr(w, 422, fmt.Errorf("token: %w", err))
		return
	}
	g.Login = login
	if err := s.store.PutGitConn(g); err != nil {
		httpErr(w, 500, err)
		return
	}
	v := gitConnView{GitConn: g}
	v.init(s.gitConnUsers())
	writeJSON(w, v)
}

func (s *Server) deleteGitConn(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.GetGitConn(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if apps := s.gitConnUsers()[name]; len(apps) > 0 {
		httpErr(w, 409, fmt.Errorf("used by %s", strings.Join(apps, ", ")))
		return
	}
	if err := s.store.DeleteGitConn(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) gitConn(name string) (*store.GitConn, error) {
	g, err := s.store.GetGitConn(name)
	if err != nil {
		return nil, fmt.Errorf("git connection %q not found", name)
	}
	return g, nil
}

func (s *Server) gitConnRepos(w http.ResponseWriter, r *http.Request) {
	g, err := s.gitConn(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	repos, err := forgeOf(g).Repos(r.Context(), r.URL.Query().Get("search"))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for i := range repos { // what source.repo should say
		repos[i].CloneURL = g.URL + "/" + repos[i].FullName
	}
	writeJSON(w, repos)
}

func (s *Server) gitConnBranches(w http.ResponseWriter, r *http.Request) {
	g, err := s.gitConn(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	full := r.URL.Query().Get("repo")
	if _, ok := forgeOf(g).ParseRepo(g.URL + "/" + full); !ok {
		httpErr(w, 422, errors.New("repo: owner/name"))
		return
	}
	bs, err := forgeOf(g).Branches(r.Context(), full)
	if gitforge.NotFound(err) {
		httpErr(w, 422, fmt.Errorf("repo %s: not found or not readable with the connection's token", full))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, bs)
}

// checkGitSource is for app PUTs: the connection exists, its token reads
// the repository, and the repository has flotila's webhook.
func (s *Server) checkGitSource(ctx context.Context, src *app.GitSource) error {
	g, err := s.gitConn(src.Git)
	if err != nil {
		return err
	}
	f := forgeOf(g)
	full, ok := f.ParseRepo(src.Repo)
	if !ok {
		return fmt.Errorf("source.repo: a repository on %s, e.g. %s/<owner>/<repo>", g.URL, g.URL)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := f.Branches(ctx, full); err != nil {
		return fmt.Errorf("source: %s: %w", full, err)
	}
	hook := strings.TrimRight(g.Base, "/") + "/hooks/git/" + g.Name
	if err := f.EnsureHook(ctx, full, hook, g.WebhookSecret); err != nil {
		return fmt.Errorf("source: adding the webhook to %s (the token needs maintainer rights there): %w", full, err)
	}
	return nil
}

// gitBuild prepares a build of a git connection source: the clone
// credentials in the build job's variable, and the ref resolved to a
// commit, so the build is exactly what statuses report.
func (s *Server) gitBuild(a *app.App, ref string) (string, error) {
	g, err := s.gitConn(a.Source.Git)
	if err != nil {
		return "", err
	}
	f := forgeOf(g)
	full, ok := f.ParseRepo(a.Source.Repo)
	if !ok {
		return "", fmt.Errorf("source.repo %q is not on %s", a.Source.Repo, g.URL)
	}
	if err := s.store.PutGitCredentials(render.SystemNamespace, render.BuildJobID(a.ID), f.CloneUser(g.Login), g.Token); err != nil {
		return "", err
	}
	if shaRe.MatchString(ref) {
		return ref, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sha, err := f.Commit(ctx, full, ref)
	if err != nil {
		return "", fmt.Errorf("ref %s: %w", ref, err)
	}
	return sha, nil
}

// verifyForgeHook: GitLab sends the secret as X-Gitlab-Token, Gitea and
// Forgejo sign the body (HMAC-SHA256, hex, no prefix).
func verifyForgeHook(kind string, r *http.Request, body []byte, secret string) bool {
	if kind == gitforge.GitLab {
		tok := r.Header.Get("X-Gitlab-Token")
		return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1
	}
	sig := r.Header.Get("X-Gitea-Signature")
	if sig == "" {
		sig = r.Header.Get("X-Forgejo-Signature")
	}
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) == 0 {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

// gitWebhook receives a connection's repository events: pushes build the
// apps that follow the branch, merge/pull requests open, update and close
// previews.
func (s *Server) gitWebhook(w http.ResponseWriter, r *http.Request) {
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
	g, err := s.store.GetGitConn(r.PathValue("name"))
	if err != nil || g.WebhookSecret == "" || !verifyForgeHook(g.Kind, r, body, g.WebhookSecret) {
		httpErr(w, 401, errors.New("invalid signature"))
		return
	}
	var ev struct {
		Ref     string `json:"ref"`
		After   string `json:"after"`
		Project struct {
			Path string `json:"path_with_namespace"`
		} `json:"project"` // GitLab
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"` // Gitea
	}
	json.Unmarshal(body, &ev)
	full, kind := ev.Repository.FullName, ""
	if g.Kind == gitforge.GitLab {
		full = ev.Project.Path
		switch r.Header.Get("X-Gitlab-Event") {
		case "Push Hook", "Tag Push Hook":
			kind = "push"
		case "Merge Request Hook":
			kind = "pull_request"
		}
	} else {
		e := r.Header.Get("X-Gitea-Event")
		if e == "" {
			e = r.Header.Get("X-Forgejo-Event")
		}
		switch e {
		case "push":
			kind = "push"
		case "pull_request":
			kind = "pull_request"
		}
	}
	if kind == "" {
		writeJSON(w, map[string]string{"status": "ignored", "reason": "event not handled"})
		return
	}
	f := forgeOf(g)
	var apps []*app.App
	names, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || a.Source == nil || a.Source.Git != g.Name {
			continue
		}
		if rf, ok := f.ParseRepo(a.Source.Repo); ok && strings.EqualFold(rf, full) {
			apps = append(apps, a)
		}
	}
	deleted := ev.After != "" && strings.Trim(ev.After, "0") == ""
	if kind == "push" && !deleted {
		s.gitopsPushed("git", g.Name, full, ev.Ref)
	}
	if kind == "pull_request" {
		s.gitopsPullRequest(r, body, "git", g.Name, full)
	}
	s.repoEvent(w, r, body, kind, ev.Ref, ev.After, deleted, apps, func(project string, number int) {
		s.commentForge(g, full, number, project, app.PreviewEnv(number))
	})
}

// commentForge tells a merge/pull request where its preview is.
func (s *Server) commentForge(g *store.GitConn, full string, number int, project, env string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := forgeOf(g).Comment(ctx, full, number, s.previewComment(g.Base, project, env)); err != nil {
		slog.Warn("git: preview comment", "repo", full, "number", number, "err", err)
	}
}
