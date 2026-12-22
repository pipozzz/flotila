package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/secretstore"
	"github.com/pipozzz/flotila/internal/store"
)

// External secret stores (app.SecretStore): a project's connections to
// Vault, 1Password Connect or Infisical. Env values reference their
// secrets as ${{secret:<store>:<path>#<key>}}; resolveEnv fetches them
// before each deploy into the resolved env (the link variable only the
// app's tasks read), so the values never pass through the API. Stores with
// refresh_minutes > 0 are polled by SecretRefresh: a changed secret
// changes the resolved env's digest and refreshEnv redeploys the app.

// secretStoreView is a store as the API shows it: which credentials are
// set, never their values, and what uses it.
type secretStoreView struct {
	*app.SecretStore
	Auth   string   `json:"auth"` // token | approle | universal_auth | none
	UsedBy []string `json:"used_by"`
}

func secretAuth(st *app.SecretStore) string {
	switch {
	case st.Kind == app.SecretInfisical && st.ClientID != "" && st.ClientSecret != "":
		return "universal_auth"
	case st.Kind == app.SecretVault && st.RoleID != "" && st.SecretID != "":
		return "approle"
	case st.Kind != app.SecretInfisical && st.Token != "":
		return "token"
	}
	return "none"
}

// secretUsers lists the apps (IDs) and env groups ("group:<env>/<name>")
// referencing a store.
func (s *Server) secretUsers(project, name string) ([]string, error) {
	uses := func(env map[string]string) bool {
		for _, v := range env {
			for _, ref := range app.SecretRefs(v) {
				if ref.Store == name {
					return true
				}
			}
		}
		return false
	}
	out := []string{}
	apps, err := s.projectApps(project)
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		if uses(a.Env) || slices.ContainsFunc(a.Services, func(sv app.Service) bool { return uses(sv.Env) }) {
			out = append(out, a.ID)
		}
	}
	groups, err := s.store.ListEnvGroups(project)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if uses(g.Env) {
			out = append(out, "group:"+cmp.Or(g.Environment, "*")+"/"+g.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Server) secretStoreView(st *app.SecretStore) (secretStoreView, error) {
	used, err := s.secretUsers(st.Project, st.Name)
	return secretStoreView{SecretStore: st, Auth: secretAuth(st), UsedBy: used}, err
}

// listSecretStores: GET /api/projects/{project}/secret-stores.
func (s *Server) listSecretStores(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	stores, err := s.store.ListSecretStores(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []secretStoreView{}
	for _, st := range stores {
		v, err := s.secretStoreView(st)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// secretStoreFor reads the store of a request (404 when missing).
func (s *Server) secretStoreFor(w http.ResponseWriter, r *http.Request) (*app.SecretStore, bool) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return nil, false
	}
	st, err := s.store.GetSecretStore(project, r.PathValue("store"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("secret store %q not found", r.PathValue("store")))
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return st, true
}

// getSecretStore: GET /api/projects/{project}/secret-stores/{store}.
func (s *Server) getSecretStore(w http.ResponseWriter, r *http.Request) {
	st, ok := s.secretStoreFor(w, r)
	if !ok {
		return
	}
	v, err := s.secretStoreView(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// secretStoreBody is a PUT: the store plus write-only credentials.
type secretStoreBody struct {
	app.SecretStore
	Token        string `json:"token"`
	RoleID       string `json:"role_id"`
	SecretID     string `json:"secret_id"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// putSecretStore: PUT /api/projects/{project}/secret-stores/{store}.
// Omitted credentials keep the stored ones (same kind). The project's apps
// whose env now resolves differently are redeployed.
func (s *Server) putSecretStore(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	var in secretStoreBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	st := in.SecretStore
	st.Project, st.Name = project, r.PathValue("store")
	st.Address = strings.TrimRight(strings.TrimSpace(st.Address), "/")
	st.Token, st.RoleID, st.SecretID, st.ClientID, st.ClientSecret = in.Token, in.RoleID, in.SecretID, in.ClientID, in.ClientSecret
	if st.Kind == app.SecretVault {
		if st.KVVersion == 0 {
			st.KVVersion = 2
		}
		if st.Mount == "" {
			st.Mount = "secret"
		}
		st.Mount = strings.Trim(st.Mount, "/")
	}
	old, err := s.store.GetSecretStore(project, st.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if old != nil && old.Kind == st.Kind && in.Token == "" && in.RoleID == "" && in.SecretID == "" && in.ClientID == "" && in.ClientSecret == "" {
		st.Token, st.RoleID, st.SecretID, st.ClientID, st.ClientSecret = old.Token, old.RoleID, old.SecretID, old.ClientID, old.ClientSecret
	}
	if err := st.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if secretAuth(&st) == "none" {
		httpErr(w, 422, map[string]error{
			app.SecretVault:       errors.New("credentials: a token, or role_id and secret_id (AppRole)"),
			app.SecretOnePassword: errors.New("credentials: the Connect server's token"),
			app.SecretInfisical:   errors.New("credentials: client_id and client_secret of a machine identity (universal auth)"),
		}[st.Kind])
		return
	}
	if err := s.store.PutSecretStore(&st); err != nil {
		httpErr(w, 500, err)
		return
	}
	var rollout string
	if old != nil {
		if rollout, err = s.refreshEnv(who(r), project, "secret store "+st.Name+" changed", ""); err != nil {
			slog.Warn("env refresh", "secret store", st.Name, "err", err)
		}
	}
	v, err := s.secretStoreView(&st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"store": v, "rollout": rollout})
}

// deleteSecretStore: DELETE /api/projects/{project}/secret-stores/{store}.
// Refused while apps or env groups reference it.
func (s *Server) deleteSecretStore(w http.ResponseWriter, r *http.Request) {
	st, ok := s.secretStoreFor(w, r)
	if !ok {
		return
	}
	used, err := s.secretUsers(st.Project, st.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(used) > 0 {
		httpErr(w, 409, fmt.Errorf("secret store %q is used by %s", st.Name, strings.Join(used, ", ")))
		return
	}
	if err := s.store.DeleteSecretStore(st.Project, st.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// testSecretStore: POST /api/projects/{project}/secret-stores/{store}/test
// {path?, key?}: signs in (and looks the secret up when given). Says
// whether it was found, never its value.
func (s *Server) testSecretStore(w http.ResponseWriter, r *http.Request) {
	st, ok := s.secretStoreFor(w, r)
	if !ok {
		return
	}
	var in struct{ Path, Key string }
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	sess := secretstore.NewSession()
	out := map[string]any{"ok": true}
	if err := sess.Check(ctx, st); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if in.Path != "" && in.Key != "" {
		_, err := sess.Get(ctx, st, strings.TrimSpace(in.Path), strings.TrimSpace(in.Key))
		switch {
		case err == nil:
			out["found"] = true
		case errors.Is(err, secretstore.ErrNotFound):
			out["found"] = false
		default:
			out["ok"], out["error"] = false, err.Error()
		}
	}
	writeJSON(w, out)
}

const secretsLease = 2 * time.Minute

type secretsState struct {
	secretsMu   sync.Mutex
	secretsLast map[string]time.Time // project → last refresh, on the lease holder
}

// SecretRefresh runs on every replica; the one holding the lease refreshes
// the env of projects whose stores ask for it (refresh_minutes, the
// shortest of a project's stores).
func (s *Server) SecretRefresh(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("secret-refresh", func() { s.secretRefreshOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) secretRefreshOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	if held, err := s.store.TakeSecretsLease(replicaID, now, now.Add(secretsLease)); err != nil || !held {
		s.secretsLast = nil
		return
	}
	stores, err := s.store.ListSecretStores("")
	if err != nil {
		slog.Warn("secret refresh: list stores", "err", err)
		return
	}
	every := map[string]int{}
	for _, st := range stores {
		if st.Refresh > 0 && (every[st.Project] == 0 || st.Refresh < every[st.Project]) {
			every[st.Project] = st.Refresh
		}
	}
	if s.secretsLast == nil {
		s.secretsLast = map[string]time.Time{}
	}
	for _, project := range slices.Sorted(maps.Keys(every)) {
		if last, ok := s.secretsLast[project]; ok && now.Sub(last) < time.Duration(every[project])*time.Minute {
			continue
		}
		s.secretsLast[project] = now
		id := worker("secrets", "secrets", []string{project})
		if ro, err := s.refreshEnv(id, project, "external secrets changed", ""); err != nil {
			slog.Warn("secret refresh", "project", project, "err", err)
		} else if ro != "" {
			slog.Info("secret refresh: redeploying", "project", project, "rollout", ro)
		}
	}
}
