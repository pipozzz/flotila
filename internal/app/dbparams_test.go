package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func paramsDB(kind string, p DBParams) *Database {
	d := &Database{ID: "p--prod--d", Project: "p", Environment: "prod", Name: "d", Kind: kind, MemoryMB: 1024, Params: p}
	d.Defaults()
	return d
}

func TestDBParamsJSON(t *testing.T) {
	var d Database
	if err := json.Unmarshal([]byte(`{"params":{"max_connections":200,"jit":false,"work_mem":"8MB","x":null,"f":0.5}}`), &d); err != nil {
		t.Fatal(err)
	}
	if d.Params["max_connections"] != "200" || d.Params["jit"] != "false" || d.Params["work_mem"] != "8MB" || d.Params["x"] != "" || d.Params["f"] != "0.5" {
		t.Fatalf("params: %v", d.Params)
	}
	if err := json.Unmarshal([]byte(`{"params":{"a":[1]}}`), &d); err == nil {
		t.Fatal("a list accepted")
	}
}

func TestDBParamsPostgres(t *testing.T) {
	ins := true
	d := paramsDB("postgres", DBParams{"Max_Connections": "200", "work_mem": "8mb", "jit": "false", "statement_timeout": "30S", "random_page_cost": "1.1", "empty": " "})
	d.Insights = &ins
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.Params["max_connections"] != "200" || d.Params["work_mem"] != "8MB" || d.Params["jit"] != "off" || d.Params["statement_timeout"] != "30s" || len(d.Params) != 5 {
		t.Fatalf("normalized: %v", d.Params)
	}
	got := strings.Join(d.PGArgs(), " ")
	want := "-c shared_preload_libraries=pg_stat_statements -c pg_stat_statements.track=top -c track_io_timing=on -c jit=off -c max_connections=200 -c random_page_cost=1.1 -c statement_timeout=30s -c work_mem=8MB"
	if got != want {
		t.Fatalf("args:\n%s\nwant\n%s", got, want)
	}
	// Params alone (no preload) still render.
	if a := paramsDB("postgres", DBParams{"jit": "on"}).PGArgs(); strings.Join(a, " ") != "-c jit=on" {
		t.Fatalf("params alone: %v", a)
	}
	for _, c := range []struct {
		p    DBParams
		want string
	}{
		{DBParams{"shared_preload_libraries": "foo"}, "insights"},
		{DBParams{"Track_IO_Timing": "on"}, "insights"},
		{DBParams{"wal_level": "minimal"}, "replicas"},
		{DBParams{"fsync": "off"}, "not on the allow list"},
		{DBParams{"max_connections": "5"}, "out of range"},
		{DBParams{"max_connections": "lots"}, "a number"},
		{DBParams{"work_mem": "8 MB"}, "kB, MB"},
		{DBParams{"work_mem": "32kB"}, "out of range"},
		{DBParams{"shared_buffers": "1GB"}, "memory_mb"},
		{DBParams{"log_statement": "some"}, "one of none"},
		{DBParams{"jit": "maybe"}, "on or off"},
		{DBParams{"statement_timeout": "1w"}, "ms, s"},
		{DBParams{"checkpoint_timeout": "10s"}, "out of range"},
		{DBParams{"bad name!": "1"}, "invalid name"},
	} {
		err := paramsDB("postgres", c.p).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.p, err, c.want)
		}
	}
	if err := paramsDB("postgres", DBParams{"shared_buffers": "256MB", "checkpoint_timeout": "15min", "wal_buffers": "-1", "effective_cache_size": "98304"}).Validate(); err != nil {
		t.Fatal(err)
	}
	old := paramsDB("postgres", DBParams{"idle_session_timeout": "1h"})
	old.Version = "13-alpine"
	if err := old.Validate(); err == nil || !strings.Contains(err.Error(), "Postgres 14") {
		t.Fatalf("version: %v", err)
	}
	if err := paramsDB("clickhouse", DBParams{"x": "1"}).Validate(); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("clickhouse: %v", err)
	}
}

func TestDBParamsPooler(t *testing.T) {
	d := paramsDB("postgres", DBParams{"max_connections": "50"})
	d.Pooler = &DBPooler{PoolSize: 40}
	d.Defaults()
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "pooler.pool_size: 1-30") {
		t.Fatalf("pool over max_connections: %v", err)
	}
	d.Params["max_connections"] = "500"
	d.Pooler.PoolSize = 200
	if err := d.Validate(); err != nil {
		t.Fatalf("a larger pool with more connections: %v", err)
	}
	d.Params = nil
	if err := d.Validate(); err == nil {
		t.Fatal("a pool of 200 with 100 connections")
	}
}

func TestDBParamsMySQL(t *testing.T) {
	d := paramsDB("mysql", DBParams{"innodb-buffer-pool-size": "512m", "slow_query_log": "true", "long_query_time": "0.5", "transaction_isolation": "read-committed", "max_execution_time": "5000"})
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(d.MyArgs(), " ")
	want := "--innodb-buffer-pool-size=512M --long-query-time=0.5 --max-execution-time=5000 --slow-query-log=ON --transaction-isolation=READ-COMMITTED"
	if got != want {
		t.Fatalf("args:\n%s\nwant\n%s", got, want)
	}
	off := false
	d.Insights = &off
	if a := d.MyArgs(); a[0] != "--performance-schema=OFF" || len(a) != 6 {
		t.Fatalf("insights off first: %v", a)
	}
	for _, c := range []struct {
		kind string
		p    DBParams
		want string
	}{
		{"mysql", DBParams{"performance_schema": "ON"}, "use insights"},
		{"mariadb", DBParams{"gtid-mode": "ON"}, "replicas"},
		{"mysql", DBParams{"innodb_buffer_pool_size": "2G"}, "memory_mb"},
		{"mysql", DBParams{"max_statement_time": "1"}, "allow list"},
		{"mariadb", DBParams{"max_execution_time": "1"}, "allow list"},
		{"mysql", DBParams{"innodb_flush_log_at_trx_commit": "3"}, "one of"},
		{"mysql", DBParams{"max_allowed_packet": "2G"}, "out of range"},
	} {
		err := paramsDB(c.kind, c.p).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: %v, want %q", c.kind, c.p, err, c.want)
		}
	}
	m := paramsDB("mariadb", DBParams{"max_statement_time": "2.5", "innodb_log_file_size": "256M"})
	if err := m.Validate(); err != nil || strings.Join(m.MyArgs(), " ") != "--innodb-log-file-size=256M --max-statement-time=2.5" {
		t.Fatalf("mariadb: %v %v", err, m.MyArgs())
	}
}

func TestDBParamsMongo(t *testing.T) {
	d := paramsDB("mongodb", DBParams{"wiredtigercachesizegb": "0.5", "notablescan": "on", "cursorTimeoutMillis": "60000"})
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if a := strings.Join(d.MongoArgs(), " "); a != "mongod --setParameter cursorTimeoutMillis=60000 --setParameter notablescan=true --wiredTigerCacheSizeGB=0.5" {
		t.Fatalf("args: %s", a)
	}
	d.Profile = &MongoProfile{SlowMS: 50}
	if a := strings.Join(d.MongoArgs(), " "); !strings.HasPrefix(a, "mongod --profile=1 --slowms=50 --setParameter") {
		t.Fatalf("with profile: %s", a)
	}
	if err := paramsDB("mongodb", DBParams{"slowms": "10"}).Validate(); err == nil || !strings.Contains(err.Error(), "profile.slowms") {
		t.Fatalf("slowms: %v", err)
	}
	if err := paramsDB("mongodb", DBParams{"wiredTigerCacheSizeGB": "1"}).Validate(); err == nil || !strings.Contains(err.Error(), "memory_mb") {
		t.Fatalf("cache over memory: %v", err)
	}
	if paramsDB("mongodb", nil).MongoArgs() != nil {
		t.Fatal("no args without profile and params")
	}
}

func TestDBParamsRedis(t *testing.T) {
	d := paramsDB("valkey", DBParams{"maxclients": "500", "notify_keyspace_events": "Ex$", "lazyfree-lazy-user-del": "true"})
	d.Redis = &RedisSettings{MaxMemory: "100mb"}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if a := d.RedisArgs(); a != "--maxmemory 100mb --lazyfree-lazy-user-del 'yes' --maxclients '500' --notify-keyspace-events 'Ex$'" {
		t.Fatalf("args: %s", a)
	}
	if a := paramsDB("redis", DBParams{"hz": "20"}).RedisArgs(); a != "--maxmemory 614mb --hz '20'" {
		t.Fatalf("params alone: %s", a)
	}
	for _, c := range []struct {
		p    DBParams
		want string
	}{
		{DBParams{"maxmemory": "1mb"}, "redis.maxmemory"},
		{DBParams{"maxmemory_policy": "noeviction"}, "redis.maxmemory_policy"},
		{DBParams{"requirepass": "x"}, "password"},
		{DBParams{"notify-keyspace-events": "E'x"}, "letters"},
		{DBParams{"hz": "1000"}, "out of range"},
	} {
		err := paramsDB("redis", c.p).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.p, err, c.want)
		}
	}
}

func TestDBParamDefsSane(t *testing.T) {
	for kind, defs := range ParamDefs {
		seen := map[string]bool{}
		for _, p := range defs {
			if seen[paramFold(p.Name)] {
				t.Errorf("%s: %s twice", kind, p.Name)
			}
			seen[paramFold(p.Name)] = true
			if n, _ := managedParam(kind, p.Name); n != "" {
				t.Errorf("%s: %s is allowed and managed", kind, p.Name)
			}
			if !paramNameRe.MatchString(p.Name) || p.Help == "" {
				t.Errorf("%s: %s: name or help", kind, p.Name)
			}
			if p.Type == "enum" && len(p.Values) == 0 || p.Type == "bytes" && unitBytes(p.Unit) == 0 && kind != "redis" && kind != "valkey" {
				t.Errorf("%s: %s: values or unit", kind, p.Name)
			}
		}
	}
}
