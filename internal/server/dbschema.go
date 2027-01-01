package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Schema browser: GET /api/addons/{name}/schema lists a postgres database's
// schemas and its tables and views (mysql, mariadb: the one database's
// tables) with row estimates and sizes, a page at a time and filtered by
// schema and a name substring; GET /api/addons/{name}/schema/table shows one
// table's columns, indexes, foreign keys both ways, checks and a view's
// definition. Read from the catalogs (pg_catalog, information_schema) in
// one exec each, like the insights: nothing in the database changes.
// Names from the request only ever reach the SQL as quoted literals,
// after a check that refuses control characters and backslashes.

const (
	schemaLimitDefault = 200
	schemaLimitMax     = 1000
	schemaNameMax      = 128
	schemaTimeout      = 20 * time.Second
	schemaSep          = "@@flotila-schema@@ "
)

// schemaOverview is GET /api/addons/{name}/schema.
type schemaOverview struct {
	Kind     string `json:"kind"`
	Database string `json:"database"`
	// Schemas: every schema with its counts (mysql, mariadb: the
	// database itself), whatever the filter.
	Schemas []schemaNS `json:"schemas"`
	// Tables: the page of tables and views that match, by schema and name.
	Tables    []schemaTable `json:"tables"`
	Total     int           `json:"total"` // that match
	Offset    int           `json:"offset"`
	Limit     int           `json:"limit"`
	Truncated bool          `json:"truncated"` // more match than this page
	Schema    string        `json:"schema,omitempty"`
	Q         string        `json:"q,omitempty"`
}

type schemaNS struct {
	Name   string `json:"name"`
	Tables int    `json:"tables"`
	Views  int    `json:"views"`
}

type schemaTable struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	// Kind: table, partitioned table, view, materialized view, foreign
	// table, sequence (mariadb).
	Kind    string `json:"kind"`
	Rows    int64  `json:"rows"`  // the planner's estimate; -1: unknown (never analyzed, a view)
	Bytes   int64  `json:"bytes"` // with indexes and TOAST
	Engine  string `json:"engine,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// schemaTableDetail is GET /api/addons/{name}/schema/table.
type schemaTableDetail struct {
	schemaTable
	Columns      []schemaColumn `json:"columns"`
	Indexes      []schemaIndex  `json:"indexes"`
	ForeignKeys  []schemaFK     `json:"foreign_keys"`
	ReferencedBy []schemaFK     `json:"referenced_by"` // foreign keys of other tables to this one
	Checks       []schemaCheck  `json:"checks"`
	Definition   string         `json:"definition,omitempty"` // a view's query
}

type schemaColumn struct {
	Position int     `json:"position"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Nullable bool    `json:"nullable"`
	Default  *string `json:"default"`         // null: none
	Primary  bool    `json:"primary"`         // in the primary key
	Extra    string  `json:"extra,omitempty"` // identity, generated, auto_increment, on update ...
	Comment  string  `json:"comment,omitempty"`
}

type schemaIndex struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"` // names or expressions; mysql: name(prefix length)
	Unique     bool     `json:"unique"`
	Primary    bool     `json:"primary"`
	Method     string   `json:"method"`               // btree, hash, gin ...; BTREE, FULLTEXT ...
	Where      string   `json:"where,omitempty"`      // a partial index's predicate
	Definition string   `json:"definition,omitempty"` // postgres: CREATE INDEX ...
	Bytes      int64    `json:"bytes,omitempty"`      // postgres
	Valid      *bool    `json:"valid,omitempty"`      // postgres: false while a concurrent build failed
}

// schemaFK: on foreign_keys Schema/Table are empty (this table); on
// referenced_by they name the table that refers to this one, Columns are
// its columns and RefColumns this table's.
type schemaFK struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema,omitempty"`
	Table      string   `json:"table,omitempty"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"ref_schema"`
	RefTable   string   `json:"ref_table"`
	RefColumns []string `json:"ref_columns"`
	OnUpdate   string   `json:"on_update"`
	OnDelete   string   `json:"on_delete"`
}

type schemaCheck struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

// schemaParam reads a name or filter from the query: at most 128 bytes
// of UTF-8 without control characters or backslashes, so a quoted
// literal of it cannot be escaped in either engine.
func schemaParam(r *http.Request, key string) (string, error) {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if len(v) > schemaNameMax || !utf8.ValidString(v) || strings.ContainsFunc(v, func(c rune) bool { return unicode.IsControl(c) || c == '\\' }) {
		return "", fmt.Errorf("%s: at most %d bytes, without control characters or backslashes", key, schemaNameMax)
	}
	return v, nil
}

// schemaPage reads limit (1-1000, default 200) and offset.
func schemaPage(r *http.Request) (limit, offset int, err error) {
	limit = schemaLimitDefault
	if s := r.URL.Query().Get("limit"); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 || limit > schemaLimitMax {
			return 0, 0, fmt.Errorf("limit: 1-%d", schemaLimitMax)
		}
	}
	if s := r.URL.Query().Get("offset"); s != "" {
		if offset, err = strconv.Atoi(s); err != nil || offset < 0 || offset > 1<<20 {
			return 0, 0, errors.New("offset: a number from 0")
		}
	}
	return limit, offset, nil
}

// schemaDB is insightsDB for the engines with a schema browser.
func (s *Server) schemaDB(w http.ResponseWriter, r *http.Request) (*app.Database, *api.Allocation) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return nil, nil
	}
	switch d.Kind {
	case "postgres", "mysql", "mariadb":
		in, code, err := s.inDatabase(r.Context(), d, al, r.URL.Query().Get("database"))
		if err != nil {
			httpErr(w, code, err)
			return nil, nil
		}
		return in, al
	}
	httpErr(w, 422, fmt.Errorf("the schema browser is for postgres, mysql and mariadb, not %s", d.Kind))
	return nil, nil
}

func (s *Server) getDBSchema(w http.ResponseWriter, r *http.Request) {
	schema, err := schemaParam(r, "schema")
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	q, err := schemaParam(r, "q")
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	limit, offset, err := schemaPage(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	d, al := s.schemaDB(w, r)
	if d == nil {
		return
	}
	var v *schemaOverview
	if d.Kind == "postgres" {
		var out string
		out, err = s.schemaPsql(r.Context(), d, al, pgSchemaOverviewSQL(schema, q, limit, offset))
		if err == nil {
			v = &schemaOverview{}
			if err = json.Unmarshal([]byte(strings.TrimSpace(out)), v); err != nil {
				err = fmt.Errorf("unexpected answer from psql: %.200s", out)
			}
		}
	} else {
		db := app.EngineDB(d.Kind, d.Name)
		var out string
		out, err = s.myRoot(r.Context(), d, al, schemaTimeout, mySchemaOverviewSQL(d.Kind, db, schema, q, limit, offset))
		if err == nil {
			v, err = parseMySchemaOverview(out, db)
		}
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v.Kind, v.Limit, v.Offset, v.Schema, v.Q = d.Kind, limit, offset, schema, q
	v.Truncated = offset+len(v.Tables) < v.Total
	writeJSON(w, v)
}

func (s *Server) getDBSchemaTable(w http.ResponseWriter, r *http.Request) {
	schema, err := schemaParam(r, "schema")
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	name, err := schemaParam(r, "name")
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if name == "" {
		httpErr(w, 400, errors.New("name: the table's name"))
		return
	}
	d, al := s.schemaDB(w, r)
	if d == nil {
		return
	}
	var v *schemaTableDetail
	if d.Kind == "postgres" {
		if schema == "" {
			schema = "public"
		}
		var out string
		out, err = s.schemaPsql(r.Context(), d, al, pgSchemaTableSQL(schema, name))
		if err == nil && strings.TrimSpace(out) != "" {
			v = &schemaTableDetail{}
			if err = json.Unmarshal([]byte(strings.TrimSpace(out)), v); err != nil {
				err = fmt.Errorf("unexpected answer from psql: %.200s", out)
			}
		}
	} else {
		db := app.EngineDB(d.Kind, d.Name)
		if schema == "" || schema == db {
			var out string
			out, err = s.myRoot(r.Context(), d, al, schemaTimeout, mySchemaTableSQL(d.Kind, db, name))
			if err == nil {
				v, err = parseMySchemaTable(out, d.Kind, db, name)
			}
		}
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if v == nil {
		httpErr(w, 404, fmt.Errorf("no table or view %q", name))
		return
	}
	writeJSON(w, v)
}

// schemaPsql runs one catalog query as the platform's superuser in a
// read-only transaction with a statement timeout.
func (s *Server) schemaPsql(ctx context.Context, d *app.Database, al *api.Allocation, sql string) (string, error) {
	opts := fmt.Sprintf("-c statement_timeout=%d -c default_transaction_read_only=on "+pgUntracked, (schemaTimeout - 5*time.Second).Milliseconds())
	cmd := []string{"env", "PGOPTIONS=" + opts, "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", app.EngineDB(d.Kind, d.Name),
		"-qAt", "-v", "ON_ERROR_STOP=1", "-c", sql}
	out, err := s.execOutFor(ctx, al, d.Kind, cmd, schemaTimeout)
	if err != nil {
		return "", fmt.Errorf("psql: %s", truncate(err.Error(), 500))
	}
	return out, nil
}

// pgLit is a postgres string literal (standard_conforming_strings is on
// since 9.1; backslashes are refused by schemaParam anyway).
func pgLit(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

// pgUserNS leaves out postgres's own schemas.
const pgUserNS = `n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast|temp_|toast_temp_)'`

const pgRelKind = `CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view'
  WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' END`

// pgRelRows and pgRelBytes: an estimate (reltuples is -1 before the first
// ANALYZE from 14 on, 0 before; the live rows counted since then stand in) and the size with indexes and TOAST; a
// partitioned table's are its partitions'.
const pgRelRows = `CASE WHEN c.relkind IN ('r', 'm', 'f') THEN CASE WHEN c.reltuples < 0 AND pg_stat_get_live_tuples(c.oid) > 0 THEN pg_stat_get_live_tuples(c.oid) ELSE GREATEST(c.reltuples, -1)::bigint END
  WHEN c.relkind = 'p' THEN COALESCE((SELECT sum(GREATEST(pc.reltuples, 0))::bigint FROM pg_partition_tree(c.oid) pt JOIN pg_class pc ON pc.oid = pt.relid WHERE pt.isleaf), -1)
  ELSE -1 END`

const pgRelBytes = `CASE WHEN c.relkind IN ('r', 'm') THEN pg_total_relation_size(c.oid)
  WHEN c.relkind = 'p' THEN COALESCE((SELECT sum(pg_total_relation_size(pt.relid))::bigint FROM pg_partition_tree(c.oid) pt WHERE pt.isleaf), 0)
  ELSE 0 END`

// pgSchemaOverviewSQL lists the schemas and a page of the relations that
// match (sizes only for the page). Partitions are left out of the list:
// their partitioned table stands for them; so are those of an extension.
func pgSchemaOverviewSQL(schema, q string, limit, offset int) string {
	filter := "true"
	if schema != "" {
		filter = "n.nspname = " + pgLit(schema)
	}
	if q != "" {
		filter += " AND strpos(lower(c.relname), lower(" + pgLit(q) + ")) > 0"
	}
	return `WITH rel AS (SELECT c.oid, n.nspname, c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND ` + pgUserNS + `
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')),
hit AS (SELECT rel.* FROM rel JOIN pg_class c ON c.oid = rel.oid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE ` + filter + `)
SELECT json_build_object(
 'database', current_database(),
 'schemas', (SELECT COALESCE(json_agg(x ORDER BY x.name), '[]') FROM (SELECT n.nspname AS name,
   count(r.oid) FILTER (WHERE r.relkind IN ('r', 'p', 'f')) AS tables, count(r.oid) FILTER (WHERE r.relkind IN ('v', 'm')) AS views
   FROM pg_namespace n LEFT JOIN rel r ON r.nspname = n.nspname WHERE ` + pgUserNS + ` GROUP BY n.nspname) x),
 'total', (SELECT count(*) FROM hit),
 'tables', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT h.nspname AS schema, h.relname AS name, ` + pgRelKind + ` AS kind,
   ` + pgRelRows + ` AS rows, ` + pgRelBytes + ` AS bytes, COALESCE(obj_description(c.oid, 'pg_class'), '') AS comment
   FROM (SELECT * FROM hit ORDER BY nspname, relname LIMIT ` + strconv.Itoa(limit) + ` OFFSET ` + strconv.Itoa(offset) + `) h
   JOIN pg_class c ON c.oid = h.oid ORDER BY h.nspname, h.relname) x)
)`
}

// pgColumnList is the names of a constraint's columns in order.
func pgColumnList(rel, keys string) string {
	return `(SELECT COALESCE(json_agg(a.attname ORDER BY k.i), '[]') FROM unnest(` + keys + `) WITH ORDINALITY k(n, i)
    JOIN pg_attribute a ON a.attrelid = ` + rel + ` AND a.attnum = k.n)`
}

const pgFKAction = `CASE %s WHEN 'a' THEN 'NO ACTION' WHEN 'r' THEN 'RESTRICT' WHEN 'c' THEN 'CASCADE' WHEN 'n' THEN 'SET NULL' WHEN 'd' THEN 'SET DEFAULT' END`

// pgSchemaTableSQL describes one relation; no row when there is none.
// Foreign keys inherited by partitions (conparentid) are left out.
func pgSchemaTableSQL(schema, name string) string {
	onUpd, onDel := fmt.Sprintf(pgFKAction, "co.confupdtype"), fmt.Sprintf(pgFKAction, "co.confdeltype")
	return `SELECT json_build_object(
 'schema', n.nspname, 'name', c.relname, 'kind', ` + pgRelKind + `,
 'rows', ` + pgRelRows + `, 'bytes', ` + pgRelBytes + `, 'comment', COALESCE(obj_description(c.oid, 'pg_class'), ''),
 'columns', (SELECT COALESCE(json_agg(x ORDER BY x.position), '[]') FROM (SELECT a.attnum AS position, a.attname AS name,
   format_type(a.atttypid, a.atttypmod) AS type, NOT a.attnotnull AS nullable,
   CASE WHEN a.attgenerated = '' THEN pg_get_expr(d.adbin, d.adrelid) END AS "default",
   EXISTS (SELECT FROM pg_index i WHERE i.indrelid = c.oid AND i.indisprimary AND a.attnum = ANY (i.indkey)) AS "primary",
   CASE WHEN a.attidentity = 'a' THEN 'identity always' WHEN a.attidentity = 'd' THEN 'identity by default'
     WHEN a.attgenerated = 's' THEN 'generated: ' || pg_get_expr(d.adbin, d.adrelid) ELSE '' END AS extra,
   COALESCE(col_description(c.oid, a.attnum), '') AS comment
   FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
   WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped) x),
 'indexes', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT ic.relname AS name,
   (SELECT json_agg(pg_get_indexdef(i.indexrelid, k, true) ORDER BY k) FROM generate_series(1, i.indnkeyatts) k) AS columns,
   i.indisunique AS "unique", i.indisprimary AS "primary", am.amname AS method, COALESCE(pg_get_expr(i.indpred, i.indrelid, true), '') AS "where",
   pg_get_indexdef(i.indexrelid) AS definition, pg_relation_size(i.indexrelid) AS bytes, i.indisvalid AS valid
   FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
   WHERE i.indrelid = c.oid ORDER BY i.indisprimary DESC, ic.relname LIMIT 500) x),
 'foreign_keys', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT co.conname AS name, ` + pgColumnList("co.conrelid", "co.conkey") + ` AS columns,
   rn.nspname AS ref_schema, rc.relname AS ref_table, ` + pgColumnList("co.confrelid", "co.confkey") + ` AS ref_columns,
   ` + onUpd + ` AS on_update, ` + onDel + ` AS on_delete
   FROM pg_constraint co JOIN pg_class rc ON rc.oid = co.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
   WHERE co.conrelid = c.oid AND co.contype = 'f' AND co.conparentid = 0 ORDER BY co.conname LIMIT 500) x),
 'referenced_by', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT co.conname AS name, sn.nspname AS schema, sc.relname AS "table",
   ` + pgColumnList("co.conrelid", "co.conkey") + ` AS columns, n.nspname AS ref_schema, c.relname AS ref_table,
   ` + pgColumnList("co.confrelid", "co.confkey") + ` AS ref_columns, ` + onUpd + ` AS on_update, ` + onDel + ` AS on_delete
   FROM pg_constraint co JOIN pg_class sc ON sc.oid = co.conrelid JOIN pg_namespace sn ON sn.oid = sc.relnamespace
   WHERE co.confrelid = c.oid AND co.contype = 'f' AND co.conparentid = 0 AND NOT sc.relispartition ORDER BY sn.nspname, sc.relname, co.conname LIMIT 500) x),
 'checks', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT co.conname AS name, pg_get_constraintdef(co.oid, true) AS definition
   FROM pg_constraint co WHERE co.conrelid = c.oid AND co.contype IN ('c', 'x') ORDER BY co.conname LIMIT 500) x),
 'definition', CASE WHEN c.relkind IN ('v', 'm') THEN pg_get_viewdef(c.oid, true) END
) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = ` + pgLit(schema) + ` AND c.relname = ` + pgLit(name) + ` AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`
}

// mySchemaOverviewSQL: the database's counts, how many tables match and
// a page of them, each result after a marker row (mysql -N -B).
func mySchemaOverviewSQL(kind, db, schema, q string, limit, offset int) string {
	var b strings.Builder
	if kind == "mysql" { // table sizes are cached for a day by default
		b.WriteString("SET SESSION information_schema_stats_expiry = 0;\n")
	}
	section := func(name, sql string) { fmt.Fprintf(&b, "SELECT '%s%s';\n%s;\n", schemaSep, name, sql) }
	where := "TABLE_SCHEMA = " + myQuote(db)
	match := where
	if schema != "" && schema != db {
		match += " AND FALSE" // the database is the only schema
	}
	if q != "" {
		match += " AND LOCATE(LOWER(" + myQuote(q) + "), LOWER(TABLE_NAME)) > 0"
	}
	section("counts", "SELECT IFNULL(SUM(TABLE_TYPE <> 'VIEW'), 0), IFNULL(SUM(TABLE_TYPE = 'VIEW'), 0) FROM information_schema.TABLES WHERE "+where)
	section("total", "SELECT COUNT(*) FROM information_schema.TABLES WHERE "+match)
	section("tables", `SELECT TABLE_NAME, TABLE_TYPE, IFNULL(ENGINE, ''), IFNULL(TABLE_ROWS, -1), IFNULL(DATA_LENGTH, 0) + IFNULL(INDEX_LENGTH, 0),
 IFNULL(TABLE_COMMENT, '') FROM information_schema.TABLES WHERE `+match+` ORDER BY TABLE_NAME LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(offset))
	return b.String()
}

// mySections splits mysql -N -B output into the result sets after the
// marker rows (SELECT '<sep>name'), fields unescaped.
func mySections(out, sep string) map[string][][]string {
	sections := map[string][][]string{}
	cur := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if name, ok := strings.CutPrefix(l, sep); ok {
			cur = name
			sections[cur] = [][]string{}
			continue
		}
		if cur == "" || l == "" {
			continue
		}
		f := strings.Split(l, "\t")
		for i := range f {
			f[i] = mySQLUnescape.Replace(f[i])
		}
		sections[cur] = append(sections[cur], f)
	}
	return sections
}

func myTableKind(t string) string {
	switch t {
	case "VIEW", "SYSTEM VIEW":
		return "view"
	case "SEQUENCE":
		return "sequence"
	}
	return "table"
}

func parseMySchemaOverview(out, db string) (*schemaOverview, error) {
	sec := mySections(out, schemaSep)
	counts, total := sec["counts"], sec["total"]
	if len(counts) == 0 || len(counts[0]) < 2 || len(total) == 0 {
		return nil, fmt.Errorf("unexpected answer from the client: %.300s", strings.TrimSpace(out))
	}
	num := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	v := &schemaOverview{Database: db, Tables: []schemaTable{},
		Schemas: []schemaNS{{Name: db, Tables: int(num(counts[0][0])), Views: int(num(counts[0][1]))}}}
	v.Total = int(num(total[0][0]))
	for _, r := range sec["tables"] {
		if len(r) < 6 {
			continue
		}
		t := schemaTable{Schema: db, Name: r[0], Kind: myTableKind(r[1]), Engine: r[2], Rows: num(r[3]), Bytes: num(r[4]), Comment: r[5]}
		if t.Kind == "view" {
			t.Rows = -1
		}
		v.Tables = append(v.Tables, t)
	}
	return v, nil
}

// mySchemaTableSQL describes one table or view of the database.
func mySchemaTableSQL(kind, db, name string) string {
	var b strings.Builder
	if kind == "mysql" {
		b.WriteString("SET SESSION information_schema_stats_expiry = 0;\n")
	}
	section := func(name, sql string) { fmt.Fprintf(&b, "SELECT '%s%s';\n%s;\n", schemaSep, name, sql) }
	at := "TABLE_SCHEMA = " + myQuote(db) + " AND TABLE_NAME = " + myQuote(name)
	section("table", `SELECT TABLE_TYPE, IFNULL(ENGINE, ''), IFNULL(TABLE_ROWS, -1), IFNULL(DATA_LENGTH, 0) + IFNULL(INDEX_LENGTH, 0), IFNULL(TABLE_COMMENT, '')
 FROM information_schema.TABLES WHERE `+at)
	section("columns", `SELECT ORDINAL_POSITION, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT IS NULL, IFNULL(COLUMN_DEFAULT, ''), COLUMN_KEY,
 IFNULL(EXTRA, ''), IFNULL(COLUMN_COMMENT, '') FROM information_schema.COLUMNS WHERE `+at+` ORDER BY ORDINAL_POSITION`)
	// An empty first field: the table, as myIndexes reads the rows.
	section("indexes", `SELECT '', INDEX_NAME, NON_UNIQUE, INDEX_TYPE, SEQ_IN_INDEX,
 IFNULL(CONCAT(COLUMN_NAME, IFNULL(CONCAT('(', SUB_PART, ')'), '')), '(expression)')
 FROM information_schema.STATISTICS WHERE `+at+` ORDER BY INDEX_NAME = 'PRIMARY' DESC, INDEX_NAME, SEQ_IN_INDEX LIMIT 5000`)
	fk := func(where, order string) string {
		return `SELECT k.CONSTRAINT_NAME, k.TABLE_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME,
 r.UPDATE_RULE, r.DELETE_RULE FROM information_schema.KEY_COLUMN_USAGE k JOIN information_schema.REFERENTIAL_CONSTRAINTS r
 ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME
 WHERE ` + where + ` ORDER BY ` + order + ` LIMIT 5000`
	}
	section("fks", fk("k.TABLE_SCHEMA = "+myQuote(db)+" AND k.TABLE_NAME = "+myQuote(name)+" AND k.REFERENCED_TABLE_NAME IS NOT NULL",
		"k.CONSTRAINT_NAME, k.ORDINAL_POSITION"))
	section("refs", fk("k.REFERENCED_TABLE_SCHEMA = "+myQuote(db)+" AND k.REFERENCED_TABLE_NAME = "+myQuote(name),
		"k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION"))
	// Check constraints: MySQL 8.0.16 and MariaDB 10.2 on. MariaDB names
	// them per table, so its join also matches the table.
	sameTable := ""
	if kind == "mariadb" {
		sameTable = " AND c.TABLE_NAME = t.TABLE_NAME"
	}
	section("checks", `SELECT c.CONSTRAINT_NAME, c.CHECK_CLAUSE FROM information_schema.TABLE_CONSTRAINTS t
 JOIN information_schema.CHECK_CONSTRAINTS c ON c.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = t.CONSTRAINT_NAME`+sameTable+`
 WHERE t.TABLE_SCHEMA = `+myQuote(db)+` AND t.TABLE_NAME = `+myQuote(name)+` AND t.CONSTRAINT_TYPE = 'CHECK' ORDER BY c.CONSTRAINT_NAME`)
	section("view", "SELECT VIEW_DEFINITION FROM information_schema.VIEWS WHERE "+at)
	return b.String()
}

// parseMySchemaTable reads mySchemaTableSQL's output; nil without the table.
func parseMySchemaTable(out, kind, db, name string) (*schemaTableDetail, error) {
	sec := mySections(out, schemaSep)
	if _, ok := sec["view"]; !ok {
		return nil, fmt.Errorf("unexpected answer from the client: %.300s", strings.TrimSpace(out))
	}
	tb := sec["table"]
	if len(tb) == 0 || len(tb[0]) < 5 {
		return nil, nil
	}
	num := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	v := &schemaTableDetail{schemaTable: schemaTable{Schema: db, Name: name, Kind: myTableKind(tb[0][0]), Engine: tb[0][1],
		Rows: num(tb[0][2]), Bytes: num(tb[0][3]), Comment: tb[0][4]},
		Columns: []schemaColumn{}, Indexes: []schemaIndex{}, ForeignKeys: []schemaFK{}, ReferencedBy: []schemaFK{}, Checks: []schemaCheck{}}
	if v.Kind == "view" {
		v.Rows = -1
	}
	for _, r := range sec["columns"] {
		if len(r) < 9 {
			continue
		}
		c := schemaColumn{Position: int(num(r[0])), Name: r[1], Type: r[2], Nullable: r[3] == "YES", Primary: r[6] == "PRI", Comment: r[8]}
		// MariaDB writes a missing default as NULL (and quotes strings).
		if r[4] == "0" && !(kind == "mariadb" && r[5] == "NULL") {
			def := r[5]
			c.Default = &def
		}
		// MySQL's DEFAULT_GENERATED only says the default is an expression.
		extra := slices.DeleteFunc(strings.Fields(r[7]), func(x string) bool { return x == "DEFAULT_GENERATED" })
		c.Extra = strings.Join(extra, " ")
		v.Columns = append(v.Columns, c)
	}
	for _, i := range myIndexes(sec["indexes"]) {
		v.Indexes = append(v.Indexes, schemaIndex{Name: i.name, Columns: i.cols, Unique: i.unique, Primary: i.name == "PRIMARY", Method: i.kind})
	}
	fks := func(rows [][]string, other bool) []schemaFK {
		out := []schemaFK{}
		for _, r := range rows {
			if len(r) < 8 {
				continue
			}
			if n := len(out); n == 0 || out[n-1].Name != r[0] || out[n-1].Table != tableIf(other, r[1]) {
				f := schemaFK{Name: r[0], RefSchema: r[3], RefTable: r[4], OnUpdate: r[6], OnDelete: r[7]}
				if other {
					f.Schema, f.Table = db, r[1]
				}
				out = append(out, f)
			}
			f := &out[len(out)-1]
			f.Columns = append(f.Columns, r[2])
			f.RefColumns = append(f.RefColumns, r[5])
		}
		return out
	}
	v.ForeignKeys, v.ReferencedBy = fks(sec["fks"], false), fks(sec["refs"], true)
	for _, r := range sec["checks"] {
		if len(r) >= 2 {
			v.Checks = append(v.Checks, schemaCheck{Name: r[0], Definition: r[1]})
		}
	}
	if vw := sec["view"]; len(vw) > 0 && len(vw[0]) > 0 {
		v.Definition = vw[0][0]
	}
	return v, nil
}

func tableIf(ok bool, t string) string {
	if ok {
		return t
	}
	return ""
}
