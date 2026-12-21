package server

import (
	"strings"
	"testing"
)

func TestExplainStatement(t *testing.T) {
	for _, c := range []struct {
		sql, stmt string
		mysql     bool
		writes    bool
		err       string
	}{
		{sql: "SELECT 1", stmt: "SELECT 1"},
		{sql: "select * from t where a = 'x;y';  -- done\n", stmt: "select * from t where a = 'x;y'"},
		{sql: "SELECT 1; SELECT 2", err: "one statement"},
		{sql: "SELECT 1;;  ;", stmt: "SELECT 1"},
		{sql: "SELECT $$a;b$$, $tag$ ; $tag$ FROM t", stmt: "SELECT $$a;b$$, $tag$ ; $tag$ FROM t"},
		{sql: "SELECT $1 FROM t; DELETE FROM t", err: "one statement"},
		{sql: "SELECT E'it\\'s;' FROM t", stmt: "SELECT E'it\\'s;' FROM t"},
		{sql: "SELECT 'it''s;' /* a; /* nested; */ b; */ FROM t", stmt: "SELECT 'it''s;' /* a; /* nested; */ b; */ FROM t"},
		{sql: `SELECT "odd;name" FROM t`, stmt: `SELECT "odd;name" FROM t`},
		{sql: "SELECT 'a\\';' FROM t # c;\n", mysql: true, stmt: "SELECT 'a\\';' FROM t"},
		{sql: "SELECT `a;b` FROM t", mysql: true, stmt: "SELECT `a;b` FROM t"},
		{sql: "SELECT 1 /*!; DROP TABLE t */", mysql: true, err: "executable comments"},
		{sql: "SELECT 'open", err: "unclosed quote"},
		{sql: "-- only a comment", err: "one statement"},
		{sql: "EXPLAIN SELECT 1", err: "without EXPLAIN"},
		{sql: "INSERT INTO t VALUES (1)", stmt: "INSERT INTO t VALUES (1)", writes: true},
		{sql: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", stmt: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", writes: true},
		{sql: "SELECT * FROM t FOR UPDATE", stmt: "SELECT * FROM t FOR UPDATE", writes: true},
		{sql: "SELECT a INTO b FROM t", stmt: "SELECT a INTO b FROM t", writes: true},
		{sql: "SELECT replace(a, 'x', 'y'), insert(a, 1, 2, 'z') FROM t", stmt: "SELECT replace(a, 'x', 'y'), insert(a, 1, 2, 'z') FROM t", mysql: true},
		{sql: "SELECT 'update' AS \"delete\" FROM t", stmt: "SELECT 'update' AS \"delete\" FROM t"},
		{sql: "(SELECT 1) UNION (SELECT 2)", stmt: "(SELECT 1) UNION (SELECT 2)"},
		{sql: "UPDATE t SET a = 1", stmt: "UPDATE t SET a = 1", writes: true},
	} {
		stmt, writes, err := explainStatement(c.sql, c.mysql)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%q: err %v, want %q", c.sql, err, c.err)
			}
			continue
		}
		if err != nil || stmt != c.stmt || writes != c.writes {
			t.Errorf("%q: %q %v %v, want %q %v", c.sql, stmt, writes, err, c.stmt, c.writes)
		}
	}
}

func TestFirstJSON(t *testing.T) {
	js, err := firstJSON("BEGIN\n[\n  {\"Plan\": {}}\n]\nROLLBACK\n")
	if err != nil || string(js) != "[\n  {\"Plan\": {}}\n]" {
		t.Fatalf("%q %v", js, err)
	}
	if _, err := firstJSON("ROLLBACK\n"); err == nil {
		t.Fatal("no JSON: want an error")
	}
}

// EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) of a join on Postgres 16.
const pgAnalyzed = `[
  {
    "Plan": {
      "Node Type": "Sort",
      "Parallel Aware": false,
      "Async Capable": false,
      "Startup Cost": 2155.43,
      "Total Cost": 2155.68,
      "Plan Rows": 100,
      "Plan Width": 44,
      "Actual Startup Time": 41.12,
      "Actual Total Time": 41.3,
      "Actual Rows": 4210,
      "Actual Loops": 1,
      "Sort Key": ["o.created_at DESC"],
      "Sort Method": "external merge",
      "Sort Space Used": 4096,
      "Sort Space Type": "Disk",
      "Shared Hit Blocks": 140,
      "Plans": [
        {
          "Node Type": "Hash Join",
          "Parent Relationship": "Outer",
          "Join Type": "Inner",
          "Startup Cost": 30.5,
          "Total Cost": 2152.1,
          "Plan Rows": 100,
          "Plan Width": 44,
          "Actual Startup Time": 0.4,
          "Actual Total Time": 38.9,
          "Actual Rows": 4210,
          "Actual Loops": 1,
          "Hash Cond": "(o.customer_id = c.id)",
          "Plans": [
            {
              "Node Type": "Seq Scan",
              "Parent Relationship": "Outer",
              "Relation Name": "orders",
              "Alias": "o",
              "Startup Cost": 0.0,
              "Total Cost": 2097.0,
              "Plan Rows": 100,
              "Plan Width": 20,
              "Actual Startup Time": 0.01,
              "Actual Total Time": 36.2,
              "Actual Rows": 4210,
              "Actual Loops": 1,
              "Filter": "(status = 'open'::text)",
              "Rows Removed by Filter": 95790
            },
            {
              "Node Type": "Hash",
              "Parent Relationship": "Inner",
              "Startup Cost": 18.0,
              "Total Cost": 18.0,
              "Plan Rows": 1000,
              "Plan Width": 28,
              "Actual Startup Time": 0.35,
              "Actual Total Time": 0.35,
              "Actual Rows": 1000,
              "Actual Loops": 1,
              "Plans": [
                {
                  "Node Type": "Index Scan",
                  "Parent Relationship": "Outer",
                  "Scan Direction": "Forward",
                  "Index Name": "customers_pkey",
                  "Relation Name": "customers",
                  "Alias": "c",
                  "Startup Cost": 0.28,
                  "Total Cost": 18.0,
                  "Plan Rows": 1000,
                  "Plan Width": 28,
                  "Actual Startup Time": 0.01,
                  "Actual Total Time": 0.002,
                  "Actual Rows": 10,
                  "Actual Loops": 100
                }
              ]
            }
          ]
        }
      ]
    },
    "Planning": {"Shared Hit Blocks": 12},
    "Planning Time": 0.31,
    "Triggers": [],
    "Execution Time": 41.9
  }
]`

func TestNormalizePostgresPlan(t *testing.T) {
	p, err := normalizePostgresPlan([]byte(pgAnalyzed))
	if err != nil {
		t.Fatal(err)
	}
	if p.Unit != "ms" || p.PlanningMS == nil || *p.PlanningMS != 0.31 || *p.ExecutionMS != 41.9 {
		t.Fatalf("unit %s planning %v execution %v", p.Unit, p.PlanningMS, p.ExecutionMS)
	}
	r := p.Root
	if r.Type != "Sort" || r.ID != 0 || len(r.Children) != 1 || r.Details["Sort Method"] != "external merge" || r.Details["Plans"] != nil {
		t.Fatalf("root %+v", r)
	}
	join := r.Children[0]
	scan, idx := join.Children[0], join.Children[1].Children[0]
	if scan.Type != "Seq Scan" || scan.Relation != "orders" || scan.ID != 2 || *scan.Rows != 100 || *scan.ActualRows != 4210 {
		t.Fatalf("scan %+v", scan)
	}
	if idx.Index != "customers_pkey" || idx.Relation != "customers" || *idx.ActualMS != 0.2 || *idx.Loops != 100 {
		t.Fatalf("index scan %+v", idx)
	}
	// Self: the scan's 36.2 of the join's 38.9 ms.
	if scan.Self != 36.2 || !scan.Hot || join.Hot || r.Self != 2.4 {
		t.Fatalf("self scan %v hot %v, join hot %v, sort self %v", scan.Self, scan.Hot, join.Hot, r.Self)
	}
	kinds := map[string]int{}
	for _, h := range p.Hints {
		kinds[h.Kind]++
		if h.Kind == "seq_scan" && (h.Node != scan.ID || !strings.Contains(h.Message, "100k rows") || !strings.Contains(h.Message, "status = 'open'")) {
			t.Errorf("seq scan hint %+v", h)
		}
	}
	// The scan (100 estimated, 4210 actual) and the sort and join above
	// it miss; the index scan (1000 vs 10 a loop) too.
	if kinds["seq_scan"] != 1 || kinds["estimate"] != 4 || kinds["disk_sort"] != 1 {
		t.Fatalf("hints %+v", p.Hints)
	}

	// A plan only: costs, no actuals, no estimate hints.
	p, err = normalizePostgresPlan([]byte(`[{"Plan": {"Node Type": "Aggregate", "Strategy": "Plain", "Total Cost": 2347.01, "Plan Rows": 1,
		"Plans": [{"Node Type": "Seq Scan", "Relation Name": "orders", "Schema": "shop", "Total Cost": 2097.0, "Plan Rows": 100000}]}}]`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Unit != "cost" || p.ExecutionMS != nil || p.Root.Children[0].Relation != "shop.orders" || p.Root.Children[0].Self != 2097 || p.Root.Self != 250.01 {
		t.Fatalf("plan %+v %+v", p, p.Root.Children[0])
	}
	if len(p.Hints) != 0 || !p.Root.Children[0].Hot || p.Root.Hot { // no filter: reading it all is the point
		t.Fatalf("hints %+v, hot %v %v", p.Hints, p.Root.Children[0].Hot, p.Root.Hot)
	}
	if _, err := normalizePostgresPlan([]byte(`[]`)); err == nil {
		t.Fatal("empty: want an error")
	}
}

// EXPLAIN FORMAT=JSON of a join with ORDER BY on MySQL 8.0.
const myPlan = `{
  "query_block": {
    "select_id": 1,
    "cost_info": {"query_cost": "10587.32"},
    "ordering_operation": {
      "using_temporary_table": true,
      "using_filesort": true,
      "cost_info": {"sort_cost": "1000.00"},
      "nested_loop": [
        {
          "table": {
            "table_name": "o",
            "access_type": "ALL",
            "possible_keys": ["customer_id"],
            "rows_examined_per_scan": 98712,
            "rows_produced_per_join": 9871,
            "filtered": "10.00",
            "cost_info": {"read_cost": "8601.06", "eval_cost": "987.12", "prefix_cost": "9588.18", "data_read_per_join": "1M"},
            "used_columns": ["id", "customer_id", "status", "created_at"],
            "attached_condition": "(` + "`shop`.`o`.`status`" + ` = 'open')"
          }
        },
        {
          "table": {
            "table_name": "c",
            "access_type": "eq_ref",
            "possible_keys": ["PRIMARY"],
            "key": "PRIMARY",
            "used_key_parts": ["id"],
            "key_length": "4",
            "ref": ["shop.o.customer_id"],
            "rows_examined_per_scan": 1,
            "rows_produced_per_join": 9871,
            "filtered": "100.00",
            "cost_info": {"read_cost": "2467.97", "eval_cost": "987.12", "prefix_cost": "13043.27", "data_read_per_join": "2M"},
            "used_columns": ["id", "email"]
          }
        }
      ]
    }
  }
}`

// ANALYZE FORMAT=JSON of a query on MariaDB 11.
const mariaAnalyzed = `{
  "query_optimization": {"r_total_time_ms": 0.142},
  "query_block": {
    "select_id": 1,
    "cost": 0.0125,
    "r_loops": 1,
    "r_total_time_ms": 12.5,
    "filesort": {
      "sort_key": "t.created_at desc",
      "r_loops": 1,
      "r_total_time_ms": 1.8,
      "r_used_priority_queue": false,
      "r_output_rows": 500,
      "r_buffer_size": "2047Kb",
      "r_sort_mode": "sort_key,rowid",
      "temporary_table": {
        "nested_loop": [
          {
            "table": {
              "table_name": "t",
              "access_type": "ALL",
              "loops": 1,
              "r_loops": 1,
              "rows": 20,
              "r_rows": 50000,
              "cost": 0.01,
              "r_table_time_ms": 9.9,
              "r_other_time_ms": 0.6,
              "r_total_time_ms": 10.5,
              "filtered": 100,
              "r_filtered": 1,
              "attached_condition": "t.kind = 'x'"
            }
          }
        ]
      }
    },
    "subqueries": [
      {"query_block": {"select_id": 2, "r_loops": 1, "r_total_time_ms": 0.1,
        "nested_loop": [{"table": {"table_name": "k", "access_type": "const", "key": "PRIMARY", "rows": 1, "r_rows": 1, "r_loops": 1, "r_total_time_ms": 0.05}}]}}
    ]
  }
}`

func TestNormalizeMySQLPlan(t *testing.T) {
	p, err := normalizeMySQLPlan([]byte(myPlan))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Root
	if p.Unit != "cost" || r.Type != "Query block #1" || *r.Cost != 10587.32 || len(r.Children) != 1 {
		t.Fatalf("root %+v", r)
	}
	sortN := r.Children[0]
	if sortN.Type != "Sort" || len(sortN.Children) != 1 || sortN.Children[0].Type != "Nested loop" {
		t.Fatalf("sort %+v", sortN)
	}
	o, c := sortN.Children[0].Children[0], sortN.Children[0].Children[1]
	if o.Type != "Full table scan" || o.Relation != "o" || *o.Rows != 98712 || *o.Cost != 9588.18 || o.Index != "" || o.ID != 3 {
		t.Fatalf("o %+v", o)
	}
	if c.Type != "Unique index lookup" || c.Index != "PRIMARY" || *c.Rows != 1 {
		t.Fatalf("c %+v", c)
	}
	// o is 74% of the cost, c (a lookup per row of o) 26%: both hot.
	if !o.Hot || !c.Hot || o.Share != 73.5 || r.Hot || sortN.Self != 0 {
		t.Fatalf("hot o %v %v c %v, root %v, sort self %v", o.Hot, o.Share, c.Hot, r.Hot, sortN.Self)
	}
	kinds := map[string]int{}
	for _, h := range p.Hints {
		kinds[h.Kind]++
	}
	if kinds["seq_scan"] != 1 || kinds["filesort"] != 1 || kinds["temporary"] != 1 || kinds["estimate"] != 0 {
		t.Fatalf("hints %+v", p.Hints)
	}

	p, err = normalizeMySQLPlan([]byte(mariaAnalyzed))
	if err != nil {
		t.Fatal(err)
	}
	r = p.Root
	if p.Unit != "ms" || *p.PlanningMS != 0.142 || *p.ExecutionMS != 12.5 {
		t.Fatalf("unit %s planning %v execution %v", p.Unit, p.PlanningMS, p.ExecutionMS)
	}
	// filesort > temporary table > t (a nested loop of one is the table);
	// the subquery's block after it.
	if len(r.Children) != 2 || r.Children[0].Type != "Filesort" || r.Children[1].Type != "Query block #2" {
		t.Fatalf("root children %+v", r.Children)
	}
	tmp := r.Children[0].Children[0]
	tbl := tmp.Children[0]
	if tmp.Type != "Temporary table" || tbl.Type != "Full table scan" || *tbl.ActualRows != 50000 || *tbl.ActualMS != 10.5 || !tbl.Hot {
		t.Fatalf("tmp %+v tbl %+v", tmp, tbl)
	}
	kinds = map[string]int{}
	for _, h := range p.Hints {
		kinds[h.Kind]++
	}
	if kinds["seq_scan"] != 1 || kinds["estimate"] != 1 || kinds["filesort"] != 1 || kinds["temporary"] != 1 {
		t.Fatalf("hints %+v", p.Hints)
	}
	if _, err := normalizeMySQLPlan([]byte(`{"x": 1}`)); err == nil {
		t.Fatal("no query block: want an error")
	}
}
