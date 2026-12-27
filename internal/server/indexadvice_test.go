package server

import (
	"os"
	"strings"
	"testing"
)

func TestParseAdvice(t *testing.T) {
	plan, err := os.ReadFile("../app/testdata/explain/orders_eq.json")
	if err != nil {
		t.Fatal(err)
	}
	compact := strings.Join(strings.Fields(string(plan)), " ")
	out := `{"statements":[{"id":"1","query":"SELECT * FROM orders WHERE customer_id = $1 AND status = $2","calls":9,"total_ms":120.5,"plan":` + compact + `},` +
		`{"id":"2","query":"SELECT $1","calls":1,"total_ms":0.1,"error":"boom"}],"version":170002,` +
		`"tables":[{"schema":"public","name":"orders","rows":50000,"seq_scans":40,"seq_rows":2000000,"index_scans":0}, ` + "\n" +
		`{"schema":"public","name":"tiny","rows":10,"seq_scans":400,"seq_rows":4000,"index_scans":0}],` +
		`"indexes":[{"schema":"public","table":"orders","name":"orders_pkey","partial":false,"columns":["id"]}, ` + "\n" +
		` {"schema":"public","table":"orders","name":"orders_x","partial":false,"columns":[null, "status"]}]}` + "\n"
	v, err := parseAdvice(out)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Statements || !v.GenericPlans || v.Explained != 1 || v.Failed != 1 || len(v.Suggestions) != 1 || len(v.Tables) != 1 || v.Tables[0].Name != "orders" {
		t.Fatalf("%+v", v)
	}
	if s := v.Suggestions[0]; s.Statement != "CREATE INDEX CONCURRENTLY IF NOT EXISTS orders_customer_id_status_idx ON public.orders (customer_id, status);" || s.Queries[0].ID != "1" {
		t.Errorf("%+v", s)
	}

	// Without pg_stat_statements: tables only.
	v, err = parseAdvice(`{"statements":null,"version":150004,"tables":[],"indexes":[]}`)
	if err != nil || v.Statements || v.GenericPlans || v.Suggestions == nil || v.Tables == nil {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := parseAdvice("ERROR: nope"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestCreateIndexReq(t *testing.T) {
	ok := createIndexReq{Schema: "public", Table: "orders", Columns: []string{"customer_id", "status"}}
	if err := ok.check(); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]createIndexReq{
		"no columns":    {Schema: "public", Table: "orders"},
		"four columns":  {Schema: "public", Table: "orders", Columns: []string{"a", "b", "c", "d"}},
		"duplicate":     {Schema: "public", Table: "orders", Columns: []string{"a", "a"}},
		"system schema": {Schema: "pg_catalog", Table: "pg_class", Columns: []string{"oid"}},
		"info schema":   {Schema: "information_schema", Table: "tables", Columns: []string{"x"}},
		"empty table":   {Schema: "public", Columns: []string{"a"}},
		"long":          {Schema: "public", Table: strings.Repeat("t", 64), Columns: []string{"a"}},
		"nul":           {Schema: "public", Table: "orders", Columns: []string{"a\x00b"}},
	} {
		if err := req.check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCreateIndexCheckSQL(t *testing.T) {
	req := createIndexReq{Schema: "my'schema", Table: `o"rders`, Columns: []string{"a'); DROP TABLE x; --", `b\`}}
	q := createIndexCheckSQL(req, "orders_a_idx")
	// Every name is a literal with its quotes doubled: nothing ends one early.
	for _, want := range []string{`'my''schema'`, `'o"rders'`, `'a''); DROP TABLE x; --'`, `'b\'`, `'orders_a_idx'`} {
		if !strings.Contains(q, want) {
			t.Errorf("missing %s in %s", want, q)
		}
	}
	if strings.Count(q, "'")%2 != 0 {
		t.Errorf("unbalanced quotes: %s", q)
	}
}

func TestJudgeCreateIndex(t *testing.T) {
	req := createIndexReq{Schema: "public", Table: "orders", Columns: []string{"status"}}
	str := func(s string) *string { return &s }
	ix := func(kind string, valid bool, table string, cols ...string) *createIndexFound {
		f := &createIndexFound{Kind: kind, Valid: valid, Table: table}
		for _, c := range cols {
			f.Columns = append(f.Columns, str(c))
		}
		return f
	}
	for _, c := range []struct {
		name   string
		check  createIndexCheck
		code   int
		exists bool
	}{
		{"ok", createIndexCheck{Kind: str("r")}, 0, false},
		{"matview", createIndexCheck{Kind: str("m")}, 0, false},
		{"no table", createIndexCheck{}, 422, false},
		{"partitioned", createIndexCheck{Kind: str("p")}, 422, false},
		{"view", createIndexCheck{Kind: str("v")}, 422, false},
		{"missing column", createIndexCheck{Kind: str("r"), Missing: []string{"status"}}, 422, false},
		{"exists", createIndexCheck{Kind: str("r"), Index: ix("i", true, "orders", "status")}, 0, true},
		{"invalid", createIndexCheck{Kind: str("r"), Index: ix("i", false, "orders", "status")}, 409, false},
		{"other table", createIndexCheck{Kind: str("r"), Index: ix("i", true, "users", "status")}, 409, false},
		{"other columns", createIndexCheck{Kind: str("r"), Index: ix("i", true, "orders", "status", "id")}, 409, false},
		{"expression", createIndexCheck{Kind: str("r"), Index: &createIndexFound{Kind: "i", Valid: true, Table: "orders", Columns: []*string{nil}}}, 409, false},
		{"a table", createIndexCheck{Kind: str("r"), Index: &createIndexFound{Kind: "r"}}, 409, false},
	} {
		code, exists, err := judgeCreateIndex(req, "orders_status_idx", c.check)
		if code != c.code || exists != c.exists || (err != nil) != (c.code != 0) {
			t.Errorf("%s: %d %v %v", c.name, code, exists, err)
		}
	}
}
