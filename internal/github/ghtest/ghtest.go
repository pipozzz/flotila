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

// Comment is a recorded issue comment.
type Comment struct {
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
	branches map[string][]string          // full name → branches
	commits  map[string]map[string]string // full name → ref → sha
	files    map[string]string            // "full name@ref:path" → content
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
	s := &Server{keys: map[int64]*rsa.PublicKey{}, tokens: map[string]token{}, branches: map[string][]string{}, commits: map[string]map[string]string{}, files: map[string]string{}}
	m := http.NewServeMux()
	m.HandleFunc("POST /app-manifests/{code}/conversions", s.convert)
	m.HandleFunc("GET /app/installations", s.app(s.listInstalls))
	m.HandleFunc("GET /repos/{o}/{r}/installation", s.app(s.repoInstall))
	m.HandleFunc("POST /app/installations/{id}/access_tokens", s.app(s.accessToken))
	m.HandleFunc("GET /installation/repositories", s.tok(s.listRepos))
	m.HandleFunc("GET /repos/{o}/{r}/branches", s.tok(s.listBranches))
	m.HandleFunc("GET /repos/{o}/{r}/commits/{ref}", s.tok(s.commit))
	m.HandleFunc("GET /repos/{o}/{r}/contents/{path...}", s.tok(s.contents))
	m.HandleFunc("POST /repos/{o}/{r}/statuses/{sha}", s.tok(s.status))
	m.HandleFunc("POST /repos/{o}/{r}/issues/{n}/comments", s.tok(s.comment))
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
	for _, b := range branches {
		s.commits[fullName][b] = SHA(fullName + "@" + b)
	}
}

// PutFile commits a file to a branch of a repository added with Repo: the
// branch gets a new head SHA (returned), at which the file can be read
// like at the branch.
func (s *Server) PutFile(fullName, branch, path, content string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256([]byte(fullName + "@" + branch + ":" + path + "\x00" + content))
	sha := hex.EncodeToString(sum[:20])
	s.commits[fullName][branch] = sha
	s.files[fullName+"@"+branch+":"+path] = content
	s.files[fullName+"@"+sha+":"+path] = content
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

func (s *Server) contents(w http.ResponseWriter, r *http.Request, t token) {
	c, ok := s.files[r.PathValue("o")+"/"+r.PathValue("r")+"@"+r.URL.Query().Get("ref")+":"+r.PathValue("path")]
	if !ok {
		fail(w, 404, "Not Found")
		return
	}
	reply(w, 200, map[string]string{"type": "file", "encoding": "base64", "path": r.PathValue("path"), "content": base64.StdEncoding.EncodeToString([]byte(c))})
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
	s.Comments = append(s.Comments, Comment{Repo: r.PathValue("o") + "/" + r.PathValue("r"), Number: n, Body: b.Body})
	reply(w, 201, map[string]string{})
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
