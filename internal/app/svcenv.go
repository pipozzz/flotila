package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Per-service env: a service's Env goes over the app's env and env groups
// for that service only (a worker's QUEUE). Values are write-only like
// the app's env and may reference apps, databases and secrets
// (${{...}}). They are stored next to the app's env in the control
// plane's variable ServiceEnvPath (one item per service), never in the
// record, and an app with service env always runs with a resolved copy
// per service (ResolvedEnv.Services), written into each service's link
// variable. The env history records them with the app's keys as
// "<service>:<KEY>" (FlatEnv).

// MaxServiceEnv is how many keys one service's env may have.
const MaxServiceEnv = 200

// ServiceEnvPath is the control plane's variable with the services' env
// of an app: an item per service, the env as JSON. No task reads it (the
// app's own env variable nomad/jobs/<id> is rendered item by item into
// every task).
func ServiceEnvPath(appID string) string { return "flotila/service-env/" + appID }

// ServiceEnvSep joins a service and a key in FlatEnv.
const ServiceEnvSep = ":"

// ServiceEnvKey is a service's key in FlatEnv.
func ServiceEnvKey(svc, key string) string { return svc + ServiceEnvSep + key }

// SplitServiceEnvKey: the service and the key of a FlatEnv key ("" for
// a key of the app's env).
func SplitServiceEnvKey(k string) (svc, key string) {
	if i := strings.Index(k, ServiceEnvSep); i >= 0 {
		return k[:i], k[i+1:]
	}
	return "", k
}

// HasServiceEnv is true when any service has env of its own.
func (a *App) HasServiceEnv() bool {
	return slices.ContainsFunc(a.Services, func(sv Service) bool { return len(sv.Env) > 0 })
}

// ServiceEnv is the services' env by service name (services without any
// left out; nil when none has).
func (a *App) ServiceEnv() map[string]map[string]string {
	var out map[string]map[string]string
	for _, sv := range a.Services {
		if len(sv.Env) > 0 {
			if out == nil {
				out = map[string]map[string]string{}
			}
			out[sv.Name] = sv.Env
		}
	}
	return out
}

// FlatEnv is the app's env and every service's in one map: the service
// keys as ServiceEnvKey (what the env history and key ages record).
func FlatEnv(env map[string]string, svcs map[string]map[string]string) map[string]string {
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	for svc, m := range svcs {
		for k, v := range m {
			out[ServiceEnvKey(svc, k)] = v
		}
	}
	return out
}

// SplitFlatEnv is FlatEnv's inverse.
func SplitFlatEnv(flat map[string]string) (env map[string]string, svcs map[string]map[string]string) {
	env, svcs = map[string]string{}, map[string]map[string]string{}
	for k, v := range flat {
		svc, key := SplitServiceEnvKey(k)
		if svc == "" {
			env[key] = v
			continue
		}
		if svcs[svc] == nil {
			svcs[svc] = map[string]string{}
		}
		svcs[svc][key] = v
	}
	return env, svcs
}

// ServiceEnvKeys are the services' env keys (sorted) by service name.
func (a *App) ServiceEnvKeys() map[string][]string {
	out := map[string][]string{}
	for _, sv := range a.Services {
		if len(sv.Env) > 0 {
			out[sv.Name] = slices.Sorted(maps.Keys(sv.Env))
		}
	}
	return out
}

// HideServiceEnv drops the services' env values (an API response).
func (a *App) HideServiceEnv() {
	a.Services = slices.Clone(a.Services)
	for i := range a.Services {
		a.Services[i].Env = nil
	}
}

func (sv *Service) validateEnv(pre string) []error {
	var errs []error
	if len(sv.Env) > MaxServiceEnv {
		errs = append(errs, fmt.Errorf(pre+"env: at most %d keys", MaxServiceEnv))
	}
	for _, k := range slices.Sorted(maps.Keys(sv.Env)) {
		if !ValidEnvName(k) {
			errs = append(errs, fmt.Errorf(pre+"invalid env name %q", k))
		}
		if strings.ContainsRune(sv.Env[k], 0) {
			errs = append(errs, errors.New(pre+"env "+k+": a NUL byte"))
		}
	}
	return errs
}
