package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintExplain(t *testing.T) {
	var e cliExplain
	err := json.Unmarshal([]byte(`{"explain":"analyze","unit":"ms","planning_ms":0.3,"execution_ms":41.9,
		"plan":{"id":0,"type":"Sort","rows":100,"cost":2155.68,"actual_rows":4210,"actual_ms":41.3,"loops":1,"share":5.7,
		"children":[{"id":1,"type":"Seq Scan","relation":"orders","rows":100,"actual_rows":4210,"actual_ms":36.2,"loops":1,"share":86.4,"hot":true},
		{"id":2,"type":"Index Scan","relation":"customers","index":"customers_pkey","actual_rows":10,"loops":100,"actual_ms":0.2}]},
		"hints":[{"kind":"seq_scan","node":1,"message":"Seq Scan on orders reads about 100k rows"}]}`), &e)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	printExplain(&b, e)
	want := `  Sort  (rows=100, cost=2155.68, actual rows=4210, time=41.3ms, 5.7%)
*   Seq Scan on orders  (rows=100, actual rows=4210, time=36.2ms, 86.4%, !)
    Index Scan on customers using customers_pkey  (actual rows=10 loops=100, time=0.2ms)
planning 0.3 ms, execution 41.9 ms
! Seq Scan on orders reads about 100k rows
`
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}
