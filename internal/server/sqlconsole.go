package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// SQL console: POST /api/addons/{name}/query runs a statement in the
// database's primary through exec (like insights), postgres, mysql and
// mariadb with their command-line clients, redis commands with
// redis-cli. Read-only by default, and not by trusting the statement:
// postgres and mysql/mariadb run it as a role that can only read
// (flotila_console), redis allows only read commands. "write": true runs
// it as the superuser and needs the project's admin. Every query is in
// the audit log with its text.

const (
	consoleRole     = "flotila_console"
	consoleTimeout  = 30 * time.Second
	consoleRowsMax  = 1000
	consoleOutMax   = 4 << 20
	consoleQueryMax = 64 << 10
	consoleAuditMax = 500
)

type queryReq struct {
	SQL     string `json:"sql"`
	Write   bool   `json:"write"`
	Explain string `json:"explain,omitempty"` // "plan" or "analyze": the statement's plan instead of its rows (sqlexplain.go)
	// Saved: a saved query's ID or name (sqlqueries.go) instead of sql,
	// run with its own write flag and Params bound as typed literals.
	Saved  string         `json:"saved,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	// Database: one inside the add-on instead of the main one (innerdbs.go).
	Database string `json:"database,omitempty"`
	// pinModes: a saved query's text with bound parameters, run with the
	// parsers' default modes (sqlparams.go).
	pinModes bool
}

type queryResult struct {
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	Truncated bool       `json:"truncated,omitempty"` // more rows than consoleRowsMax, or too much output
	Message   string     `json:"message,omitempty"`   // a statement without rows: its status (INSERT 0 1)
	MS        int64      `json:"ms"`
	Write     bool       `json:"write"`
}

// redisReadCommands are the commands a read-only console may send.
var redisReadCommands = map[string]bool{
	"GET": true, "MGET": true, "STRLEN": true, "GETRANGE": true, "EXISTS": true, "TYPE": true, "TTL": true, "PTTL": true,
	"HGET": true, "HMGET": true, "HGETALL": true, "HKEYS": true, "HVALS": true, "HLEN": true, "HEXISTS": true, "HSCAN": true,
	"LRANGE": true, "LLEN": true, "LINDEX": true, "SMEMBERS": true, "SCARD": true, "SISMEMBER": true, "SSCAN": true,
	"ZRANGE": true, "ZREVRANGE": true, "ZRANGEBYSCORE": true, "ZCARD": true, "ZSCORE": true, "ZRANK": true, "ZSCAN": true,
	"SCAN": true, "DBSIZE": true, "INFO": true, "PING": true, "XLEN": true, "XRANGE": true, "XREVRANGE": true, "XINFO": true,
	"MEMORY": true, "OBJECT": true, "TIME": true, "RANDOMKEY": true, "PFCOUNT": true, "GEOPOS": true, "GEODIST": true,
	"BITCOUNT": true, "GETBIT": true, "LPOS": true, "SRANDMEMBER": true, "HRANDFIELD": true, "ZRANDMEMBER": true, "ZCOUNT": true,
}

func (s *Server) queryDB(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var req queryReq
	dec := json.NewDecoder(io.LimitReader(r.Body, consoleQueryMax+queryParamsMax*(queryParamValMax+256)+1024))
	dec.UseNumber() // parameter values keep their digits
	if err := dec.Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	saved := ""
	if req.Saved != "" {
		if req.Explain != "" {
			httpErr(w, 422, errors.New("explain a saved query from its text (Edit as new)"))
			return
		}
		if saved, err = s.resolveSavedQuery(who(r), d, &req); err != nil {
			httpErr(w, 422, err)
			return
		}
	} else if len(req.Params) > 0 {
		httpErr(w, 422, errors.New("params go with a saved query"))
		return
	}
	req.SQL = strings.TrimSpace(req.SQL)
	if req.SQL == "" || len(req.SQL) > consoleQueryMax || !utf8.ValidString(req.SQL) {
		httpErr(w, 422, fmt.Errorf("sql: a statement of at most %d KiB", consoleQueryMax>>10))
		return
	}
	if err := consoleClientCommand(d.Kind, req.SQL); err != nil {
		httpErr(w, 422, err)
		return
	}
	if req.Write && !who(r).roleIn(d.Project).Allows(auth.Admin) {
		httpErr(w, 403, errors.New("writes from the console need the project's admin"))
		return
	}
	mode := "read-only"
	if req.Write {
		mode = "write"
		var ok bool
		if r, ok = s.gateSession(w, r, "a write from the SQL console"); !ok {
			return
		}
	}
	if req.Database != "" && req.Database != d.Name {
		al, err := s.primaryAlloc(d)
		if err != nil {
			httpErr(w, 409, err)
			return
		}
		in, code, err := s.inDatabase(r.Context(), d, al, req.Database)
		if err != nil {
			httpErr(w, code, err)
			return
		}
		d = in
		mode += ", database " + req.Database
	}
	if saved != "" {
		mode += ", saved " + strconv.Quote(saved)
	}
	if req.Explain != "" {
		s.explainDB(w, r, d, req, mode)
		return
	}
	addAuditNote(r, "query ("+mode+"): "+truncate(strings.Join(strings.Fields(req.SQL), " "), consoleAuditMax))
	switch d.Kind {
	case "postgres", "mysql", "mariadb", "redis", "valkey":
	default:
		httpErr(w, 422, fmt.Errorf("the console is for postgres, mysql, mariadb, redis and valkey, not %s", d.Kind))
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), consoleTimeout+10*time.Second)
	defer cancel()
	start := time.Now()
	var res *queryResult
	switch d.Kind {
	case "postgres":
		res, err = s.queryPostgres(ctx, d, al, req)
	case "mysql", "mariadb":
		res, err = s.queryMySQL(ctx, d, al, req)
	case "redis", "valkey":
		res, err = s.queryRedis(ctx, d, al, req)
	}
	if err != nil {
		var qe queryError
		if errors.As(err, &qe) {
			httpErr(w, 422, err) // the statement failed: the database's message
			return
		}
		httpErr(w, 502, err)
		return
	}
	res.MS, res.Write = time.Since(start).Milliseconds(), req.Write
	writeJSON(w, res)
}

// consoleClientCommand refuses what the command-line clients would run
// themselves instead of sending it to the server: psql takes a -c text
// that starts with a backslash as one of its meta-commands (\! runs a
// shell command in the database's container); the mysql and mariadb
// clients run their own commands (\! and system, pager, tee) from -e
// text. The console runs mysql with --binary-mode, which turns those off
// in batch mode; this check refuses them up front as well, for both
// modes: a shell in the database is the terminal's, for its admins and
// with its recording.
func consoleClientCommand(kind, sql string) error {
	switch kind {
	case "postgres":
		if strings.HasPrefix(strings.TrimSpace(sql), `\`) {
			return errors.New(`sql: psql meta-commands (\d, \! and the like) are not run by the console; write the query in SQL (the Schema tab lists tables)`)
		}
	case "mysql", "mariadb":
		for i := 0; i < len(sql)-1; i++ {
			if sql[i] != '\\' {
				continue
			}
			switch sql[i+1] {
			case '!', 'P', 'T':
				return fmt.Errorf(`sql: the client command \%c is not run by the console`, sql[i+1])
			}
			i++ // an escaped character, \\ included
		}
		for _, line := range strings.Split(sql, "\n") {
			f := strings.Fields(strings.TrimRight(strings.TrimSpace(line), ";"))
			if len(f) == 0 {
				continue
			}
			switch w := strings.ToLower(strings.TrimRight(f[0], ";")); w {
			case "system", "pager", "tee":
				return fmt.Errorf("sql: the client command %s is not run by the console", w)
			}
		}
	}
	return nil
}

// queryError is the database refusing the statement (its message).
type queryError struct{ msg string }

func (e queryError) Error() string { return e.msg }

// consoleExec runs cmd in the database's task with the console's timeout
// and output limit. A non-zero exit is a queryError with stderr.
func (s *Server) consoleExec(ctx context.Context, al *api.Allocation, task string, cmd []string) (string, bool, error) {
	var out limitedBuffer
	out.max = consoleOutMax
	var errOut bytes.Buffer
	code, err := s.execFull(ctx, al, task, cmd, nil, &out, &errOut)
	if err != nil {
		return "", false, err
	}
	if code != 0 {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", code)
		}
		return "", false, queryError{truncate(msg, 2000)}
	}
	return out.String(), out.cut, nil
}

// limitedBuffer keeps the first max bytes and notes the rest was cut.
type limitedBuffer struct {
	bytes.Buffer
	max int
	cut bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room < len(p) {
		b.cut = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// postgresConsoleRole makes the read-only role: it logs in over the
// socket (trusted there; no password, so not over the network) and reads
// every table (pg_read_all_data from 14, SELECT on public before).
const postgresConsoleRole = `DO $$BEGIN
IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '` + consoleRole + `') THEN CREATE ROLE ` + consoleRole + ` LOGIN; END IF;
EXECUTE format('GRANT CONNECT ON DATABASE %I TO ` + consoleRole + `', current_database());
IF current_setting('server_version_num')::int >= 140000 THEN EXECUTE 'GRANT pg_read_all_data TO ` + consoleRole + `';
ELSE EXECUTE 'GRANT USAGE ON SCHEMA public TO ` + consoleRole + `'; EXECUTE 'GRANT SELECT ON ALL TABLES IN SCHEMA public TO ` + consoleRole + `'; END IF;
END$$`

func (s *Server) queryPostgres(ctx context.Context, d *app.Database, al *api.Allocation, req queryReq) (*queryResult, error) {
	user := app.DBUser
	if !req.Write {
		if _, err := s.psql(ctx, d, al, postgresConsoleRole); err != nil {
			return nil, fmt.Errorf("read-only role: %w", err)
		}
		user = consoleRole
	}
	opts := fmt.Sprintf("-c statement_timeout=%d", consoleTimeout.Milliseconds())
	if !req.Write {
		opts += " -c default_transaction_read_only=on"
	}
	if req.pinModes {
		opts += " -c standard_conforming_strings=on"
	}
	// psql -c runs the text as one request: the result is the last
	// statement's. --csv with a header; a statement without rows prints
	// its status instead (no header), told apart by -v QUIET off below.
	cmd := []string{"env", "PGOPTIONS=" + opts, "psql", "-h", "/var/run/postgresql", "-U", user, "-d", app.EngineDB(d.Kind, d.Name),
		"--csv", "-v", "ON_ERROR_STOP=1", "-c", req.SQL}
	out, cut, err := s.consoleExec(ctx, al, "postgres", cmd)
	if err != nil {
		return nil, err
	}
	return parseCSVResult(out, cut), nil
}

// parseCSVResult reads psql --csv output: a header and rows, or a status
// line (INSERT 0 1, CREATE TABLE) for statements without rows.
func parseCSVResult(out string, cut bool) *queryResult {
	res := &queryResult{Columns: []string{}, Rows: [][]string{}, Truncated: cut}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		res.Message = "OK"
		return res
	}
	rd := csv.NewReader(strings.NewReader(out))
	rd.FieldsPerRecord = -1
	recs, err := rd.ReadAll()
	if err != nil && len(recs) == 0 {
		res.Message = truncate(trimmed, 2000)
		return res
	}
	// Statements before the last print their status (CREATE TABLE,
	// INSERT 0 2): skip them; only statuses left: the last one.
	for len(recs) > 0 && len(recs[0]) == 1 && isStatusLine(recs[0][0]) && (len(recs) == 1 || !looksLikeRowOf(recs[1], recs[0])) {
		res.Message = recs[0][0]
		recs = recs[1:]
	}
	if len(recs) == 0 {
		return res
	}
	res.Message = ""
	res.Columns = recs[0]
	for _, rec := range recs[1:] {
		if len(res.Rows) == consoleRowsMax {
			res.Truncated = true
			break
		}
		res.Rows = append(res.Rows, rec)
	}
	return res
}

// looksLikeRowOf: next has as many fields as a one-column header (then
// header is a column name, not a status).
func looksLikeRowOf(next, header []string) bool {
	return len(next) == 1 && len(header) == 1 && !isStatusLine(next[0])
}

// isStatusLine tells psql's command status (INSERT 0 1, UPDATE 3, CREATE
// TABLE, ...) from a one-column header.
func isStatusLine(s string) bool {
	f := strings.Fields(s)
	if len(f) == 0 {
		return false
	}
	for _, c := range f[0] {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return len(f) > 1 || map[string]bool{"BEGIN": true, "COMMIT": true, "ROLLBACK": true, "VACUUM": true, "ANALYZE": true, "SET": true, "RESET": true, "DO": true}[f[0]]
}

func (s *Server) queryMySQL(ctx context.Context, d *app.Database, al *api.Allocation, req queryReq) (*queryResult, error) {
	user, pw, err := s.mysqlConsoleUser(ctx, d, al, req.Write)
	if err != nil {
		return nil, err
	}
	text := req.SQL
	if req.pinModes {
		text = mysqlDefaultQuoting + "; " + text
	}
	cmd := []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-u" + user, "--batch", "--binary-mode", "--init-command=" + mysqlConsoleTimeout(d.Kind), app.EngineDB(d.Kind, d.Name), "-e", text}
	out, cut, err := s.consoleExec(ctx, al, d.Kind, cmd)
	if err != nil {
		return nil, err
	}
	return parseTSVResult(out, cut), nil
}

// mysqlConsoleUser returns the user and password a console statement runs
// as: root for writes, else a user that may only read this database, with
// a new password each time (none is stored).
func (s *Server) mysqlConsoleUser(ctx context.Context, d *app.Database, al *api.Allocation, write bool) (string, string, error) {
	rootPW, err := s.store.DBPassword(d.ID)
	if err != nil {
		return "", "", err
	}
	if write {
		return "root", rootPW, nil
	}
	pw := store.NewPassword()
	db := app.EngineDB(d.Kind, d.Name)
	setup := fmt.Sprintf("CREATE USER IF NOT EXISTS '%[1]s'@'localhost' IDENTIFIED BY '%[2]s'; ALTER USER '%[1]s'@'localhost' IDENTIFIED BY '%[2]s'; GRANT SELECT, SHOW VIEW ON `%[3]s`.* TO '%[1]s'@'localhost'",
		consoleRole, pw, myGrantName(db))
	if _, _, err := s.consoleExec(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + rootPW, d.Kind, myCharset, "-uroot", "-e", setup}); err != nil {
		return "", "", fmt.Errorf("read-only user: %w", err)
	}
	s.mysqlConsoleGrants(ctx, d, al, rootPW)
	return consoleRole, pw, nil
}

// mysqlConsoleStats are the performance_schema tables the read-only user
// may read for the saved query library (sqllibrary.go): index use and
// lock waits, and on MariaDB statement digests (normalized, no literals);
// never tables with statement texts: threads, history, and MySQL's
// digests, whose QUERY_SAMPLE_TEXT keeps a statement with its literals.
var mysqlConsoleStats = map[string][]string{
	"mysql":   {"table_io_waits_summary_by_index_usage", "data_lock_waits", "data_locks"},
	"mariadb": {"events_statements_summary_by_digest", "table_io_waits_summary_by_index_usage"},
}

// consoleGrants: when the read-only user of a database instance
// (allocation) got the performance_schema grants (ok) or last failed to.
var consoleGrants sync.Map

type consoleGrant struct {
	ok bool
	at time.Time
}

// mysqlConsoleGrants gives the read-only user SELECT on mysqlConsoleStats
// once per instance; a failure is logged and tried again after 10
// minutes, the library's queries meanwhile fail with the database's
// message.
func (s *Server) mysqlConsoleGrants(ctx context.Context, d *app.Database, al *api.Allocation, rootPW string) {
	if v, ok := consoleGrants.Load(al.ID); ok && (v.(consoleGrant).ok || time.Since(v.(consoleGrant).at) < 10*time.Minute) {
		return
	}
	var stmts []string
	for _, t := range mysqlConsoleStats[d.Kind] {
		stmts = append(stmts, fmt.Sprintf("GRANT SELECT ON performance_schema.%s TO '%s'@'localhost'", t, consoleRole))
	}
	if _, _, err := s.consoleExec(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + rootPW, d.Kind, myCharset, "-uroot", "-e", strings.Join(stmts, "; ")}); err != nil {
		slog.Warn("sql console: performance_schema grants", "db", d.ID, "err", err)
		consoleGrants.Store(al.ID, consoleGrant{at: time.Now()})
		return
	}
	consoleGrants.Store(al.ID, consoleGrant{ok: true, at: time.Now()})
}

// mysqlDefaultQuoting takes the modes that change how quotes and
// backslashes read (NO_BACKSLASH_ESCAPES, ANSI_QUOTES and ANSI, which
// includes it) out of the session's sql_mode for a saved query's run.
const mysqlDefaultQuoting = `SET SESSION sql_mode = TRIM(BOTH ',' FROM REPLACE(REPLACE(REPLACE(CONCAT(',', @@SESSION.sql_mode, ','), ',NO_BACKSLASH_ESCAPES,', ','), ',ANSI_QUOTES,', ','), ',ANSI,', ','))`

// myCharset makes the mysql and mariadb clients talk UTF-8: without it they
// take the character set from the container's locale (latin1, or utf8mb3
// without emoji) and text with diacritics is stored and shown damaged.
const myCharset = "--default-character-set=utf8mb4"

// mysqlConsoleTimeout is the session's statement time limit.
func mysqlConsoleTimeout(kind string) string {
	if kind == "mariadb" {
		return fmt.Sprintf("SET SESSION max_statement_time=%d", int(consoleTimeout.Seconds()))
	}
	return fmt.Sprintf("SET SESSION max_execution_time=%d", consoleTimeout.Milliseconds())
}

// parseTSVResult reads mysql --batch output: a header and tab-separated
// rows with \t, \n and \\ escaped. Several result sets are read as one.
func parseTSVResult(out string, cut bool) *queryResult {
	res := &queryResult{Columns: []string{}, Rows: [][]string{}, Truncated: cut}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if strings.TrimSpace(out) == "" {
		res.Message = "OK"
		return res
	}
	split := func(l string) []string {
		f := strings.Split(l, "\t")
		for i := range f {
			f[i] = mySQLUnescape.Replace(f[i])
		}
		return f
	}
	res.Columns = split(lines[0])
	for _, l := range lines[1:] {
		if len(res.Rows) == consoleRowsMax {
			res.Truncated = true
			break
		}
		res.Rows = append(res.Rows, split(l))
	}
	return res
}

func (s *Server) queryRedis(ctx context.Context, d *app.Database, al *api.Allocation, req queryReq) (*queryResult, error) {
	args, err := splitCommand(req.SQL)
	if err != nil {
		return nil, queryError{err.Error()}
	}
	name := strings.ToUpper(args[0])
	if !req.Write && !redisReadCommands[name] {
		return nil, queryError{fmt.Sprintf("%s may change data: the read-only console allows reading commands (GET, HGETALL, SCAN, INFO, ...); an admin can run it as a write", name)}
	}
	// The password from the task's environment, not on the command line.
	cli := app.RedisCLI(d.Kind)
	cmd := append([]string{"sh", "-c", `exec ` + cli + ` -a "$REDIS_PASSWORD" --no-auth-warning "$@"`, cli}, args...)
	out, cut, err := s.consoleExec(ctx, al, d.Kind, cmd)
	if err != nil {
		return nil, err
	}
	res := &queryResult{Columns: []string{"result"}, Rows: [][]string{}, Truncated: cut}
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if len(res.Rows) == consoleRowsMax {
			res.Truncated = true
			break
		}
		res.Rows = append(res.Rows, []string{l})
	}
	return res, nil
}

// splitCommand splits a redis command into words: spaces separate,
// "double" and 'single' quotes group, \ escapes in double quotes.
func splitCommand(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, quote, esc := false, rune(0), false
	for _, c := range s {
		switch {
		case esc:
			cur.WriteRune(c)
			esc = false
		case quote == '"' && c == '\\':
			esc = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(c)
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(c)
			in = true
		}
	}
	if quote != 0 || esc {
		return nil, errors.New("an unclosed quote")
	}
	if in {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return nil, errors.New("no command")
	}
	return out, nil
}
