package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Missing index advice for postgres (GET /api/addons/{name}/insights/indexes/advice):
// one psql exec explains the heaviest statements of pg_stat_statements
// (a generic plan, never ANALYZE, in a read-only transaction) and reads
// the tables' scan statistics and the existing btree indexes;
// app.AdviseIndexes turns the plans into suggestions. Nothing is created
// here; the project's admin creates one with createAdvisedIndex (below).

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
	if d = s.askedDatabase(w, r, d, al, r.URL.Query().Get("database")); d == nil {
		return
	}
	if _, err := s.psql(r.Context(), d, al, postgresConsoleRole, adviceSetup); err != nil {
		httpErr(w, 502, fmt.Errorf("read-only role: %w", err))
		return
	}
	cmd := []string{"env", "PGAPPNAME=" + pgAppName, "PGOPTIONS=-c statement_timeout=20000 -c lock_timeout=1000 -c default_transaction_read_only=on",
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

// Creating a suggested index (POST /api/addons/{name}/insights/indexes/advice/create,
// the project's admin): the body names the suggestion's schema, table and
// columns; the server checks them against the catalog and runs
// app.CreateIndexSQL (CREATE INDEX CONCURRENTLY IF NOT EXISTS) as the
// superuser, like a write from the SQL console: the session gate, the
// statement in the audit log. Never SQL from the client. The request
// waits up to the console's timeout; a build still running then goes on
// in the database (no statement_timeout, so it is not cancelled half-way).

type createIndexReq struct {
	Schema  string   `json:"schema"`
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
	// Database: one inside the add-on; "": its main one.
	Database string `json:"database"`
}

type createIndexResult struct {
	Statement string `json:"statement"`
	Index     string `json:"index"`
	// Status: created, exists (a valid index of that name was there) or
	// running (still building after the console's timeout).
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	MS      int64  `json:"ms"`
}

// validAdviceIdent: a name postgres could have (1-63 bytes, no NUL).
func validAdviceIdent(s string) bool {
	return s != "" && len(s) <= 63 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (req *createIndexReq) check() error {
	if !validAdviceIdent(req.Schema) || !validAdviceIdent(req.Table) {
		return errors.New("schema and table: names of 1-63 bytes")
	}
	if strings.HasPrefix(req.Schema, "pg_") || req.Schema == "information_schema" {
		return errors.New("schema: not a system schema")
	}
	if len(req.Columns) == 0 || len(req.Columns) > 3 {
		return errors.New("columns: 1 to 3, as the advice suggests")
	}
	seen := map[string]bool{}
	for _, c := range req.Columns {
		if !validAdviceIdent(c) || seen[c] {
			return errors.New("columns: distinct names of 1-63 bytes")
		}
		seen[c] = true
	}
	return nil
}

// createIndexCheckSQL (run with standard_conforming_strings on, so
// pgLit needs no backslash escapes) reads what the catalog says about the table, the
// columns and an index of the name the statement would create.
func createIndexCheckSQL(req createIndexReq, index string) string {
	cols := make([]string, len(req.Columns))
	for i, c := range req.Columns {
		cols[i] = pgLit(c)
	}
	rel := `(SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ` + pgLit(req.Schema) + ` AND c.relname = ` + pgLit(req.Table) + `)`
	return `SELECT json_build_object(
 'kind', (SELECT relkind::text FROM pg_class WHERE oid = ` + rel + `),
 'missing', (SELECT COALESCE(json_agg(x), '[]') FROM unnest(ARRAY[` + strings.Join(cols, ", ") + `]::text[]) x
   WHERE NOT EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = ` + rel + ` AND a.attname = x AND a.attnum > 0 AND NOT a.attisdropped)),
 'index', (SELECT json_build_object('kind', ic.relkind::text, 'valid', i.indisvalid, 'table', t.relname,
     'columns', (SELECT json_agg(a.attname ORDER BY k.o) FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(n, o)
       LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.n WHERE k.o <= i.indnkeyatts))
   FROM pg_class ic JOIN pg_namespace n ON n.oid = ic.relnamespace
   LEFT JOIN pg_index i ON i.indexrelid = ic.oid LEFT JOIN pg_class t ON t.oid = i.indrelid
   WHERE n.nspname = ` + pgLit(req.Schema) + ` AND ic.relname = ` + pgLit(index) + `)
)`
}

type createIndexFound struct {
	Kind    string    `json:"kind"`
	Valid   bool      `json:"valid"`
	Table   string    `json:"table"`
	Columns []*string `json:"columns"` // null for an expression
}

// sameColumns: the index's key columns are cols, in order.
func (f *createIndexFound) sameColumns(cols []string) bool {
	if len(f.Columns) != len(cols) {
		return false
	}
	for i, c := range f.Columns {
		if c == nil || *c != cols[i] {
			return false
		}
	}
	return true
}

type createIndexCheck struct {
	Kind    *string  `json:"kind"`
	Missing []string `json:"missing"`
	// Index: any relation of the index's name in the schema.
	Index *createIndexFound `json:"index"`
}

// judgeCreateIndex says why the statement must not run (status, error),
// or that the index is already there.
func judgeCreateIndex(req createIndexReq, index string, c createIndexCheck) (status int, exists bool, err error) {
	switch {
	case c.Kind == nil:
		return 422, false, fmt.Errorf("table %s.%s not found", req.Schema, req.Table)
	case *c.Kind == "p":
		return 422, false, errors.New("a partitioned table: CREATE INDEX CONCURRENTLY works on each partition, not on the parent; create it from your migrations")
	case *c.Kind != "r" && *c.Kind != "m":
		return 422, false, fmt.Errorf("%s.%s is not a table", req.Schema, req.Table)
	case len(c.Missing) > 0:
		return 422, false, fmt.Errorf("columns not found: %s", strings.Join(c.Missing, ", "))
	case c.Index != nil && c.Index.Kind != "i":
		return 409, false, fmt.Errorf("%s.%s already names another relation, not an index", req.Schema, index)
	case c.Index != nil && c.Index.Table != req.Table:
		return 409, false, fmt.Errorf("an index %s already exists on another table (%s)", index, c.Index.Table)
	case c.Index != nil && !c.Index.sameColumns(req.Columns):
		return 409, false, fmt.Errorf("an index %s already exists on %s with other columns", index, req.Table)
	case c.Index != nil && !c.Index.Valid:
		return 409, false, fmt.Errorf("the index %s exists but is invalid (an earlier build failed or is still running): if no build runs, drop it with DROP INDEX CONCURRENTLY %s.%s and try again",
			index, app.QuoteIdent(req.Schema), app.QuoteIdent(index))
	case c.Index != nil:
		return 0, true, nil
	}
	return 0, false, nil
}

func (s *Server) createAdvisedIndex(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if d.Kind != "postgres" {
		httpErr(w, 422, errors.New("index advice is for postgres"))
		return
	}
	var req createIndexReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := req.check(); err != nil {
		httpErr(w, 422, err)
		return
	}
	var ok bool
	if r, ok = s.gateSession(w, r, "creating an index"); !ok {
		return
	}
	index := app.IndexName(req.Table, req.Columns)
	stmt := app.CreateIndexSQL(req.Schema, req.Table, req.Columns)
	addAuditNote(r, "create index: "+truncate(stmt, consoleAuditMax))
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	if d = s.askedDatabase(w, r, d, al, req.Database); d == nil {
		return
	}
	psqlCmd := func(opts, sql string) []string {
		return []string{"env", "PGOPTIONS=-c standard_conforming_strings=on " + opts, "psql", "-X", "-qAt", "-h", "/var/run/postgresql",
			"-U", app.DBUser, "-d", app.EngineDB(d.Kind, d.Name), "-v", "ON_ERROR_STOP=1", "-c", sql}
	}
	out, _, err := s.consoleExec(r.Context(), al, "postgres", psqlCmd("-c statement_timeout=10000", createIndexCheckSQL(req, index)))
	if err != nil {
		httpErr(w, 502, fmt.Errorf("catalog: %w", err))
		return
	}
	var c createIndexCheck
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &c); err != nil {
		httpErr(w, 502, fmt.Errorf("unexpected answer from psql: %.200s", out))
		return
	}
	code, exists, err := judgeCreateIndex(req, index, c)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	res := createIndexResult{Statement: stmt, Index: index, Status: "created"}
	if exists {
		res.Status = "exists"
		writeJSON(w, res)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), consoleTimeout)
	defer cancel()
	start := time.Now()
	_, _, err = s.consoleExec(ctx, al, "postgres", psqlCmd("-c statement_timeout=0", stmt))
	res.MS = time.Since(start).Milliseconds()
	if err != nil && ctx.Err() != nil && r.Context().Err() == nil {
		res.Status = "running"
		res.Message = fmt.Sprintf("still building after %s: the build goes on in the database; see its connections in the insights, and Check again once it is done", consoleTimeout)
		writeJSONCode(w, http.StatusAccepted, res)
		return
	}
	if err != nil {
		var qe queryError
		if errors.As(err, &qe) {
			httpErr(w, 422, err)
			return
		}
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, res)
}
