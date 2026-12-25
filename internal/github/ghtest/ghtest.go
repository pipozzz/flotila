// Package ghtest is a fake GitHub API for tests: the manifest conversion
// creates an app with a real RSA key, JWTs are verified against it, and
// installation tokens are limited to the repositories they were asked for.
// Statuses and comments are recorded for the test to read.
package ghtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status is a recorded commit status.
type Status struct {
	Repo, SHA, State, Context, Description, TargetURL string
}

// Deployment is a recorded deployment with its statuses.
type Deployment struct {
	ID                     int64
	Repo, Ref, Environment string
	Description            string
	Transient, Production  bool
	Statuses               []DeploymentStatus
}

// DeploymentStatus is one status of a deployment.
type DeploymentStatus struct {
	State, EnvironmentURL, LogURL, Description string
}

// Comment is a recorded issue comment (ID from 1; edits replace Body).
type Comment struct {
	ID     int64
	Repo   string
	Number int
	Body   string
}

type install struct {
	ID      int64
	App     int64
	Account string
	Repos   []string // full names
}

type token struct {
	inst  *install
	repos []string // full names it may use
}

// Server is the fake. Add repositories with Repo before installing.
type Server struct {
	mu       sync.Mutex
	keys     map[int64]*rsa.PublicKey
	installs []*install
	tokens   map[string]token
	branches map[string][]string               // full name → branches
	commits  map[string]map[string]string      // full name → ref → sha
	files    map[string]string                 // "full name@ref:path" → content
	public   map[string]bool                   // full names readable without a token
	history  map[string]map[string]*fakeCommit // full name → sha → commit
	ticks    int                               // commits made (their times)
	Statuses []Status
	Comments []Comment
	// Deployments are recorded; NoDeployments makes tokens that ask for
	// the deployments permission fail, like an app installed before it
	// asked for that permission.
	Deployments   []Deployment
	NoDeployments bool
	Created       []string // names of apps created from manifests
	mux           *http.ServeMux
}

// New returns an empty fake.
func New() *Server {
	s := &Server{keys: map[int64]*rsa.PublicKey{}, tokens: map[string]token{}, branches: map[string][]string{}, commits: map[string]map[string]string{}, files: map[string]string{}, public: map[string]bool{}, history: map[string]map[string]*fakeCommit{}}
	m := http.NewServeMux()
	m.HandleFunc("POST /app-manifests/{code}/conversions", s.convert)
	m.HandleFunc("GET /app/installations", s.app(s.listInstalls))
	m.HandleFunc("GET /repos/{o}/{r}/installation", s.app(s.repoInstall))
	m.HandleFunc("POST /app/installations/{id}/access_tokens", s.app(s.accessToken))
	m.HandleFunc("GET /installation/repositories", s.tok(s.listRepos))
	m.HandleFunc("GET /repos/{o}/{r}/branches", s.tok(s.listBranches))
	m.HandleFunc("GET /repos/{o}/{r}/commits/{ref}", s.tok(s.commit))
	m.HandleFunc("GET /repos/{o}/{r}/compare/{basehead}", s.tok(s.compare))
	m.HandleFunc("GET /repos/{o}/{r}/contents/{path...}", s.read(s.contents))
	m.HandleFunc("GET /repos/{o}/{r}/contents", s.read(s.contents))
	m.HandleFunc("GET /repos/{o}/{r}", s.read(s.repoInfo))
	m.HandleFunc("GET /raw/{o}/{r}/{ref}/{path...}", s.raw)
	m.HandleFunc("POST /repos/{o}/{r}/statuses/{sha}", s.tok(s.status))
	m.HandleFunc("POST /repos/{o}/{r}/issues/{n}/comments", s.tok(s.comment))
	m.HandleFunc("GET /repos/{o}/{r}/issues/{n}/comments", s.tok(s.listComments))
	m.HandleFunc("PATCH /repos/{o}/{r}/issues/comments/{id}", s.tok(s.editComment))
	m.HandleFunc("POST /repos/{o}/{r}/deployments", s.tok(s.deployment))
	m.HandleFunc("POST /repos/{o}/{r}/deployments/{id}/statuses", s.tok(s.deploymentStatus))
	s.mux = m
	return s
}

// Repo adds a repository with branches; each branch's head is a made-up SHA.
func (s *Server) Repo(fullName string, branches ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.branches[fullName] = branches
	s.commits[fullName] = map[string]string{}
	s.history[fullName] = map[string]*fakeCommit{}
	for _, b := range branches {
		s.commits[fullName][b] = SHA(fullName + "@" + b)
		s.record(fullName, s.commits[fullName][b], "", "Initial commit")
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
func (s *Server) record(fullName, sha, parent, message string) {
	if s.history[fullName] == nil {
		s.history[fullName] = map[string]*fakeCommit{}
	}
	if _, ok := s.history[fullName][sha]; ok {
		return
	}
	s.ticks++
	s.history[fullName][sha] = &fakeCommit{SHA: sha, Parent: parent, Message: message, Author: Author,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(s.ticks) * time.Minute)}
}

// Commit adds a commit with message on top of a branch of a repository
// added with Repo and returns its SHA, the branch's new head. Files of the
// branch stay readable at the new SHA.
func (s *Server) Commit(fullName, branch, message string) string {
	return s.CommitFiles(fullName, branch, message)
}

// CommitFiles is Commit with the paths the commit changed (listed by the
// compare API).
func (s *Server) CommitFiles(fullName, branch, message string, files ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	parent := s.commits[fullName][branch]
	sha := SHA(fmt.Sprintf("%s@%s#%d:%s\x00%s", fullName, branch, s.ticks, parent, message))
	prefix := fullName + "@" + parent + ":"
	for k, v := range s.files {
		if p, ok := strings.CutPrefix(k, prefix); ok && parent != "" {
			s.files[fullName+"@"+sha+":"+p] = v
		}
	}
	s.commits[fullName][branch] = sha
	s.record(fullName, sha, parent, message)
	s.history[fullName][sha].Files = files
	return sha
}

// PutFile commits a file to a branch of a repository added with Repo: the
// branch gets a new head SHA (returned), at which the file can be read
// like at the branch.
func (s *Server) PutFile(fullName, branch, path, content string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256([]byte(fullName + "@" + branch + ":" + path + "\x00" + content))
	sha := hex.EncodeToString(sum[:20])
	s.record(fullName, sha, s.commits[fullName][branch], "Update "+path)
	s.history[fullName][sha].Files = []string{path}
	s.commits[fullName][branch] = sha
	s.files[fullName+"@"+branch+":"+path] = content
	s.files[fullName+"@"+sha+":"+path] = content
	return sha
}

// Branch adds a branch of a repository added with Repo starting at the
// head of from (its files too) and returns that commit.
func (s *Server) Branch(fullName, name, from string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := s.commits[fullName][from]
	s.commits[fullName][name] = sha
	s.branches[fullName] = append(s.branches[fullName], name)
	for k, v := range s.files {
		if p, ok := strings.CutPrefix(k, fullName+"@"+from+":"); ok {
			s.files[fullName+"@"+name+":"+p] = v
		}
	}
	return sha
}

// SHA is the fake head commit of a branch ("owner/repo@branch").
func SHA(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:20])
}

// Install installs app id on account with access to repos (full names).
func (s *Server) Install(app int64, account string, repos ...string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := &install{ID: int64(100 + len(s.installs)), App: app, Account: account, Repos: repos}
	s.installs = append(s.installs, in)
	return in.ID
}

// Snapshot returns copies of the recorded statuses and comments.
func (s *Server) Snapshot() ([]Status, []Comment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Statuses), slices.Clone(s.Comments)
}

// DeploymentsSnapshot returns copies of the recorded deployments.
func (s *Server) DeploymentsSnapshot() []Deployment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.Deployments)
	for i := range out {
		out[i].Statuses = slices.Clone(out[i].Statuses)
	}
	return out
}

// ServeHTTP answers under any prefix (e.g. /api/v3) or at the root.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mux.ServeHTTP(w, r)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		json.NewEncoder(w).Encode(v)
	}
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"message": msg})
}

func (s *Server) convert(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !strings.HasPrefix(code, "good") {
		fail(w, 404, "Not Found")
		return
	}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	id := int64(1000 + len(s.keys))
	s.keys[id] = &key.PublicKey
	p := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	name := "flotila-" + code
	s.Created = append(s.Created, name)
	reply(w, 201, map[string]any{"id": id, "slug": name, "name": name, "html_url": "https://github.com/apps/" + name,
		"webhook_secret": "whsec-" + code, "pem": string(p), "owner": map[string]string{"login": "acme"}})
}

// app checks an app JWT and passes the app id on.
func (s *Server) app(h func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		parts := strings.Split(jwt, ".")
		if !ok || len(parts) != 3 {
			fail(w, 401, "A JSON web token could not be decoded")
			return
		}
		var claims struct {
			Iss string `json:"iss"`
			Exp int64  `json:"exp"`
		}
		b, _ := base64.RawURLEncoding.DecodeString(parts[1])
		json.Unmarshal(b, &claims)
		id, _ := strconv.ParseInt(claims.Iss, 10, 64)
		key := s.keys[id]
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if key == nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
			fail(w, 401, "Integration not found or bad signature")
			return
		}
		if claims.Exp < time.Now().Unix() || claims.Exp > time.Now().Add(10*time.Minute).Unix() {
			fail(w, 401, "'Expiration time' claim ('exp') is too far in the future or in the past")
			return
		}
		h(w, r, id)
	}
}

func (s *Server) listInstalls(w http.ResponseWriter, r *http.Request, app int64) {
	out := []map[string]any{}
	for _, in := range s.installs {
		if in.App == app {
			out = append(out, map[string]any{"id": in.ID, "account": map[string]string{"login": in.Account, "type": "Organization"},
				"repository_selection": "selected", "html_url": fmt.Sprintf("https://github.com/organizations/%s/settings/installations/%d", in.Account, in.ID)})
		}
	}
	reply(w, 200, out)
}

func (s *Server) repoInstall(w http.ResponseWriter, r *http.Request, app int64) {
	full := r.PathValue("o") + "/" + r.PathValue("r")
	for _, in := range s.installs {
		if in.App == app && slices.Contains(in.Repos, full) {
			reply(w, 200, map[string]any{"id": in.ID})
			return
		}
	}
	fail(w, 404, "Not Found")
}

func (s *Server) accessToken(w http.ResponseWriter, r *http.Request, app int64) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in *install
	for _, x := range s.installs {
		if x.ID == id && x.App == app {
			in = x
		}
	}
	if in == nil {
		fail(w, 404, "Not Found")
		return
	}
	var body struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	if _, ok := body.Permissions["deployments"]; ok && s.NoDeployments {
		fail(w, 422, "The permissions requested are not granted to this installation.")
		return
	}
	repos := in.Repos
	if body.Repositories != nil {
		repos = nil
		for _, name := range body.Repositories {
			full := in.Account + "/" + name
			if !slices.Contains(in.Repos, full) {
				fail(w, 422, "There is at least one repository that does not exist or is not accessible to the parent installation.")
				return
			}
			repos = append(repos, full)
		}
	}
	t := fmt.Sprintf("ghs_fake%d_%d", id, len(s.tokens))
	s.tokens[t] = token{inst: in, repos: repos}
	reply(w, 201, map[string]any{"token": t, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
}

// tok checks an installation token (and its repository, when the path has one).
func (s *Server) tok(h func(http.ResponseWriter, *http.Request, token)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "token ")]
		if !ok {
			fail(w, 401, "Bad credentials")
			return
		}
		if o := r.PathValue("o"); o != "" && !slices.Contains(t.repos, o+"/"+r.PathValue("r")) {
			fail(w, 404, "Not Found")
			return
		}
		h(w, r, t)
	}
}

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request, t token) {
	out := []map[string]any{}
	for _, full := range t.repos {
		def := "main"
		if b := s.branches[full]; len(b) > 0 {
			def = b[0]
		}
		out = append(out, map[string]any{"full_name": full, "private": true, "default_branch": def, "clone_url": "https://github.com/" + full + ".git"})
	}
	reply(w, 200, map[string]any{"total_count": len(out), "repositories": out})
}

func (s *Server) listBranches(w http.ResponseWriter, r *http.Request, t token) {
	out := []map[string]string{}
	for _, b := range s.branches[r.PathValue("o")+"/"+r.PathValue("r")] {
		out = append(out, map[string]string{"name": b})
	}
	reply(w, 200, out)
}

func (s *Server) commit(w http.ResponseWriter, r *http.Request, t token) {
	ref := r.PathValue("ref")
	if sha, ok := s.commits[r.PathValue("o")+"/"+r.PathValue("r")][ref]; ok {
		reply(w, 200, map[string]string{"sha": sha})
		return
	}
	if len(ref) == 40 {
		reply(w, 200, map[string]string{"sha": ref})
		return
	}
	fail(w, 422, "No commit found for SHA: "+ref)
}

// resolve turns a branch or a known SHA into a commit of the history.
func (s *Server) resolve(full, ref string) *fakeCommit {
	if sha, ok := s.commits[full][ref]; ok {
		ref = sha
	}
	return s.history[full][ref]
}

// ancestors lists head and its ancestors, newest first, up to stop (not
// included); found reports whether stop was reached.
func (s *Server) ancestors(full string, head *fakeCommit, stop string) (out []*fakeCommit, found bool) {
	for c := head; c != nil; c = s.history[full][c.Parent] {
		if c.SHA == stop {
			return out, true
		}
		out = append(out, c)
	}
	return out, false
}

// compare answers GET /repos/{o}/{r}/compare/{base}...{head} like GitHub:
// the commits after base up to head, oldest first.
func (s *Server) compare(w http.ResponseWriter, r *http.Request, t token) {
	full := r.PathValue("o") + "/" + r.PathValue("r")
	b, h, ok := strings.Cut(r.PathValue("basehead"), "...")
	base, head := s.resolve(full, b), s.resolve(full, h)
	if !ok || base == nil || head == nil {
		fail(w, 404, "Not Found")
		return
	}
	ahead, found := s.ancestors(full, head, base.SHA)
	behind := 0
	if !found {
		ahead = nil
		if back, ok := s.ancestors(full, base, head.SHA); ok {
			behind = len(back)
		}
	}
	commits, files, seen := []map[string]any{}, []map[string]any{}, map[string]bool{}
	for i := len(ahead) - 1; i >= 0; i-- {
		c := ahead[i]
		for _, f := range c.Files {
			if !seen[f] {
				seen[f] = true
				files = append(files, map[string]any{"filename": f, "status": "modified"})
			}
		}
		commits = append(commits, map[string]any{"sha": c.SHA, "html_url": "https://github.com/" + full + "/commit/" + c.SHA,
			"commit": map[string]any{"message": c.Message, "author": map[string]any{"name": c.Author, "email": "ann@example.com", "date": c.Time.Format(time.RFC3339)}}})
	}
	status := "ahead"
	switch {
	case len(ahead) == 0 && behind == 0:
		status = "identical"
	case behind > 0:
		status = "behind"
	}
	reply(w, 200, map[string]any{"status": status, "ahead_by": len(ahead), "behind_by": behind, "total_commits": len(ahead),
		"html_url": "https://github.com/" + full + "/compare/" + b + "..." + h, "commits": commits, "files": files})
}

func (s *Server) contents(w http.ResponseWriter, r *http.Request, t token) {
	full, path := r.PathValue("o")+"/"+r.PathValue("r"), strings.Trim(r.PathValue("path"), "/")
	ref := r.URL.Query().Get("ref")
	if ref == "" && len(s.branches[full]) > 0 {
		ref = s.branches[full][0]
	}
	if c, ok := s.files[full+"@"+ref+":"+path]; ok {
		reply(w, 200, map[string]string{"type": "file", "encoding": "base64", "path": path, "content": base64.StdEncoding.EncodeToString([]byte(c))})
		return
	}
	// A directory: the entries under it.
	prefix := full + "@" + ref + ":"
	if path != "" {
		prefix += path + "/"
	}
	seen, out := map[string]bool{}, []map[string]any{}
	for k, c := range s.files {
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		name, sub, dir := strings.Cut(rest, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		e := map[string]any{"name": name, "type": "file", "size": len(c)}
		if dir && sub != "" {
			e["type"], e["size"] = "dir", 0
		}
		out = append(out, e)
	}
	if len(out) == 0 {
		fail(w, 404, "Not Found")
		return
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
	reply(w, 200, out)
}

// Public makes a repository added with Repo readable without a token
// (contents, the repository, raw files), like a public one on GitHub.
func (s *Server) Public(fullName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.public[fullName] = true
}

// read is tok that also lets anonymous requests read public repositories.
func (s *Server) read(h func(http.ResponseWriter, *http.Request, token)) http.HandlerFunc {
	authed := s.tok(h)
	return func(w http.ResponseWriter, r *http.Request) {
		pub := s.public[r.PathValue("o")+"/"+r.PathValue("r")]
		if r.Header.Get("Authorization") == "" {
			if !pub {
				fail(w, 404, "Not Found") // GitHub hides private repositories
				return
			}
			h(w, r, token{})
			return
		}
		authed(w, r)
	}
}

func (s *Server) repoInfo(w http.ResponseWriter, r *http.Request, t token) {
	full := r.PathValue("o") + "/" + r.PathValue("r")
	b, ok := s.branches[full]
	if !ok {
		fail(w, 404, "Not Found")
		return
	}
	def := "main"
	if len(b) > 0 {
		def = b[0]
	}
	reply(w, 200, map[string]any{"full_name": full, "private": !s.public[full], "default_branch": def})
}

// raw serves raw.githubusercontent.com's /owner/repo/ref/path of public
// repositories (mounted at /raw: point github.Raw at URL+"/raw").
func (s *Server) raw(w http.ResponseWriter, r *http.Request) {
	full := r.PathValue("o") + "/" + r.PathValue("r")
	c, ok := s.files[full+"@"+r.PathValue("ref")+":"+r.PathValue("path")]
	if !s.public[full] || !ok {
		http.Error(w, "404: Not Found", 404)
		return
	}
	w.Write([]byte(c))
}

func (s *Server) status(w http.ResponseWriter, r *http.Request, t token) {
	var b struct {
		State, Context, Description string
		TargetURL                   string `json:"target_url"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	s.Statuses = append(s.Statuses, Status{Repo: r.PathValue("o") + "/" + r.PathValue("r"), SHA: r.PathValue("sha"),
		State: b.State, Context: b.Context, Description: b.Description, TargetURL: b.TargetURL})
	reply(w, 201, map[string]string{"state": b.State})
}

func (s *Server) comment(w http.ResponseWriter, r *http.Request, t token) {
	var b struct{ Body string }
	json.NewDecoder(r.Body).Decode(&b)
	n, _ := strconv.Atoi(r.PathValue("n"))
	id := int64(len(s.Comments) + 1)
	s.Comments = append(s.Comments, Comment{ID: id, Repo: r.PathValue("o") + "/" + r.PathValue("r"), Number: n, Body: b.Body})
	reply(w, 201, map[string]any{"id": id})
}

// listComments answers a pull request's comments, oldest first (one page).
func (s *Server) listComments(w http.ResponseWriter, r *http.Request, t token) {
	n, _ := strconv.Atoi(r.PathValue("n"))
	out := []map[string]any{}
	if p := r.URL.Query().Get("page"); p == "" || p == "1" {
		for _, c := range s.Comments {
			if c.Repo == r.PathValue("o")+"/"+r.PathValue("r") && c.Number == n {
				out = append(out, map[string]any{"id": c.ID, "body": c.Body})
			}
		}
	}
	reply(w, 200, out)
}

func (s *Server) editComment(w http.ResponseWriter, r *http.Request, t token) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var b struct{ Body string }
	json.NewDecoder(r.Body).Decode(&b)
	for i := range s.Comments {
		if s.Comments[i].ID == id && s.Comments[i].Repo == r.PathValue("o")+"/"+r.PathValue("r") {
			s.Comments[i].Body = b.Body
			reply(w, 200, map[string]any{"id": id})
			return
		}
	}
	fail(w, 404, "Not Found")
}

func (s *Server) deployment(w http.ResponseWriter, r *http.Request, t token) {
	var b struct {
		Ref, Environment, Description string
		Transient                     bool `json:"transient_environment"`
		Production                    bool `json:"production_environment"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	if b.Ref == "" || b.Environment == "" {
		fail(w, 422, "ref and environment are required")
		return
	}
	d := Deployment{ID: int64(1000 + len(s.Deployments)), Repo: r.PathValue("o") + "/" + r.PathValue("r"), Ref: b.Ref,
		Environment: b.Environment, Description: b.Description, Transient: b.Transient, Production: b.Production}
	s.Deployments = append(s.Deployments, d)
	reply(w, 201, map[string]any{"id": d.ID})
}

func (s *Server) deploymentStatus(w http.ResponseWriter, r *http.Request, t token) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var b struct {
		State, Description string
		EnvironmentURL     string `json:"environment_url"`
		LogURL             string `json:"log_url"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	for i := range s.Deployments {
		d := &s.Deployments[i]
		if d.ID != id || d.Repo != r.PathValue("o")+"/"+r.PathValue("r") {
			continue
		}
		if !slices.Contains([]string{"in_progress", "success", "failure", "error", "inactive", "queued", "pending"}, b.State) {
			fail(w, 422, "invalid state")
			return
		}
		d.Statuses = append(d.Statuses, DeploymentStatus{State: b.State, EnvironmentURL: b.EnvironmentURL, LogURL: b.LogURL, Description: b.Description})
		// auto_inactive: a success makes the environment's other deployments inactive.
		if b.State == "success" {
			for j := range s.Deployments {
				o := &s.Deployments[j]
				if o.ID != d.ID && o.Repo == d.Repo && o.Environment == d.Environment && len(o.Statuses) > 0 && o.Statuses[len(o.Statuses)-1].State == "success" {
					o.Statuses = append(o.Statuses, DeploymentStatus{State: "inactive"})
				}
			}
		}
		reply(w, 201, map[string]string{"state": b.State})
		return
	}
	fail(w, 404, "Not Found")
}

// SetNoDeployments turns the deployments permission off (or back on).
func (s *Server) SetNoDeployments(off bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.NoDeployments = off
}
