package server

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/dotenv"
	"github.com/pipozzz/flotila/internal/store"
)

// Importing a .env file (internal/dotenv) into an app's env or an env
// group. POST /api/import/dotenv parses and compares without saving; the
// import itself is a PATCH field, "env_import", turned into an "env" patch
// of the keys that differ, so it is one env change (one history version)
// that approvals, freezes and the audit log treat like any other.

// envImport is the PATCH field: {"dotenv": text, "remove_missing": bool,
// "service": name}; with a service, into that service's own env.
type envImport struct {
	Dotenv        string `json:"dotenv"`
	RemoveMissing bool   `json:"remove_missing"`
	Service       string `json:"service,omitempty"`
}

// patch is the env patch that makes cur what the file says: the keys it
// sets that differ, and with RemoveMissing null for cur's keys it lacks.
// A file with errors is refused, as is one without any variable.
func (in envImport) patch(cur map[string]string) (map[string]any, error) {
	res := dotenv.Parse([]byte(in.Dotenv))
	if err := res.Err(); err != nil {
		return nil, err
	}
	env := res.Env()
	if len(env) == 0 {
		return nil, errors.New("env_import: the .env file sets no variables")
	}
	out := map[string]any{}
	for k, v := range env {
		if old, ok := cur[k]; !ok || old != v {
			out[k] = v
		}
	}
	if in.RemoveMissing {
		for k := range cur {
			if _, ok := env[k]; !ok {
				out[k] = nil
			}
		}
	}
	return out, nil
}

// dotenvKey is a key of the file as the preview shows it: its line and,
// against a target, "added", "changed" or "unchanged". Never the value.
type dotenvKey struct {
	Key    string `json:"key"`
	Line   int    `json:"line"`
	Status string `json:"status,omitempty"`
	// Credential: the kind of credential the value looks like when the
	// secret patterns (and the app's overrides) do not name the key.
	Credential string `json:"credential,omitempty"`
}

// dotenvPreview compares a parsed file with a target's env (nil = none);
// cred finds the credentials among its values (app.UnnamedCredentials).
func dotenvPreview(res dotenv.Result, cur map[string]string, cred func(map[string]string) []app.CredentialFinding) map[string]any {
	keys := []dotenvKey{}
	env := res.Env()
	kinds := map[string]string{}
	for _, f := range cred(env) {
		kinds[f.Key] = f.Kind
	}
	for _, e := range res.Keys() {
		k := dotenvKey{Key: e.Key, Line: e.Line, Credential: kinds[e.Key]}
		if cur != nil {
			switch old, ok := cur[e.Key]; {
			case !ok:
				k.Status = "added"
			case old != env[e.Key]:
				k.Status = "changed"
			default:
				k.Status = "unchanged"
			}
		}
		keys = append(keys, k)
	}
	errs, dups := res.Errors, res.Duplicates
	if errs == nil {
		errs = []dotenv.LineError{}
	}
	if dups == nil {
		dups = []dotenv.Duplicate{}
	}
	out := map[string]any{"keys": keys, "errors": errs, "duplicates": dups}
	if cur != nil {
		missing := []string{}
		for _, k := range slices.Sorted(maps.Keys(cur)) {
			if _, ok := env[k]; !ok {
				missing = append(missing, k)
			}
		}
		out["missing"] = missing
	}
	return out
}

// importDotenv: POST /api/import/dotenv with a .env file as the body →
// {"keys":[{key,line,status}],"errors":[{line,error}],"duplicates":[{key,lines}],
// "missing"}. Against ?app=ID (&service=S: that service's own env) or ?project=P&environment=E&group=G (the
// project's deployer: telling changed from unchanged reveals whether a
// value is the stored one) each key gets a status and "missing" lists the
// target's keys the file lacks. Nothing is saved; values never come back.
func (s *Server) importDotenv(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	q := r.URL.Query()
	var cur map[string]string
	var owner *app.App // its secret_keys / not_secret_keys
	names := &app.SecretAge{}
	if id := q.Get("app"); id != "" {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(a.Project)) {
			httpErr(w, 404, fmt.Errorf("app %q not found", id))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		if !s.canImport(w, r, a.Project) {
			return
		}
		cur, owner, names = a.Env, a, s.secretNames(a.Project)
		if svc := q.Get("service"); svc != "" {
			sv := a.Service(svc)
			if sv == nil {
				httpErr(w, 404, fmt.Errorf("app %q has no service %q", id, svc))
				return
			}
			cur = sv.Env
		}
	} else if g := q.Get("group"); g != "" {
		project, env := q.Get("project"), q.Get("environment")
		p, err := s.store.GetProject(project)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(project)) {
			httpErr(w, 404, fmt.Errorf("project %q not found", project))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		if env != "" && !slices.Contains(p.Environments, env) {
			httpErr(w, 404, fmt.Errorf("project %q has no environment %q", project, env))
			return
		}
		if !s.canImport(w, r, project) {
			return
		}
		names = s.secretNames(project)
		grp, err := s.store.GetEnvGroup(project, env, g)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			httpErr(w, 500, err)
			return
		}
		if grp != nil {
			cur = grp.Env
		}
	}
	if (q.Get("app") != "" || q.Get("group") != "") && cur == nil {
		cur = map[string]string{}
	}
	svc := q.Get("service")
	writeJSON(w, dotenvPreview(dotenv.Parse(raw), cur, func(env map[string]string) []app.CredentialFinding {
		if svc != "" && owner != nil { // a service's own: its overrides as "<service>:KEY"
			fs := owner.UnnamedCredentials(names, app.FlatEnv(nil, map[string]map[string]string{svc: env}))
			for i := range fs {
				_, fs[i].Key = app.SplitServiceEnvKey(fs[i].Key)
			}
			return fs
		}
		return owner.UnnamedCredentials(names, env)
	}))
}

// canImport: comparing against stored values needs the project's deployer.
func (s *Server) canImport(w http.ResponseWriter, r *http.Request, project string) bool {
	if role := who(r).roleIn(project); !role.Allows(auth.Deployer) {
		httpErr(w, 403, fmt.Errorf("role %q cannot compare env values in %s (needs deployer)", role, project))
		return false
	}
	return true
}
