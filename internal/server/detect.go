package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/detect"
	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// The deploy button (#750): GET /api/detect?repo=… reads a repository's
// files through a GitHub App or GitLab/Gitea connection that can see it,
// or anonymously when it is public, and works out the app the way flotila
// init does (internal/detect): the stack, its port, a database the code
// expects. A flotila.yaml next to the code wins: a project file is handed
// to plan and apply, an app's repository config becomes the app's
// source.config_path. Detection lists one directory and reads at most the
// files detect.Candidates names (and the flotila.yaml): nothing from the
// repository is ever run, and the repository is never cloned.

// detectHTTP reads public repositories on hosts other than GitHub: the
// user gives the address, so private networks only when an admin allows
// GitOps sources there (outbound.go). Tests swap it for one that trusts
// their TLS fakes.
var detectHTTP = optIn(outGitOps).Client(20 * time.Second)

// detectGitHubHTTP talks to GitHub's API and raw files (fixed hosts).
var detectGitHubHTTP = ghClient

var (
	detectRefRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	detectPathRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
)

// repoEntry is a file or directory of a repository directory.
type repoEntry struct {
	Name string
	File bool
	Size int64 // 0: unknown
}

// repoFiles reads one repository.
type repoFiles interface {
	defaultBranch(ctx context.Context) (string, error)
	list(ctx context.Context, dir, ref string) ([]repoEntry, error)
	read(ctx context.Context, file, ref string) ([]byte, error)
}

// ghFiles reads a GitHub repository: with an installation token, or
// public (token ""): the API for the branch and the listing, raw files
// for the contents (no API rate limit).
type ghFiles struct {
	c                  *http.Client
	token, owner, repo string
}

func (g ghFiles) defaultBranch(ctx context.Context) (string, error) {
	return github.DefaultBranch(ctx, g.c, g.token, g.owner, g.repo)
}

func (g ghFiles) list(ctx context.Context, dir, ref string) ([]repoEntry, error) {
	es, err := github.Dir(ctx, g.c, g.token, g.owner, g.repo, dir, ref)
	if err != nil {
		return nil, err
	}
	out := make([]repoEntry, 0, len(es))
	for _, e := range es {
		out = append(out, repoEntry{Name: e.Name, File: e.Type == "file", Size: e.Size})
	}
	return out, nil
}

func (g ghFiles) read(ctx context.Context, file, ref string) ([]byte, error) {
	if g.token != "" {
		return github.File(ctx, g.c, g.token, g.owner, g.repo, file, ref)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, github.RawURL(g.owner, g.repo, ref, file), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "flotila")
	resp, err := g.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", file, resp.Status)
	}
	return netguard.ReadAll(resp.Body, detect.MaxFile)
}

// forgeFiles reads a GitLab or Gitea/Forgejo repository (Token "": public).
type forgeFiles struct {
	f    *gitforge.Forge
	full string
}

func (g forgeFiles) defaultBranch(ctx context.Context) (string, error) {
	return g.f.DefaultBranch(ctx, g.full)
}

func (g forgeFiles) list(ctx context.Context, dir, ref string) ([]repoEntry, error) {
	es, err := g.f.Dir(ctx, g.full, dir, ref)
	if err != nil {
		return nil, err
	}
	out := make([]repoEntry, 0, len(es))
	for _, e := range es {
		out = append(out, repoEntry{Name: e.Name, File: e.Type == "file"})
	}
	return out, nil
}

func (g forgeFiles) read(ctx context.Context, file, ref string) ([]byte, error) {
	return g.f.File(ctx, g.full, file, ref)
}

// detected is what detection read and found in a repository directory.
type detected struct {
	Ref    string
	Files  []string // the files read
	Stack  detect.Stack
	Config string // the flotila.yaml's name ("" none)
	Raw    []byte // its content
}

// detectRepo reads dir of the repository at ref ("" the default branch)
// and works out the app.
func detectRepo(ctx context.Context, src repoFiles, ref, dir string) (*detected, error) {
	if ref == "" {
		b, err := src.defaultBranch(ctx)
		if err != nil {
			return nil, err
		}
		ref = b
	}
	es, err := src.list(ctx, dir, ref)
	if err != nil {
		return nil, err
	}
	want := append(slices.Clone(detect.Candidates), detect.ConfigFiles...)
	var names []string
	for _, e := range es {
		if e.File && slices.Contains(want, e.Name) && (e.Size == 0 || e.Size <= detect.MaxFile) {
			names = append(names, e.Name)
		}
	}
	slices.Sort(names)
	files := map[string][]byte{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := src.read(ctx, path.Join(dir, n), ref)
			if err != nil || len(b) > detect.MaxFile {
				return // unreadable: as if missing
			}
			mu.Lock()
			files[n] = b
			mu.Unlock()
		}()
	}
	wg.Wait()
	out := &detected{Ref: ref, Files: []string{}, Stack: detect.Detect(detect.Map(files))}
	for _, n := range names {
		if _, ok := files[n]; ok {
			out.Files = append(out.Files, path.Join(dir, n))
		}
	}
	for _, n := range detect.ConfigFiles {
		if b, ok := files[n]; ok {
			out.Config, out.Raw = path.Join(dir, n), b
			break
		}
	}
	return out, nil
}

// repoSource picks how to read repo: the named connection, else the first
// GitHub App or git connection that can see it, else anonymously.
func (s *Server) repoSource(ctx context.Context, repo, ghName, gitName string) (src repoFiles, via, conn string, err error) {
	u, _ := url.Parse(repo)
	web, _ := url.Parse(github.Web)
	onGitHub := web != nil && strings.EqualFold(u.Host, web.Host)
	if ghName != "" || gitName != "" {
		if ghName != "" {
			src, err = s.githubSource(ctx, ghName, repo)
			return src, "github", ghName, err
		}
		gc, err := s.gitConn(gitName)
		if err != nil {
			return nil, "", "", err
		}
		f := forgeOf(gc)
		full, ok := f.ParseRepo(repo)
		if !ok {
			return nil, "", "", fmt.Errorf("repo %q is not on %s", repo, gc.URL)
		}
		return forgeFiles{f, full}, "git", gitName, nil
	}
	if onGitHub {
		if apps, err := s.store.ListGitHubApps(); err == nil {
			for _, g := range apps {
				if g.AppID == 0 {
					continue
				}
				if src, err := s.githubSource(ctx, g.Name, repo); err == nil {
					return src, "github", g.Name, nil
				}
			}
		}
		owner, name, ok := github.ParseRepo(repo)
		if !ok {
			return nil, "", "", fmt.Errorf("repo %q is not a GitHub repository URL", repo)
		}
		return ghFiles{c: detectGitHubHTTP(), owner: owner, repo: name}, "public", "", nil
	}
	if conns, err := s.store.ListGitConns(); err == nil {
		for _, gc := range conns {
			f := forgeOf(gc)
			if full, ok := f.ParseRepo(repo); ok {
				return forgeFiles{f, full}, "git", gc.Name, nil
			}
		}
	}
	// A public repository elsewhere: GitLab's API, else Gitea's.
	for _, kind := range []string{gitforge.GitLab, gitforge.Gitea} {
		f := &gitforge.Forge{Kind: kind, URL: u.Scheme + "://" + u.Host, HTTP: detectHTTP}
		full, ok := f.ParseRepo(repo)
		if !ok {
			return nil, "", "", fmt.Errorf("repo %q: not a repository URL", repo)
		}
		if _, err = f.DefaultBranch(ctx, full); err == nil || netguard.Refused(err) {
			return forgeFiles{f, full}, "public", "", err
		}
	}
	return nil, "", "", fmt.Errorf("%s: no GitHub, GitLab or Gitea repository found (a private repository needs a connection: Settings → Git connections): %w", repo, err)
}

// githubSource reads repo through a GitHub App connection's installation.
func (s *Server) githubSource(ctx context.Context, name, repo string) (repoFiles, error) {
	g, err := s.connected(name)
	if err != nil {
		return nil, err
	}
	owner, rname, ok := github.ParseRepo(repo)
	if !ok {
		return nil, fmt.Errorf("repo %q is not a GitHub repository URL", repo)
	}
	t, err := ghApp(g).RepoToken(ctx, owner, rname, map[string]string{"contents": "read"})
	if err != nil {
		return nil, err
	}
	return ghFiles{c: detectGitHubHTTP(), token: t.Token, owner: owner, repo: rname}, nil
}

// detectView is GET /api/detect's answer.
type detectView struct {
	Repo       string         `json:"repo"`
	Ref        string         `json:"ref"`
	Path       string         `json:"path,omitempty"`
	Via        string         `json:"via"`                  // github | git | public
	Connection string         `json:"connection,omitempty"` // the connection's name
	Name       string         `json:"name"`                 // a name for the app (and project)
	Stack      detect.Stack   `json:"stack"`
	Files      []string       `json:"files"` // the files read
	Database   *detectDB      `json:"database,omitempty"`
	Config     *detectConfig  `json:"config,omitempty"`
	App        map[string]any `json:"app"` // the app's PUT body (no domains, no links)
	Notes      []string       `json:"notes,omitempty"`
}

type detectDB struct {
	Kind   string `json:"kind"`
	Why    string `json:"why"`
	EnvVar string `json:"env_var"` // what the link sets
}

// detectConfig is the flotila.yaml found next to the code.
type detectConfig struct {
	Path string `json:"path"`
	// Kind: project (File is the project file to plan and apply, with
	// the project and environment asked for) or app (the app's
	// source.config_path: applied with each build).
	Kind  string `json:"kind"`
	File  string `json:"file,omitempty"`
	Error string `json:"error,omitempty"` // neither: why it is not used
}

func (s *Server) detectRepoHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	repo := detect.HTTPSRemote(q.Get("repo"))
	if repo == "" {
		httpErr(w, 422, errors.New("repo: an https URL of a git repository (or git@host:owner/name)"))
		return
	}
	ref, dir := q.Get("ref"), strings.Trim(q.Get("path"), "/")
	if err := checkDetectInput(ref, dir); err != nil {
		httpErr(w, 422, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	src, via, conn, err := s.repoSource(ctx, repo, q.Get("github"), q.Get("git"))
	if err != nil {
		httpErr(w, detectStatus(err), err)
		return
	}
	d, err := detectRepo(ctx, src, ref, dir)
	if err != nil {
		if via == "public" && (github.NotFound(err) || gitforge.NotFound(err)) {
			err = fmt.Errorf("%w (a private repository needs a GitHub App or git connection that can see it)", err)
		}
		httpErr(w, detectStatus(err), err)
		return
	}
	out := buildDetectView(repo, ref, dir, via, conn, d, q.Get("project"), q.Get("environment"))
	writeJSON(w, out)
}

// checkDetectInput checks a ref and a directory given to detection.
func checkDetectInput(ref, dir string) error {
	if ref != "" && (!detectRefRe.MatchString(ref) || strings.Contains(ref, "..")) {
		return errors.New("ref: a branch, tag or commit")
	}
	if !detectPathRe.MatchString(dir) || slices.Contains(strings.Split(dir, "/"), "..") || strings.Contains(dir, "//") {
		return errors.New("path: a directory of the repository, relative to its root")
	}
	return nil
}

// detectStatus: 404 when the repository, ref or path is not there, 422
// for a refused address, else 502 (the forge failed).
func detectStatus(err error) int {
	switch {
	case github.NotFound(err), gitforge.NotFound(err):
		return 404
	case netguard.Refused(err):
		return 422
	case strings.Contains(err.Error(), "not found"), strings.Contains(err.Error(), "not a GitHub"), strings.Contains(err.Error(), "is not on"),
		strings.Contains(err.Error(), "not a repository URL"):
		return 422
	}
	return 502
}

// buildDetectView turns what was found into the suggestion: names, the
// app's PUT body, the database to create and link, the flotila.yaml.
func buildDetectView(repo, ref, dir, via, conn string, d *detected, project, env string) detectView {
	base := path.Base(repo)
	if dir != "" {
		base = path.Base(dir)
	}
	v := detectView{Repo: repo, Ref: d.Ref, Path: dir, Via: via, Connection: conn, Name: detect.Segment(base), Stack: d.Stack, Files: d.Files}
	if d.Stack.DB != "" {
		v.Database = &detectDB{Kind: d.Stack.DB, Why: d.Stack.DBWhy, EnvVar: app.Kinds[d.Stack.DB].EnvVar}
	}
	src := map[string]any{"repo": repo, "ref": d.Ref, "builder": d.Stack.Builder}
	switch via {
	case "github":
		src["github"] = conn
	case "git":
		src["git"] = conn
	}
	if dir != "" {
		src["context"] = dir
	}
	if st := d.Stack.Static; st != nil {
		m := map[string]any{}
		if st.Command != "" {
			m["command"] = st.Command
		}
		if st.Dir != "" {
			m["dir"] = st.Dir
		}
		if st.SPA {
			m["spa"] = true
		}
		src["static"] = m
	}
	services := []any{map[string]any{"name": "web", "port": d.Stack.Port}}
	if d.Config != "" {
		c := &detectConfig{Path: d.Config, Kind: detect.ConfigKind(d.Raw)}
		switch c.Kind {
		case detect.ConfigProject:
			c.File, c.Error = projectFileFor(d.Raw, project, env)
			if c.Error != "" {
				c.Kind = ""
			}
		case detect.ConfigApp:
			src["config_path"] = d.Config
			if svcs := repoConfigServices(d.Raw, d.Stack.Port); len(svcs) > 0 {
				services = svcs
			}
			v.Notes = append(v.Notes, d.Config+" is the app's repository config: each build applies it (services, cron, release, env).")
		default:
			c.Error = "neither a project file (project, environments) nor an app's repository config (services, cron, release, env)"
		}
		v.Config = c
	}
	if d.Stack.Kind == "unknown" {
		v.Notes = append(v.Notes, "No Dockerfile or known stack found: Railpack will try to build it; check the port.")
	}
	v.App = map[string]any{"source": src, "services": services}
	return v
}

// repoConfigServices are the services an app's repository config names,
// as the app's first services (name and port; port from the file or the
// detected one): the build's config then merges into them by name.
func repoConfigServices(raw []byte, port int) []any {
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return nil
	}
	var doc struct {
		Services []struct {
			Name string `json:"name"`
			Port *int   `json:"port"`
		} `json:"services"`
	}
	if json.Unmarshal(js, &doc) != nil {
		return nil
	}
	var out []any
	for i, sv := range doc.Services {
		if app.ValidSegment("service", sv.Name) != nil {
			return nil
		}
		m := map[string]any{"name": sv.Name}
		switch {
		case sv.Port != nil:
			m["port"] = *sv.Port
		case i == 0:
			m["port"] = port
		}
		out = append(out, m)
	}
	return out
}

// projectFileFor is a project file with project and env put in: the
// project's name replaced, and the file's only environment renamed (a
// file with several keeps them; env must then be one of them).
func projectFileFor(raw []byte, project, env string) (file, problem string) {
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return "", "not valid YAML: " + err.Error()
	}
	var doc map[string]any
	if err := json.Unmarshal(js, &doc); err != nil {
		return "", "not a mapping"
	}
	if project != "" {
		doc["project"] = project
	}
	envs, _ := doc["environments"].(map[string]any)
	if env != "" && len(envs) > 0 {
		if _, ok := envs[env]; !ok {
			if len(envs) != 1 {
				names := make([]string, 0, len(envs))
				for k := range envs {
					names = append(names, k)
				}
				slices.Sort(names)
				return "", "the file has environments " + strings.Join(names, ", ") + ", not " + env
			}
			for k, e := range envs {
				delete(envs, k)
				envs[env] = e
			}
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return "", err.Error()
	}
	y, err := yamlx.FromJSON(b)
	if err != nil {
		return "", err.Error()
	}
	return string(y), ""
}
