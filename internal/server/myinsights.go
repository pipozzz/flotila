package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// MySQL and MariaDB insights: statement statistics from performance_schema
// digests, table sizes, unused indexes (performance_schema's index usage),
// redundant indexes (information_schema.STATISTICS, worked out here so
// MySQL and MariaDB answer the same without the sys schema) and the
// connections (PROCESSLIST, killed by an admin). Read with the mysql or
// mariadb client as root through exec in the primary's task, like the
// postgres insights. performance_schema is on by default in MySQL and off
// in MariaDB; the database's insights setting changes that
// (Database.MyArgs). Without it, tables and connections are still shown.

const (
	myInsightsSep  = "@@flotila-insights@@ "
	myStatementTop = 20
)

// myInsightsView is GET /api/dbs/{name}/insights for mysql and mariadb.
type myInsightsView struct {
	Kind string `json:"kind"` // mysql or mariadb
	// Enabled: the database's setting; PerformanceSchema: the running
	// server has it (the setting applies after a restart); Statements:
	// statement digests are collected.
	Enabled           bool           `json:"enabled"`
	PerformanceSchema bool           `json:"performance_schema"`
	Statements        bool           `json:"statements"`
	Data              myInsightsData `json:"data"`
}

type myInsightsData struct {
	Version  string        `json:"version"`
	Slowest  []myStatement `json:"slowest"`  // by mean time
	Frequent []myStatement `json:"frequent"` // by calls
	Heaviest []myStatement `json:"heaviest"` // by total time
	Tables   []myTable     `json:"tables"`
	// Unused: never used since the server started (null without
	// performance_schema); primary keys and unique indexes left out.
	Unused      []myIndex      `json:"unused_indexes"`
	Redundant   []myRedundant  `json:"redundant_indexes"`
	Connections []myConnection `json:"connections"`
	// StatsSince: the oldest digest's first sighting (after a reset or a
	// restart the statistics start over).
	StatsSince *time.Time `json:"stats_since,omitempty"`
}

type myStatement struct {
	ID           string     `json:"id"` // the digest
	Query        string     `json:"query"`
	Calls        int64      `json:"calls"`
	TotalMS      float64    `json:"total_ms"`
	MeanMS       float64    `json:"mean_ms"`
	Rows         int64      `json:"rows"` // sent
	RowsExamined int64      `json:"rows_examined"`
	Errors       int64      `json:"errors"`
	LastSeen     *time.Time `json:"last_seen,omitempty"`
}

type myTable struct {
	Name       string `json:"name"`
	Engine     string `json:"engine"`
	Rows       int64  `json:"rows"` // the engine's estimate
	TableBytes int64  `json:"table_bytes"`
	IndexBytes int64  `json:"index_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

type myIndex struct {
	Table   string   `json:"table"`
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
}

// myRedundant: Index is covered by Covered (its columns are a left prefix
// of the other's, or the same columns twice).
type myRedundant struct {
	Table   string   `json:"table"`
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	By      string   `json:"by"`
	ByCols  []string `json:"by_columns"`
	Drop    string   `json:"drop"` // the statement that removes it
}

type myConnection struct {
	ID       int64  `json:"pid"` // the name the connection routes use
	User     string `json:"user"`
	Client   string `json:"client,omitempty"` // host:port
	Database string `json:"database,omitempty"`
	Command  string `json:"command"` // Query, Sleep, ...
	TimeS    int64  `json:"time_s"`  // in this command
	State    string `json:"state,omitempty"`
	Query    string `json:"query,omitempty"`
}

// myQuote is a string literal for MySQL and MariaDB.
func myQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(s) + "'"
}

// myClientFilter leaves out the server's own threads and this session.
const myClientFilter = `ID <> CONNECTION_ID() AND COMMAND NOT IN ('Daemon', 'Binlog Dump', 'Binlog Dump GTID') AND USER NOT IN ('system user', 'event_scheduler')`

// myInsightsSQL is one batch of statements, each result set after a
// marker row (SELECT '<sep>name'). Without a default database the batch's
// own statements are not counted for the database's digests.
func myInsightsSQL(kind, db string) string {
	q := myQuote(db)
	var b strings.Builder
	if kind == "mysql" { // table sizes are cached for a day by default
		b.WriteString("SET SESSION information_schema_stats_expiry = 0;\n")
	}
	section := func(name, sql string) {
		fmt.Fprintf(&b, "SELECT '%s%s';\n%s;\n", myInsightsSep, name, sql)
	}
	section("server", `SELECT VERSION(), @@performance_schema,
 IFNULL((SELECT ENABLED FROM performance_schema.setup_consumers WHERE NAME = 'statements_digest'), 'NO'),
 IFNULL((SELECT UNIX_TIMESTAMP(MIN(FIRST_SEEN)) FROM performance_schema.events_statements_summary_by_digest), 0)`)
	digests := func(order string) string {
		return `SELECT DIGEST, REPLACE(LEFT(IFNULL(DIGEST_TEXT, ''), 2000), '\n', ' '), COUNT_STAR,
 ROUND(SUM_TIMER_WAIT / 1000000000, 3), ROUND(AVG_TIMER_WAIT / 1000000000, 3),
 SUM_ROWS_SENT, SUM_ROWS_EXAMINED, SUM_ERRORS, IFNULL(UNIX_TIMESTAMP(LAST_SEEN), 0)
 FROM performance_schema.events_statements_summary_by_digest
 WHERE SCHEMA_NAME = ` + q + ` AND DIGEST IS NOT NULL ORDER BY ` + order + ` DESC LIMIT ` + strconv.Itoa(myStatementTop)
	}
	section("slowest", digests("AVG_TIMER_WAIT"))
	section("frequent", digests("COUNT_STAR"))
	section("heaviest", digests("SUM_TIMER_WAIT"))
	section("tables", `SELECT TABLE_NAME, IFNULL(ENGINE, ''), IFNULL(TABLE_ROWS, 0), IFNULL(DATA_LENGTH, 0), IFNULL(INDEX_LENGTH, 0)
 FROM information_schema.TABLES WHERE TABLE_SCHEMA = `+q+` AND TABLE_TYPE = 'BASE TABLE'
 ORDER BY IFNULL(DATA_LENGTH, 0) + IFNULL(INDEX_LENGTH, 0) DESC LIMIT 50`)
	section("indexes", `SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE, SEQ_IN_INDEX,
 IFNULL(CONCAT(COLUMN_NAME, IFNULL(CONCAT('(', SUB_PART, ')'), '')), '')
 FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = `+q+` ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX LIMIT 5000`)
	section("usage", `SELECT OBJECT_NAME, INDEX_NAME, COUNT_STAR FROM performance_schema.table_io_waits_summary_by_index_usage
 WHERE OBJECT_SCHEMA = `+q+` AND INDEX_NAME IS NOT NULL LIMIT 5000`)
	section("connections", `SELECT ID, USER, IFNULL(HOST, ''), IFNULL(DB, ''), COMMAND, IFNULL(TIME, 0), IFNULL(STATE, ''), LEFT(IFNULL(INFO, ''), 2000)
 FROM information_schema.PROCESSLIST WHERE `+myClientFilter+` ORDER BY TIME DESC LIMIT 200`)
	return b.String()
}

// mySQLUnescape undoes the mysql client's batch-mode escaping.
var mySQLUnescape = strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\\`, `\`, `\0`, "\x00")

// parseMyInsights reads the output of myInsightsSQL (mysql -N -B).
func parseMyInsights(out string) (*myInsightsView, error) {
	sections := map[string][][]string{}
	cur := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if name, ok := strings.CutPrefix(l, myInsightsSep); ok {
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
	srv := sections["server"]
	if len(srv) == 0 || len(srv[0]) < 4 {
		return nil, fmt.Errorf("unexpected answer from the client: %.300s", strings.TrimSpace(out))
	}
	num := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	flt := func(s string) float64 { n, _ := strconv.ParseFloat(s, 64); return n }
	when := func(s string) *time.Time {
		if f := flt(s); f > 0 {
			t := time.Unix(int64(f), 0).UTC()
			return &t
		}
		return nil
	}
	v := &myInsightsView{PerformanceSchema: srv[0][1] == "1"}
	v.Statements = v.PerformanceSchema && strings.EqualFold(srv[0][2], "YES")
	v.Data.Version = srv[0][0]
	if v.Statements {
		v.Data.StatsSince = when(srv[0][3])
		stmts := func(name string) []myStatement {
			out := []myStatement{}
			for _, r := range sections[name] {
				if len(r) < 9 {
					continue
				}
				out = append(out, myStatement{ID: r[0], Query: r[1], Calls: num(r[2]), TotalMS: flt(r[3]), MeanMS: flt(r[4]),
					Rows: num(r[5]), RowsExamined: num(r[6]), Errors: num(r[7]), LastSeen: when(r[8])})
			}
			return out
		}
		v.Data.Slowest, v.Data.Frequent, v.Data.Heaviest = stmts("slowest"), stmts("frequent"), stmts("heaviest")
	}
	v.Data.Tables = []myTable{}
	for _, r := range sections["tables"] {
		if len(r) < 5 {
			continue
		}
		t := myTable{Name: r[0], Engine: r[1], Rows: num(r[2]), TableBytes: num(r[3]), IndexBytes: num(r[4])}
		t.TotalBytes = t.TableBytes + t.IndexBytes
		v.Data.Tables = append(v.Data.Tables, t)
	}
	idx := myIndexes(sections["indexes"])
	v.Data.Redundant = myRedundantIndexes(idx)
	if v.PerformanceSchema {
		v.Data.Unused = myUnusedIndexes(idx, sections["usage"])
	}
	v.Data.Connections = []myConnection{}
	for _, r := range sections["connections"] {
		if len(r) < 8 {
			continue
		}
		v.Data.Connections = append(v.Data.Connections, myConnection{ID: num(r[0]), User: r[1], Client: r[2], Database: r[3],
			Command: r[4], TimeS: num(r[5]), State: r[6], Query: r[7]})
	}
	return v, nil
}

// myIndexDef is one index of a table from information_schema.STATISTICS.
type myIndexDef struct {
	table, name, kind string
	unique            bool
	cols              []string // name or name(prefix length); "" for an expression
}

// myIndexes groups STATISTICS rows (ordered by table, index, position).
func myIndexes(rows [][]string) []*myIndexDef {
	var out []*myIndexDef
	var last *myIndexDef
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		if last == nil || last.table != r[0] || last.name != r[1] {
			last = &myIndexDef{table: r[0], name: r[1], unique: r[2] == "0", kind: r[3]}
			out = append(out, last)
		}
		last.cols = append(last.cols, r[5])
	}
	return out
}

// myUnusedIndexes are the non-unique indexes performance_schema saw
// without a single read or write since the server started (like the sys
// schema's schema_unused_indexes).
func myUnusedIndexes(idx []*myIndexDef, usage [][]string) []myIndex {
	used := map[[2]string]int64{}
	for _, r := range usage {
		if len(r) >= 3 {
			n, _ := strconv.ParseInt(r[2], 10, 64)
			used[[2]string{r[0], r[1]}] = n
		}
	}
	out := []myIndex{}
	for _, i := range idx {
		n, seen := used[[2]string{i.table, i.name}]
		if i.unique || i.name == "PRIMARY" || !seen || n > 0 {
			continue
		}
		out = append(out, myIndex{Table: i.table, Name: i.name, Columns: i.cols})
	}
	return out
}

// myRedundantIndexes finds B-tree indexes whose columns are a left prefix
// of another index's on the same table (a non-unique one only: a unique
// prefix enforces a constraint the longer index does not), or the same
// columns as another (the non-unique one goes, or of two alike the later
// name). Expression and fulltext/spatial indexes are left out.
func myRedundantIndexes(idx []*myIndexDef) []myRedundant {
	ok := func(i *myIndexDef) bool { return i.kind == "BTREE" && !slices.Contains(i.cols, "") }
	prefix := func(a, b []string) bool { // a is a left prefix of b (or equal)
		if len(a) > len(b) {
			return false
		}
		for k := range a {
			if a[k] != b[k] {
				return false
			}
		}
		return true
	}
	out := []myRedundant{}
	for _, r := range idx {
		if !ok(r) || r.name == "PRIMARY" {
			continue
		}
		for _, d := range idx {
			if d == r || d.table != r.table || !ok(d) || !prefix(r.cols, d.cols) {
				continue
			}
			same := len(r.cols) == len(d.cols)
			redundant := false
			switch {
			case !same:
				redundant = !r.unique
			case r.unique != d.unique:
				redundant = !r.unique // keep the unique one
			default: // two alike: the primary key or the first name stays
				redundant = d.name == "PRIMARY" || d.name < r.name
			}
			if redundant {
				out = append(out, myRedundant{Table: r.table, Name: r.name, Columns: r.cols, By: d.name, ByCols: d.cols,
					Drop: fmt.Sprintf("ALTER TABLE `%s` DROP INDEX `%s`", strings.ReplaceAll(r.table, "`", "``"), strings.ReplaceAll(r.name, "`", "``"))})
				break
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Table < out[b].Table })
	return out
}

// myRoot runs SQL as root in the database's task (-N -B: tab-separated
// rows without names, special characters escaped).
func (s *Server) myRoot(ctx context.Context, d *app.Database, al *api.Allocation, limit time.Duration, sql string) (string, error) {
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return "", err
	}
	out, err := s.execOutFor(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, "-uroot", "-N", "-B", "-e", sql}, limit)
	if err != nil {
		return "", fmt.Errorf("%s: %s", d.Kind, truncate(err.Error(), 500))
	}
	return out, nil
}

func (s *Server) getMyInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	out, err := s.myRoot(r.Context(), d, al, 20*time.Second, myInsightsSQL(d.Kind, app.EngineDB(d.Kind, d.Name)))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v, err := parseMyInsights(out)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v.Kind, v.Enabled = d.Kind, d.InsightsOn()
	writeJSON(w, v)
}

// resetMyInsights empties the statement digests (of every database on
// the server: there is one per server here).
func (s *Server) resetMyInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	out, err := s.myRoot(r.Context(), d, al, 10*time.Second, "SELECT @@performance_schema")
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if strings.TrimSpace(out) != "1" {
		httpErr(w, 409, errors.New("performance_schema is off for this database"))
		return
	}
	if _, err := s.myRoot(r.Context(), d, al, 10*time.Second, "TRUNCATE TABLE performance_schema.events_statements_summary_by_digest"); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(204)
}

// killMyConnection stops a connection's statement (cancel: KILL QUERY) or
// closes it (terminate: KILL CONNECTION); only client connections.
func (s *Server) killMyConnection(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation, id int) {
	kill := map[string]string{"cancel": "KILL QUERY", "terminate": "KILL CONNECTION"}[r.PathValue("action")]
	if kill == "" {
		httpErr(w, 404, errors.New("cancel or terminate"))
		return
	}
	out, err := s.myRoot(r.Context(), d, al, 10*time.Second,
		fmt.Sprintf("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID = %d AND %s", id, myClientFilter))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if strings.TrimSpace(out) != "1" {
		httpErr(w, 404, fmt.Errorf("no client connection %d", id))
		return
	}
	if _, err := s.myRoot(r.Context(), d, al, 10*time.Second, fmt.Sprintf("%s %d", kill, id)); err != nil {
		if strings.Contains(err.Error(), "Unknown thread") { // ended meanwhile
			httpErr(w, 404, fmt.Errorf("no client connection %d", id))
			return
		}
		httpErr(w, 502, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("%s %d", strings.ToLower(kill), id))
	writeJSON(w, map[string]any{"pid": id, "action": r.PathValue("action")})
}
