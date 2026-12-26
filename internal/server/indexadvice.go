package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// Missing index advice for postgres (GET /api/dbs/{name}/insights/indexes/advice):
// one psql exec explains the heaviest statements of pg_stat_statements
// (a generic plan, never ANALYZE, in a read-only transaction) and reads
// the tables' scan statistics and the existing btree indexes;
// app.AdviseIndexes turns the plans into suggestions. Nothing is created.

// adviceStatements is how many of the heaviest statements are explained.
const adviceStatements = 15

// adviceSetup runs as the platform's superuser: the console's read-only
// role, allowed to read every role's statement texts (pg_read_all_stats,
// as the insights show them to deployers), and the extension once the
// library is loaded (like getInsights).
const adviceSetup = `DO $f$ BEGIN
IF current_setting('shared_preload_libraries') ~ 'pg_stat_statements' THEN CREATE EXTENSION IF NOT EXISTS pg_stat_statements; END IF;
EXECUTE 'GRANT pg_read_all_stats TO ` + consoleRole + `';
END $f$`

// adviceSQL returns the commands run as the console role in a read-only
// session (never the superuser: planning evaluates functions the
// statements call, which any database user may have written); the last
// prints one JSON document. The plans go through a transaction-local
// setting because a DO block prints nothing and a read-only transaction
// creates no table. Only SELECT and WITH: the role may not plan writes.
func adviceSQL() []string {
	return []string{
		`BEGIN TRANSACTION READ ONLY`,
		`DO $f$
DECLARE r record; p json; opts text := 'FORMAT JSON, VERBOSE'; res jsonb := '[]';
BEGIN
  -- the console role may not read shared_preload_libraries: the setup
  -- (as the superuser) creates the extension only once it is loaded
  IF to_regclass('pg_stat_statements') IS NULL THEN
    PERFORM set_config('flotila.advice', 'null', true);
    RETURN;
  END IF;
  IF current_setting('server_version_num')::int >= 160000 THEN opts := opts || ', GENERIC_PLAN'; END IF;
  FOR r IN SELECT queryid::text AS id, min(query) AS query, sum(calls)::bigint AS calls, round(sum(total_exec_time)::numeric, 2) AS total_ms
    FROM pg_stat_statements
    WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
    AND query ~* '^\s*(select|with)\s'
    AND query !~* 'pg_stat_statements|pg_stat_activity|pg_stat_user_|pg_catalog|information_schema'
    GROUP BY queryid ORDER BY sum(total_exec_time) DESC LIMIT ` + fmt.Sprint(adviceStatements) + ` LOOP
    BEGIN
      EXECUTE 'EXPLAIN (' || opts || ') ' || r.query INTO p;
      res := res || jsonb_build_array(jsonb_build_object('id', r.id, 'query', left(r.query, 2000), 'calls', r.calls, 'total_ms', r.total_ms, 'plan', p));
    EXCEPTION WHEN OTHERS THEN
      res := res || jsonb_build_array(jsonb_build_object('id', r.id, 'query', left(r.query, 2000), 'calls', r.calls, 'total_ms', r.total_ms, 'error', SQLERRM));
    END;
  END LOOP;
  PERFORM set_config('flotila.advice', res::text, true);
END $f$`,
		`SELECT json_build_object(
 'statements', current_setting('flotila.advice')::json,
 'version', current_setting('server_version_num')::int,
 'tables', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT st.schemaname AS schema, st.relname AS name,
   GREATEST(st.n_live_tup, c.reltuples::bigint) AS rows,
   COALESCE(st.seq_scan, 0) AS seq_scans, COALESCE(st.seq_tup_read, 0) AS seq_rows, COALESCE(st.idx_scan, 0) AS index_scans
   FROM pg_stat_user_tables st JOIN pg_class c ON c.oid = st.relid ORDER BY st.seq_tup_read DESC NULLS LAST LIMIT 500) x),
 'indexes', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT n.nspname AS schema, t.relname AS "table", ic.relname AS name,
   i.indpred IS NOT NULL AS partial,
   (SELECT json_agg(a.attname ORDER BY k.o) FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(n, o)
     LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.n WHERE k.o <= i.indnkeyatts) AS columns
   FROM pg_index i JOIN pg_class t ON t.oid = i.indrelid JOIN pg_class ic ON ic.oid = i.indexrelid
   JOIN pg_namespace n ON n.oid = t.relnamespace JOIN pg_am am ON am.oid = ic.relam
   WHERE i.indisvalid AND am.amname = 'btree' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
   LIMIT 5000) x)
)`,
		`ROLLBACK`,
	}
}

// indexAdviceView is the answer.
type indexAdviceView struct {
	Kind string `json:"kind"`
	// Statements: pg_stat_statements is loaded; without it only the tables.
	Statements   bool              `json:"statements"`
	GenericPlans bool              `json:"generic_plans"` // postgres 16+: statements with $n are explained
	Explained    int               `json:"explained"`
	Failed       int               `json:"failed"`
	Suggestions  []app.IndexAdvice `json:"suggestions"`
	// Tables: the most rows read by sequential scans (at least
	// app.AdviceMinRows rows), with or without a suggestion.
	Tables []app.AdviceTable `json:"tables"`
}

type adviceAnswer struct {
	app.AdviceInput
	Statements *[]app.AdviceStatement `json:"statements"`
	Version    int                    `json:"version"`
}

// parseAdvice turns psql's answer into the view.
func parseAdvice(out string) (indexAdviceView, error) {
	v := indexAdviceView{Kind: "postgres", Suggestions: []app.IndexAdvice{}, Tables: []app.AdviceTable{}}
	// One document; json_agg puts newlines between elements.
	var a adviceAnswer
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &a); err != nil {
		return v, fmt.Errorf("unexpected answer from psql: %.200s", out)
	}
	v.GenericPlans = a.Version >= 160000
	if a.Statements != nil {
		v.Statements = true
		a.AdviceInput.Statements = *a.Statements
		for _, st := range *a.Statements {
			if st.Error != "" {
				v.Failed++
			} else {
				v.Explained++
			}
		}
	}
	v.Suggestions = app.AdviseIndexes(a.AdviceInput)
	for _, t := range a.Tables {
		if t.Rows >= app.AdviceMinRows && t.SeqRows > 0 {
			v.Tables = append(v.Tables, t)
		}
	}
	sort.SliceStable(v.Tables, func(i, j int) bool { return v.Tables[i].SeqRows > v.Tables[j].SeqRows })
	if len(v.Tables) > 10 {
		v.Tables = v.Tables[:10]
	}
	return v, nil
}

func (s *Server) getIndexAdvice(w http.ResponseWriter, r *http.Request) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return
	}
	if d.Kind != "postgres" {
		httpErr(w, 422, errors.New("index advice is for postgres"))
		return
	}
	if _, err := s.psql(r.Context(), d, al, postgresConsoleRole, adviceSetup); err != nil {
		httpErr(w, 502, fmt.Errorf("read-only role: %w", err))
		return
	}
	cmd := []string{"env", "PGOPTIONS=-c statement_timeout=20000 -c lock_timeout=1000 -c default_transaction_read_only=on",
		"psql", "-X", "-qAt", "-h", "/var/run/postgresql", "-U", consoleRole, "-d", app.EngineDB(d.Kind, d.Name), "-v", "ON_ERROR_STOP=1"}
	for _, q := range adviceSQL() {
		cmd = append(cmd, "-c", q)
	}
	out, err := s.execOutFor(r.Context(), al, d.Kind, cmd, 30*time.Second)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v, err := parseAdvice(out)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}
