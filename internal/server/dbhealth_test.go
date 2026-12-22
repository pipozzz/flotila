package server

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseDBHealth(t *testing.T) {
	var h store.DBHealth
	pg := `{"connections" : 12, "max_connections" : 100, "longest" : {"pid":4711,"user":"app","database":"shop","state":"idle in transaction","seconds":2400.5,"query":"UPDATE items SET n = 1"}}` + "\n"
	if err := parsePGHealth(pg, &h); err != nil {
		t.Fatal(err)
	}
	if h.Connections != 12 || h.MaxConnections != 100 || h.Longest == nil || h.Longest.PID != 4711 || h.Longest.Seconds != 2400.5 ||
		h.Longest.State != "idle in transaction" || h.Longest.Query != "UPDATE items SET n = 1" {
		t.Fatalf("%+v %+v", h, h.Longest)
	}
	if err := parsePGHealth(`{"connections" : 3, "max_connections" : 100, "longest" : null}`, &h); err != nil || h.Longest != nil || h.Connections != 3 {
		t.Fatalf("%+v %v", h, err)
	}
	if err := parsePGHealth("psql: error", &h); err == nil {
		t.Fatal("garbage parsed")
	}

	sep := myInsightsSep
	my := sep + "max\n151\n" + sep + "conn\nThreads_connected\t9\n" + sep + "longest\n42\tapp\tshop\tSleep\t95\tUPDATE t SET a = 'x\\ty'\n"
	h = store.DBHealth{}
	if err := parseMyHealth(my, &h); err != nil {
		t.Fatal(err)
	}
	if h.MaxConnections != 151 || h.Connections != 9 || h.Longest == nil || h.Longest.PID != 42 || h.Longest.Seconds != 95 ||
		h.Longest.State != "Sleep" || h.Longest.Query != "UPDATE t SET a = 'x\ty'" {
		t.Fatalf("%+v %+v", h, h.Longest)
	}
	if err := parseMyHealth(sep+"max\n151\n"+sep+"conn\nThreads_connected\t2\n"+sep+"longest\n", &h); err != nil || h.Longest != nil || h.Connections != 2 {
		t.Fatalf("%+v %v", h, err)
	}
	if err := parseMyHealth("ERROR 1045", &h); err == nil {
		t.Fatal("garbage parsed")
	}
	q := myHealthSQL()
	for _, s := range []string{sep + "max", sep + "conn", sep + "longest", "INNODB_TRX", "SQL_NO_CACHE", "CONNECTION_ID()"} {
		if !strings.Contains(q, s) {
			t.Errorf("myHealthSQL has no %q", s)
		}
	}
}

func TestReplicaLags(t *testing.T) {
	members := []dbMember{
		{Member: 0, Group: "db", Primary: true, Role: "primary", Status: "running"},
		{Member: 1, Group: "db-1", Role: "replica", Status: "running", Streaming: true, LagSeconds: 900}, // idle primary: caught up
		{Member: 2, Group: "db-2", Role: "replica", Status: "running", Streaming: true, LagBytes: 4096, LagSeconds: 75},
		{Member: 3, Group: "db-3", Status: "pending"},
	}
	r := replicaLags("postgres", members)
	if len(r) != 2 || r[0].Group != "db-1" || r[0].Seconds != 0 || r[1].Seconds != 75 || r[1].Bytes != 4096 {
		t.Fatalf("%+v", r)
	}
	r = replicaLags("mysql", []dbMember{{Member: 1, Group: "db-1", Role: "replica", Status: "running", LagSeconds: 30}})
	if len(r) != 1 || r[0].Seconds != 30 || r[0].Streaming {
		t.Fatalf("%+v", r)
	}
}

func TestDBHealthAlerts(t *testing.T) {
	now := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)
	recs := []*store.DBHealth{
		{DB: "shop--prod--db", Kind: "postgres", Measured: now.Add(-time.Minute), Connections: 85, MaxConnections: 100,
			Longest: &store.LongTxn{PID: 7, User: "app", State: "idle in transaction", Seconds: 2700, Query: "secret literal"},
			Replicas: []store.ReplicaLag{{Member: 1, Group: "db-1", Streaming: true, Seconds: 90}, {Member: 2, Group: "db-2"},
				{Member: 3, Group: "db-3", Error: "exec failed"}}},
		{DB: "shop--prod--old", Kind: "mysql", Measured: now.Add(-time.Hour), Connections: 150, MaxConnections: 151}, // stale
		{DB: "blog--prod--db", Kind: "mysql", Measured: now, Connections: 5, MaxConnections: 151,
			Longest: &store.LongTxn{PID: 3, Seconds: 10, State: "Query"}},
		{DB: "gone", Measured: now, Connections: 99, MaxConnections: 100}, // not a database
		{DB: "shop--prod--new", Error: "the database is not running"},     // never measured
	}
	refs := map[string]workloadRef{"shop--prod--db": {"shop", "prod", "db"}, "shop--prod--old": {"shop", "prod", "old"},
		"blog--prod--db": {"blog", "prod", "db"}, "shop--prod--new": {"shop", "prod", "new"}}
	obs := dbHealthObservations(recs, refs, now)
	// shop db: connections, long transaction, two replicas; blog: connections, long transaction.
	if len(obs) != 6 {
		t.Fatalf("%d: %+v", len(obs), obs)
	}
	cs := conditions(builtinRules(), obs)
	keys := map[string]condition{}
	for _, c := range cs {
		keys[c.Key] = c
	}
	if len(cs) != 4 {
		t.Fatalf("%+v", cs)
	}
	c, ok := keys["db_connections/shop--prod--db"]
	if !ok || c.Project != "shop" || !strings.Contains(c.Detail, "85 of 100") || c.For != 300*time.Second {
		t.Fatalf("%+v", c)
	}
	c, ok = keys["db_long_transaction/shop--prod--db"]
	if !ok || !strings.Contains(c.Detail, "45 min") || !strings.Contains(c.Detail, "30 min") || !strings.Contains(c.Detail, "session 7 of user app") ||
		strings.Contains(c.Detail, "secret literal") {
		t.Fatalf("%+v", c)
	}
	if c, ok = keys["db_replication_lag/shop--prod--db/db-1"]; !ok || !strings.Contains(c.Detail, "90 s behind") {
		t.Fatalf("%+v", c)
	}
	if c, ok = keys["db_replication_lag/shop--prod--db/db-2"]; !ok || !strings.Contains(c.Detail, "not replicating") {
		t.Fatalf("%+v", c)
	}

	// Rules in force for a database: the lowest threshold in its scope.
	rules := append(builtinRules(), &store.AlertRule{Name: "shop-conn", Kind: "db_connections", Threshold: 60, Project: "shop"},
		&store.AlertRule{Name: "blog-conn", Kind: "db_connections", Threshold: 50, Project: "blog"},
		&store.AlertRule{Name: "off", Kind: "db_long_transaction", Threshold: 1, Disabled: true})
	th := dbHealthThresholds(rules, &app.Database{ID: "shop--prod--db", Project: "shop", Environment: "prod", Name: "db"})
	if th["db_connections"].Rule != "shop-conn" || th["db_connections"].Threshold != 60 || th["db_long_transaction"].Threshold != 1800 ||
		th["db_replication_lag"].Threshold != 60 || th["db_replication_lag"].ForSeconds != 120 {
		t.Fatalf("%+v", th)
	}

	// The database's alerts from the notify state.
	st := &store.NotifyState{
		Pending: map[string]time.Time{"db_connections/shop--prod--db": now, "db_replication_lag/shop--prod--db/db-1": now,
			"db_long_transaction/shop--prod--db#mine": now, "db_connections/shop--prod--dbx": now, "memory_high/shop--prod--db/db": now},
		Firing: map[string]store.Alert{"db_replication_lag/shop--prod--db/db-1": {Detail: "behind", Since: now.Add(-time.Minute)}},
	}
	as := dbAlerts(st, "shop--prod--db")
	if len(as) != 3 || as[0].State != "firing" || as[0].Kind != "db_replication_lag" || as[0].Detail != "behind" {
		t.Fatalf("%+v", as)
	}
	var mine bool
	for _, a := range as {
		mine = mine || a.Rule == "mine" && a.Kind == "db_long_transaction" && a.State == "pending"
	}
	if !mine {
		t.Fatalf("named rule: %+v", as)
	}
	if fmtSeconds(30) != "30 s" || fmtSeconds(600) != "10 min" || fmtSeconds(5*3600) != "5.0 h" || fmtSeconds(math.MaxFloat64) == "" {
		t.Fatal("fmtSeconds")
	}
}
