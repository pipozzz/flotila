package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// patchApp applies a JSON merge patch (RFC 7396) to an app and deploys it
// like PUT. Two additions make it practical: "services" and "cron" may be
// an object keyed by name, merged into that entry (null removes it, an
// unknown name adds it), and "env" merges per key (null removes a key).
//
//	PATCH /api/apps/shop--production--web {"services":{"worker":{"count":4}}}
//	PATCH /api/apps/shop--production--web {"image":"acme/web:1.5","env":{"FEATURE_X":"on"}}
//	PATCH /api/apps/shop--production--web {"cron":{"cleanup":{"suspended":true}}}
func (s *Server) patchApp(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
		httpErr(w, 400, err)
		return
	}
	old, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, k := range []string{"id", "name", "project", "environment"} {
		if _, ok := patch[k]; ok {
			httpErr(w, 422, fmt.Errorf("%s is part of the address and cannot change", k))
			return
		}
	}
	// "env_restore": N puts back the env of history version N (a patch of
	// the keys that differ), so approvals, freezes and rollbacks treat it
	// like any other env change.
	if v, ok := patch["env_restore"]; ok {
		n, isNum := v.(float64)
		if !isNum || n != float64(int(n)) || n < 1 {
			httpErr(w, 422, errors.New("env_restore: a version number from the env history"))
			return
		}
		if _, ok := patch["env"]; ok {
			httpErr(w, 422, errors.New("env_restore and env: one or the other"))
			return
		}
		env, err := s.envAt(old.ID, int(n))
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		pe := map[string]any{}
		for k := range old.Env {
			if _, ok := env[k]; !ok {
				pe[k] = nil
			}
		}
		for k, v := range env {
			if old.Env[k] != v {
				pe[k] = v
			}
		}
		delete(patch, "env_restore")
		patch["env"] = pe
		r = r.WithContext(context.WithValue(r.Context(), envRestoreKey{}, int(n)))
	}
	// "env_import": {"dotenv": text, "remove_missing": bool} sets what a
	// .env file says (dotenvimport.go): an "env" patch of the keys that
	// differ, so the import is one env change.
	if v, ok := patch["env_import"]; ok {
		if _, ok := patch["env"]; ok {
			httpErr(w, 422, errors.New("env_import and env: one or the other"))
			return
		}
		if _, ok := patch["env_restore"]; ok {
			httpErr(w, 422, errors.New("env_import and env_restore: one or the other"))
			return
		}
		var in envImport
		b, _ := json.Marshal(v)
		if err := json.Unmarshal(b, &in); err != nil {
			httpErr(w, 422, fmt.Errorf("env_import: %w", err))
			return
		}
		pe, err := in.patch(old.Env)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		delete(patch, "env_import")
		patch["env"] = pe
	}
	body, err := mergedApp(old, patch)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	s.putApp(w, r)
}

// mergedApp applies a patch (see patchApp) to an app and returns the body
// for the PUT handler.
func mergedApp(old *app.App, patch map[string]any) ([]byte, error) {
	b, err := json.Marshal(old) // includes env values and the backup source
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	json.Unmarshal(b, &doc)
	rest := map[string]any{}
	for k, v := range patch {
		rest[k] = v
	}
	for _, key := range []string{"services", "cron"} {
		byName, ok := rest[key].(map[string]any)
		if !ok {
			continue
		}
		list, _ := doc[key].([]any)
		for name, sp := range byName {
			i := -1
			for j, x := range list {
				if m, _ := x.(map[string]any); m["name"] == name {
					i = j
				}
			}
			switch {
			case sp == nil && i >= 0:
				list = append(list[:i], list[i+1:]...)
			case sp == nil:
			case i >= 0:
				list[i] = mergePatch(list[i], sp)
			default:
				m := mergePatch(map[string]any{"name": name}, sp).(map[string]any)
				if _, ok := m["count"]; !ok && key == "services" {
					m["count"] = 1
				}
				list = append(list, m)
			}
		}
		doc[key] = list
		delete(rest, key)
	}
	return json.Marshal(mergePatch(doc, rest))
}

// previousValues is the patch that undoes patch on old: the old values of
// the top-level keys it touches (all services, and each env key it sets).
func previousValues(old *app.App, patch map[string]any) (json.RawMessage, error) {
	b, err := json.Marshal(old)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	json.Unmarshal(b, &doc)
	prev := map[string]any{}
	for k, v := range patch {
		switch {
		case k == "env":
			env := map[string]any{}
			if pe, ok := v.(map[string]any); ok {
				for ek := range pe {
					if ov, ok := old.Env[ek]; ok {
						env[ek] = ov
					} else {
						env[ek] = nil
					}
				}
			}
			prev["env"] = env
		default:
			prev[k] = doc[k] // nil (absent before) removes it again
		}
	}
	return json.Marshal(prev)
}

// mergePatch implements RFC 7396.
func mergePatch(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	t, ok := target.(map[string]any)
	if !ok {
		t = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(t, k)
		} else {
			t[k] = mergePatch(t[k], v)
		}
	}
	return t
}
