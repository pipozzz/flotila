package app

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("testdata/explain/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPlanSeqScans(t *testing.T) {
	for _, c := range []struct {
		file string
		want []SeqScan
	}{
		{"orders_eq.json", []SeqScan{{Schema: "public", Table: "orders", Rows: 12, Equal: []string{"customer_id", "status"}}}},
		{"events_range.json", []SeqScan{{Schema: "public", Table: "events", Rows: 1731, Equal: []string{"kind"}, Range: []string{"created_at"}}}},
		{"users_join.json", nil}, // an OR, and a scan without a filter
		{"index_scan.json", nil},
	} {
		got, err := PlanSeqScans(fixture(t, c.file))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.file, got, err, c.want)
		}
	}
	if _, err := PlanSeqScans(json.RawMessage(`{"x":1}`)); err == nil {
		t.Error("not a plan accepted")
	}
}

func TestFilterColumns(t *testing.T) {
	for _, c := range []struct {
		filter, alias string
		eq, rng       []string
	}{
		{`(t.a = $1)`, "t", []string{"a"}, nil},
		{`((t."Mixed Case")::text = 'x'::text)`, "t", []string{"Mixed Case"}, nil},
		{`((t.a = $1) AND (t.b > now()) AND (t.a = 3) AND (t.c < $2))`, "t", []string{"a"}, []string{"b", "c"}},
		{`((t.a = $1) AND (other.b = $2))`, "t", []string{"a"}, nil},               // another relation's column
		{`((t.a = t.b) AND (t.c IS NULL) AND (t.d ~~ 'x%'::text))`, "t", nil, nil}, // nothing usable
		{`((t.a = $1) AND ((t.b = 1) OR (t.c = 2)))`, "t", []string{"a"}, nil},     // OR nested: the rest still counts
		{`((t.a = 'x AND y'::text) OR (t.b = 1))`, "t", nil, nil},                  // OR at the top
		{`(t.note = 'it''s (odd) AND'::text)`, "t", []string{"note"}, nil},
	} {
		eq, rng := FilterColumns(c.filter, c.alias)
		if !reflect.DeepEqual(eq, c.eq) || !reflect.DeepEqual(rng, c.rng) {
			t.Errorf("%s: %v %v, want %v %v", c.filter, eq, rng, c.eq, c.rng)
		}
	}
}

func strs(s ...string) []*string {
	out := make([]*string, len(s))
	for i := range s {
		if s[i] != "" {
			out[i] = &s[i]
		}
	}
	return out
}

func TestAdviseIndexes(t *testing.T) {
	in := AdviceInput{
		Statements: []AdviceStatement{
			{ID: "1", Query: "SELECT * FROM orders WHERE customer_id = $1 AND status = $2", Calls: 900, TotalMs: 5400, Plan: fixture(t, "orders_eq.json")},
			{ID: "2", Query: "SELECT count(*) FROM events WHERE created_at >= $1 AND kind = ANY($2)", Calls: 10, TotalMs: 9000, Plan: fixture(t, "events_range.json")},
			{ID: "3", Query: "SELECT * FROM items WHERE id = $1", Calls: 5, TotalMs: 1, Plan: fixture(t, "index_scan.json")},
			{ID: "4", Query: "SELECT * FROM orders WHERE customer_id = $1 AND status = $2 LIMIT $3", Calls: 3, TotalMs: 600, Plan: fixture(t, "orders_eq.json")},
			{ID: "5", Query: "SELECT $1 FROM broken", Error: "relation \"broken\" does not exist"},
		},
		Tables: []AdviceTable{
			{Schema: "public", Name: "orders", Rows: 100000, SeqScans: 950, SeqRows: 95000000},
			{Schema: "public", Name: "events", Rows: 2000000, SeqScans: 12, SeqRows: 24000000},
		},
		Indexes: []AdviceIndex{
			{Schema: "public", Table: "orders", Name: "orders_status", Columns: strs("status")},                                // wrong leading column
			{Schema: "public", Table: "orders", Name: "orders_partial", Columns: strs("customer_id", "status"), Partial: true}, // partial
		},
	}
	got := AdviseIndexes(in)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Table != "events" || !reflect.DeepEqual(got[0].Columns, []string{"kind", "created_at"}) ||
		got[0].Statement != "CREATE INDEX CONCURRENTLY IF NOT EXISTS events_kind_created_at_idx ON public.events (kind, created_at);" {
		t.Errorf("first %+v", got[0])
	}
	if got[1].Table != "orders" || !reflect.DeepEqual(got[1].Columns, []string{"customer_id", "status"}) || len(got[1].Queries) != 2 || got[1].TotalMs != 6000 {
		t.Errorf("second %+v", got[1])
	}
	if !strings.Contains(got[1].Reason, "equality on customer_id, status") || !strings.Contains(got[0].Reason, "then a range on created_at") {
		t.Errorf("reasons %q / %q", got[0].Reason, got[1].Reason)
	}

	// An index starting with the equality columns in another order covers it.
	in.Indexes = append(in.Indexes, AdviceIndex{Schema: "public", Table: "orders", Name: "o2", Columns: strs("status", "customer_id", "created_at")})
	// Equality column then another column: not the range column, kept.
	in.Indexes = append(in.Indexes, AdviceIndex{Schema: "public", Table: "events", Name: "e1", Columns: strs("kind", "account_id")})
	if got := AdviseIndexes(in); len(got) != 1 || got[0].Table != "events" {
		t.Errorf("with covering index: %+v", got)
	}
	in.Indexes = append(in.Indexes, AdviceIndex{Schema: "public", Table: "events", Name: "e2", Columns: strs("kind", "created_at", "")})
	if got := AdviseIndexes(in); len(got) != 0 {
		t.Errorf("all covered: %+v", got)
	}

	// Small tables and scans returning much of the table get nothing.
	in.Indexes = nil
	in.Tables[0].Rows = 500
	in.Tables[1].Rows = 5000
	if got := AdviseIndexes(in); len(got) != 0 {
		t.Errorf("small tables: %+v", got)
	}
}

func TestCreateIndexSQL(t *testing.T) {
	got := CreateIndexSQL("My Schema", "user", []string{"Email", "order", "a\"b"})
	want := `CREATE INDEX CONCURRENTLY IF NOT EXISTS user_email_order_a_b_idx ON "My Schema"."user" ("Email", "order", "a""b");`
	if got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if n := indexName(strings.Repeat("t", 80), []string{"a"}); len(n) > 63 {
		t.Errorf("long name %q", n)
	}
}
