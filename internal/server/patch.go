package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// patchApp applies a JSON merge patch (RFC 7396) to an app and deploys it
// like PUT. Two additions make it practical: "services" and "cron" may be
// an object keyed by name, merged into that entry (null removes it, an
// unknown name adds it), and "env" merges per key (null removes a key), as
// does a service's "env" ({"services":{"worker":{"env":{"QUEUE":"low"}}}}).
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
		flat, err := s.envAt(old.ID, int(n))
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		// The version keeps the services' keys too ("<service>:<KEY>"):
		// each service that still exists gets its own env patch.
		env, svcEnv := app.SplitFlatEnv(flat)
		patch["env"] = envDiffPatch(old.Env, env)
		svcs := map[string]any{}
		for _, sv := range old.Services {
			if pe := envDiffPatch(sv.Env, svcEnv[sv.Name]); len(pe) > 0 {
				svcs[sv.Name] = map[string]any{"env": pe}
			}
		}
		if len(svcs) > 0 {
			if _, ok := patch["services"]; ok {
				httpErr(w, 422, errors.New("env_restore and services: one or the other"))
				return
			}
			patch["services"] = svcs
		}
		delete(patch, "env_restore")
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
		cur := old.Env
		if in.Service != "" {
			sv := old.Service(in.Service)
			if sv == nil {
				httpErr(w, 422, fmt.Errorf("env_import: app %s has no service %q", old.Name, in.Service))
				return
			}
			if _, ok := patch["services"]; ok {
				httpErr(w, 422, errors.New("env_import of a service and services: one or the other"))
				return
			}
			cur = sv.Env
		}
		pe, err := in.patch(cur)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		delete(patch, "env_import")
		if in.Service != "" {
			patch["services"] = map[string]any{in.Service: map[string]any{"env": pe}}
		} else {
			patch["env"] = pe
		}
	}
	// "env_rotate": {"keys": [...], "service"?, "format"?} gives the keys
	// new generated values (envrotate.go): an env patch of those keys.
	var rotated []string
	if v, ok := patch["env_rotate"]; ok {
		for _, k := range []string{"env", "env_restore", "env_import", "services"} {
			if _, ok := patch[k]; ok {
				httpErr(w, 422, fmt.Errorf("env_rotate and %s: one or the other", k))
				return
			}
		}
		pe, svc, keys, err := rotatePatch(old, v)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		delete(patch, "env_rotate")
		if svc != "" {
			patch["services"] = map[string]any{svc: map[string]any{"env": pe}}
		} else {
			patch["env"] = pe
		}
		rotated = keys
		r = r.WithContext(context.WithValue(r.Context(), envRotateKey{}, keys))
	}
	if ks := unknownKeys(patch); len(ks) > 0 {
		httpErr(w, 422, fmt.Errorf("unknown field %s; nothing was changed", strings.Join(ks, ", ")))
		return
	}
	body, err := mergedApp(old, patch)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if rotated != nil {
		s.putRotated(w, r, old, rotated)
		return
	}
	s.putApp(w, r)
}

// unknownKeys are the keys of a patch or a file's entry that an app, or a
// service or cron entry in it, does not have: a typo would otherwise be
// ignored without a word. Deeper settings are not checked.
func unknownKeys(m map[string]any) []string {
	app.UpgradeAppMap(m)
	out := keysOutside(reflect.TypeFor[app.App](), "", m)
	for _, in := range []struct {
		key string
		t   reflect.Type
	}{{"services", reflect.TypeFor[app.Service]()}, {"cron", reflect.TypeFor[app.Cron]()}} {
		switch list := m[in.key].(type) {
		case map[string]any: // by name
			for _, name := range slices.Sorted(maps.Keys(list)) {
				out = append(out, keysOutside(in.t, in.key+"."+name+".", list[name])...)
			}
		case []any:
			for i, v := range list {
				name := strconv.Itoa(i)
				if e, _ := v.(map[string]any); e["name"] != nil {
					name = fmt.Sprint(e["name"])
				}
				out = append(out, keysOutside(in.t, in.key+"."+name+".", v)...)
			}
		}
	}
	return out
}

// nestedOutside are the keys inside v's settings (failover: {after: 60s})
// that name no JSON field, at any depth; v's own keys are keysOutside's.
// Free-form maps and types that read themselves are left alone.
func nestedOutside(t reflect.Type, prefix string, v any) []string {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	var out []string
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" || m[name] == nil {
			continue
		}
		ft := f.Type
		list := ft.Kind() == reflect.Slice
		if list {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() != reflect.Struct || reflect.PointerTo(ft).Implements(reflect.TypeFor[json.Unmarshaler]()) || reflect.PointerTo(f.Type).Implements(reflect.TypeFor[json.Unmarshaler]()) {
			continue
		}
		check := func(at string, x any) {
			out = append(out, keysOutside(ft, at, x)...)
			out = append(out, nestedOutside(ft, at, x)...)
		}
		if !list {
			check(prefix+name+".", m[name])
			continue
		}
		xs, _ := m[name].([]any)
		for i, x := range xs {
			at := strconv.Itoa(i)
			if e, _ := x.(map[string]any); e["name"] != nil {
				at = fmt.Sprint(e["name"])
			}
			check(prefix+name+"."+at+".", x)
		}
	}
	return out
}

// uniq sorts and drops repeats.
func uniq(ks []string) []string {
	slices.Sort(ks)
	return slices.Compact(ks)
}

// keysOutside are v's keys that name no JSON field of t, after prefix.
func keysOutside(t reflect.Type, prefix string, v any) []string {
	m, _ := v.(map[string]any)
	known, out := jsonKeys(t), []string{}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !known[k] {
			out = append(out, prefix+k)
		}
	}
	return out
}

// jsonKeys are the names of a struct's JSON fields.
func jsonKeys(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for _, f := range reflect.VisibleFields(t) {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}

// envDiffPatch is the env patch that makes cur want: changed and new
// keys, null for keys want lacks.
func envDiffPatch(cur, want map[string]string) map[string]any {
	pe := map[string]any{}
	for k := range cur {
		if _, ok := want[k]; !ok {
			pe[k] = nil
		}
	}
	for k, v := range want {
		if ov, ok := cur[k]; !ok || ov != v {
			pe[k] = v
		}
	}
	return pe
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
	app.UpgradeAppMap(rest) // databases: [{db}] from older clients and approvals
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
	app.UpgradeAppMap(patch) // old keys name nothing in doc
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
