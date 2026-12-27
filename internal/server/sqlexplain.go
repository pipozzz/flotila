package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// EXPLAIN in the SQL console: POST /api/addons/{name}/query with "explain":
// "plan" or "analyze" returns the statement's plan, normalized into one
// tree for every engine (planNode, sqlplan.go), with hints and the
// engine's own JSON. Postgres: EXPLAIN (FORMAT JSON), analyze adds
// ANALYZE and BUFFERS; MySQL and MariaDB: EXPLAIN FORMAT=JSON, analyze
// (MariaDB only) is ANALYZE FORMAT=JSON. Analyze executes the statement,
// always inside a transaction that is rolled back; it runs as the
// console's read-only role unless "write" (the project's admin), and a
// statement that writes needs "write". One statement only.

type explainResult struct {
	Explain     string          `json:"explain"` // plan or analyze
	Kind        string          `json:"kind"`
	Plan        *planNode       `json:"plan"`
	Hints       []planHint      `json:"hints"`
	Unit        string          `json:"unit"` // what nodes' self and share measure: ms (analyze) or cost
	PlanningMS  *float64        `json:"planning_ms,omitempty"`
	ExecutionMS *float64        `json:"execution_ms,omitempty"`
	Raw         json.RawMessage `json:"raw"` // the engine's JSON
	MS          int64           `json:"ms"`
	Write       bool            `json:"write"`
}

func (s *Server) explainDB(w http.ResponseWriter, r *http.Request, d *app.Database, req queryReq, mode string) {
	if req.Explain != "plan" && req.Explain != "analyze" {
		httpErr(w, 422, errors.New(`explain: "plan" or "analyze"`))
		return
	}
	addAuditNote(r, "explain "+req.Explain+" ("+mode+"): "+truncate(strings.Join(strings.Fields(req.SQL), " "), consoleAuditMax))
	switch d.Kind {
	case "postgres", "mariadb":
	case "mysql":
		if req.Explain == "analyze" {
			// MySQL's EXPLAIN ANALYZE prints a text tree only.
			httpErr(w, 422, errors.New("explain analyze is for postgres and mariadb; mysql: plan"))
			return
		}
	default:
		httpErr(w, 422, fmt.Errorf("explain is for postgres, mysql and mariadb, not %s", d.Kind))
		return
	}
	stmt, writes, err := explainStatement(req.SQL, d.Kind != "postgres")
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if req.Explain == "analyze" && writes && !req.Write {
		// The read-only role would refuse it too; say why up front.
		httpErr(w, 403, errors.New("explain analyze runs the statement, and this one writes: it needs write mode (the project's admin), and is rolled back"))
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
	var raw string
	if d.Kind == "postgres" {
		raw, err = s.explainPostgres(ctx, d, al, stmt, req)
	} else {
		raw, err = s.explainMySQL(ctx, d, al, stmt, req)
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
	js, err := firstJSON(raw)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("the plan: %w", err))
		return
	}
	var p *explainPlan
	if d.Kind == "postgres" {
		p, err = normalizePostgresPlan(js)
	} else {
		p, err = normalizeMySQLPlan(js)
	}
	if err != nil {
		httpErr(w, 502, fmt.Errorf("the plan: %w", err))
		return
	}
	writeJSON(w, &explainResult{Explain: req.Explain, Kind: d.Kind, Plan: p.Root, Hints: p.Hints, Unit: p.Unit,
		PlanningMS: p.PlanningMS, ExecutionMS: p.ExecutionMS, Raw: js,
		MS: time.Since(start).Milliseconds(), Write: req.Write})
}

// explainPostgres prints the plan as JSON: psql with one -c per command,
// so the explained statement is alone in its request, between BEGIN and
// ROLLBACK (ANALYZE executes it).
func (s *Server) explainPostgres(ctx context.Context, d *app.Database, al *api.Allocation, stmt string, req queryReq) (string, error) {
	user := app.DBUser
	if !req.Write {
		if _, err := s.psql(ctx, d, al, postgresConsoleRole); err != nil {
			return "", fmt.Errorf("read-only role: %w", err)
		}
		user = consoleRole
	}
	opts := fmt.Sprintf("-c statement_timeout=%d", consoleTimeout.Milliseconds())
	if !req.Write {
		opts += " -c default_transaction_read_only=on"
	}
	explain := "EXPLAIN (FORMAT JSON) "
	if req.Explain == "analyze" {
		explain = "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "
	}
	cmd := []string{"env", "PGOPTIONS=" + opts, "psql", "-X", "-q", "-A", "-t", "-h", "/var/run/postgresql", "-U", user, "-d", app.EngineDB(d.Kind, d.Name),
		"-v", "ON_ERROR_STOP=1", "-c", "BEGIN", "-c", explain + stmt, "-c", "ROLLBACK"}
	out, _, err := s.consoleExec(ctx, al, "postgres", cmd)
	return out, err
}

// explainMySQL: EXPLAIN FORMAT=JSON, or MariaDB's ANALYZE FORMAT=JSON in
// a transaction that is rolled back (it executes the statement).
func (s *Server) explainMySQL(ctx context.Context, d *app.Database, al *api.Allocation, stmt string, req queryReq) (string, error) {
	user, pw, err := s.mysqlConsoleUser(ctx, d, al, req.Write)
	if err != nil {
		return "", err
	}
	sql := "EXPLAIN FORMAT=JSON " + stmt
	if req.Explain == "analyze" {
		sql = "START TRANSACTION; ANALYZE FORMAT=JSON " + stmt + "; ROLLBACK"
	}
	cmd := []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-u" + user, "--batch", "--binary-mode", "--raw", "--skip-column-names",
		"--init-command=" + mysqlConsoleTimeout(d.Kind), app.EngineDB(d.Kind, d.Name), "-e", sql}
	out, _, err := s.consoleExec(ctx, al, d.Kind, cmd)
	return out, err
}

// firstJSON is the first JSON value in out (psql may print other lines).
func firstJSON(out string) (json.RawMessage, error) {
	i := strings.IndexAny(out, "[{")
	if i < 0 {
		return nil, errors.New("no JSON in the output")
	}
	var v json.RawMessage
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// explainStatement checks that sql is one statement to explain and
// returns it without trailing semicolons and comments, and whether it
// (probably) writes. The guess only gives a clear answer early: the
// read-only role and transaction are what keep a read-only explain from
// writing.
func explainStatement(sql string, mysql bool) (string, bool, error) {
	sc, err := scanSQL(sql, mysql)
	if err != nil {
		return "", false, err
	}
	if sc.statements != 1 {
		return "", false, errors.New("explain takes one statement")
	}
	if len(sc.words) == 0 {
		return "", false, errors.New("no statement to explain")
	}
	switch sc.words[0].w {
	case "EXPLAIN", "ANALYZE", "DESCRIBE", "DESC":
		return "", false, errors.New("give the statement without EXPLAIN: the console adds it")
	}
	return sql[:sc.end], sqlWrites(sc.words), nil
}

// sqlWrites guesses whether a statement changes data: anything but a
// query (SELECT, WITH, VALUES, TABLE), or a query with a data-changing
// part (a CTE's INSERT/UPDATE/DELETE/MERGE, SELECT INTO, FOR UPDATE).
// INSERT( and REPLACE( are MySQL string functions, not writes.
func sqlWrites(words []sqlWord) bool {
	switch words[0].w {
	case "SELECT", "WITH", "VALUES", "TABLE", "(":
	default:
		return true
	}
	for _, w := range words[1:] {
		switch w.w {
		case "INSERT", "UPDATE", "DELETE", "MERGE":
			if !w.call {
				return true
			}
		case "INTO":
			return true
		}
	}
	return false
}

type sqlWord struct {
	w    string // upper-cased
	call bool   // followed by "(": a function
}

type sqlScan struct {
	words      []sqlWord // bare words outside strings, quoted names and comments; a leading "(" too
	statements int       // non-empty statements
	end        int       // offset after the last statement's last token
}

// scanSQL walks SQL outside strings, quoted identifiers, comments and
// (postgres) dollar quotes. mysql: backslash escapes in strings, "#"
// comments and backticks; postgres: E” escapes, nested /* */ comments
// and $tag$ quotes.
func scanSQL(s string, mysql bool) (sqlScan, error) {
	var sc sqlScan
	content := false // the current statement has a token
	token := func(end int) {
		if !content {
			sc.statements++
			content = true
		}
		sc.end = end
	}
	isWord := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
	}
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case c == '-' && i+1 < n && s[i+1] == '-', mysql && c == '#':
			for i < n && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && s[i+1] == '*':
			if mysql && i+2 < n && s[i+2] == '!' {
				// MySQL runs what is in /*! */: not a comment to skip.
				return sc, errors.New("explain: executable comments (/*! */) are not supported")
			}
			depth := 0
			for i < n {
				if i+1 < n && s[i] == '/' && s[i+1] == '*' {
					if depth == 0 || !mysql {
						depth++
					}
					i += 2
				} else if i+1 < n && s[i] == '*' && s[i+1] == '/' {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
			if depth > 0 {
				return sc, errors.New("an unclosed comment")
			}
		case c == ';':
			content = false
			i++
		case c == '\'' || c == '"' || c == '`' && mysql:
			// E'..' (postgres) and every mysql string take backslash escapes.
			esc := mysql && c != '`' || c == '\'' && i > 0 && (s[i-1] == 'E' || s[i-1] == 'e') && (i == 1 || !isWord(s[i-2]))
			j := i + 1
			for ; j < n; j++ {
				if esc && s[j] == '\\' {
					j++
					continue
				}
				if s[j] == c {
					if j+1 < n && s[j+1] == c { // doubled quote
						j++
						continue
					}
					break
				}
			}
			if j >= n {
				return sc, errors.New("an unclosed quote")
			}
			i = j + 1
			token(i)
		case c == '$' && !mysql && (i == 0 || !isWord(s[i-1])) && dollarTag(s[i:]) != "":
			tag := dollarTag(s[i:])
			k := strings.Index(s[i+len(tag):], tag)
			if k < 0 {
				return sc, errors.New("an unclosed dollar quote")
			}
			i += len(tag) + k + len(tag)
			token(i)
		case isWord(c):
			j := i
			for j < n && isWord(s[j]) {
				j++
			}
			k := j
			for k < n && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '\r') {
				k++
			}
			sc.words = append(sc.words, sqlWord{w: strings.ToUpper(s[i:j]), call: k < n && s[k] == '('})
			i = j
			token(i)
		default:
			if c == '(' && !content {
				sc.words = append(sc.words, sqlWord{w: "("})
			}
			i++
			token(i)
		}
	}
	return sc, nil
}

// dollarTag is the $tag$ (or $$) s starts with, or "".
func dollarTag(s string) string {
	for j := 1; j < len(s); j++ {
		c := s[j]
		if c == '$' {
			return s[:j+1]
		}
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 || j > 1 && c >= '0' && c <= '9') {
			return ""
		}
	}
	return ""
}
