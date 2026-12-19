package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/pipozzz/flotila/internal/store"
)

// Env history (store/envhistory.go): GET lists the versions with key
// names; PATCH {"env_restore": N} (patch.go) puts a version back.

type envRestoreKey struct{}

type envVersionView struct {
	store.EnvVersion
	Env  any      `json:"env,omitempty"` // hidden: values
	Keys []string `json:"keys"`          // the env's keys after the change
}

// envHistory: GET /api/apps/{name}/env/history → newest first.
func (s *Server) envHistory(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.Get(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	vs, err := s.store.EnvHistory(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []envVersionView{}
	for _, v := range vs {
		keys := []string{}
		for k := range v.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out = append(out, envVersionView{EnvVersion: v, Keys: keys})
	}
	writeJSON(w, out)
}

// envAt: the env of version n.
func (s *Server) envAt(id string, n int) (map[string]string, error) {
	vs, err := s.store.EnvHistory(id)
	if err != nil {
		return nil, err
	}
	for _, v := range vs {
		if v.Version == n {
			if v.Env == nil {
				return map[string]string{}, nil
			}
			return v.Env, nil
		}
	}
	return nil, fmt.Errorf("env_restore: no version %d in the env history (the last %d are kept)", n, len(vs))
}
