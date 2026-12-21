package server

import (
	"strings"
	"testing"
)

// mongoInsightsSample is what mongoInsightsScript prints (from a run of
// the script against stubs), after a line mongosh may print first.
const mongoInsightsSample = "Using MongoDB: 8.2.1\n" + `@@flotila-insights@@ {"version":"8.2.1","uptime_s":100,"connections":{"current":5,"available":800,"total_created":9,"active":2},"opcounters":{"insert":3,"query":4,"update":1,"delete":0,"getmore":0,"command":77},"memory":{"resident_mb":120,"virtual_mb":2000},"cache":{"bytes":1234,"max_bytes":1000000000,"dirty_bytes":0,"read_bytes":0,"written_bytes":0},"profile_level":1,"slowms":100,"databases":[{"name":"admin","size_bytes":40960,"empty":false,"system":true},{"name":"app","size_bytes":81920,"empty":false,"system":false}],"collections":[{"database":"app","name":"orders","count":3,"size_bytes":300,"storage_bytes":4096,"index_bytes":8192,"avg_obj_bytes":100,"capped":false,"indexes":[{"name":"_id_","keys":"{\"_id\":1}","bytes":4096,"ops":5,"since":"1970-01-01T00:00:00.000Z"},{"name":"by_c","keys":"","bytes":4096,"ops":null,"since":""}]}],"operations":[{"opid":7,"client":"10.0.0.1:1","app":"app","user":"app","ns":"app.orders","op":"query","secs_running":0,"micros_running":5000,"waiting_for_lock":false,"plan":"","command":"{\"find\":\"orders\"}"}],"slow":[{"ts":"1970-01-01T00:00:01.000Z","database":"app","ns":"app.orders","op":"query","millis":250,"docs_examined":1000,"keys_examined":0,"returned":1,"plan":"COLLSCAN","app":"","client":"","command":"{\"find\":\"orders\",\"filter\":{\"x\":1}}"}]}` + "\n"

func TestParseMongoInsights(t *testing.T) {
	var d mongoInsightsData
	if err := parseMongoOut(mongoInsightsSample, &d); err != nil {
		t.Fatal(err)
	}
	if d.Version != "8.2.1" || d.Connections.Current != 5 || d.Opcounters.Command != 77 || d.Cache.MaxBytes != 1e9 || d.Profile != 1 || d.SlowMS != 100 {
		t.Fatalf("server: %+v", d)
	}
	if len(d.Databases) != 2 || !d.Databases[0].System || d.Databases[1].SizeBytes != 81920 {
		t.Fatalf("databases: %+v", d.Databases)
	}
	if len(d.Collections) != 1 || d.Collections[0].IndexBytes != 8192 || len(d.Collections[0].Indexes) != 2 {
		t.Fatalf("collections: %+v", d.Collections)
	}
	if ix := d.Collections[0].Indexes; ix[0].Ops == nil || *ix[0].Ops != 5 || ix[1].Ops != nil {
		t.Fatalf("index usage: %+v", ix)
	}
	if len(d.Operations) != 1 || d.Operations[0].OpID != 7 || d.Operations[0].Command != `{"find":"orders"}` {
		t.Fatalf("operations: %+v", d.Operations)
	}
	if len(d.Slow) != 1 || d.Slow[0].Millis != 250 || d.Slow[0].Plan != "COLLSCAN" {
		t.Fatalf("slow: %+v", d.Slow)
	}
	if err := parseMongoOut("MongoServerError: Authentication failed.", &d); err == nil || !strings.Contains(err.Error(), "Authentication failed") {
		t.Fatalf("no marker: %v", err)
	}
	var k struct{ Killed bool }
	if err := parseMongoOut(mongoInsightsSep+`{"killed":true}`, &k); err != nil || !k.Killed {
		t.Fatal(k, err)
	}
}

func TestMongoScripts(t *testing.T) {
	// The password comes from the environment, never the script.
	for _, s := range []string{mongoInsightsScript(), mongoKillScript(42), mongoResetScript()} {
		if !strings.Contains(s, "process.env.FLOTILA_PW") || !strings.Contains(s, mongoInsightsSep) {
			t.Fatalf("script:\n%s", s)
		}
	}
	if s := mongoKillScript(42); !strings.Contains(s, "clientOps({opid: 42})") || !strings.Contains(s, "killOp") {
		t.Fatalf("kill:\n%s", s)
	}
	if s := mongoInsightsScript(); !strings.Contains(s, `["admin","config","local"]`) || !strings.Contains(s, "$collStats") {
		t.Fatalf("insights:\n%s", s)
	}
}
