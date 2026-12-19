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
)

// Status is a recorded commit status.
type Status struct {
	Repo, SHA, State, Context, Description, TargetURL string
}

// Comment is a recorded merge/pull request comment.
type Comment struct {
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
	repos    map[string][]string // full name → branches
	files    map[string]string   // "full name@ref:path" → content
	Statuses []Status
	Comments []Comment
	Hooks    []Hook
}

// New returns a fake of kind accepting token, whose user is login.
func New(kind, token, login string) *Server {
	return &Server{Kind: kind, Token: token, Login: login, repos: map[string][]string{}, files: map[string]string{}}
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
}

// PutFile sets a file at a ref (a branch: also at the branch's SHA).
func (s *Server) PutFile(full, ref, path, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[full+"@"+ref+":"+path] = content
	s.files[full+"@"+SHA(full+"@"+ref)+":"+path] = content
}

func (s *Server) file(w http.ResponseWriter, full, ref, path string) {
	c, ok := s.files[full+"@"+ref+":"+path]
	if !ok {
		fail(w, 404, "404 File Not Found")
		return
	}
	reply(w, map[string]string{"type": "file", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(c))})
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
	if tok != s.Token {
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
	if path == "/user" {
		if s.Kind == "gitlab" {
			reply(w, map[string]string{"username": s.Login})
		} else {
			reply(w, map[string]string{"login": s.Login})
		}
		return
	}
	if s.Kind == "gitlab" {
		s.gitlab(w, r, path)
	} else {
		s.gitea(w, r, path)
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

func (s *Server) gitlab(w http.ResponseWriter, r *http.Request, path string) {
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
	if !ok {
		fail(w, 404, "404 Project Not Found")
		return
	}
	switch {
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
		if !slices.Contains(branches, ref) {
			fail(w, 404, "404 Commit Not Found")
			return
		}
		reply(w, map[string]string{"id": SHA(full + "@" + ref)})
	case strings.HasPrefix(sub, "statuses/") && r.Method == "POST":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Statuses = append(s.Statuses, Status{full, strings.TrimPrefix(sub, "statuses/"), b["state"], b["name"], b["description"], b["target_url"]})
		reply(w, map[string]any{"id": len(s.Statuses)})
	case strings.HasPrefix(sub, "merge_requests/") && strings.HasSuffix(sub, "/notes") && r.Method == "POST":
		var n int
		fmt.Sscanf(sub, "merge_requests/%d/notes", &n)
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Comments = append(s.Comments, Comment{full, n, b["body"]})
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

func (s *Server) gitea(w http.ResponseWriter, r *http.Request, path string) {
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
	if len(parts) < 3 {
		fail(w, 404, "not found")
		return
	}
	owner, _ := url.PathUnescape(parts[0])
	name, _ := url.PathUnescape(parts[1])
	full, sub := owner+"/"+name, parts[2]
	branches, ok := s.repos[full]
	if !ok {
		fail(w, 404, "The target couldn't be found.")
		return
	}
	switch {
	case strings.HasPrefix(sub, "contents/"):
		p, _ := url.PathUnescape(strings.TrimPrefix(sub, "contents/"))
		s.file(w, full, r.URL.Query().Get("ref"), p)
	case sub == "branches":
		out := []map[string]string{}
		for _, b := range branches {
			out = append(out, map[string]string{"name": b})
		}
		reply(w, out)
	case sub == "commits":
		ref := r.URL.Query().Get("sha")
		if !slices.Contains(branches, ref) {
			fail(w, 404, "sha not found")
			return
		}
		reply(w, []map[string]string{{"sha": SHA(full + "@" + ref)}})
	case strings.HasPrefix(sub, "statuses/") && r.Method == "POST":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Statuses = append(s.Statuses, Status{full, strings.TrimPrefix(sub, "statuses/"), b["state"], b["context"], b["description"], b["target_url"]})
		reply(w, map[string]any{"id": len(s.Statuses)})
	case strings.HasPrefix(sub, "issues/") && strings.HasSuffix(sub, "/comments") && r.Method == "POST":
		var n int
		fmt.Sscanf(sub, "issues/%d/comments", &n)
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		s.Comments = append(s.Comments, Comment{full, n, b["body"]})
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

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": msg})
}
