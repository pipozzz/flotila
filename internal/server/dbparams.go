package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Database configuration parameters (Database.Params, app/dbparams.go).
// GET /api/addons/{name}/params lists the kind's allow list with the
// database's values and the server's current ones, read through exec in
// the primary (the same clients as insights). A database that does not
// run still answers, with live_error and no current values.

// paramsShownManaged: managed parameters whose current value is shown
// (read only) next to the allow list.
var paramsShownManaged = map[string][]string{
	"postgres": {"shared_preload_libraries", "track_io_timing"},
	"mysql":    {"performance_schema"},
	"mariadb":  {"performance_schema"},
	"redis":    {"maxmemory", "maxmemory-policy"},
	"valkey":   {"maxmemory", "maxmemory-policy"},
}

// paramRow is one parameter of GET /api/addons/{name}/params.
type paramRow struct {
	app.ParamDef
	Value   string `json:"value,omitempty"`   // the database's (params)
	Current string `json:"current,omitempty"` // the running server's
}

type managedRow struct {
	Name    string `json:"name"`
	Reason  string `json:"reason"`
	Current string `json:"current,omitempty"`
}

type paramsView struct {
	DB        string       `json:"addon"`
	Kind      string       `json:"kind"`
	Params    []paramRow   `json:"params"`
	Managed   []managedRow `json:"managed"`
	LiveError string       `json:"live_error,omitempty"`
}

// paramNames: the allow list's names and the shown managed ones.
func paramNames(kind string) []string {
	var out []string
	for _, p := range app.ParamDefs[kind] {
		out = append(out, p.Name)
	}
	return append(out, paramsShownManaged[kind]...)
}

// pgParamsQuery reads the current settings as one JSON object.
func pgParamsQuery(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = quoteLit(n)
	}
	return `SELECT coalesce(json_object_agg(name, current_setting(name)), '{}') FROM pg_settings WHERE name IN (` + strings.Join(q, ", ") + `)`
}

// myParamsQuery reads the current settings as name<TAB>value lines.
func myParamsQuery(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "'" + n + "'" // allow list names only
	}
	return `SHOW GLOBAL VARIABLES WHERE Variable_name IN (` + strings.Join(q, ", ") + `)`
}

func parseTabPairs(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(l, "\r"), "\t"); ok {
			m[strings.ToLower(k)] = v
		}
	}
	return m
}

// parseRedisConfig reads CONFIG GET's raw answer (redis-cli without a
// TTY): name and value lines in turn, an empty value an empty line.
func parseRedisConfig(out string) map[string]string {
	l := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	m := map[string]string{}
	for i := 0; i+1 < len(l); i += 2 {
		m[strings.ToLower(l[i])] = l[i+1]
	}
	return m
}

// mongoParamsScript prints the server parameters (getParameter), the
// WiredTiger cache in GB and the connection limit (serverStatus).
func mongoParamsScript() string {
	var names []string
	for _, p := range app.ParamDefs["mongodb"] {
		if p.SetParameter {
			names = append(names, p.Name)
		}
	}
	js, _ := json.Marshal(names)
	return mongoPrelude() + `const names = ` + string(js) + `;
const q = {getParameter: 1}; for (const n of names) q[n] = 1;
const gp = admin.runCommand(q);
const out = {};
for (const n of names) if (gp[n] !== undefined && gp[n] !== null) out[n] = String(typeof gp[n] === 'object' ? num(gp[n]) : gp[n]);
const ss = admin.runCommand({serverStatus: 1});
const wt = ((ss.wiredTiger || {}).cache || {})['maximum bytes configured'];
if (wt != null) out.wiredTigerCacheSizeGB = String(Math.round(num(wt) / 1073741824 * 100) / 100);
const c = ss.connections || {};
if (c.available != null) out.maxConns = String(num(c.current) + num(c.available));
say(out);
`
}

// currentParams reads the running server's values, by lowercase name.
func (s *Server) currentParams(ctx context.Context, d *app.Database, al *api.Allocation) (map[string]string, error) {
	names := paramNames(d.Kind)
	switch d.Kind {
	case "postgres":
		out, err := s.psql(ctx, d, al, pgParamsQuery(names))
		if err != nil {
			return nil, err
		}
		var m map[string]string
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &m); err != nil {
			return nil, fmt.Errorf("unexpected answer from psql: %.200s", out)
		}
		return m, nil
	case "mysql", "mariadb":
		out, err := s.myRoot(ctx, d, al, 20*time.Second, myParamsQuery(names))
		if err != nil {
			return nil, err
		}
		return parseTabPairs(out), nil
	case "redis", "valkey":
		out, err := s.redisCLI(ctx, d, al, 10*time.Second, "redis-cli", "CONFIG", "GET", "*")
		if err != nil {
			return nil, err
		}
		return parseRedisConfig(out), nil
	case "mongodb":
		var m map[string]string
		if err := s.mongosh(ctx, d, al, 20*time.Second, mongoParamsScript(), &m); err != nil {
			return nil, err
		}
		low := map[string]string{}
		for k, v := range m {
			low[strings.ToLower(k)] = v
		}
		return low, nil
	}
	return nil, errors.New("no parameters for " + d.Kind)
}

// paramsRows merges the allow list, the database's values and the live
// ones (nil: not read).
func paramsRows(d *app.Database, live map[string]string) paramsView {
	v := paramsView{DB: d.ID, Kind: d.Kind, Params: []paramRow{}, Managed: []managedRow{}}
	for _, p := range app.ParamDefs[d.Kind] {
		r := paramRow{ParamDef: p, Value: d.Params[p.Name], Current: live[strings.ToLower(p.Name)]}
		v.Params = append(v.Params, r)
	}
	for _, n := range paramsShownManaged[d.Kind] {
		v.Managed = append(v.Managed, managedRow{Name: n, Reason: app.ManagedParams[d.Kind][n], Current: live[strings.ToLower(n)]})
	}
	return v
}

// getDBParams: GET /api/addons/{name}/params.
func (s *Server) getDBParams(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if len(app.ParamDefs[d.Kind]) == 0 {
		httpErr(w, 422, errors.New("params are for postgres, mysql, mariadb, mongodb, redis and valkey databases"))
		return
	}
	var live map[string]string
	var liveErr string
	if al, err := s.primaryAlloc(d); err != nil {
		liveErr = err.Error()
	} else if m, err := s.currentParams(r.Context(), d, al); err != nil {
		liveErr = err.Error()
	} else {
		live = m
	}
	v := paramsRows(d, live)
	v.LiveError = liveErr
	writeJSON(w, v)
}

// getParamDefs: GET /api/addon-params/{kind}: a kind's allow list and the
// parameters flotila manages (the database form offers them before a
// database exists).
func (s *Server) getParamDefs(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	defs := app.ParamDefs[kind]
	if len(defs) == 0 {
		httpErr(w, 404, errors.New("no params for "+kind))
		return
	}
	managed := []managedRow{}
	for _, n := range slices.Sorted(maps.Keys(app.ManagedParams[kind])) {
		managed = append(managed, managedRow{Name: n, Reason: app.ManagedParams[kind][n]})
	}
	writeJSON(w, map[string]any{"kind": kind, "params": defs, "managed": managed})
}
