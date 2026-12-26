package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Secret rotation (#792): POST /api/apps/{name}/env/rotate and
// POST /api/projects/{project}/env-groups/{group}/rotate give env keys new
// generated values of the same shape (app/rotate.go). Both are a PATCH
// with "env_rotate" through the gated PATCH handler, so approvals, freezes,
// the env scope, policies and the audit apply as to any env change; an
// approval holds the request (key names), and the values are generated
// when it is applied. The new values are never returned or logged: the
// env history records the change with a "rotated" marker, the event log a
// secret_rotated event with the key names.

type envRotateKey struct{}

// rotateBody: what to rotate. Service: a service's own env (apps only).
// Format: app.ParseSecretFormat; empty infers it from each current value.
type rotateBody struct {
	Keys    []string `json:"keys"`
	Service string   `json:"service,omitempty"`
	Format  string   `json:"format,omitempty"`
}

func decodeRotate(v any) (rotateBody, error) {
	var in rotateBody
	b, _ := json.Marshal(v)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, fmt.Errorf("env_rotate: %w", err)
	}
	for _, k := range in.Keys {
		if !app.ValidEnvName(k) {
			return in, fmt.Errorf("env_rotate: %q is not an env key", k)
		}
	}
	if in.Format != "" {
		if _, err := app.ParseSecretFormat(in.Format); err != nil {
			return in, fmt.Errorf("env_rotate: %w", err)
		}
	}
	return in, nil
}

// rotatePatch: the env patch that rotates the keys of v (an env_rotate
// value) in the app's env or one service's, the service, and the keys
// rotated as the env history names them ("<service>:<KEY>" for a
// service's).
func rotatePatch(old *app.App, v any) (map[string]any, string, []string, error) {
	in, err := decodeRotate(v)
	if err != nil {
		return nil, "", nil, err
	}
	env := old.Env
	if in.Service != "" {
		sv := old.Service(in.Service)
		if sv == nil {
			return nil, "", nil, fmt.Errorf("env_rotate: app %s has no service %q", old.Name, in.Service)
		}
		env = sv.Env
	}
	nv, err := app.RotateValues(env, in.Keys, in.Format)
	if err != nil {
		return nil, "", nil, fmt.Errorf("env_rotate: %w", err)
	}
	pe := map[string]any{}
	var keys []string
	for _, k := range slices.Sorted(maps.Keys(nv)) {
		pe[k] = nv[k]
		if in.Service != "" {
			keys = append(keys, in.Service+app.ServiceEnvSep+k)
		} else {
			keys = append(keys, k)
		}
	}
	return pe, in.Service, keys, nil
}

// putRotated saves a rotation through putApp and records the event when
// it was applied (not held for an approval, not a dry run).
func (s *Server) putRotated(w http.ResponseWriter, r *http.Request, old *app.App, keys []string) {
	rec := httptest.NewRecorder()
	s.putApp(rec, r)
	copyRecorded(w, rec)
	if rec.Code == http.StatusOK && !s.dryRun(r) {
		s.secretRotated(r, old.Project, old.ID, keys)
	}
}

func (s *Server) dryRun(r *http.Request) bool {
	return isDryRun(r) || r.Context().Value(dryRunKey{}) != nil
}

func copyRecorded(w http.ResponseWriter, rec *httptest.ResponseRecorder) {
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	w.Write(rec.Body.Bytes())
}

func (s *Server) secretRotated(r *http.Request, project, name string, keys []string) {
	addAuditNote(r, "rotated "+strings.Join(keys, ", "))
	s.emit(store.Event{Time: time.Now().UTC(), Type: "secret_rotated", Project: project, Name: name,
		Detail: strings.Join(keys, ", "), User: who(r).Name, Auto: who(r).Via == "rotation"})
}

// rotateAppEnv: POST /api/apps/{name}/env/rotate {keys, service?, format?}
// = PATCH {"env_rotate": {...}}.
func (s *Server) rotateAppEnv(w http.ResponseWriter, r *http.Request) {
	s.rotateVia(w, r, "/env/rotate", s.gate("app.patch", s.patchApp))
}

// rotateGroupEnv: POST /api/projects/{project}/env-groups/{group}/rotate
// ?environment= {keys, format?} = PATCH {"env_rotate": {...}} of the group.
func (s *Server) rotateGroupEnv(w http.ResponseWriter, r *http.Request) {
	s.rotateVia(w, r, "/rotate", s.gate("group.patch", s.patchEnvGroup))
}

// rotateVia sends the request on as the PATCH it stands for (method, the
// resource's path, the query kept), so an approval holds that PATCH and
// replays it through the PATCH handler.
func (s *Server) rotateVia(w http.ResponseWriter, r *http.Request, suffix string, h http.HandlerFunc) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var in any
	if err := json.Unmarshal(b, &in); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := decodeRotate(in); err != nil {
		httpErr(w, 422, err)
		return
	}
	body, _ := json.Marshal(map[string]any{"env_rotate": in})
	r2 := r.Clone(r.Context())
	r2.Method = http.MethodPatch
	r2.URL.Path, r2.URL.RawPath = strings.TrimSuffix(r.URL.Path, suffix), ""
	r2.RequestURI = r2.URL.RequestURI()
	r2.Body = io.NopCloser(bytes.NewReader(body))
	r2.ContentLength = int64(len(body))
	h(w, r2)
}

// rotateGroup: the group env patch of an env_rotate value (no service).
func rotateGroup(g *app.EnvGroup, v *rotateBody) (map[string]*string, []string, error) {
	if v.Service != "" {
		return nil, nil, errors.New("env_rotate: env groups have no services")
	}
	nv, err := app.RotateValues(g.Env, v.Keys, v.Format)
	if err != nil {
		return nil, nil, fmt.Errorf("env_rotate: %w", err)
	}
	out := map[string]*string{}
	keys := slices.Sorted(maps.Keys(nv))
	for _, k := range keys {
		val := nv[k]
		out[k] = &val
	}
	return out, keys, nil
}
