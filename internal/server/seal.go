package server

// Sealed env values (flotila.yaml in a repository): the cluster keeps an
// X25519 key pair in flotila/seal-key, GET /api/seal/key hands out the
// public key, `flotila seal KEY=VALUE` (or POST /api/seal) encrypts a value
// for it, and plan/apply/GitOps open "sealed:v1:..." env values of apps,
// services and env groups before planning. The private key never leaves
// the server; rotation keeps older keys for opening.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/store"
)

// sealKeyView: GET /api/seal/key's answer (public halves only).
type sealKeyView struct {
	seal.Public
	Format    string        `json:"format"`
	Algorithm string        `json:"algorithm"`
	Keys      []sealKeyInfo `json:"keys"`
}

type sealKeyInfo struct {
	seal.Public
	Current bool `json:"current"`
}

func sealView(keys []seal.Key) sealKeyView {
	v := sealKeyView{Format: strings.TrimSuffix(seal.Prefix, ":"), Algorithm: "NaCl sealed box (X25519, XSalsa20-Poly1305)", Keys: []sealKeyInfo{}}
	for i, k := range keys {
		if i == 0 {
			v.Public = k.Strip()
		}
		v.Keys = append(v.Keys, sealKeyInfo{Public: k.Strip(), Current: i == 0})
	}
	return v
}

// sealKeys returns the key pairs, making the first one on first use.
func (s *Server) sealKeys(w http.ResponseWriter) ([]seal.Key, bool) {
	keys, err := s.store.SealKeys()
	if err == nil && len(keys) == 0 {
		if err = s.writable(); err != nil {
			httpErr(w, 503, fmt.Errorf("no seal key yet and the control plane is read-only: %w", err))
			return nil, false
		}
		keys, err = s.store.EnsureSealKey()
	}
	if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return keys, true
}

// getSealKey: GET /api/seal/key, made on first use.
func (s *Server) getSealKey(w http.ResponseWriter, r *http.Request) {
	if keys, ok := s.sealKeys(w); ok {
		writeJSON(w, sealView(keys))
	}
}

// sealValue: POST /api/seal {"key","value","project"} → {"sealed","key_id"}:
// sealing on the server for the UI (the CLI seals locally with the public
// key). A pure conversion: nothing is stored and the value is not logged.
func (s *Server) sealValue(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Project string `json:"project"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, seal.MaxLen)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Project != "" && !who(r).sees(b.Project) {
		httpErr(w, 403, fmt.Errorf("project %s: not allowed", b.Project))
		return
	}
	keys, ok := s.sealKeys(w)
	if !ok {
		return
	}
	out, err := seal.Seal(keys[0].Public, b.Key, b.Project, b.Value)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	writeJSON(w, map[string]string{"sealed": out, "key_id": keys[0].ID})
}

// rotateSealKey: POST /api/seal/key/rotate (admin): a new current key;
// values sealed with the older ones still open.
func (s *Server) rotateSealKey(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.RotateSealKey()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, sealView(keys))
}

// deleteSealKey: DELETE /api/seal/keys/{id} (admin): an older key; values
// sealed with it stop opening (plan fails on them).
func (s *Server) deleteSealKey(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.DeleteSealKey(r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpErr(w, 404, errors.New("no such seal key"))
		return
	case errors.Is(err, store.ErrCurrentSealKey):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, sealView(keys))
}

// openSealed replaces the sealed env values of a file (apps' env,
// services' env, env groups' env) with what they carry, checking that each
// was sealed for its key name and, when bound, for the file's project.
// keys is called only when there is a sealed value. It returns how many it
// opened and by which keys.
func openSealed(d *iacDoc, keys func() ([]seal.Key, error)) (int, []string, error) {
	var ks []seal.Key
	loaded := false
	n := 0
	used := map[string]bool{}
	open := func(where string, env map[string]any) error {
		for _, k := range slices.Sorted(maps.Keys(env)) {
			v, ok := env[k].(string)
			if !ok || !strings.HasPrefix(v, "sealed:") {
				continue
			}
			if !loaded {
				var err error
				if ks, err = keys(); err != nil {
					return err
				}
				loaded = true
			}
			p, id, err := seal.Open(ks, v)
			switch {
			case err != nil:
				return fmt.Errorf("%s: env %s: %w", where, k, err)
			case p.Key != k:
				return fmt.Errorf("%s: env %s: sealed for the key %s (seal it again for %s)", where, k, p.Key, k)
			case p.Project != "" && p.Project != d.Project:
				return fmt.Errorf("%s: env %s: sealed for the project %s", where, k, p.Project)
			}
			env[k] = p.Value
			used[id] = true
			n++
		}
		return nil
	}
	envOf := func(m map[string]any) map[string]any {
		e, _ := m["env"].(map[string]any)
		return e
	}
	for _, g := range slices.Sorted(maps.Keys(d.EnvGroups)) {
		if err := open("env group "+g, d.EnvGroups[g].Env); err != nil {
			return 0, nil, err
		}
	}
	for _, e := range slices.Sorted(maps.Keys(d.Environments)) {
		ef := d.Environments[e]
		for _, g := range slices.Sorted(maps.Keys(ef.EnvGroups)) {
			if err := open("env group "+e+"/"+g, ef.EnvGroups[g].Env); err != nil {
				return 0, nil, err
			}
		}
		for _, a := range slices.Sorted(maps.Keys(ef.Apps)) {
			entry := ef.Apps[a]
			if err := open("app "+e+"/"+a, envOf(entry)); err != nil {
				return 0, nil, err
			}
			svcs, _ := entry["services"].([]any)
			for _, sv := range svcs {
				m, ok := sv.(map[string]any)
				if !ok {
					continue
				}
				if err := open(fmt.Sprintf("app %s/%s service %v", e, a, m["name"]), envOf(m)); err != nil {
					return 0, nil, err
				}
			}
		}
	}
	return n, slices.Sorted(maps.Keys(used)), nil
}

// openSealedNote: the plan's note on the values opened.
func openSealedNote(n int, ids []string) string {
	return fmt.Sprintf("%d sealed env value(s) opened with key %s (compared and applied as their plain values, which the plan never shows)", n, strings.Join(ids, ", "))
}
