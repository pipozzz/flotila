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
