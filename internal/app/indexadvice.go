package app

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Postgres missing index advice: the heaviest statements of
// pg_stat_statements are explained (a generic plan, never ANALYZE) and
// every sequential scan with a filter names the columns an index could
// use: equality conditions first, then one range condition. Candidates an
// existing btree index already starts with are dropped. A heuristic: the
// reason says what was seen, nothing is created.

// AdviceStatement is one explained statement.
type AdviceStatement struct {
	ID      string          `json:"id"`
	Query   string          `json:"query"`
	Calls   int64           `json:"calls"`
	TotalMs float64         `json:"total_ms"`
	Plan    json.RawMessage `json:"plan,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// AdviceTable is a table's scan statistics (pg_stat_user_tables).
type AdviceTable struct {
	Schema     string `json:"schema"`
	Name       string `json:"name"`
	Rows       int64  `json:"rows"`
	SeqScans   int64  `json:"seq_scans"`
	SeqRows    int64  `json:"seq_rows"`
	IndexScans int64  `json:"index_scans"`
}

// AdviceIndex is an existing valid btree index: its key columns in order,
// null for an expression.
type AdviceIndex struct {
	Schema  string    `json:"schema"`
	Table   string    `json:"table"`
	Name    string    `json:"name"`
	Columns []*string `json:"columns"`
	Partial bool      `json:"partial"`
}

// AdviceInput is what the database answers.
type AdviceInput struct {
	Statements []AdviceStatement `json:"statements"`
	Tables     []AdviceTable     `json:"tables"`
	Indexes    []AdviceIndex     `json:"indexes"`
}

// AdviceQuery is a statement a suggestion helps.
type AdviceQuery struct {
	ID      string  `json:"id"`
	Query   string  `json:"query"`
	Calls   int64   `json:"calls"`
	TotalMs float64 `json:"total_ms"`
}

// IndexAdvice is one suggested index.
type IndexAdvice struct {
	Schema    string        `json:"schema"`
	Table     string        `json:"table"`
	Columns   []string      `json:"columns"`
	Statement string        `json:"statement"`
	Reason    string        `json:"reason"`
	Rows      int64         `json:"rows"`
	SeqScans  int64         `json:"seq_scans"`
	TotalMs   float64       `json:"total_ms"`
	Queries   []AdviceQuery `json:"queries"`
}

const (
	// AdviceMinRows: smaller tables are read faster than an index.
	AdviceMinRows = 1000
	// adviceMaxShare: a scan expected to return more of the table than
	// this gains little from an index.
	adviceMaxShare = 0.2
	adviceMaxCols  = 3
	adviceMax      = 10
)

// planNode is the part of an EXPLAIN (FORMAT JSON, VERBOSE) node used here.
type planNode struct {
	Type     string     `json:"Node Type"`
	Relation string     `json:"Relation Name"`
	Schema   string     `json:"Schema"`
	Alias    string     `json:"Alias"`
	Filter   string     `json:"Filter"`
	Rows     float64    `json:"Plan Rows"`
	Plans    []planNode `json:"Plans"`
}

// SeqScan is a sequential scan with a filter found in a plan.
type SeqScan struct {
	Schema, Table string
	Rows          float64 // estimated rows returned
	Equal, Range  []string
}

// PlanSeqScans returns the filtered sequential scans of an EXPLAIN
// (FORMAT JSON, VERBOSE) answer.
func PlanSeqScans(plan json.RawMessage) ([]SeqScan, error) {
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(plan, &doc); err != nil {
		return nil, err
	}
	var out []SeqScan
	var walk func(n *planNode)
	walk = func(n *planNode) {
		if n.Type == "Seq Scan" && n.Relation != "" && n.Filter != "" {
			alias := n.Alias
			if alias == "" {
				alias = n.Relation
			}
			eq, rng := FilterColumns(n.Filter, alias)
			if len(eq)+len(rng) > 0 {
				schema := n.Schema
				if schema == "" {
					schema = "public"
				}
				out = append(out, SeqScan{Schema: schema, Table: n.Relation, Rows: n.Rows, Equal: eq, Range: rng})
			}
		}
		for i := range n.Plans {
			walk(&n.Plans[i])
		}
	}
	for i := range doc {
		walk(&doc[i].Plan)
	}
	return out, nil
}

var (
	identRe = `(?:"(?:[^"]|"")+"|[A-Za-z_][A-Za-z0-9_$]*)`
	// (alias.col) or alias.col, an optional cast, an operator and the rest.
	condRe = regexp.MustCompile(`^\(?(` + identRe + `)\.(` + identRe + `)\)?(?:::[a-z][a-z0-9 _]*?(?:\[\])?)?\s+(=|<=|>=|<|>)\s+(.+)$`)
	// A column reference on the right side: a join or a comparison of two
	// columns, nothing an index on one of them answers alone.
	colRefRe     = regexp.MustCompile(`^\(*` + identRe + `\.` + identRe)
	plainIdentRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	notIdentRe   = regexp.MustCompile(`[^a-z0-9_]+`)
)

func unquoteIdent(s string) string {
	if strings.HasPrefix(s, `"`) {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}

// stripParens removes parentheses around the whole expression.
func stripParens(s string) string {
	for {
		s = strings.TrimSpace(s)
		if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' || matchingParen(s) != len(s)-1 {
			return s
		}
		s = s[1 : len(s)-1]
	}
}

// matchingParen is the index of the parenthesis closing s[0], -1 if none.
func matchingParen(s string) int {
	depth, quote := 0, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// splitAnd splits a filter into its top-level AND conditions; nil when
// the top level has an OR (no single index answers it).
func splitAnd(s string) []string {
	s = stripParens(s)
	var parts []string
	depth, quote, start := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && c == ' ':
			if strings.HasPrefix(s[i:], " OR ") {
				return nil
			}
			if strings.HasPrefix(s[i:], " AND ") {
				parts = append(parts, s[start:i])
				start = i + 5
				i += 4
			}
		}
	}
	return append(parts, s[start:])
}

// FilterColumns returns the columns of a scan's filter compared with a
// value: equality (also = ANY) and range conditions, each once in order.
// Columns of other relations (qualified with another alias) are skipped.
func FilterColumns(filter, alias string) (equal, rng []string) {
	seen := map[string]bool{}
	for _, c := range splitAnd(filter) {
		if len(splitAnd(c)) != 1 { // an OR (or a nested AND) inside
			continue
		}
		m := condRe.FindStringSubmatch(stripParens(c))
		if m == nil || unquoteIdent(m[1]) != alias {
			continue
		}
		col, op, rhs := unquoteIdent(m[2]), m[3], strings.TrimSpace(m[4])
		if colRefRe.MatchString(rhs) || seen[col] {
			continue
		}
		seen[col] = true
		if op == "=" {
			equal = append(equal, col)
		} else {
			rng = append(rng, col)
		}
	}
	return equal, rng
}

// candidateColumns: the equality columns, then one range column.
func candidateColumns(eq, rng []string) []string {
	cols := append([]string{}, eq...)
	if len(cols) > adviceMaxCols {
		cols = cols[:adviceMaxCols]
	}
	if len(cols) < adviceMaxCols && len(rng) > 0 {
		cols = append(cols, rng[0])
	}
	return cols
}

// covered: an index whose leading key columns are the candidate's
// equality columns (in any order), followed by its range column if it has
// one.
func covered(ix AdviceIndex, cols []string, nEq int) bool {
	if ix.Partial {
		return false
	}
	var key []string
	for _, c := range ix.Columns {
		if c == nil {
			break
		}
		key = append(key, *c)
	}
	if len(key) < len(cols) {
		return false
	}
	lead := map[string]bool{}
	for _, c := range key[:nEq] {
		lead[c] = true
	}
	for _, c := range cols[:nEq] {
		if !lead[c] {
			return false
		}
	}
	return len(cols) == nEq || key[nEq] == cols[nEq]
}

// QuoteIdent quotes a postgres identifier unless it is a plain lower-case
// name that is not a keyword.
func QuoteIdent(s string) string {
	if plainIdentRe.MatchString(s) && !pgReserved[s] {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// pgReserved: postgres's reserved key words (and those reserved as
// column names: type and function names).
var pgReserved = map[string]bool{"all": true, "analyse": true, "analyze": true, "and": true, "any": true, "array": true, "as": true, "asc": true,
	"both": true, "case": true, "cast": true, "check": true, "collate": true, "column": true, "constraint": true, "create": true, "current_date": true,
	"current_role": true, "current_time": true, "current_timestamp": true, "current_user": true, "default": true, "desc": true, "distinct": true,
	"do": true, "else": true, "end": true, "except": true, "false": true, "fetch": true, "for": true, "foreign": true, "from": true, "grant": true,
	"group": true, "having": true, "in": true, "initially": true, "intersect": true, "into": true, "lateral": true, "leading": true, "limit": true,
	"localtime": true, "localtimestamp": true, "not": true, "null": true, "offset": true, "on": true, "only": true, "or": true, "order": true,
	"placing": true, "primary": true, "references": true, "returning": true, "select": true, "session_user": true, "some": true, "symmetric": true,
	"table": true, "then": true, "to": true, "trailing": true, "true": true, "union": true, "unique": true, "user": true, "using": true,
	"variadic": true, "when": true, "where": true, "window": true, "with": true,
	// type and function names, reserved as names too
	"authorization": true, "binary": true, "collation": true, "concurrently": true, "cross": true, "current_schema": true, "current_catalog": true,
	"asymmetric": true, "deferrable": true, "freeze": true, "full": true, "ilike": true, "inner": true, "is": true, "isnull": true, "join": true,
	"left": true, "like": true, "natural": true, "notnull": true, "outer": true, "overlaps": true, "right": true, "similar": true,
	"system_user": true, "tablesample": true, "verbose": true}

// IndexName is the name CreateIndexSQL gives a suggested index.
func IndexName(table string, cols []string) string { return indexName(table, cols) }

// indexName: <table>_<columns>_idx within postgres's 63 bytes.
func indexName(table string, cols []string) string {
	n := strings.ToLower(table + "_" + strings.Join(cols, "_"))
	n = notIdentRe.ReplaceAllString(n, "_")
	if len(n) > 59 {
		n = n[:59]
	}
	return n + "_idx"
}

// CreateIndexSQL is the statement that creates a suggested index.
func CreateIndexSQL(schema, table string, cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = QuoteIdent(c)
	}
	return fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s.%s (%s);", QuoteIdent(indexName(table, cols)), QuoteIdent(schema), QuoteIdent(table), strings.Join(q, ", "))
}

// AdviseIndexes turns the explained statements into suggestions, the
// ones helping the most total execution time first.
func AdviseIndexes(in AdviceInput) []IndexAdvice {
	tables := map[string]AdviceTable{}
	for _, t := range in.Tables {
		tables[t.Schema+"."+t.Name] = t
	}
	byKey := map[string]*IndexAdvice{}
	var order []string
	for _, st := range in.Statements {
		if len(st.Plan) == 0 {
			continue
		}
		scans, err := PlanSeqScans(st.Plan)
		if err != nil {
			continue
		}
		for _, sc := range scans {
			t, ok := tables[sc.Schema+"."+sc.Table]
			if !ok || t.Rows < AdviceMinRows || sc.Rows > adviceMaxShare*float64(t.Rows) {
				continue
			}
			cols := candidateColumns(sc.Equal, sc.Range)
			nEq := min(len(sc.Equal), len(cols))
			skip := false
			for _, ix := range in.Indexes {
				if ix.Schema == sc.Schema && ix.Table == sc.Table && covered(ix, cols, nEq) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			key := sc.Schema + "." + sc.Table + "(" + strings.Join(cols, ",") + ")"
			a := byKey[key]
			if a == nil {
				a = &IndexAdvice{Schema: sc.Schema, Table: sc.Table, Columns: cols, Statement: CreateIndexSQL(sc.Schema, sc.Table, cols),
					Rows: t.Rows, SeqScans: t.SeqScans, Queries: []AdviceQuery{}}
				byKey[key] = a
				order = append(order, key)
				what := "equality on " + strings.Join(cols[:nEq], ", ")
				if nEq == 0 {
					what = "a range on " + cols[0]
				} else if len(cols) > nEq {
					what += ", then a range on " + cols[nEq]
				}
				a.Reason = fmt.Sprintf("Sequential scan of %s (about %d rows) filtering by %s; about %.0f rows match. The table had %d sequential scans reading %d rows since the table statistics were last reset.",
					sc.Table, t.Rows, what, sc.Rows, t.SeqScans, t.SeqRows)
			}
			dup := false
			for _, q := range a.Queries {
				dup = dup || q.ID == st.ID
			}
			if !dup {
				a.Queries = append(a.Queries, AdviceQuery{ID: st.ID, Query: st.Query, Calls: st.Calls, TotalMs: st.TotalMs})
				a.TotalMs += st.TotalMs
			}
		}
	}
	out := make([]IndexAdvice, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TotalMs > out[j].TotalMs })
	if len(out) > adviceMax {
		out = out[:adviceMax]
	}
	return out
}
