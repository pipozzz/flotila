// Package github talks to GitHub as a GitHub App: the app is created from a
// manifest (no keys to copy), signs JWTs with its private key, and asks for
// short-lived installation tokens scoped to one repository for builds,
// repository and branch listings, commit statuses and pull request comments.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// API and Web are GitHub's endpoints (tests and GitHub Enterprise: env
// FLOTILA_GITHUB_API / FLOTILA_GITHUB_WEB).
var (
	API = "https://api.github.com"
	Web = "https://github.com"
)

// Error is an error answer from GitHub.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("github: %s (%d)", e.Message, e.Status) }

// NotFound reports a 404 answer (GitHub also answers 404 for no access).
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == 404
}

// App is a GitHub App's identity.
type App struct {
	ID         int64
	PrivateKey string // PEM
	HTTP       *http.Client
}

func (a *App) client() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// JWT is the app's own token (10 minutes at most, GitHub's limit).
func (a *App) JWT(now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(a.PrivateKey))
	if block == nil {
		return "", errors.New("github: private key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k, err2 := x509.ParsePKCS8PrivateKey(block.Bytes); err2 == nil {
		var ok bool
		if key, ok = k.(*rsa.PrivateKey); !ok {
			return "", errors.New("github: private key is not RSA")
		}
	} else {
		return "", fmt.Errorf("github: private key: %w", err)
	}
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(a.ID, 10)})
	signing := head + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// call sends a request with auth ("Bearer <jwt>" or "token <installation token>").
func call(ctx context.Context, c *http.Client, auth, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(API, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "flotila")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = http.StatusText(resp.StatusCode)
		}
		return &Error{Status: resp.StatusCode, Message: e.Message}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (a *App) asApp(ctx context.Context, method, path string, in, out any) error {
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return err
	}
	return call(ctx, a.client(), "Bearer "+jwt, method, path, in, out)
}

// Installation is where the app is installed: a user or an organization.
type Installation struct {
	ID      int64  `json:"id"`
	Account string `json:"account"`
	Type    string `json:"type"` // User | Organization
	All     bool   `json:"all_repositories"`
	URL     string `json:"url"` // its settings page on GitHub
}

// Installations lists the app's installations.
func (a *App) Installations(ctx context.Context) ([]Installation, error) {
	var raw []struct {
		ID      int64 `json:"id"`
		Account struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"account"`
		Selection string `json:"repository_selection"`
		HTMLURL   string `json:"html_url"`
	}
	if err := a.asApp(ctx, "GET", "/app/installations?per_page=100", nil, &raw); err != nil {
		return nil, err
	}
	out := []Installation{}
	for _, r := range raw {
		out = append(out, Installation{ID: r.ID, Account: r.Account.Login, Type: r.Account.Type, All: r.Selection == "all", URL: r.HTMLURL})
	}
	return out, nil
}

// Token is an installation token: it acts as the app in one installation.
type Token struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires_at"`
}

// RepoToken is a token for one repository with the given permissions
// (nil: all the app has), from the installation that has the repository.
func (a *App) RepoToken(ctx context.Context, owner, repo string, perms map[string]string) (*Token, error) {
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := a.asApp(ctx, "GET", "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo)+"/installation", nil, &inst); err != nil {
		if NotFound(err) {
			return nil, fmt.Errorf("github: the app is not installed on %s/%s (or has no access to it)", owner, repo)
		}
		return nil, err
	}
	body := map[string]any{"repositories": []string{repo}}
	if perms != nil {
		body["permissions"] = perms
	}
	var t Token
	if err := a.asApp(ctx, "POST", fmt.Sprintf("/app/installations/%d/access_tokens", inst.ID), body, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// InstallationToken is a token for a whole installation.
func (a *App) InstallationToken(ctx context.Context, id int64) (*Token, error) {
	var t Token
	err := a.asApp(ctx, "POST", fmt.Sprintf("/app/installations/%d/access_tokens", id), map[string]any{}, &t)
	return &t, err
}

// Repo is a repository the app can see.
type Repo struct {
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	CloneURL      string `json:"clone_url"`
	Installation  int64  `json:"installation"`
}

// Repos lists every repository of every installation, sorted by name.
func (a *App) Repos(ctx context.Context) ([]Repo, error) {
	insts, err := a.Installations(ctx)
	if err != nil {
		return nil, err
	}
	out := []Repo{}
	for _, in := range insts {
		t, err := a.InstallationToken(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		for page := 1; page <= 20; page++ {
			var res struct {
				Total int    `json:"total_count"`
				Repos []Repo `json:"repositories"`
			}
			if err := call(ctx, a.client(), "token "+t.Token, "GET", fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), nil, &res); err != nil {
				return nil, err
			}
			for _, r := range res.Repos {
				r.Installation = in.ID
				out = append(out, r)
			}
			if len(res.Repos) < 100 {
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].FullName) < strings.ToLower(out[j].FullName) })
	return out, nil
}

// Branches lists a repository's branches (up to 1000).
func Branches(ctx context.Context, c *http.Client, token, owner, repo string) ([]string, error) {
	out := []string{}
	for page := 1; page <= 10; page++ {
		var res []struct {
			Name string `json:"name"`
		}
		if err := call(ctx, c, "token "+token, "GET", fmt.Sprintf("/repos/%s/%s/branches?per_page=100&page=%d", url.PathEscape(owner), url.PathEscape(repo), page), nil, &res); err != nil {
			return nil, err
		}
		for _, b := range res {
			out = append(out, b.Name)
		}
		if len(res) < 100 {
			break
		}
	}
	return out, nil
}

// Commit resolves a branch, tag or SHA to a commit SHA.
func Commit(ctx context.Context, c *http.Client, token, owner, repo, ref string) (string, error) {
	var res struct {
		SHA string `json:"sha"`
	}
	err := call(ctx, c, "token "+token, "GET", fmt.Sprintf("/repos/%s/%s/commits/%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(ref)), nil, &res)
	return res.SHA, err
}

// CompareCommit is one commit between two revisions.
type CompareCommit struct {
	SHA     string    `json:"sha"`
	Message string    `json:"message"` // the first line
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
	URL     string    `json:"url,omitempty"`
}

// Comparison is the commits after base up to head, oldest first.
type Comparison struct {
	Commits []CompareCommit `json:"commits"`
	Total   int             `json:"total"`            // may exceed len(Commits) (the API returns at most 250)
	URL     string          `json:"url,omitempty"`    // the compare page
	Behind  int             `json:"behind,omitempty"` // head is behind base by this many (a rollback)
	// Files: the paths the comparison changes (both names of a rename);
	// FilesPartial: the API cut the list short (watch paths then build).
	Files        []string `json:"-"`
	FilesPartial bool     `json:"-"`
}

// Compare lists the commits after base up to head (branches, tags or SHAs).
func Compare(ctx context.Context, c *http.Client, token, owner, repo, base, head string) (*Comparison, error) {
	var res struct {
		Total   int    `json:"total_commits"`
		Behind  int    `json:"behind_by"`
		HTMLURL string `json:"html_url"`
		Commits []struct {
			SHA     string `json:"sha"`
			HTMLURL string `json:"html_url"`
			Commit  struct {
				Message string `json:"message"`
				Author  struct {
					Name string    `json:"name"`
					Date time.Time `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		} `json:"commits"`
		Files []struct {
			Filename string `json:"filename"`
			Previous string `json:"previous_filename"`
		} `json:"files"`
	}
	path := fmt.Sprintf("/repos/%s/%s/compare/%s...%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(base), url.PathEscape(head))
	if err := call(ctx, c, "token "+token, "GET", path, nil, &res); err != nil {
		return nil, err
	}
	out := &Comparison{Commits: []CompareCommit{}, Total: res.Total, URL: res.HTMLURL, Behind: res.Behind}
	for _, f := range res.Files {
		out.Files = append(out.Files, f.Filename)
		if f.Previous != "" {
			out.Files = append(out.Files, f.Previous)
		}
	}
	// The compare API lists at most 300 files.
	out.FilesPartial = len(res.Files) >= 300
	for _, x := range res.Commits {
		msg, _, _ := strings.Cut(strings.TrimSpace(x.Commit.Message), "\n")
		out.Commits = append(out.Commits, CompareCommit{SHA: x.SHA, Message: strings.TrimSpace(msg),
			Author: x.Commit.Author.Name, Time: x.Commit.Author.Date, URL: x.HTMLURL})
	}
	if out.Total < len(out.Commits) {
		out.Total = len(out.Commits)
	}
	return out, nil
}

// File reads a file of the repository at ref (a branch, tag or SHA).
// The contents API serves files up to 1 MB, plenty for a flotila.yaml.
func File(ctx context.Context, c *http.Client, token, owner, repo, path, ref string) ([]byte, error) {
	var res struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	esc := strings.Split(path, "/")
	for i := range esc {
		esc[i] = url.PathEscape(esc[i])
	}
	if err := call(ctx, c, "token "+token, "GET", fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", url.PathEscape(owner), url.PathEscape(repo), strings.Join(esc, "/"), url.QueryEscape(ref)), nil, &res); err != nil {
		return nil, err
	}
	if res.Type != "file" || res.Encoding != "base64" {
		return nil, fmt.Errorf("github: %s is not a file", path)
	}
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(res.Content, "\n", ""))
}

// Status sets a commit status: state pending | success | failure | error.
func Status(ctx context.Context, c *http.Client, token, owner, repo, sha, state, context_, desc, target string) error {
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	body := map[string]string{"state": state, "context": context_, "description": desc}
	if target != "" {
		body["target_url"] = target
	}
	return call(ctx, c, "token "+token, "POST", fmt.Sprintf("/repos/%s/%s/statuses/%s", url.PathEscape(owner), url.PathEscape(repo), sha), body, nil)
}

// DeploymentRequest is a new deployment of a commit to an environment.
type DeploymentRequest struct {
	Ref         string `json:"ref"`
	Environment string `json:"environment"`
	Description string `json:"description,omitempty"`
	// Transient: the environment goes away (a preview); Production: it is
	// where users are.
	Transient  bool `json:"transient_environment"`
	Production bool `json:"production_environment"`
}

// CreateDeployment creates a deployment and returns its ID. Commit status
// checks are not required (required_contexts empty) and the default branch
// is never merged in (auto_merge false): the commit was already built.
func CreateDeployment(ctx context.Context, c *http.Client, token, owner, repo string, d DeploymentRequest) (int64, error) {
	body := map[string]any{"ref": d.Ref, "environment": d.Environment, "description": d.Description,
		"transient_environment": d.Transient, "production_environment": d.Production,
		"auto_merge": false, "required_contexts": []string{}}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := call(ctx, c, "token "+token, "POST", fmt.Sprintf("/repos/%s/%s/deployments", url.PathEscape(owner), url.PathEscape(repo)), body, &out); err != nil {
		return 0, err
	}
	if out.ID == 0 {
		return 0, errors.New("github: the deployment has no id")
	}
	return out.ID, nil
}

// DeploymentStatus sets a deployment's state: in_progress, success,
// failure, error or inactive. A success makes the environment's earlier
// deployments inactive (auto_inactive).
func DeploymentStatus(ctx context.Context, c *http.Client, token, owner, repo string, id int64, state, envURL, logURL, desc string) error {
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	body := map[string]any{"state": state, "description": desc, "auto_inactive": true}
	if envURL != "" {
		body["environment_url"] = envURL
	}
	if logURL != "" {
		body["log_url"] = logURL
	}
	return call(ctx, c, "token "+token, "POST", fmt.Sprintf("/repos/%s/%s/deployments/%d/statuses", url.PathEscape(owner), url.PathEscape(repo), id), body, nil)
}

// Comment adds a comment to an issue or pull request.
func Comment(ctx context.Context, c *http.Client, token, owner, repo string, number int, body string) error {
	return call(ctx, c, "token "+token, "POST", fmt.Sprintf("/repos/%s/%s/issues/%d/comments", url.PathEscape(owner), url.PathEscape(repo), number), map[string]string{"body": body}, nil)
}

// IssueComment is a comment of an issue or pull request.
type IssueComment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

// Comments lists the comments of an issue or pull request, oldest first
// (at most the first 1000).
func Comments(ctx context.Context, c *http.Client, token, owner, repo string, number int) ([]IssueComment, error) {
	var out []IssueComment
	for page := 1; page <= 10; page++ {
		var cs []IssueComment
		if err := call(ctx, c, "token "+token, "GET", fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=100&page=%d", url.PathEscape(owner), url.PathEscape(repo), number, page), nil, &cs); err != nil {
			return nil, err
		}
		out = append(out, cs...)
		if len(cs) < 100 {
			break
		}
	}
	return out, nil
}

// EditComment replaces the body of an issue or pull request comment.
func EditComment(ctx context.Context, c *http.Client, token, owner, repo string, id int64, body string) error {
	return call(ctx, c, "token "+token, "PATCH", fmt.Sprintf("/repos/%s/%s/issues/comments/%d", url.PathEscape(owner), url.PathEscape(repo), id), map[string]string{"body": body}, nil)
}

// UpsertComment keeps one comment per pull request: the first comment
// that contains marker gets body (which should contain marker too);
// without one, body is added as a new comment.
func UpsertComment(ctx context.Context, c *http.Client, token, owner, repo string, number int, marker, body string) error {
	cs, err := Comments(ctx, c, token, owner, repo, number)
	if err != nil {
		return err
	}
	for _, x := range cs {
		if strings.Contains(x.Body, marker) {
			if x.Body == body {
				return nil
			}
			return EditComment(ctx, c, token, owner, repo, x.ID, body)
		}
	}
	return Comment(ctx, c, token, owner, repo, number, body)
}

// Conversion is what GitHub returns for a manifest code: the new app.
type Conversion struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	HTMLURL       string `json:"html_url"`
	WebhookSecret string `json:"webhook_secret"`
	PEM           string `json:"pem"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
}

// Convert finishes the manifest flow (the code is valid for an hour, once).
func Convert(ctx context.Context, c *http.Client, code string) (*Conversion, error) {
	var out Conversion
	if err := call(ctx, c, "", "POST", "/app-manifests/"+url.PathEscape(code)+"/conversions", nil, &out); err != nil {
		return nil, err
	}
	if out.ID == 0 || out.PEM == "" {
		return nil, errors.New("github: the conversion returned no app")
	}
	return &out, nil
}

// Manifest is the app flotila asks GitHub to create. base is flotila's public
// URL; name is the connection's name in flotila.
func Manifest(appName, base, name string) map[string]any {
	return map[string]any{
		"name":   appName,
		"url":    base,
		"public": false,
		"hook_attributes": map[string]any{
			"url":    base + "/hooks/github/" + name,
			"active": true,
		},
		"redirect_url": base + "/api/github/apps/" + name + "/created",
		"setup_url":    base + "/#/system",
		"default_permissions": map[string]string{
			"contents":      "read",
			"metadata":      "read",
			"pull_requests": "write",
			"statuses":      "write",
			"deployments":   "write",
		},
		"default_events": []string{"push", "pull_request"},
	}
}

// NewAppURL is where the browser posts the manifest: a personal app, or one
// owned by an organization.
func NewAppURL(org, state string) string {
	u := strings.TrimRight(Web, "/") + "/settings/apps/new"
	if org != "" {
		u = strings.TrimRight(Web, "/") + "/organizations/" + url.PathEscape(org) + "/settings/apps/new"
	}
	return u + "?state=" + url.QueryEscape(state)
}

var repoURLRe = regexp.MustCompile(`^https://[^/]+/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(\.git)?/?$`)

// ParseRepo splits https://github.com/owner/repo[.git] into owner and repo.
func ParseRepo(u string) (owner, repo string, ok bool) {
	m := repoURLRe.FindStringSubmatch(u)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// RepoURL is the https clone URL of owner/repo.
func RepoURL(fullName string) string {
	return strings.TrimRight(Web, "/") + "/" + fullName
}

// auth is the Authorization value of an installation token ("": none,
// a public repository read without one).
func auth(token string) string {
	if token == "" {
		return ""
	}
	return "token " + token
}

// DefaultBranch is the repository's default branch. token may be empty
// for a public repository (GitHub's anonymous rate limit applies).
func DefaultBranch(ctx context.Context, c *http.Client, token, owner, repo string) (string, error) {
	var res struct {
		DefaultBranch string `json:"default_branch"`
	}
	err := call(ctx, c, auth(token), "GET", fmt.Sprintf("/repos/%s/%s", url.PathEscape(owner), url.PathEscape(repo)), nil, &res)
	if err == nil && res.DefaultBranch == "" {
		err = errors.New("github: the repository has no default branch")
	}
	return res.DefaultBranch, err
}

// Entry is a file or directory of a repository directory.
type Entry struct {
	Name string `json:"name"`
	Type string `json:"type"` // file | dir | symlink | submodule
	Size int64  `json:"size"`
}

// Dir lists a directory of the repository at ref ("" path: the root).
// token may be empty for a public repository.
func Dir(ctx context.Context, c *http.Client, token, owner, repo, path, ref string) ([]Entry, error) {
	p := fmt.Sprintf("/repos/%s/%s/contents", url.PathEscape(owner), url.PathEscape(repo))
	if path = strings.Trim(path, "/"); path != "" {
		p += "/" + escPath(path)
	}
	var raw json.RawMessage
	if err := call(ctx, c, auth(token), "GET", p+"?ref="+url.QueryEscape(ref), nil, &raw); err != nil {
		return nil, err
	}
	var out []Entry
	if json.Unmarshal(raw, &out) != nil {
		return nil, fmt.Errorf("github: %s is not a directory", orRoot(path))
	}
	return out, nil
}

func orRoot(p string) string {
	if p == "" {
		return "the root"
	}
	return p
}

// Raw is where files of public repositories are read without the API
// (no rate limit): Raw/owner/repo/ref/path. Tests point it at a fake.
var Raw = "https://raw.githubusercontent.com"

// RawURL is a public repository's file at ref on Raw.
func RawURL(owner, repo, ref, path string) string {
	return strings.TrimRight(Raw, "/") + "/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/" + escPath(ref) + "/" + escPath(path)
}

// escPath escapes each segment of a slash-separated path.
func escPath(p string) string {
	esc := strings.Split(strings.Trim(p, "/"), "/")
	for i := range esc {
		esc[i] = url.PathEscape(esc[i])
	}
	return strings.Join(esc, "/")
}
