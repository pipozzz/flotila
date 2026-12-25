// Package forgetest is a fake GitLab or Gitea API for tests: one token,
// repositories with branches, and recorded commit statuses, comments and
// webhooks.
package forgetest

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Status is a recorded commit status.
type Status struct {
	Repo, SHA, State, Context, Description, TargetURL string
}

// Comment is a recorded merge/pull request comment (ID from 1; edits
// replace Body).
type Comment struct {
	ID     int64
	Repo   string
	Number int
	Body   string
}

// Hook is a recorded repository webhook.
type Hook struct {
	Repo, URL, Secret string
}

// Server is the fake for one kind ("gitlab" or "gitea").
type Server struct {
	Kind  string
	Token string
	Login string

	mu       sync.Mutex
	repos    map[string][]string               // full name → branches
	files    map[string]string                 // "full name@ref:path" → content
	public   map[string]bool                   // full names readable without the token
	heads    map[string]map[string]string      // full name → branch → sha
	history  map[string]map[string]*fakeCommit // full name → sha → commit
	ticks    int                               // commits made (their times)
	Statuses []Status
	Comments []Comment
	Hooks    []Hook
}

// New returns a fake of kind accepting token, whose user is login.
func New(kind, token, login string) *Server {
	return &Server{Kind: kind, Token: token, Login: login, repos: map[string][]string{}, files: map[string]string{}, public: map[string]bool{},
		heads: map[string]map[string]string{}, history: map[string]map[string]*fakeCommit{}}
}

// SHA is the fake commit of a ref ("<full name>@<branch>" for branch heads).
func SHA(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// Repo adds a repository the token can read.
func (s *Server) Repo(full string, branches ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos[full] = branches
	s.heads[full] = map[string]string{}
	s.history[full] = map[string]*fakeCommit{}
	for _, b := range branches {
		s.heads[full][b] = SHA(full + "@" + b)
		s.record(full, s.heads[full][b], "", "Initial commit")
	}
}

// fakeCommit is one commit of a repository's history.
type fakeCommit struct {
	SHA, Parent, Message, Author string
	Time                         time.Time
	Files                        []string // the paths it changed
}

// Author is the author of the fake's commits.
const Author = "Ann Example"

// record adds a commit to a repository's history (once per SHA).
func (s *Server) record(full, sha, parent, message string) {
	if _, ok := s.history[full][sha]; ok {
		return
	}
	s.ticks++
	s.history[full][sha] = &fakeCommit{SHA: sha, Parent: parent, Message: message, Author: Author,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(s.ticks) * time.Minute)}
}

// Commit adds a commit with message on top of a branch of a repository
// added with Repo and returns its SHA, the branch's new head. Files of the
// branch stay readable at the new SHA.
func (s *Server) Commit(full, branch, message string) string {
	return s.CommitFiles(full, branch, message)
}

// CommitFiles is Commit with the paths the commit changed (listed by the
// compare APIs).
func (s *Server) CommitFiles(full, branch, message string, files ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	parent := s.heads[full][branch]
	sha := SHA(fmt.Sprintf("%s@%s#%d:%s\x00%s", full, branch, s.ticks, parent, message))
	if parent != "" {
		prefix := full + "@" + parent + ":"
		for k, v := range s.files {
			if p, ok := strings.CutPrefix(k, prefix); ok {
				s.files[full+"@"+sha+":"+p] = v
			}
		}
	}
	s.heads[full][branch] = sha
	s.record(full, sha, parent, message)
	s.history[full][sha].Files = files
	return sha
}

// PutFile sets a file at a ref (a branch: also at the branch's SHA).
func (s *Server) PutFile(full, ref, path, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[full+"@"+ref+":"+path] = content
	sha := SHA(full + "@" + ref)
	if h, ok := s.heads[full][ref]; ok {
		sha = h
	}
	s.files[full+"@"+sha+":"+path] = content
}

// Branch adds a branch of a repository added with Repo starting at the
// head of from (its files too) and returns that commit.
func (s *Server) Branch(full, name, from string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := s.heads[full][from]
	s.heads[full][name] = sha
	s.repos[full] = append(s.repos[full], name)
	for k, v := range s.files {
		if p, ok := strings.CutPrefix(k, full+"@"+from+":"); ok {
			s.files[full+"@"+name+":"+p] = v
		}
	}
	return sha
}

// resolve turns a branch or a known SHA into a commit of the history.
func (s *Server) resolve(full, ref string) *fakeCommit {
	if sha, ok := s.heads[full][ref]; ok {
		ref = sha
	}
	return s.history[full][ref]
}

// between lists the commits after base up to head, newest first (empty
// when head does not descend from base); nil commits mean an unknown ref.
func (s *Server) between(full, base, head string) ([]*fakeCommit, bool) {
	b, h := s.resolve(full, base), s.resolve(full, head)
	if b == nil || h == nil {
		return nil, false
	}
	var out []*fakeCommit
	for c := h; c != nil; c = s.history[full][c.Parent] {
		if c.SHA == b.SHA {
			return out, true
		}
		out = append(out, c)
	}
	return []*fakeCommit{}, true
}

func (s *Server) file(w http.ResponseWriter, full, ref, path string) {
	c, ok := s.files[full+"@"+ref+":"+path]
	if !ok {
		fail(w, 404, "404 File Not Found")
		return
	}
	reply(w, map[string]string{"type": "file", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(c))})
}

// Public makes a repository added with Repo readable without the token
// (GET requests of the repository, its files and directories).
func (s *Server) Public(full string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.public[full] = true
}

// dir lists the entries {name, file|dir} of a directory at ref, sorted.
func (s *Server) dir(full, ref, path string) [][2]string {
	prefix := full + "@" + ref + ":"
	if path = strings.Trim(path, "/"); path != "" {
		prefix += path + "/"
	}
	seen := map[string]string{}
	for k := range s.files {
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		name, sub, isDir := strings.Cut(rest, "/")
		if isDir && sub != "" {
			seen[name] = "dir"
		} else if seen[name] == "" {
			seen[name] = "file"
		}
	}
	var out [][2]string
	for n, t := range seen {
		out = append(out, [2]string{n, t})
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

// Snapshot copies what was recorded.
func (s *Server) Snapshot() ([]Status, []Comment, []Hook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Statuses), slices.Clone(s.Comments), slices.Clone(s.Hooks)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok := r.Header.Get("PRIVATE-TOKEN")
	prefix := "/api/v4"
	if s.Kind != "gitlab" {
		tok = strings.TrimPrefix(r.Header.Get("Authorization"), "token ")
		prefix = "/api/v1"
	}
	anon := tok == "" && s.Token != "" && r.Method == http.MethodGet
	if tok != s.Token && !anon {
		fail(w, 401, "401 Unauthorized")
		return
	}
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
	if !ok {
		fail(w, 404, "not found")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if anon && (path == "/user" || path == "/projects" || path == "/user/repos") {
		fail(w, 401, "401 Unauthorized")
		return
	}
	if path == "/user" {
		if s.Kind == "gitlab" {
			reply(w, map[string]string{"username": s.Login})
		} else {
			reply(w, map[string]string{"login": s.Login})
		}
		return
	}
	if s.Kind == "gitlab" {
		s.gitlab(w, r, path, anon)
	} else {
		s.gitea(w, r, path, anon)
	}
}

func (s *Server) names() []string {
	var out []string
	for n := range s.repos {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func (s *Server) gitlab(w http.ResponseWriter, r *http.Request, path string, anon bool) {
	if path == "/projects" {
		out := []map[string]any{}
		for _, n := range s.names() {
			if q := r.URL.Query().Get("search"); q == "" || strings.Contains(n, q) {
				out = append(out, map[string]any{"path_with_namespace": n, "visibility": "private", "default_branch": s.repos[n][0],
					"http_url_to_repo": "http://" + r.Host + "/" + n + ".git"})
			}
		}
		reply(w, out)
		return
	}
	rest, ok := strings.CutPrefix(path, "/projects/")
	if !ok {
		fail(w, 404, "404 Not Found")
		return
	}
	id, sub, _ := strings.Cut(rest, "/")
	full, _ := url.PathUnescape(id)
	branches, ok := s.repos[full]
	if !ok || (anon && !s.public[full]) {
		fail(w, 404, "404 Project Not Found")
		return
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		reply(w, map[string]any{"path_with_namespace": full, "default_branch": branches[0]})
	case sub == "repository/tree":
		var out []map[string]string
		for _, e := range s.dir(full, r.URL.Query().Get("ref"), r.URL.Query().Get("path")) {
			out = append(out, map[string]string{"name": e[0], "type": map[string]string{"file": "blob", "dir": "tree"}[e[1]]})
		}
		if out == nil {
			fail(w, 404, "404 Tree Not Found")
			return
		}
		reply(w, out)
	case strings.HasPrefix(sub, "repository/files/"):
		p, _ := url.PathUnescape(strings.TrimPrefix(sub, "repository/files/"))
		s.file(w, full, r.URL.Query().Get("ref"), p)
	case sub == "repository/branches":
		out := []map[string]string{}
		for _, b := range branches {
			out = append(out, map[string]string{"name": b})
		}
		reply(w, out)
	case strings.HasPrefix(sub, "repository/commits/"):
		ref, _ := url.PathUnescape(strings.TrimPrefix(sub, "repository/commits/"))
		c := s.resolve(full, ref)
		if c == nil {
			fail(w, 404, "404 Commit Not Found")
			return
		}
		reply(w, map[string]string{"id": c.SHA})
	case sub == "repository/compare":
		q := r.URL.Query()
		cs, ok := s.between(full, q.Get("from"), q.Get("to"))
		if !ok {
			fail(w, 404, "404 Ref Not Found")
			return
		}
		out, diffs := []map[string]any{}, []map[string]any{}
		for i := len(cs) - 1; i >= 0; i-- { // oldest first, like GitLab
			c := cs[i]
			for _, f := range c.Files {
				diffs = append(diffs, map[string]any{"old_path": f, "new_path": f})
			}
			title, _, _ := strings.Cut(c.Message, "\n")
			at := c.Time.Format(time.RFC3339)
			out = append(out, map[string]any{"id": c.SHA, "short_id": c.SHA[:8], "title": title, "message": c.Message,
				"author_name": c.Author, "authored_date": at, "created_at": at, "committed_date": at,
				"web_url": "http://" + r.Host + "/" + full + "/-/commit/" + c.SHA})
		}
		reply(w, map[string]any{"commits": out, "diffs": diffs, "compare_timeout": false, "compare_same_ref": q.Get("from") == q.Get("to"),
			"web_url": "http://" + r.Host + "/" + full + "/-/compare/" + q.Get("from") + "..." + q.Get("to")})
	case strings.HasPrefix(sub, "statuses/") && r.Method == "POST":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Statuses = append(s.Statuses, Status{full, strings.TrimPrefix(sub, "statuses/"), b["state"], b["name"], b["description"], b["target_url"]})
		reply(w, map[string]any{"id": len(s.Statuses)})
	case strings.HasPrefix(sub, "merge_requests/") && strings.HasSuffix(sub, "/notes") && r.Method == "GET":
		var n int
		fmt.Sscanf(sub, "merge_requests/%d/notes", &n)
		s.listComments(w, r, full, n)
	case strings.HasPrefix(sub, "merge_requests/") && strings.Contains(sub, "/notes/") && r.Method == "PUT":
		var n int
		var id int64
		fmt.Sscanf(sub, "merge_requests/%d/notes/%d", &n, &id)
		s.editComment(w, r, full, id)
	case strings.HasPrefix(sub, "merge_requests/") && strings.HasSuffix(sub, "/notes") && r.Method == "POST":
		var n int
		fmt.Sscanf(sub, "merge_requests/%d/notes", &n)
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Comments = append(s.Comments, Comment{ID: int64(len(s.Comments) + 1), Repo: full, Number: n, Body: b["body"]})
		reply(w, map[string]any{"id": len(s.Comments)})
	case sub == "hooks" && r.Method == "GET":
		out := []map[string]string{}
		for _, h := range s.Hooks {
			if h.Repo == full {
				out = append(out, map[string]string{"url": h.URL})
			}
		}
		reply(w, out)
	case sub == "hooks" && r.Method == "POST":
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if b["push_events"] != true || b["merge_requests_events"] != true {
			fail(w, 400, "events missing")
			return
		}
		s.Hooks = append(s.Hooks, Hook{full, fmt.Sprint(b["url"]), fmt.Sprint(b["token"])})
		reply(w, map[string]any{"id": len(s.Hooks)})
	default:
		fail(w, 404, "404 Not Found")
	}
}

func (s *Server) gitea(w http.ResponseWriter, r *http.Request, path string, anon bool) {
	if path == "/user/repos" {
		out := []map[string]any{}
		if r.URL.Query().Get("page") == "1" {
			for _, n := range s.names() {
				out = append(out, map[string]any{"full_name": n, "private": true, "default_branch": s.repos[n][0], "clone_url": "http://" + r.Host + "/" + n + ".git"})
			}
		}
		reply(w, out)
		return
	}
	rest, ok := strings.CutPrefix(path, "/repos/")
	if !ok {
		fail(w, 404, "not found")
		return
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		fail(w, 404, "not found")
		return
	}
	owner, _ := url.PathUnescape(parts[0])
	name, _ := url.PathUnescape(parts[1])
	full, sub := owner+"/"+name, ""
	if len(parts) == 3 {
		sub = parts[2]
	}
	branches, ok := s.repos[full]
	if !ok || (anon && !s.public[full]) {
		fail(w, 404, "The target couldn't be found.")
		return
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		reply(w, map[string]any{"full_name": full, "default_branch": branches[0]})
	case sub == "contents" || strings.HasPrefix(sub, "contents/"):
		p, _ := url.PathUnescape(strings.TrimPrefix(strings.TrimPrefix(sub, "contents"), "/"))
		ref := r.URL.Query().Get("ref")
		if _, isFile := s.files[full+"@"+ref+":"+p]; isFile {
			s.file(w, full, ref, p)
			return
		}
		var out []map[string]string
		for _, e := range s.dir(full, ref, p) {
			out = append(out, map[string]string{"name": e[0], "type": e[1]})
		}
		if out == nil {
			fail(w, 404, "The target couldn't be found.")
			return
		}
		reply(w, out)
	case sub == "branches":
		out := []map[string]string{}
		for _, b := range branches {
			out = append(out, map[string]string{"name": b})
		}
		reply(w, out)
	case sub == "commits":
		c := s.resolve(full, r.URL.Query().Get("sha"))
		if c == nil {
			fail(w, 404, "sha not found")
			return
		}
		reply(w, []map[string]string{{"sha": c.SHA}})
	case strings.HasPrefix(sub, "compare/"):
		bh, _ := url.PathUnescape(strings.TrimPrefix(sub, "compare/"))
		base, head, ok := strings.Cut(bh, "...")
		cs, found := s.between(full, base, head)
		if !ok || !found {
			fail(w, 404, "The target couldn't be found.")
			return
		}
		out := []map[string]any{}
		for _, c := range cs { // newest first, like Gitea (git log base..head)
			files := []map[string]string{}
			for _, f := range c.Files {
				files = append(files, map[string]string{"filename": f, "status": "modified"})
			}
			out = append(out, map[string]any{"sha": c.SHA, "html_url": "http://" + r.Host + "/" + full + "/commit/" + c.SHA,
				"commit": map[string]any{"message": c.Message, "author": map[string]any{"name": c.Author, "email": "ann@example.com", "date": c.Time.Format(time.RFC3339)}},
				"files":  files})
		}
		reply(w, map[string]any{"total_commits": len(out), "commits": out, "files": []any{}})
	case strings.HasPrefix(sub, "statuses/") && r.Method == "POST":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Statuses = append(s.Statuses, Status{full, strings.TrimPrefix(sub, "statuses/"), b["state"], b["context"], b["description"], b["target_url"]})
		reply(w, map[string]any{"id": len(s.Statuses)})
	case strings.HasPrefix(sub, "issues/comments/") && r.Method == "PATCH":
		var id int64
		fmt.Sscanf(sub, "issues/comments/%d", &id)
		s.editComment(w, r, full, id)
	case strings.HasPrefix(sub, "issues/") && strings.HasSuffix(sub, "/comments") && r.Method == "GET":
		var n int
		fmt.Sscanf(sub, "issues/%d/comments", &n)
		s.listComments(w, r, full, n)
	case strings.HasPrefix(sub, "issues/") && strings.HasSuffix(sub, "/comments") && r.Method == "POST":
		var n int
		fmt.Sscanf(sub, "issues/%d/comments", &n)
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Comments = append(s.Comments, Comment{ID: int64(len(s.Comments) + 1), Repo: full, Number: n, Body: b["body"]})
		reply(w, map[string]any{"id": len(s.Comments)})
	case sub == "hooks" && r.Method == "GET":
		out := []map[string]any{}
		for _, h := range s.Hooks {
			if h.Repo == full {
				out = append(out, map[string]any{"config": map[string]string{"url": h.URL}})
			}
		}
		reply(w, out)
	case sub == "hooks" && r.Method == "POST":
		var b struct {
			Events []string          `json:"events"`
			Config map[string]string `json:"config"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		if !slices.Contains(b.Events, "push") || !slices.Contains(b.Events, "pull_request") {
			fail(w, 422, "events missing")
			return
		}
		s.Hooks = append(s.Hooks, Hook{full, b.Config["url"], b.Config["secret"]})
		reply(w, map[string]any{"id": len(s.Hooks)})
	default:
		fail(w, 404, "not found")
	}
}

// listComments answers a request's comments, oldest first (one page).
func (s *Server) listComments(w http.ResponseWriter, r *http.Request, full string, n int) {
	out := []map[string]any{}
	if p := r.URL.Query().Get("page"); p == "" || p == "1" {
		for _, c := range s.Comments {
			if c.Repo == full && c.Number == n {
				out = append(out, map[string]any{"id": c.ID, "body": c.Body})
			}
		}
	}
	reply(w, out)
}

func (s *Server) editComment(w http.ResponseWriter, r *http.Request, full string, id int64) {
	var b map[string]string
	json.NewDecoder(r.Body).Decode(&b)
	for i := range s.Comments {
		if s.Comments[i].ID == id && s.Comments[i].Repo == full {
			s.Comments[i].Body = b["body"]
			reply(w, map[string]any{"id": id})
			return
		}
	}
	fail(w, 404, "404 Not Found")
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": msg})
}
