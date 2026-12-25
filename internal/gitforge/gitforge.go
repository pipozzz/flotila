// Package gitforge talks to self-hostable git forges (GitLab, and Gitea
// with its fork Forgejo) with an access token: the repositories and
// branches the token can read, commits, commit statuses, merge/pull request
// comments and repository webhooks. It is what a flotila "git connection"
// does; GitHub has its own package (internal/github) because it works
// through a GitHub App.
package gitforge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
)

// Kinds of forges.
const (
	GitLab = "gitlab"
	Gitea  = "gitea" // also Forgejo (same API)
)

// Kinds lists the supported kinds.
var Kinds = []string{GitLab, Gitea}

// Forge is a connection to one instance with one token.
type Forge struct {
	Kind  string
	URL   string // the instance, e.g. https://gitlab.com (no trailing slash)
	Token string
	HTTP  *http.Client
}

// Client is the HTTP client new forges use (tests swap it for one that
// trusts their TLS fakes).
var Client = netguard.Private.Client(20 * time.Second)

// New returns a forge client; url is the instance's web address.
func New(kind, base, token string) *Forge {
	return &Forge{Kind: kind, URL: strings.TrimRight(base, "/"), Token: token, HTTP: Client}
}

// Error is an API error.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("git forge: %s (%d)", e.Message, e.Status) }

// NotFound reports a 404 from the forge.
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (f *Forge) api() string {
	if f.Kind == GitLab {
		return f.URL + "/api/v4"
	}
	return f.URL + "/api/v1"
}

func (f *Forge) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, f.api()+path, body)
	if err != nil {
		return err
	}
	switch {
	case f.Token == "": // a public repository, read anonymously
	case f.Kind == GitLab:
		req.Header.Set("PRIVATE-TOKEN", f.Token)
	default:
		req.Header.Set("Authorization", "token "+f.Token)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "flotila")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := f.HTTP
	if c == nil {
		c = Client
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("git forge: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message any    `json:"message"`
			Error   string `json:"error"`
		}
		json.Unmarshal(data, &e)
		msg := e.Error
		if e.Message != nil {
			msg = fmt.Sprint(e.Message)
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &Error{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// User is the login of the token's owner (checks the token).
func (f *Forge) User(ctx context.Context) (string, error) {
	var u struct {
		Username string `json:"username"` // GitLab
		Login    string `json:"login"`    // Gitea
	}
	if err := f.call(ctx, "GET", "/user", nil, &u); err != nil {
		return "", err
	}
	if u.Username != "" {
		return u.Username, nil
	}
	return u.Login, nil
}

// CloneUser is the user name builds clone with: GitLab takes any name with
// a token ("oauth2" by convention), Gitea the token owner's login.
func (f *Forge) CloneUser(login string) string {
	if f.Kind == GitLab {
		return "oauth2"
	}
	return login
}

// Repo is a repository the token can read.
type Repo struct {
	FullName      string `json:"full_name"` // owner/name; on GitLab group/sub/name
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	CloneURL      string `json:"clone_url"`
}

// Repos lists the repositories the token's user is a member of (up to
// 2000), sorted by name. search narrows them by name.
func (f *Forge) Repos(ctx context.Context, search string) ([]Repo, error) {
	out := []Repo{}
	for page := 1; page <= 20; page++ {
		more := false
		if f.Kind == GitLab {
			var res []struct {
				Path          string `json:"path_with_namespace"`
				Visibility    string `json:"visibility"`
				DefaultBranch string `json:"default_branch"`
				HTTPURL       string `json:"http_url_to_repo"`
			}
			q := url.Values{"membership": {"true"}, "simple": {"true"}, "per_page": {"100"}, "page": {fmt.Sprint(page)}, "order_by": {"path"}, "sort": {"asc"}}
			if search != "" {
				q.Set("search", search)
			}
			if err := f.call(ctx, "GET", "/projects?"+q.Encode(), nil, &res); err != nil {
				return nil, err
			}
			for _, r := range res {
				out = append(out, Repo{FullName: r.Path, Private: r.Visibility != "public", DefaultBranch: r.DefaultBranch, CloneURL: r.HTTPURL})
			}
			more = len(res) == 100
		} else {
			var res []struct {
				FullName      string `json:"full_name"`
				Private       bool   `json:"private"`
				DefaultBranch string `json:"default_branch"`
				CloneURL      string `json:"clone_url"`
			}
			if err := f.call(ctx, "GET", fmt.Sprintf("/user/repos?limit=50&page=%d", page), nil, &res); err != nil {
				return nil, err
			}
			for _, r := range res {
				if search == "" || strings.Contains(strings.ToLower(r.FullName), strings.ToLower(search)) {
					out = append(out, Repo(r))
				}
			}
			more = len(res) == 50
		}
		if !more {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].FullName) < strings.ToLower(out[j].FullName) })
	return out, nil
}

// repoPath is the API path of a repository.
func (f *Forge) repoPath(full string) string {
	if f.Kind == GitLab {
		return "/projects/" + url.PathEscape(full)
	}
	owner, name, _ := strings.Cut(full, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// Branches lists a repository's branches (up to 1000).
func (f *Forge) Branches(ctx context.Context, full string) ([]string, error) {
	out := []string{}
	for page := 1; page <= 10; page++ {
		var res []struct {
			Name string `json:"name"`
		}
		path := fmt.Sprintf("%s/branches?limit=100&page=%d", f.repoPath(full), page)
		if f.Kind == GitLab {
			path = fmt.Sprintf("%s/repository/branches?per_page=100&page=%d", f.repoPath(full), page)
		}
		if err := f.call(ctx, "GET", path, nil, &res); err != nil {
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

// Commit resolves a branch, tag or commit to a commit SHA.
func (f *Forge) Commit(ctx context.Context, full, ref string) (string, error) {
	if f.Kind == GitLab {
		var c struct {
			ID string `json:"id"`
		}
		err := f.call(ctx, "GET", f.repoPath(full)+"/repository/commits/"+url.PathEscape(ref), nil, &c)
		return c.ID, err
	}
	var cs []struct {
		SHA string `json:"sha"`
	}
	q := url.Values{"sha": {ref}, "limit": {"1"}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
	if err := f.call(ctx, "GET", f.repoPath(full)+"/commits?"+q.Encode(), nil, &cs); err != nil {
		return "", err
	}
	if len(cs) == 0 {
		return "", &Error{Status: 404, Message: "no commit " + ref}
	}
	return cs[0].SHA, nil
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
	Total   int             `json:"total"`            // may exceed len(Commits)
	URL     string          `json:"url,omitempty"`    // the compare page
	Behind  int             `json:"behind,omitempty"` // head is behind base by this many (not reported by GitLab or Gitea)
	// Files: the paths the comparison changes (both names of a rename);
	// FilesPartial: the API cut the list short.
	Files        []string `json:"-"`
	FilesPartial bool     `json:"-"`
}

// Compare lists the commits after base up to head (branches, tags or SHAs).
func (f *Forge) Compare(ctx context.Context, full, base, head string) (*Comparison, error) {
	out := &Comparison{Commits: []CompareCommit{}}
	if f.Kind == GitLab {
		var res struct {
			WebURL  string `json:"web_url"`
			Commits []struct {
				ID            string    `json:"id"`
				Title         string    `json:"title"`
				Message       string    `json:"message"`
				AuthorName    string    `json:"author_name"`
				AuthoredDate  time.Time `json:"authored_date"`
				CreatedAt     time.Time `json:"created_at"`
				CommittedDate time.Time `json:"committed_date"`
				WebURL        string    `json:"web_url"`
			} `json:"commits"`
			Diffs []struct {
				New string `json:"new_path"`
				Old string `json:"old_path"`
			} `json:"diffs"`
			Timeout bool `json:"compare_timeout"`
		}
		q := url.Values{"from": {base}, "to": {head}}
		if err := f.call(ctx, "GET", f.repoPath(full)+"/repository/compare?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		for _, c := range res.Commits {
			msg := c.Title
			if msg == "" {
				msg = c.Message
			}
			when := c.AuthoredDate
			for _, t := range []time.Time{c.CreatedAt, c.CommittedDate} {
				if when.IsZero() {
					when = t
				}
			}
			out.Commits = append(out.Commits, CompareCommit{SHA: c.ID, Message: firstLine(msg), Author: c.AuthorName, Time: when, URL: c.WebURL})
		}
		for _, d := range res.Diffs {
			out.addFile(d.New, d.Old)
		}
		out.FilesPartial = res.Timeout
		out.URL = res.WebURL
		if out.URL == "" {
			out.URL = f.URL + "/" + full + "/-/compare/" + base + "..." + head
		}
	} else {
		var res struct {
			Total   int `json:"total_commits"`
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
				Files []struct {
					Filename string `json:"filename"`
				} `json:"files"`
			} `json:"commits"`
			Files []struct {
				Filename string `json:"filename"`
			} `json:"files"`
		}
		if err := f.call(ctx, "GET", f.repoPath(full)+"/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head), nil, &res); err != nil {
			return nil, err
		}
		for _, c := range res.Commits {
			out.Commits = append(out.Commits, CompareCommit{SHA: c.SHA, Message: firstLine(c.Commit.Message), Author: c.Commit.Author.Name, Time: c.Commit.Author.Date, URL: c.HTMLURL})
			for _, x := range c.Files {
				out.addFile(x.Filename)
			}
		}
		for _, x := range res.Files {
			out.addFile(x.Filename)
		}
		out.Total = res.Total
		// Gitea lists changed files per listed commit: fewer commits than
		// the total and no files of the whole range leave some out.
		out.FilesPartial = len(res.Files) == 0 && res.Total > len(res.Commits)
		out.URL = f.URL + "/" + full + "/compare/" + base + "..." + head
	}
	if out.Total < len(out.Commits) {
		out.Total = len(out.Commits)
	}
	oldestFirst(out.Commits, head)
	return out, nil
}

// addFile adds changed paths once each.
func (c *Comparison) addFile(paths ...string) {
	for _, p := range paths {
		if p != "" && !slices.Contains(c.Files, p) {
			c.Files = append(c.Files, p)
		}
	}
}

// oldestFirst puts commits in order oldest first: head (included) is the
// last; when head is not a SHA prefix (a branch), the times decide.
func oldestFirst(cs []CompareCommit, head string) {
	n := len(cs)
	if n < 2 {
		return
	}
	isHead := func(sha string) bool {
		return len(head) >= 7 && strings.HasPrefix(strings.ToLower(sha), strings.ToLower(head))
	}
	switch {
	case isHead(cs[n-1].SHA):
	case isHead(cs[0].SHA), cs[0].Time.After(cs[n-1].Time):
		slices.Reverse(cs)
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// File reads a file of the repository at ref (a branch, tag or SHA).
func (f *Forge) File(ctx context.Context, full, path, ref string) ([]byte, error) {
	var res struct {
		Type     string `json:"type"` // Gitea
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if f.Kind == GitLab {
		if err := f.call(ctx, "GET", f.repoPath(full)+"/repository/files/"+url.PathEscape(path)+"?ref="+url.QueryEscape(ref), nil, &res); err != nil {
			return nil, err
		}
	} else {
		esc := strings.Split(path, "/")
		for i := range esc {
			esc[i] = url.PathEscape(esc[i])
		}
		if err := f.call(ctx, "GET", f.repoPath(full)+"/contents/"+strings.Join(esc, "/")+"?ref="+url.QueryEscape(ref), nil, &res); err != nil {
			return nil, err
		}
		if res.Type != "file" {
			return nil, fmt.Errorf("git forge: %s is not a file", path)
		}
	}
	if res.Encoding != "base64" {
		return nil, fmt.Errorf("git forge: %s: unexpected encoding %q", path, res.Encoding)
	}
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(res.Content, "\n", ""))
}

// Status sets a commit status. state: pending, success or failure.
func (f *Forge) Status(ctx context.Context, full, sha, state, name, desc, target string) error {
	if f.Kind == GitLab {
		gl := map[string]string{"pending": "running", "success": "success", "failure": "failed"}[state]
		body := map[string]string{"state": gl, "name": name, "description": desc}
		if target != "" {
			body["target_url"] = target
		}
		return f.call(ctx, "POST", f.repoPath(full)+"/statuses/"+url.PathEscape(sha), body, nil)
	}
	body := map[string]string{"state": state, "context": name, "description": desc}
	if target != "" {
		body["target_url"] = target
	}
	return f.call(ctx, "POST", f.repoPath(full)+"/statuses/"+url.PathEscape(sha), body, nil)
}

// Comment comments on a merge request (GitLab) or pull request (Gitea).
func (f *Forge) Comment(ctx context.Context, full string, number int, body string) error {
	if f.Kind == GitLab {
		return f.call(ctx, "POST", fmt.Sprintf("%s/merge_requests/%d/notes", f.repoPath(full), number), map[string]string{"body": body}, nil)
	}
	return f.call(ctx, "POST", fmt.Sprintf("%s/issues/%d/comments", f.repoPath(full), number), map[string]string{"body": body}, nil)
}

// Note is a comment of a merge request (GitLab) or pull request (Gitea).
type Note struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

// Comments lists a merge/pull request's comments, oldest first (at most
// the first 1000).
func (f *Forge) Comments(ctx context.Context, full string, number int) ([]Note, error) {
	var out []Note
	for page := 1; page <= 10; page++ {
		var ns []Note
		p := fmt.Sprintf("%s/issues/%d/comments?limit=100&page=%d", f.repoPath(full), number, page)
		if f.Kind == GitLab {
			p = fmt.Sprintf("%s/merge_requests/%d/notes?sort=asc&order_by=created_at&per_page=100&page=%d", f.repoPath(full), number, page)
		}
		if err := f.call(ctx, "GET", p, nil, &ns); err != nil {
			return nil, err
		}
		out = append(out, ns...)
		if len(ns) < 100 {
			break
		}
	}
	return out, nil
}

// EditComment replaces a merge/pull request comment's body.
func (f *Forge) EditComment(ctx context.Context, full string, number int, id int64, body string) error {
	if f.Kind == GitLab {
		return f.call(ctx, "PUT", fmt.Sprintf("%s/merge_requests/%d/notes/%d", f.repoPath(full), number, id), map[string]string{"body": body}, nil)
	}
	return f.call(ctx, "PATCH", fmt.Sprintf("%s/issues/comments/%d", f.repoPath(full), id), map[string]string{"body": body}, nil)
}

// UpsertComment keeps one comment per merge/pull request: the first
// comment that contains marker gets body (which should contain marker
// too); without one, body is added as a new comment.
func (f *Forge) UpsertComment(ctx context.Context, full string, number int, marker, body string) error {
	ns, err := f.Comments(ctx, full, number)
	if err != nil {
		return err
	}
	for _, n := range ns {
		if strings.Contains(n.Body, marker) {
			if n.Body == body {
				return nil
			}
			return f.EditComment(ctx, full, number, n.ID, body)
		}
	}
	return f.Comment(ctx, full, number, body)
}

// EnsureHook adds a webhook for pushes and merge/pull requests to the
// repository unless one with this URL exists. secret is the GitLab token
// or the Gitea HMAC secret.
func (f *Forge) EnsureHook(ctx context.Context, full, hookURL, secret string) error {
	if f.Kind == GitLab {
		var hs []struct {
			URL string `json:"url"`
		}
		if err := f.call(ctx, "GET", f.repoPath(full)+"/hooks?per_page=100", nil, &hs); err != nil {
			return err
		}
		for _, h := range hs {
			if h.URL == hookURL {
				return nil
			}
		}
		return f.call(ctx, "POST", f.repoPath(full)+"/hooks", map[string]any{"url": hookURL, "token": secret,
			"push_events": true, "tag_push_events": true, "merge_requests_events": true, "enable_ssl_verification": true}, nil)
	}
	var hs []struct {
		Config map[string]string `json:"config"`
	}
	if err := f.call(ctx, "GET", f.repoPath(full)+"/hooks?limit=50", nil, &hs); err != nil {
		return err
	}
	for _, h := range hs {
		if h.Config["url"] == hookURL {
			return nil
		}
	}
	return f.call(ctx, "POST", f.repoPath(full)+"/hooks", map[string]any{"type": "gitea", "active": true,
		"events": []string{"push", "pull_request"}, "config": map[string]string{"url": hookURL, "content_type": "json", "secret": secret}}, nil)
}

// ParseRepo returns a repository URL's full name if it is on this
// instance: <url>/<owner>/<name>[.git] (GitLab: any group depth).
func (f *Forge) ParseRepo(repo string) (string, bool) {
	base, err := url.Parse(f.URL)
	if err != nil {
		return "", false
	}
	u, err := url.Parse(repo)
	if err != nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) || u.User != nil || u.RawQuery != "" {
		return "", false
	}
	prefix := strings.TrimRight(base.Path, "/") + "/"
	if !strings.HasPrefix(u.Path, prefix) {
		return "", false
	}
	full := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(u.Path, prefix), "/"), ".git")
	parts := strings.Split(full, "/")
	if len(parts) < 2 || (f.Kind != GitLab && len(parts) != 2) {
		return "", false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || p == "-" {
			return "", false
		}
	}
	return full, true
}

// RepoURL is the clone URL of a repository on this instance.
func (f *Forge) RepoURL(full string) string { return f.URL + "/" + full + ".git" }

// DefaultBranch is the repository's default branch.
func (f *Forge) DefaultBranch(ctx context.Context, full string) (string, error) {
	var res struct {
		DefaultBranch string `json:"default_branch"`
	}
	err := f.call(ctx, "GET", f.repoPath(full), nil, &res)
	if err == nil && res.DefaultBranch == "" {
		err = errors.New("git forge: the repository has no default branch")
	}
	return res.DefaultBranch, err
}

// Entry is a file or directory of a repository directory.
type Entry struct {
	Name string `json:"name"`
	Type string `json:"type"` // file | dir (others: symlinks, submodules)
}

// Dir lists a directory of the repository at ref ("" path: the root;
// GitLab: the first 100 entries).
func (f *Forge) Dir(ctx context.Context, full, path, ref string) ([]Entry, error) {
	path = strings.Trim(path, "/")
	if f.Kind == GitLab {
		var res []struct {
			Name string `json:"name"`
			Type string `json:"type"` // blob | tree | commit
		}
		q := url.Values{"ref": {ref}, "per_page": {"100"}}
		if path != "" {
			q.Set("path", path)
		}
		if err := f.call(ctx, "GET", f.repoPath(full)+"/repository/tree?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		out := make([]Entry, 0, len(res))
		for _, e := range res {
			t := map[string]string{"blob": "file", "tree": "dir"}[e.Type]
			if t == "" {
				t = e.Type
			}
			out = append(out, Entry{Name: e.Name, Type: t})
		}
		return out, nil
	}
	p := f.repoPath(full) + "/contents"
	if path != "" {
		esc := strings.Split(path, "/")
		for i := range esc {
			esc[i] = url.PathEscape(esc[i])
		}
		p += "/" + strings.Join(esc, "/")
	}
	var raw json.RawMessage
	if err := f.call(ctx, "GET", p+"?ref="+url.QueryEscape(ref), nil, &raw); err != nil {
		return nil, err
	}
	var out []Entry
	if json.Unmarshal(raw, &out) != nil {
		return nil, fmt.Errorf("git forge: %s is not a directory", path)
	}
	return out, nil
}
