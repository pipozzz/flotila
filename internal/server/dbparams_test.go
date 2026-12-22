package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestParamsParse(t *testing.T) {
	m := parseRedisConfig("maxclients\n10000\nnotify-keyspace-events\n\nhz\n10\n")
	if m["maxclients"] != "10000" || m["notify-keyspace-events"] != "" || m["hz"] != "10" {
		t.Fatalf("redis: %v", m)
	}
	if m := parseRedisConfig("hz\n10\nnotify-keyspace-events\n\n"); m["hz"] != "10" || len(m) != 2 {
		t.Fatalf("redis, empty last: %v", m)
	}
	if m := parseTabPairs("max_connections\t151\nperformance_schema\tON\n"); m["max_connections"] != "151" || m["performance_schema"] != "ON" {
		t.Fatalf("mysql: %v", m)
	}
	q := pgParamsQuery(paramNames("postgres"))
	if !strings.Contains(q, "'work_mem'") || !strings.Contains(q, "'shared_preload_libraries'") {
		t.Fatalf("pg query: %s", q)
	}
	if s := mongoParamsScript(); !strings.Contains(s, `"cursorTimeoutMillis"`) || strings.Contains(s, `"maxConns"]`) {
		t.Fatalf("mongo script: %s", s)
	}
}

func TestParamsRows(t *testing.T) {
	d := &app.Database{ID: "p--e--db", Kind: "postgres", Params: app.DBParams{"work_mem": "8MB"}}
	v := paramsRows(d, map[string]string{"work_mem": "8MB", "max_connections": "100", "shared_preload_libraries": "pg_stat_statements"})
	i := slices.IndexFunc(v.Params, func(r paramRow) bool { return r.Name == "work_mem" })
	if i < 0 || v.Params[i].Value != "8MB" || v.Params[i].Current != "8MB" {
		t.Fatalf("rows: %+v", v.Params)
	}
	if len(v.Managed) != 2 || v.Managed[0].Current != "pg_stat_statements" || v.Managed[0].Reason == "" {
		t.Fatalf("managed: %+v", v.Managed)
	}
	if v := paramsRows(&app.Database{Kind: "mongodb"}, nil); len(v.Params) == 0 || len(v.Managed) != 0 {
		t.Fatalf("mongo: %+v", v)
	}
}

func TestParamsPlanDiff(t *testing.T) {
	a := &app.Database{Kind: "postgres", Version: "17", Params: app.DBParams{"work_mem": "8MB"}}
	b := &app.Database{Kind: "postgres", Version: "17", Params: app.DBParams{"work_mem": "16MB", "jit": "off"}}
	if f := diff(canonDB(a), canonDB(b)); strings.Join(f, ",") != "params.jit,params.work_mem" {
		t.Fatalf("diff: %v", f)
	}
	if f := diff(canonDB(a), canonDB(a)); len(f) != 0 {
		t.Fatalf("no diff: %v", f)
	}
}
