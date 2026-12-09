// Package server is flotila's stateless HTTP API and UI.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

//go:embed ui
var uiFS embed.FS

type Server struct {
	nomad *api.Client
	store *store.Store
	token string // FLOTILA_TOKEN: break-glass admin, also bootstraps the first user
	build render.BuildOpts

	keyMu  sync.Mutex
	key    []byte // session signing key, cached
	logins limiter
}

func New(c *api.Client, token string, build render.BuildOpts) *Server {
	return &Server{nomad: c, store: store.New(c), token: token, build: build}
}

// Bootstrap ensures the system namespace exists. Creating it needs a
// management token, so in production deploy/install.sh does it once and the
// control plane (with a narrower workload identity) only checks.
func (s *Server) Bootstrap() error {
	if ns, _, err := s.nomad.Namespaces().Info(render.SystemNamespace, nil); err == nil && ns != nil {
		return nil
	}
	_, err := s.nomad.Namespaces().Register(&api.Namespace{
		Name:        render.SystemNamespace,
		Description: "flotila platform jobs: edge, backups, snapshots",
	}, nil)
	return err
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("GET /", http.FileServerFS(subFS()))
	V, D, A := auth.Viewer, auth.Deployer, auth.Admin
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/me", s.need(V, s.me))
	mux.HandleFunc("PUT /api/me/password", s.need(V, s.changePassword))
	mux.HandleFunc("GET /api/me/tokens", s.need(V, s.listTokens))
	mux.HandleFunc("POST /api/me/tokens", s.need(V, s.createToken))
	mux.HandleFunc("DELETE /api/me/tokens/{id}", s.need(V, s.deleteToken))
	mux.HandleFunc("GET /api/users", s.need(A, s.listUsers))
	mux.HandleFunc("PUT /api/users/{name}", s.need(A, s.putUser))
	mux.HandleFunc("DELETE /api/users/{name}", s.need(A, s.deleteUser))
	mux.HandleFunc("GET /api/users/{name}/tokens", s.need(A, s.listTokens))
	mux.HandleFunc("POST /api/users/{name}/tokens", s.need(A, s.createToken))
	mux.HandleFunc("DELETE /api/users/{name}/tokens/{id}", s.need(A, s.deleteToken))

	mux.HandleFunc("GET /api/notifications", s.need(A, s.listChannels))
	mux.HandleFunc("PUT /api/notifications/{name}", s.need(A, s.putChannel))
	mux.HandleFunc("DELETE /api/notifications/{name}", s.need(A, s.deleteChannel))
	mux.HandleFunc("POST /api/notifications/{name}/test", s.need(A, s.testChannel))

	mux.HandleFunc("GET /api/apps", s.need(V, s.listApps))
	mux.HandleFunc("GET /api/apps/{name}", s.need(V, s.getApp))
	mux.HandleFunc("PUT /api/apps/{name}", s.need(D, s.putApp))
	mux.HandleFunc("DELETE /api/apps/{name}", s.need(D, s.deleteApp))
	mux.HandleFunc("GET /api/apps/{name}/status", s.need(V, s.status))
	mux.HandleFunc("POST /api/apps/{name}/build", s.need(D, s.triggerBuild))
	mux.HandleFunc("GET /api/apps/{name}/builds", s.need(V, s.listBuilds))
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/logs", s.need(V, s.buildLogs))
	mux.HandleFunc("POST /api/apps/{name}/builds/{id}/deploy", s.need(D, s.deployBuild))
	mux.HandleFunc("GET /api/apps/{name}/logs", s.need(V, s.logs))
	mux.HandleFunc("GET /api/apps/{name}/metrics", s.need(V, s.metrics))
	mux.HandleFunc("GET /api/apps/{name}/exec", s.need(D, s.exec))
	mux.HandleFunc("GET /api/dbs/{name}/exec", s.need(A, s.exec))
	mux.HandleFunc("GET /api/dbs/{name}/logs", s.need(V, s.logs))
	mux.HandleFunc("GET /api/dbs/{name}/metrics", s.need(V, s.metrics))
	mux.HandleFunc("GET /api/dbs", s.need(V, s.listDBs))
	mux.HandleFunc("GET /api/dbs/{name}", s.need(V, s.getDB))
	mux.HandleFunc("PUT /api/dbs/{name}", s.need(D, s.putDB))
	mux.HandleFunc("DELETE /api/dbs/{name}", s.need(A, s.deleteDB))
	mux.HandleFunc("GET /api/dbs/{name}/status", s.need(V, s.status))
	mux.HandleFunc("GET /api/dbs/{name}/credentials", s.need(D, s.dbCredentials))
	mux.HandleFunc("GET /api/apps/{name}/backups", s.need(D, s.listAppBackups))
	mux.HandleFunc("POST /api/apps/{name}/restore", s.need(A, s.restoreApp))
	mux.HandleFunc("GET /api/apps/{name}/restore", s.need(V, s.getRestore))
	mux.HandleFunc("GET /api/dbs/{name}/backups", s.need(D, s.listBackups))
	mux.HandleFunc("POST /api/dbs/{name}/restore", s.need(A, s.restoreDB))
	mux.HandleFunc("GET /api/dbs/{name}/restore", s.need(V, s.getRestore))
	// Webhooks authenticate with the per-app secret (HMAC), not the API token.
	mux.HandleFunc("POST /hooks/{name}", s.webhook)
	return mux
}

type appSummary struct {
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Domains []string `json:"domains"`
	Count   int      `json:"count"`
	Running int      `json:"running"`
	Status  string   `json:"status"`
	Project string   `json:"project,omitempty"`
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	names, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []appSummary{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || !who(r).sees(a.Project) {
			continue
		}
		sum := appSummary{Name: a.Name, Image: a.Image, Domains: a.Domains, Count: a.Count, Status: "missing", Project: a.Project}
		if a.Image == "" && a.Source != nil {
			sum.Status = "awaiting build"
		}
		if job, _, err := s.nomad.Jobs().Info(n, store.Stale); err == nil && job.Status != nil {
			sum.Status = *job.Status
		}
		if js, _, err := s.nomad.Jobs().Summary(n, store.Stale); err == nil {
			for _, tg := range js.Summary {
				sum.Running += tg.Running
			}
		}
		out = append(out, sum)
	}
	writeJSON(w, out)
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	// Never echo secret values back; list env keys only.
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	a.Env = nil
	if a.Backup != nil {
		a.Backup.Source = "(hidden)"
	}
	out := map[string]any{"app": a, "env_keys": keys}
	if a.Source != nil {
		out["webhook_url_path"] = "/hooks/" + a.Name
		if who(r).Role.Allows(auth.Deployer) { // a secret: not for viewers
			out["webhook_secret"], _ = s.store.WebhookSecret(a.Name)
		}
	}
	writeJSON(w, out)
}

func (s *Server) putApp(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var a app.App
	var present map[string]json.RawMessage
	if err := json.Unmarshal(body, &a); err != nil {
		httpErr(w, 400, err)
		return
	}
	json.Unmarshal(body, &present)
	a.Name = r.PathValue("name")
	// Secret-bearing fields are never returned by GET, so a client editing an
	// app cannot echo them back. Omitted = keep; {} / null = clear.
	if old, err := s.store.Get(a.Name); err == nil {
		if _, ok := present["env"]; !ok {
			a.Env = old.Env
		}
		if _, ok := present["backup"]; !ok {
			a.Backup = old.Backup
		} else if a.Backup != nil && a.Backup.Source == "" && old.Backup != nil && old.Backup.Kind == a.Backup.Kind {
			a.Backup.Source = old.Backup.Source // unchanged: GET never shows it
		}
		if _, ok := present["databases"]; !ok {
			a.Databases = old.Databases
		}
		if _, ok := present["project"]; !ok {
			a.Project = old.Project
		}
	} else if errors.Is(err, store.ErrNotFound) {
		if _, err := s.store.GetDB(a.Name); err == nil {
			httpErr(w, 409, fmt.Errorf("a database named %q exists", a.Name))
			return
		}
	} else {
		httpErr(w, 500, err)
		return
	}
	if err := s.checkProject(r, a.Project); err != nil {
		httpErr(w, 422, err)
		return
	}
	a.Defaults()
	linkPw, err := s.resolveLinks(r, &a)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if a.Source != nil {
		if s.build.Registry == "" {
			httpErr(w, 422, errors.New("builds disabled: FLOTILA_REGISTRY not configured"))
			return
		}
		// For git apps the image is owned by the platform: keep the last build.
		if old, err := s.store.Get(a.Name); err == nil && old.Source != nil {
			a.Image, a.Build = old.Image, old.Build
		} else {
			a.Image = ""
		}
	}
	if err := a.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	// Persist first: if registration fails, the desired state is still recorded
	// and a re-PUT (from any replica) converges.
	if err := s.store.Put(&a); err != nil {
		httpErr(w, 500, err)
		return
	}
	// Linked database passwords, readable only by this app's task group.
	if err := s.store.PutVar("default", render.LinkPath(a.Name), linkPw); err != nil {
		httpErr(w, 500, err)
		return
	}
	if a.Source != nil {
		if err := s.store.PutGitToken(render.SystemNamespace, render.BuildJobID(a.Name), a.Source.Token); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	if err := s.syncBackup(&a); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.ensureAppVolumes(&a); err != nil {
		httpErr(w, 502, err)
		return
	}
	if a.Image == "" {
		// First deploy of a git app: build; the reconciler deploys on success.
		id, err := s.startBuild(&a, a.Source.Ref)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		writeJSON(w, map[string]string{"app": a.Name, "build_id": id})
		return
	}
	resp, _, err := s.nomad.Jobs().Register(render.AppJob(&a), nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("deployed", "app", a.Name, "eval", resp.EvalID)
	writeJSON(w, map[string]string{"app": a.Name, "eval_id": resp.EvalID})
}

func (s *Server) syncBackup(a *app.App) error {
	id := render.BackupJobID(a.Name)
	sys := &api.WriteOptions{Namespace: render.SystemNamespace}
	if a.Backup == nil {
		if _, _, err := s.nomad.Jobs().Deregister(id, true, sys); err != nil && !isNotFound(err) {
			return err
		}
		return s.store.DeleteBackupSource(render.SystemNamespace, id)
	}
	if err := s.store.PutBackupSource(render.SystemNamespace, id, a.Backup.Source); err != nil {
		return err
	}
	_, _, err := s.nomad.Jobs().Register(render.BackupJob(a), sys)
	return err
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, _, err := s.nomad.Jobs().Deregister(name, true, nil); err != nil && !isNotFound(err) {
		httpErr(w, 502, err)
		return
	}
	if err := s.syncBackup(&app.App{Name: name}); err != nil {
		httpErr(w, 502, err)
		return
	}
	// A restore leaves its job and a copy of the backup source behind.
	s.nomad.Jobs().Deregister(render.RestoreJobID(name), true, sysW)
	s.nomad.Jobs().Deregister(render.SnapshotsJobID(name), true, sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.RestoreJobID(name)), nil)
	if err := s.removeBuilds(name); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.store.PutVar("default", render.LinkPath(name), nil); err != nil {
		httpErr(w, 500, err)
		return
	}
	// Volumes (data) are kept unless asked; re-creating the app finds them.
	if r.URL.Query().Get("purge_data") == "true" {
		if err := s.deleteAppVolumes(name); err != nil {
			httpErr(w, 502, fmt.Errorf("app stopped, but its data is still there: %w", err))
			return
		}
	}
	if err := s.store.Delete(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type allocView struct {
	ID      string `json:"id"`
	Node    string `json:"node"`
	Status  string `json:"status"`
	Version uint64 `json:"version"`
	Healthy *bool  `json:"healthy,omitempty"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	allocs, _, err := s.nomad.Jobs().Allocations(r.PathValue("name"), false, store.Stale)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := []allocView{}
	for _, al := range allocs {
		v := allocView{ID: al.ID[:8], Node: al.NodeName, Status: al.ClientStatus, Version: al.JobVersion}
		if al.DeploymentStatus != nil {
			v.Healthy = al.DeploymentStatus.Healthy
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

func isNotFound(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "not found"))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, err error) {
	// Nomad without quorum: tell clients to retry rather than report a bug.
	// With ACLs on, a leaderless cluster fails token resolution instead.
	if msg := err.Error(); code >= 500 && (strings.Contains(msg, "No cluster leader") || strings.Contains(msg, "Server error authenticating request")) {
		code = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "10")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// checkProject validates the project of a resource being written: a valid
// name, and one of the caller's projects when the caller is limited.
func (s *Server) checkProject(r *http.Request, project string) error {
	if err := app.ValidProject(project); err != nil {
		return err
	}
	if id := who(r); !id.sees(project) {
		return fmt.Errorf("project: you can only use %s", strings.Join(id.Projects, ", "))
	}
	return nil
}
