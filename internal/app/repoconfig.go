package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// An app built from git may keep part of its config in the repository
// (source.config_path, e.g. flotila.yaml): each build prints the file into
// its log and the control plane applies it before deploying the build, so
// config changes ship with the code (and with PR previews). The file wins
// for what it sets:
//
//	services: merged by name, field by field; services the file does not
//	          name stay as they are (domains, path, tcp_port, udp_port and redirect_from
//	          belong to the environment and are refused)
//	cron:     replaces the app's cron jobs
//	release:  replaces the release command
//	env:      plain values set the variable; a key without a value (null)
//	          only declares it: its value comes from flotila (secrets)
//
// Anything else in the file is an error, which fails the build.

// MaxRepoConfig is the largest config file a build hands over.
const MaxRepoConfig = 64 << 10

// RepoConfigState is what the last build's config file did.
type RepoConfigState struct {
	Build string `json:"build"`
	Path  string `json:"path"`
	// Managed: the fields the file set (services.<name>.<field>, cron,
	// release, env.<KEY>); the UI marks them.
	Managed []string `json:"managed,omitempty"`
	// Declared: env keys the file names without a value; Missing: those
	// flotila has no value for (a warning, not an error).
	Declared []string `json:"declared,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	// Error: the file was invalid and the build was not deployed.
	Error string `json:"error,omitempty"`
	// None: the build found no file at Path (nothing applied).
	None bool `json:"none,omitempty"`
}

// environmentFields are a service's settings that differ per environment
// (and per preview): never from the repository.
var environmentFields = []string{"domains", "path", "tcp_port", "udp_port", "redirect_from"}

var repoTopLevel = []string{"services", "cron", "release", "env"}

// ApplyRepoConfig returns a copy of a with the repository file raw (YAML
// or JSON) applied, and what it set. a is not changed.
func ApplyRepoConfig(a *App, raw []byte) (*App, *RepoConfigState, error) {
	if len(raw) > MaxRepoConfig {
		return nil, nil, fmt.Errorf("larger than %d KiB", MaxRepoConfig>>10)
	}
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("not valid YAML: %w", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(js, &top); err != nil || top == nil {
		return nil, nil, errors.New("must be a mapping with services, cron, release or env")
	}
	var unknown []string
	for k := range top {
		if !slices.Contains(repoTopLevel, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, nil, fmt.Errorf("unknown field %s (a repository config sets only %s)", strings.Join(unknown, ", "), strings.Join(repoTopLevel, ", "))
	}

	out, err := cloneApp(a)
	if err != nil {
		return nil, nil, err
	}
	st := &RepoConfigState{}
	strict := func(raw json.RawMessage, v any) error {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		return d.Decode(v)
	}

	if raw, ok := top["services"]; ok {
		var svcs []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &svcs); err != nil {
			return nil, nil, errors.New("services: a list of services")
		}
		for i, in := range svcs {
			var name string
			if json.Unmarshal(in["name"], &name) != nil || name == "" {
				return nil, nil, fmt.Errorf("services[%d]: name is required", i)
			}
			for _, f := range environmentFields {
				if _, ok := in[f]; ok {
					return nil, nil, fmt.Errorf("service %s: %s belongs to the environment; set it in flotila, not in the repository", name, f)
				}
			}
			if _, ok := in["env"]; ok {
				return nil, nil, fmt.Errorf("service %s: env may hold secrets; set a service's env in flotila, not in the repository", name)
			}
			if raw, ok := in["extra_ports"]; ok {
				var eps []map[string]json.RawMessage
				json.Unmarshal(raw, &eps)
				for _, ep := range eps {
					for _, f := range []string{"tcp_port", "udp_port"} {
						if _, ok := ep[f]; ok {
							return nil, nil, fmt.Errorf("service %s: extra_ports: %s belongs to the environment; set it in flotila, not in the repository", name, f)
						}
					}
				}
			}
			j := slices.IndexFunc(out.Services, func(sv Service) bool { return sv.Name == name })
			base := map[string]json.RawMessage{}
			if j >= 0 {
				b, _ := json.Marshal(out.Services[j])
				json.Unmarshal(b, &base)
			} else if _, ok := in["count"]; !ok {
				// A new service: the usual default instance count.
				base["count"] = json.RawMessage("-1")
			}
			var keys []string
			for k, v := range in {
				base[k] = v
				if k != "name" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			b, _ := json.Marshal(base)
			b = upgradeJSON(b, func(m map[string]any) { UpgradeServiceMap(m) })
			var sv Service
			if err := strict(b, &sv); err != nil {
				return nil, nil, fmt.Errorf("service %s: %v", name, err)
			}
			if j >= 0 {
				// Edge ports of extra ports stay as flotila has them.
				for k := range sv.ExtraPorts {
					if prev := out.Services[j].ExtraPort(sv.ExtraPorts[k].Name); prev != nil {
						sv.ExtraPorts[k].TCPPort, sv.ExtraPorts[k].UDPPort = prev.TCPPort, prev.UDPPort
					}
				}
				out.Services[j] = sv
			} else {
				out.Services = append(out.Services, sv)
			}
			for _, k := range keys {
				st.Managed = append(st.Managed, "services."+name+"."+k)
			}
		}
	}
	if raw, ok := top["cron"]; ok {
		var cron []Cron
		if err := strict(raw, &cron); err != nil {
			return nil, nil, fmt.Errorf("cron: %v", err)
		}
		out.Cron = cron
		st.Managed = append(st.Managed, "cron")
	}
	if raw, ok := top["release"]; ok {
		var rel []string
		if err := json.Unmarshal(raw, &rel); err != nil {
			return nil, nil, errors.New(`release: a list of strings, e.g. ["bin/rails", "db:migrate"]`)
		}
		out.Release = rel
		st.Managed = append(st.Managed, "release")
	}
	if raw, ok := top["env"]; ok {
		var env map[string]*json.RawMessage
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, nil, errors.New("env: a mapping of names to plain values")
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !ValidEnvName(k) {
				return nil, nil, fmt.Errorf("env: invalid name %q", k)
			}
			v := env[k]
			if v == nil || string(*v) == "null" {
				st.Declared = append(st.Declared, k)
				continue
			}
			var val any
			json.Unmarshal(*v, &val)
			switch x := val.(type) {
			case string:
				setEnv(out, k, x)
			case float64, bool:
				setEnv(out, k, strings.TrimSpace(string(*v)))
			default:
				return nil, nil, fmt.Errorf("env %s: a plain value (string, number or true/false)", k)
			}
			st.Managed = append(st.Managed, "env."+k)
		}
	}
	return out, st, nil
}

func setEnv(a *App, k, v string) {
	if a.Env == nil {
		a.Env = map[string]string{}
	}
	a.Env[k] = v
}

func cloneApp(a *App) (*App, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	var out App
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	out.Env = make(map[string]string, len(a.Env))
	for k, v := range a.Env {
		out.Env[k] = v
	}
	return &out, nil
}
