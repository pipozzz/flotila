// Package storetest is a fake Vault (KV v1 and v2, tokens and AppRole),
// 1Password Connect and Infisical (universal auth) for tests. Set secrets
// with Set; Reads counts the secret reads.
package storetest

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
)

// Credentials the fake accepts.
const (
	VaultToken   = "hvs.test"
	RoleID       = "role-1"
	SecretID     = "secret-1"
	OPToken      = "op-connect-token"
	ClientID     = "inf-client"
	ClientSecret = "inf-secret"
)

// Server is the fake. Paths are "<mount>/<path>" for Vault,
// "<vault>/<item>" for 1Password and "<env>:<folder>" for Infisical.
type Server struct {
	mu      sync.Mutex
	secrets map[string]map[string]string
	Reads   int
}

// New returns an empty fake.
func New() *Server { return &Server{secrets: map[string]map[string]string{}} }

// Set stores the keys of a path (replacing it).
func (s *Server) Set(path string, kv map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[path] = kv
}

func (s *Server) get(path string) (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Reads++
	kv, ok := s.secrets[path]
	return kv, ok
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/v1/auth/approle/login":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if b["role_id"] != RoleID || b["secret_id"] != SecretID {
			w.WriteHeader(400)
			return
		}
		reply(w, map[string]any{"auth": map[string]string{"client_token": VaultToken}})
	case p == "/v1/auth/token/lookup-self":
		if r.Header.Get("X-Vault-Token") != VaultToken {
			w.WriteHeader(403)
			return
		}
		reply(w, map[string]any{"data": map[string]any{}})
	case strings.HasPrefix(p, "/v1/vaults"):
		s.onePassword(w, r)
	case strings.HasPrefix(p, "/v1/"):
		if r.Header.Get("X-Vault-Token") != VaultToken {
			w.WriteHeader(403)
			return
		}
		rest := strings.TrimPrefix(p, "/v1/")
		mount, path, _ := strings.Cut(rest, "/")
		if d, ok := strings.CutPrefix(path, "data/"); ok { // KV v2
			kv, found := s.get(mount + "/" + d)
			if !found {
				w.WriteHeader(404)
				return
			}
			reply(w, map[string]any{"data": map[string]any{"data": kv, "metadata": map[string]any{"version": 1}}})
			return
		}
		kv, found := s.get(mount + "/" + path)
		if !found {
			w.WriteHeader(404)
			return
		}
		reply(w, map[string]any{"data": kv})
	case p == "/api/v1/auth/universal-auth/login":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if b["clientId"] != ClientID || b["clientSecret"] != ClientSecret {
			w.WriteHeader(401)
			return
		}
		reply(w, map[string]string{"accessToken": "inf-access"})
	case strings.HasPrefix(p, "/api/v3/secrets/raw/"):
		if r.Header.Get("Authorization") != "Bearer inf-access" {
			w.WriteHeader(401)
			return
		}
		q := r.URL.Query()
		key := strings.TrimPrefix(p, "/api/v3/secrets/raw/")
		kv, found := s.get(q.Get("environment") + ":" + q.Get("secretPath"))
		v, has := kv[key]
		if !found || !has || q.Get("workspaceId") == "" {
			w.WriteHeader(404)
			return
		}
		reply(w, map[string]any{"secret": map[string]string{"secretKey": key, "secretValue": v}})
	default:
		w.WriteHeader(404)
	}
}

// onePassword: vault and item IDs are their titles, lowercased and with
// spaces as dashes.
func (s *Server) onePassword(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+OPToken {
		w.WriteHeader(401)
		return
	}
	id := func(t string) string { return strings.ToLower(strings.ReplaceAll(t, " ", "-")) }
	title := func() string { // filter=title eq "X"
		f := r.URL.Query().Get("filter")
		t, _ := strings.CutPrefix(f, "title eq ")
		u, err := unquote(t)
		if err != nil {
			return ""
		}
		return u
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/vaults"), "/")
	s.mu.Lock()
	var paths []string
	for k := range s.secrets {
		paths = append(paths, k)
	}
	s.mu.Unlock()
	switch len(parts) {
	case 1: // /v1/vaults
		out := []map[string]string{}
		seen := map[string]bool{}
		for _, k := range paths {
			v, _, _ := strings.Cut(k, "/")
			if (title() == "" || v == title()) && !seen[v] {
				seen[v] = true
				out = append(out, map[string]string{"id": id(v), "title": v})
			}
		}
		reply(w, out)
	case 3: // /v1/vaults/{v}/items
		out := []map[string]string{}
		for _, k := range paths {
			v, it, _ := strings.Cut(k, "/")
			if id(v) == parts[1] && (title() == "" || it == title()) {
				out = append(out, map[string]string{"id": id(it), "title": it})
			}
		}
		reply(w, out)
	case 4: // /v1/vaults/{v}/items/{i}
		for _, k := range paths {
			v, it, _ := strings.Cut(k, "/")
			if id(v) == parts[1] && id(it) == parts[3] {
				kv, _ := s.get(k)
				fields := []map[string]string{}
				for label, val := range kv {
					fields = append(fields, map[string]string{"id": id(label), "label": label, "value": val})
				}
				reply(w, map[string]any{"id": id(it), "title": it, "fields": fields})
				return
			}
		}
		w.WriteHeader(404)
	default:
		w.WriteHeader(404)
	}
}

func unquote(s string) (string, error) {
	var out string
	err := json.Unmarshal([]byte(s), &out)
	return out, err
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
