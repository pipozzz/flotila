// Package secretstore reads secrets from external stores: HashiCorp Vault
// (KV v1 and v2, a token or an AppRole), 1Password Connect and Infisical
// (machine identity, universal auth). A Session caches logins and fetched
// documents for one resolution, so an app with ten references to one item
// asks the store once.
package secretstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
)

// Client is the HTTP client sessions use (tests swap it).
var Client = netguard.Private.Client(20 * time.Second)

// ErrNotFound is a missing path or key.
var ErrNotFound = errors.New("not found")

// Session fetches secrets; not safe for concurrent use.
type Session struct {
	tokens map[string]string            // store → login token
	docs   map[string]map[string]string // store+path → key → value
}

// NewSession starts a session with empty caches.
func NewSession() *Session {
	return &Session{tokens: map[string]string{}, docs: map[string]map[string]string{}}
}

// Get returns one secret value.
func (s *Session) Get(ctx context.Context, st *app.SecretStore, path, key string) (string, error) {
	id := st.Project + "/" + st.Name + "\x00" + path
	doc, ok := s.docs[id]
	if !ok {
		var err error
		if doc, err = s.fetch(ctx, st, path, key); err != nil {
			return "", err
		}
		if st.Kind != app.SecretInfisical { // Infisical is fetched per key
			s.docs[id] = doc
		}
	}
	v, ok := doc[key]
	if !ok {
		return "", fmt.Errorf("%s has no key %q: %w", path, key, ErrNotFound)
	}
	return v, nil
}

// Check logs in and makes one cheap read: it tells whether the address and
// credentials work.
func (s *Session) Check(ctx context.Context, st *app.SecretStore) error {
	switch st.Kind {
	case app.SecretVault:
		tok, err := s.vaultToken(ctx, st)
		if err != nil {
			return err
		}
		return call(ctx, "GET", strings.TrimRight(st.Address, "/")+"/v1/auth/token/lookup-self", vaultHeaders(st, tok), nil, nil)
	case app.SecretOnePassword:
		return call(ctx, "GET", strings.TrimRight(st.Address, "/")+"/v1/vaults", bearer(st.Token), nil, nil)
	case app.SecretInfisical:
		_, err := s.infisicalToken(ctx, st)
		return err
	}
	return fmt.Errorf("unknown kind %q", st.Kind)
}

func (s *Session) fetch(ctx context.Context, st *app.SecretStore, path, key string) (map[string]string, error) {
	switch st.Kind {
	case app.SecretVault:
		return s.vault(ctx, st, path)
	case app.SecretOnePassword:
		return onePassword(ctx, st, path)
	case app.SecretInfisical:
		return s.infisical(ctx, st, path, key)
	}
	return nil, fmt.Errorf("unknown kind %q", st.Kind)
}

// ---- Vault ----

func vaultHeaders(st *app.SecretStore, tok string) map[string]string {
	h := map[string]string{"X-Vault-Token": tok}
	if st.Namespace != "" {
		h["X-Vault-Namespace"] = st.Namespace
	}
	return h
}

func (s *Session) vaultToken(ctx context.Context, st *app.SecretStore) (string, error) {
	if st.Token != "" {
		return st.Token, nil
	}
	id := st.Project + "/" + st.Name
	if t, ok := s.tokens[id]; ok {
		return t, nil
	}
	var res struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	h := map[string]string{}
	if st.Namespace != "" {
		h["X-Vault-Namespace"] = st.Namespace
	}
	err := call(ctx, "POST", strings.TrimRight(st.Address, "/")+"/v1/auth/approle/login", h,
		map[string]string{"role_id": st.RoleID, "secret_id": st.SecretID}, &res)
	if err != nil {
		return "", fmt.Errorf("approle login: %w", err)
	}
	s.tokens[id] = res.Auth.ClientToken
	return res.Auth.ClientToken, nil
}

func (s *Session) vault(ctx context.Context, st *app.SecretStore, path string) (map[string]string, error) {
	tok, err := s.vaultToken(ctx, st)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(st.Address, "/") + "/v1/" + escapePath(st.Mount) + "/"
	var res struct {
		Data map[string]any `json:"data"`
	}
	u := base + escapePath(path)
	if st.KVVersion != 1 {
		u = base + "data/" + escapePath(path)
	}
	if err := call(ctx, "GET", u, vaultHeaders(st, tok), nil, &res); err != nil {
		return nil, err
	}
	data := res.Data
	if st.KVVersion != 1 {
		d, _ := res.Data["data"].(map[string]any)
		data = d
	}
	out := map[string]string{}
	for k, v := range data {
		out[k] = stringify(v)
	}
	return out, nil
}

// ---- 1Password Connect ----

// onePassword reads an item given as "<vault>/<item>" (titles or IDs).
func onePassword(ctx context.Context, st *app.SecretStore, path string) (map[string]string, error) {
	vault, item, ok := strings.Cut(path, "/")
	if !ok || vault == "" || item == "" {
		return nil, errors.New("1Password path: <vault>/<item>")
	}
	base := strings.TrimRight(st.Address, "/") + "/v1"
	h := bearer(st.Token)
	find := func(list, title string) (string, error) {
		var res []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		q := url.Values{"filter": {fmt.Sprintf("title eq %q", title)}}
		if err := call(ctx, "GET", list+"?"+q.Encode(), h, nil, &res); err != nil {
			return "", err
		}
		for _, r := range res {
			if r.Title == title || r.ID == title {
				return r.ID, nil
			}
		}
		return "", fmt.Errorf("%q: %w", title, ErrNotFound)
	}
	vid, err := find(base+"/vaults", vault)
	if err != nil {
		return nil, fmt.Errorf("vault %w", err)
	}
	iid, err := find(base+"/vaults/"+url.PathEscape(vid)+"/items", item)
	if err != nil {
		return nil, fmt.Errorf("item %w", err)
	}
	var it struct {
		Fields []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Value string `json:"value"`
		} `json:"fields"`
	}
	if err := call(ctx, "GET", base+"/vaults/"+url.PathEscape(vid)+"/items/"+url.PathEscape(iid), h, nil, &it); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range it.Fields {
		if f.ID != "" {
			out[f.ID] = f.Value
		}
		if f.Label != "" {
			out[f.Label] = f.Value
		}
	}
	return out, nil
}

// ---- Infisical ----

func (s *Session) infisicalToken(ctx context.Context, st *app.SecretStore) (string, error) {
	id := st.Project + "/" + st.Name
	if t, ok := s.tokens[id]; ok {
		return t, nil
	}
	var res struct {
		AccessToken string `json:"accessToken"`
	}
	err := call(ctx, "POST", strings.TrimRight(st.Address, "/")+"/api/v1/auth/universal-auth/login", nil,
		map[string]string{"clientId": st.ClientID, "clientSecret": st.ClientSecret}, &res)
	if err != nil {
		return "", fmt.Errorf("universal auth login: %w", err)
	}
	s.tokens[id] = res.AccessToken
	return res.AccessToken, nil
}

// infisical reads one secret: path is the folder ("/" or "/backend").
func (s *Session) infisical(ctx context.Context, st *app.SecretStore, path, key string) (map[string]string, error) {
	tok, err := s.infisicalToken(ctx, st)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	q := url.Values{"workspaceId": {st.InfisicalProject}, "environment": {st.InfisicalEnv}, "secretPath": {path}}
	var res struct {
		Secret struct {
			SecretValue string `json:"secretValue"`
		} `json:"secret"`
	}
	u := strings.TrimRight(st.Address, "/") + "/api/v3/secrets/raw/" + url.PathEscape(key) + "?" + q.Encode()
	if err := call(ctx, "GET", u, bearer(tok), nil, &res); err != nil {
		return nil, err
	}
	return map[string]string{key: res.Secret.SecretValue}, nil
}

// ---- HTTP ----

func bearer(t string) map[string]string { return map[string]string{"Authorization": "Bearer " + t} }

func escapePath(p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64, bool:
		return fmt.Sprint(t)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// StatusError is an error response of a store (never with the body).
type StatusError struct{ Status int }

func (e *StatusError) Error() string {
	if e.Status == http.StatusNotFound {
		return "not found (404)"
	}
	return fmt.Sprintf("%s (%d)", http.StatusText(e.Status), e.Status)
}

func (e *StatusError) Unwrap() error {
	if e.Status == http.StatusNotFound {
		return ErrNotFound
	}
	return nil
}

func call(ctx context.Context, method, u string, headers map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return &StatusError{resp.StatusCode} // bodies may echo secrets: not shown
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}
