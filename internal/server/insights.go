package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Postgres insights: query statistics (pg_stat_statements, preloaded when
// the database's insights are on), table and index sizes, unused indexes
// and the connections, read with psql through exec in the primary's task
// (like the replica members), so nothing listens besides postgres itself.

// insightsQuery returns one JSON document. With statements, the query
// statistics of this database (normalized texts: literals are $n).
func insightsQuery(statements bool) string {
	slow, freq, total := `'[]'::json`, `'[]'::json`, `'[]'::json`
	with := ""
	if statements {
		with = `WITH s AS (SELECT queryid::text AS id, left(query, 2000) AS query, calls, round(total_exec_time::numeric, 2) AS total_ms,
  round(mean_exec_time::numeric, 2) AS mean_ms, rows
  FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
  AND NOT (userid = COALESCE(to_regrole('` + consoleRole + `')::oid, 0) AND query ~* '^\s*(begin|rollback|do|set)\M')
  AND query !~* 'pg_stat_statements|pg_stat_activity|pg_stat_user_|pg_class c JOIN pg_namespace')
`
		pick := func(order string) string {
			return `(SELECT COALESCE(json_agg(x), '[]') FROM (SELECT * FROM s ORDER BY ` + order + ` DESC LIMIT 20) x)`
		}
		slow, freq, total = pick("mean_ms"), pick("calls"), pick("total_ms")
	}
	return with + `SELECT json_build_object(
 'slowest', ` + slow + `,
 'frequent', ` + freq + `,
 'heaviest', ` + total + `,
 'tables', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT n.nspname AS schema, c.relname AS name,
   pg_total_relation_size(c.oid) AS total_bytes, pg_relation_size(c.oid) AS table_bytes, pg_indexes_size(c.oid) AS index_bytes,
   GREATEST(c.reltuples::bigint, pg_stat_get_live_tuples(c.oid), 0) AS rows, COALESCE(st.seq_scan, 0) AS seq_scans, COALESCE(st.idx_scan, 0) AS index_scans
   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_stat_user_tables st ON st.relid = c.oid
   WHERE c.relkind IN ('r', 'p', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
   ORDER BY 3 DESC LIMIT 50) x),
 'indexes', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT s.schemaname AS schema, s.relname AS "table", s.indexrelname AS name,
   pg_relation_size(s.indexrelid) AS bytes, s.idx_scan AS scans, i.indisunique AS "unique", i.indisprimary AS "primary"
   FROM pg_stat_user_indexes s JOIN pg_index i ON i.indexrelid = s.indexrelid ORDER BY 4 DESC LIMIT 100) x),
 'connections', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT pid, usename AS "user", datname AS database,
   application_name AS application, client_addr::text AS client, state, left(query, 2000) AS query,
   backend_start AS started, query_start, state_change, wait_event_type AS wait
   FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND application_name <> '` + pgAppName + `' ORDER BY query_start NULLS LAST) x),
 'stats_since', (SELECT stats_reset FROM pg_stat_database WHERE datname = current_database())
)`
}

// insightsView is GET /api/addons/{name}/insights.
type insightsView struct {
	Kind string `json:"kind"` // postgres (redis: redisInsightsView; mysql, mariadb: myInsightsView; mongodb: mongoInsightsView)
	// Statements: pg_stat_statements is loaded (insights on and postgres
	// restarted since); Enabled: the database's setting.
	Enabled    bool            `json:"enabled"`
	Statements bool            `json:"statements"`
	Data       json.RawMessage `json:"data"`
}

// insightsDB loads a postgres, mysql, mariadb, redis, valkey, mongodb, rabbitmq, qdrant or redpanda database and its primary's
// running allocation.
func (s *Server) insightsDB(w http.ResponseWriter, r *http.Request) (*app.Database, *api.Allocation) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, nil
	}
	switch d.Kind {
	case "postgres", "mysql", "mariadb", "redis", "valkey", "mongodb", "rabbitmq", "qdrant", "redpanda":
	default:
		httpErr(w, 422, errors.New("insights are for postgres, mysql, mariadb, redis, valkey, mongodb, rabbitmq, qdrant and redpanda"))
		return nil, nil
	}
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, store.Stale)
	if err != nil {
		httpErr(w, 502, err)
		return nil, nil
	}
	group := app.MemberGroup(d.Primary)
	for _, stub := range allocs {
		if stub.TaskGroup == group && stub.ClientStatus == "running" {
			al, _, err := s.nomad.Allocations().Info(stub.ID, store.Stale)
			if err != nil {
				httpErr(w, 502, err)
				return nil, nil
			}
			return d, al
		}
	}
	httpErr(w, 409, errors.New("the database is not running"))
	return nil, nil
}

// pgAppName names flotila's own short sessions, which the list of
// connections leaves out.
const pgAppName = "flotila"

// pgUntracked keeps flotila's own queries out of pg_stat_statements, so
// the insights show the apps' (only a superuser may set it; unknown to a
// server that did not load the library, it is ignored).
const pgUntracked = "-c pg_stat_statements.track=none"

// psql runs SQL in the database as the platform's superuser.
func (s *Server) psql(ctx context.Context, d *app.Database, al *api.Allocation, sql ...string) (string, error) {
	return s.psqlIn(ctx, d, al, app.EngineDB(d.Kind, d.Name), sql...)
}

// psqlIn is psql in another database of the add-on.
func (s *Server) psqlIn(ctx context.Context, d *app.Database, al *api.Allocation, database string, sql ...string) (string, error) {
	cmd := []string{"env", "PGAPPNAME=" + pgAppName, "PGOPTIONS=" + pgUntracked, "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", database, "-qAt", "-v", "ON_ERROR_STOP=1"}
	for _, q := range sql {
		cmd = append(cmd, "-c", q)
	}
	return s.execOut(ctx, al, d.Kind, cmd)
}

func (s *Server) getInsights(w http.ResponseWriter, r *http.Request) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return
	}
	if d = s.askedDatabase(w, r, d, al, r.URL.Query().Get("database")); d == nil {
		return
	}
	switch d.Kind {
	case "redis", "valkey":
		s.getRedisInsights(w, r, d, al)
		return
	case "mysql", "mariadb":
		s.getMyInsights(w, r, d, al)
		return
	case "mongodb":
		s.getMongoInsights(w, r, d, al)
		return
	case "rabbitmq":
		s.getRabbitInsights(w, r, d, al)
		return
	case "qdrant":
		s.getQdrantInsights(w, r, d, al)
		return
	case "redpanda":
		s.getRedpandaInsights(w, r, d, al)
		return
	}
	v := insightsView{Kind: d.Kind, Enabled: d.InsightsOn()}
	pre, err := s.psql(r.Context(), d, al, "SHOW shared_preload_libraries")
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v.Statements = strings.Contains(pre, "pg_stat_statements")
	sql := []string{insightsQuery(v.Statements)}
	if v.Statements {
		sql = append([]string{"CREATE EXTENSION IF NOT EXISTS pg_stat_statements"}, sql...)
	}
	out, err := s.psql(r.Context(), d, al, sql...)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v.Data = json.RawMessage(strings.TrimSpace(out))
	if !json.Valid(v.Data) {
		httpErr(w, 502, fmt.Errorf("unexpected answer from psql: %.200s", out))
		return
	}
	writeJSON(w, v)
}

// resetInsights starts the query statistics over.
func (s *Server) resetInsights(w http.ResponseWriter, r *http.Request) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return
	}
	switch d.Kind {
	case "redis", "valkey":
		s.resetRedisInsights(w, r, d, al)
		return
	case "mysql", "mariadb":
		s.resetMyInsights(w, r, d, al)
		return
	case "mongodb":
		s.resetMongoInsights(w, r, d, al)
		return
	case "rabbitmq", "qdrant", "redpanda":
		httpErr(w, 422, fmt.Errorf("%s insights have no statistics to reset", d.Kind))
		return
	}
	if !d.InsightsOn() {
		httpErr(w, 409, errors.New("query statistics are off for this database"))
		return
	}
	if _, err := s.psql(r.Context(), d, al, "SELECT pg_stat_statements_reset()"); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(204)
}

// stopConnection cancels a connection's query or terminates it
// (POST /api/addons/{name}/connections/{pid}/cancel|terminate); redis: kills
// a client (POST /api/addons/{name}/connections/{client id}/kill); mysql and
// mariadb: KILL QUERY (cancel) or KILL CONNECTION (terminate); mongodb:
// killOp of a client operation (POST .../connections/{opid}/kill).
func (s *Server) stopConnection(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil || pid <= 0 {
		httpErr(w, 400, errors.New("pid: a process ID (redis: a client ID, mongodb: an opid) from the connections list"))
		return
	}
	d, al := s.insightsDB(w, r)
	if d == nil {
		return
	}
	switch d.Kind {
	case "redis", "valkey":
		s.killRedisClient(w, r, d, al, pid)
		return
	case "mysql", "mariadb":
		s.killMyConnection(w, r, d, al, pid)
		return
	case "mongodb":
		s.killMongoOp(w, r, d, al, pid)
		return
	case "rabbitmq", "qdrant", "redpanda":
		httpErr(w, 422, fmt.Errorf("%s connections are not stopped from insights", d.Kind))
		return
	}
	fn := map[string]string{"cancel": "pg_cancel_backend", "terminate": "pg_terminate_backend"}[r.PathValue("action")]
	if fn == "" {
		httpErr(w, 404, errors.New("cancel or terminate"))
		return
	}
	// Only client connections: not postgres's own processes or replication.
	out, err := s.psql(r.Context(), d, al, fmt.Sprintf("SELECT COALESCE((SELECT %s(pid) FROM pg_stat_activity WHERE pid = %d AND backend_type = 'client backend'), false)", fn, pid))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if strings.TrimSpace(out) != "t" {
		httpErr(w, 404, fmt.Errorf("no client connection %d", pid))
		return
	}
	writeJSON(w, map[string]any{"pid": pid, "action": r.PathValue("action")})
}
