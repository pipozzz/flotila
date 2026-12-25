package server

// GitOps: a project follows a flotila.yaml kept in git. A check reads the
// file (GitHub App or GitLab/Gitea connection, or a plain URL), plans it
// against the project like POST /api/plan and, in mode apply, applies a
// new version of the file like POST /api/apply, as the worker identity
// gitops:<project> with the configured role (deployer by default, so
// protected environments still wait for approvals and freezes hold).
//
// Checks run on a push to the followed branch (the connections' webhooks)
// and every interval; one replica at a time per project (a lease in the
// record). Drift (the project differs from the file it applied) is
// reported, and applied again only with self_heal.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/yamlx"
)

const (
	gitopsLease = 3 * time.Minute // a check in progress
	gitopsMax   = 4 << 20         // the file's size limit (like apply)
)

// cliVar is the CLI's ${NAME} (filled in by flotila apply from its
// environment) and its escape $${; ${{…}} references are the server's own.
var cliVar = regexp.MustCompile(`\$\$\{|\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// cliEscapes reads the file like flotila apply does, without an
// environment: $${ becomes ${, and ${NAME} is an error. It returns JSON.
func cliEscapes(raw []byte) ([]byte, error) {
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var doc any
	if err := json.Unmarshal(js, &doc); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var found string
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return cliVar.ReplaceAllStringFunc(x, func(m string) string {
				if m == "$${" {
					return "${"
				}
				if found == "" {
					found = m
				}
				return m
			})
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	doc = walk(doc)
	if found != "" {
		return nil, fmt.Errorf("the file uses %s, which only the CLI fills in from its environment; write null to keep a secret's current value", found)
	}
	return json.Marshal(doc)
}

var errGitOpsBusy = errors.New("a sync of this project is in progress; try again in a minute")

// gitopsHTTP reads url sources.
// (private networks only when an admin allows "gitops"; outbound.go).
var gitopsHTTP = optIn(outGitOps).Client(20 * time.Second)

// GitOps checks the projects that follow a file in git.
func (s *Server) GitOps(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("gitops", func() { s.gitopsOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) gitopsOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListGitOps()
	if err != nil {
		slog.Warn("gitops: list", "err", err)
		return
	}
	for _, p := range names {
		g, err := s.store.GetGitOps(p)
		if err != nil {
			continue
		}
		if _, err := s.store.GetProject(p); errors.Is(err, store.ErrNotFound) {
			s.store.DeleteGitOps(p) // the project is gone (deleteProject removes it; a crash may not)
			continue
		}
		if g.Config.Paused || (g.Owner != "" && g.Owner != replicaID && now.Before(g.LeaseUntil)) {
			continue
		}
		if !g.Due && !g.Checked.IsZero() && now.Sub(g.Checked) < g.Config.Every() {
			continue
		}
		by := "interval"
		if g.Due {
			by = "push"
		}
		if _, err := s.gitopsSync(p, by, false); err != nil && !errors.Is(err, errGitOpsBusy) {
			slog.Warn("gitops: sync", "project", p, "err", err)
		}
	}
}

// gitopsRequest is the identity a project's file is applied as.
func gitopsRequest(project, role string) *http.Request {
	id := worker("gitops:"+project, "gitops", []string{project})
	if role == "admin" {
		id.Role, id.base = auth.Admin, auth.Admin
	}
	return httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(context.Background(), idKey{}, id))
}

// gitopsFetch reads the file: its content and, from a repository, the
// commit it was read at.
func (s *Server) gitopsFetch(ctx context.Context, g app.GitOps) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch {
	case g.GitHub != "":
		gh, err := s.connected(g.GitHub)
		if err != nil {
			return nil, "", err
		}
		owner, repo, ok := github.ParseRepo(g.Repo)
		if !ok {
			return nil, "", fmt.Errorf("repo %q is not a GitHub repository URL", g.Repo)
		}
		t, err := ghApp(gh).RepoToken(ctx, owner, repo, map[string]string{"contents": "read"})
		if err != nil {
			return nil, "", err
		}
		sha, err := github.Commit(ctx, ghClient(), t.Token, owner, repo, g.Branch)
		if err != nil {
			return nil, "", fmt.Errorf("branch %s: %w", g.Branch, err)
		}
		b, err := github.File(ctx, ghClient(), t.Token, owner, repo, g.Path, sha)
		if err != nil {
			return nil, sha, fmt.Errorf("%s at %.7s: %w", g.Path, sha, err)
		}
		return b, sha, nil
	case g.Git != "":
		gc, err := s.gitConn(g.Git)
		if err != nil {
			return nil, "", err
		}
		f := forgeOf(gc)
		full, ok := f.ParseRepo(g.Repo)
		if !ok {
			return nil, "", fmt.Errorf("repo %q is not on %s", g.Repo, gc.URL)
		}
		sha, err := f.Commit(ctx, full, g.Branch)
		if err != nil {
			return nil, "", fmt.Errorf("branch %s: %w", g.Branch, err)
		}
		b, err := f.File(ctx, full, g.Path, sha)
		if err != nil {
			return nil, sha, fmt.Errorf("%s at %.7s: %w", g.Path, sha, err)
		}
		return b, sha, nil
	default:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.URL, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", "flotila")
		resp, err := gitopsHTTP.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("%s: %s", g.URL, resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, gitopsMax+1))
		if err != nil {
			return nil, "", err
		}
		if len(b) > gitopsMax {
			return nil, "", errors.New("the file is larger than 4 MiB")
		}
		return b, "", nil
	}
}

// gitopsSync checks one project: reads the file, plans it and applies
// what the config says. force (an admin's sync with apply) applies drift
// once even without self_heal. Busy when another check holds the lease.
func (s *Server) gitopsSync(project, by string, force bool) (*store.GitOpsState, error) {
	g, err := s.store.GetGitOps(project)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if g.Owner != "" && g.Owner != replicaID && now.Before(g.LeaseUntil) {
		return nil, errGitOpsBusy
	}
	g.Owner, g.LeaseUntil, g.Due = replicaID, now.Add(gitopsLease), false
	if err := s.store.PutGitOps(g); err != nil {
		return nil, errGitOpsBusy // someone else took it (or changed the config)
	}
	cfg := g.Config
	prevStatus, prevErr := g.Status, g.Error
	var prevPlan struct {
		ID string `json:"plan_id"`
	}
	json.Unmarshal(g.Plan, &prevPlan)

	fail := func(err error) {
		g.Status, g.Error = "error", err.Error()
		if prevStatus != "error" || prevErr != g.Error {
			g.AddRun(store.GitOpsRun{Time: now, By: by, Result: "failed", Commit: g.Commit, Error: g.Error})
		}
	}
	raw, commit, err := s.gitopsFetch(context.Background(), cfg)
	g.Checked, g.Commit = now, commit
	var pl *plan
	switch {
	case err != nil:
		fail(fmt.Errorf("reading the file: %w", err))
	default:
		sum := sha256.Sum256(raw)
		hash := hex.EncodeToString(sum[:])
		g.FileHash = hash
		var d *iacDoc
		js, err := cliEscapes(raw)
		if err == nil {
			d, err = parseDoc(js)
		}
		if err == nil && d.Project != project {
			err = fmt.Errorf("the file describes project %q, not %q", d.Project, project)
		}
		if err != nil {
			fail(err)
			break
		}
		r := gitopsRequest(project, cfg.Role)
		pl, err = s.makePlan(r, d, cfg.Prune)
		if err != nil {
			fail(fmt.Errorf("plan: %w", err))
			break
		}
		changed := hash != g.Applied
		g.Error = ""
		switch {
		case len(pl.Changes) == 0:
			g.Status = "synced"
			if cfg.Mode == app.GitOpsApply && changed {
				g.Applied, g.AppliedAt = hash, now
			}
		case cfg.Mode == app.GitOpsApply && (changed || cfg.SelfHeal || force) && s.lockedFor(project) != "":
			// Applied once the lockdown is lifted (lockdown.go).
			g.Status, g.Error = "paused", "apply "+s.lockedFor(project)
			if prevStatus != "paused" {
				g.AddRun(store.GitOpsRun{Time: now, By: by, Result: "paused", Commit: commit, Changes: len(pl.Changes)})
			}
		case cfg.Mode == app.GitOpsApply && (changed || cfg.SelfHeal || force):
			ok := s.runPlan(r, pl)
			waiting := false
			for _, c := range pl.Changes {
				if c.Approval != "" {
					waiting = true
				}
			}
			if !ok {
				var msg string
				for _, c := range pl.Changes {
					if c.Error != "" {
						msg = fmt.Sprintf("%s %s: %s", c.Kind, c.ID, c.Error)
					}
				}
				fail(errors.New("apply: " + msg))
				break
			}
			g.Applied, g.AppliedAt = hash, now
			result := "applied"
			g.Status = "synced"
			if waiting {
				g.Status, result = "waiting", "waiting"
			}
			g.AddRun(store.GitOpsRun{Time: now, By: by, Result: result, Commit: commit, Changes: len(pl.Changes)})
		default:
			g.Status = "drift"
			if prevStatus != "drift" || prevPlan.ID != pl.ID {
				g.AddRun(store.GitOpsRun{Time: now, By: by, Result: "drift", Commit: commit, Changes: len(pl.Changes)})
			}
		}
	}
	if pl != nil {
		g.Plan, _ = json.Marshal(pl)
	}
	g.Owner, g.LeaseUntil = "", time.Time{}
	if err := s.store.PutGitOps(g); err != nil {
		// The config changed meanwhile (PUT): keep it, record the check.
		cur, err2 := s.store.GetGitOps(project)
		if err2 != nil {
			return nil, err
		}
		cur.Status, cur.Error, cur.Checked, cur.Commit, cur.FileHash, cur.Plan = g.Status, g.Error, g.Checked, g.Commit, g.FileHash, g.Plan
		cur.Applied, cur.AppliedAt, cur.Runs = g.Applied, g.AppliedAt, g.Runs
		cur.Owner, cur.LeaseUntil = "", time.Time{}
		if err := s.store.PutGitOps(cur); err != nil {
			return nil, err
		}
		g = cur
	}
	return g, nil
}

// gitopsPushed marks the projects that follow a pushed branch due and
// checks them now. kind: "github" or "git" (the connection's kind).
func (s *Server) gitopsPushed(kind, conn, full, ref string) {
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		return
	}
	names, err := s.store.ListGitOps()
	if err != nil {
		return
	}
	for _, p := range names {
		g, err := s.store.GetGitOps(p)
		if err != nil || g.Config.Paused || g.Config.Branch != branch || !s.gitopsFollows(g.Config, kind, conn, full) {
			continue
		}
		g.Due = true
		if s.store.PutGitOps(g) == nil {
			go s.gitopsSync(p, "push", false)
		}
	}
}

// gitopsFollows: the config reads repository full of connection conn
// (kind "github" or "git").
func (s *Server) gitopsFollows(cfg app.GitOps, kind, conn, full string) bool {
	var repo string
	switch {
	case kind == "github" && cfg.GitHub == conn:
		if o, r, ok := github.ParseRepo(cfg.Repo); ok {
			repo = o + "/" + r
		}
	case kind == "git" && cfg.Git == conn:
		if gc, err := s.gitConn(conn); err == nil {
			repo, _ = forgeOf(gc).ParseRepo(cfg.Repo)
		}
	}
	return repo != "" && strings.EqualFold(repo, full)
}

// gitopsView is the record without the lease.
type gitopsView struct {
	Project   string            `json:"project"`
	Config    *app.GitOps       `json:"config"`
	UpdatedBy string            `json:"updated_by,omitempty"`
	Status    string            `json:"status"` // off when there is no config
	Error     string            `json:"error,omitempty"`
	Checked   time.Time         `json:"checked,omitzero"`
	NextCheck time.Time         `json:"next_check,omitzero"`
	Commit    string            `json:"commit,omitempty"`
	FileHash  string            `json:"file_hash,omitempty"`
	Applied   string            `json:"applied,omitempty"`
	AppliedAt time.Time         `json:"applied_at,omitzero"`
	Plan      json.RawMessage   `json:"plan,omitempty"`
	Runs      []store.GitOpsRun `json:"runs"`
	Running   bool              `json:"running,omitempty"`
	// PullRequests: the open requests whose file was planned.
	PullRequests []store.GitOpsPR `json:"pull_requests"`
	Hook         string           `json:"hook,omitempty"` // where pushes arrive from
}

func viewGitOps(g *store.GitOpsState) gitopsView {
	cfg := g.Config
	v := gitopsView{Project: g.Project, Config: &cfg, UpdatedBy: g.UpdatedBy, Status: g.Status, Error: g.Error, Checked: g.Checked,
		Commit: g.Commit, FileHash: g.FileHash, Applied: g.Applied, AppliedAt: g.AppliedAt, Plan: g.Plan, Runs: g.Runs,
		Running: g.Owner != "" && time.Now().Before(g.LeaseUntil)}
	if v.Runs == nil {
		v.Runs = []store.GitOpsRun{}
	}
	if v.PullRequests = g.PRs; v.PullRequests == nil {
		v.PullRequests = []store.GitOpsPR{}
	}
	if !cfg.Paused {
		if g.Checked.IsZero() || g.Due {
			v.NextCheck = time.Now().UTC()
		} else {
			v.NextCheck = g.Checked.Add(cfg.Every())
		}
	}
	switch {
	case cfg.GitHub != "":
		v.Hook = "github:" + cfg.GitHub
	case cfg.Git != "":
		v.Hook = "git:" + cfg.Git
	}
	return v
}

// getGitOps: GET /api/projects/{project}/gitops
func (s *Server) getGitOps(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project")
	g, err := s.store.GetGitOps(p)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, gitopsView{Project: p, Status: "off", Runs: []store.GitOpsRun{}, PullRequests: []store.GitOpsPR{}})
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewGitOps(g))
}

// putGitOps: PUT /api/projects/{project}/gitops (admin). A new source
// starts over (pending); the first check runs within the loop's tick.
func (s *Server) putGitOps(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project")
	if _, err := s.store.GetProject(p); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s not found", p))
		return
	}
	var cfg app.GitOps
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		httpErr(w, 400, err)
		return
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if cfg.URL != "" {
		if err := optIn(outGitOps).CheckURL(cfg.URL); err != nil {
			httpErr(w, 422, fmt.Errorf("url: %w", err))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	switch {
	case cfg.GitHub != "":
		if err := s.checkGitHubSource(ctx, &app.GitSource{Repo: cfg.Repo, GitHub: cfg.GitHub}); err != nil {
			httpErr(w, 422, fmt.Errorf("gitops: %w", err))
			return
		}
	case cfg.Git != "":
		// Also adds the repository's webhook, so pushes arrive.
		if err := s.checkGitSource(ctx, &app.GitSource{Repo: cfg.Repo, Git: cfg.Git}); err != nil {
			httpErr(w, 422, fmt.Errorf("gitops: %w", err))
			return
		}
	}
	g, err := s.store.GetGitOps(p)
	if errors.Is(err, store.ErrNotFound) {
		g, err = &store.GitOpsState{Project: p}, nil
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	old := g.Config
	if old.Repo != cfg.Repo || old.Branch != cfg.Branch || old.Path != cfg.Path || old.GitHub != cfg.GitHub || old.Git != cfg.Git || old.URL != cfg.URL || g.Status == "" {
		// Another file: nothing of it was applied yet.
		g.Status, g.Error, g.Commit, g.FileHash, g.Applied, g.AppliedAt, g.Plan, g.Checked = "pending", "", "", "", "", time.Time{}, nil, time.Time{}
		g.PRs = nil
	}
	g.Config, g.UpdatedBy, g.Due = cfg, who(r).Name, !cfg.Paused
	if err := s.store.PutGitOps(g); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	writeJSON(w, viewGitOps(g))
}

// deleteGitOps: DELETE /api/projects/{project}/gitops (admin). The
// project keeps what was applied.
func (s *Server) deleteGitOps(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteGitOps(r.PathValue("project")); err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// syncGitOps: POST /api/projects/{project}/gitops/sync[?apply=true]
// checks now (deployer). apply=true (admin, mode apply) applies drift
// even without self_heal.
func (s *Server) syncGitOps(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project")
	force := r.URL.Query().Get("apply") == "true"
	if force && !who(r).roleIn(p).Allows(auth.Admin) {
		httpErr(w, 403, errors.New("apply=true needs the admin role in the project"))
		return
	}
	g, err := s.store.GetGitOps(p)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("project %s does not follow a file (PUT its gitops first)", p))
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if force && g.Config.Mode != app.GitOpsApply {
		httpErr(w, 422, errors.New("apply=true: the project's gitops mode is plan"))
		return
	}
	g, err = s.gitopsSync(p, who(r).Name, force)
	if errors.Is(err, errGitOpsBusy) {
		httpErr(w, 409, err)
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewGitOps(g))
}

// gitopsEvents are the runs since from: gitops_applied (also with changes
// waiting for approvals), gitops_failed, gitops_drift.
func (s *Server) gitopsEvents(from time.Time) []event {
	names, err := s.store.ListGitOps()
	if err != nil {
		return nil
	}
	var out []event
	for _, p := range names {
		g, err := s.store.GetGitOps(p)
		if err != nil {
			continue
		}
		for _, run := range g.Runs {
			if run.Time.Before(from) {
				continue
			}
			at := ""
			if run.Commit != "" {
				at = " at " + shortSHA(run.Commit)
			}
			e := event{Key: fmt.Sprintf("gitops/%s/%d", p, run.Time.UnixNano()), Name: "gitops", Project: p, Time: run.Time}
			switch run.Result {
			case "applied":
				e.Event, e.Detail = "gitops_applied", fmt.Sprintf("applied %d changes from the file%s (%s)", run.Changes, at, run.By)
			case "waiting":
				e.Event, e.Detail = "gitops_applied", fmt.Sprintf("applied the file%s (%s); some of its %d changes wait for approval", at, run.By, run.Changes)
			case "drift":
				e.Event, e.Detail = "gitops_drift", fmt.Sprintf("the project differs from the file%s in %d changes", at, run.Changes)
			default:
				e.Event, e.Detail = "gitops_failed", fmt.Sprintf("the sync failed (%s): %s", run.By, run.Error)
			}
			out = append(out, e)
		}
	}
	return out
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// parseDoc reads a flotila.yaml (YAML or JSON).
func parseDoc(raw []byte) (*iacDoc, error) {
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var d iacDoc
	dec := json.NewDecoder(bytes.NewReader(js))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if err := app.ValidProject(d.Project); err != nil {
		return nil, err
	}
	if len(d.Environments) == 0 {
		return nil, errors.New("environments: at least one")
	}
	for e := range d.Environments {
		if err := app.ValidSegment("environment", e); err != nil {
			return nil, err
		}
	}
	return &d, nil
}
