// Package server is flotila's stateless HTTP API and UI.
package server

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

//go:embed ui/index.html
var uiFS embed.FS

type Server struct {
	nomad *api.Client
	store *store.Store
	token string
	build render.BuildOpts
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
	mux.HandleFunc("GET /api/apps", s.auth(s.listApps))
	mux.HandleFunc("GET /api/apps/{name}", s.auth(s.getApp))
	mux.HandleFunc("PUT /api/apps/{name}", s.auth(s.putApp))
	mux.HandleFunc("DELETE /api/apps/{name}", s.auth(s.deleteApp))
	mux.HandleFunc("GET /api/apps/{name}/status", s.auth(s.status))
	mux.HandleFunc("POST /api/apps/{name}/build", s.auth(s.triggerBuild))
	mux.HandleFunc("GET /api/apps/{name}/builds", s.auth(s.listBuilds))
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/logs", s.auth(s.buildLogs))
	mux.HandleFunc("POST /api/apps/{name}/builds/{id}/deploy", s.auth(s.deployBuild))
	mux.HandleFunc("GET /api/dbs", s.auth(s.listDBs))
	mux.HandleFunc("GET /api/dbs/{name}", s.auth(s.getDB))
	mux.HandleFunc("PUT /api/dbs/{name}", s.auth(s.putDB))
	mux.HandleFunc("DELETE /api/dbs/{name}", s.auth(s.deleteDB))
	mux.HandleFunc("GET /api/dbs/{name}/status", s.auth(s.status))
	mux.HandleFunc("GET /api/dbs/{name}/credentials", s.auth(s.dbCredentials))
	mux.HandleFunc("GET /api/dbs/{name}/backups", s.auth(s.listBackups))
	mux.HandleFunc("POST /api/dbs/{name}/restore", s.auth(s.restoreDB))
	mux.HandleFunc("GET /api/dbs/{name}/restore", s.auth(s.getRestore))
	// Webhooks authenticate with the per-app secret (HMAC), not the API token.
	mux.HandleFunc("POST /hooks/{name}", s.webhook)
	return mux
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if s.token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			httpErr(w, http.StatusUnauthorized, errors.New("unauthorized"))
			return
		}
		h(w, r)
	}
}

type appSummary struct {
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Domains []string `json:"domains"`
	Count   int      `json:"count"`
	Running int      `json:"running"`
	Status  string   `json:"status"`
}

func (s *Server) listApps(w http.ResponseWriter, _ *http.Request) {
	names, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []appSummary{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		sum := appSummary{Name: a.Name, Image: a.Image, Domains: a.Domains, Count: a.Count, Status: "missing"}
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
		out["webhook_secret"], _ = s.store.WebhookSecret(a.Name)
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
		}
		if _, ok := present["databases"]; !ok {
			a.Databases = old.Databases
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
	a.Defaults()
	linkPw, err := s.resolveLinks(&a)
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
	if err := s.removeBuilds(name); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.store.PutVar("default", render.LinkPath(name), nil); err != nil {
		httpErr(w, 500, err)
		return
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
