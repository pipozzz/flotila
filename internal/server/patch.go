package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/pipozzz/flotila/internal/store"
)

// patchApp applies a JSON merge patch (RFC 7396) to an app and deploys it
// like PUT. Two additions make it practical: "services" may be an object
// keyed by service name, merged into that service (null removes it, an
// unknown name adds it), and "env" merges per key (null removes a key).
//
//	PATCH /api/apps/shop--production--web {"services":{"worker":{"count":4}}}
//	PATCH /api/apps/shop--production--web {"image":"acme/web:1.5","env":{"FEATURE_X":"on"}}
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
	b, err := json.Marshal(old) // includes env values and the backup source
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var doc map[string]any
	json.Unmarshal(b, &doc)
	if svcs, ok := patch["services"].(map[string]any); ok {
		list, _ := doc["services"].([]any)
		for name, sp := range svcs {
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
				if _, ok := m["count"]; !ok {
					m["count"] = 1
				}
				list = append(list, m)
			}
		}
		doc["services"] = list
		delete(patch, "services")
	}
	merged := mergePatch(doc, patch)
	body, err := json.Marshal(merged)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	s.putApp(w, r)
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
