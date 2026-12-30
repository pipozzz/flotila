package render

import (
	"strconv"
	"strings"
	"testing"
	"text/template"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func stableDB(kind string) *app.Database {
	return &app.Database{ID: "shop--production--main", Name: "main", Project: "shop", Environment: "production", Kind: kind, Version: "17-alpine",
		CPU: 500, MemoryMB: 512, Replicas: 1, MemberPort: 11010}
}

func TestStableDatabaseJob(t *testing.T) {
	for _, kind := range app.FailoverKinds {
		j := DBJob(stableDB(kind))
		for _, tg := range j.TaskGroups {
			n := tg.Networks[0]
			if len(n.DynamicPorts) != 0 || len(n.ReservedPorts) != 1 || n.ReservedPorts[0].Value != 11010 || n.ReservedPorts[0].To != app.Kinds[kind].Port {
				t.Fatalf("%s: ports %+v", kind, n)
			}
			if len(tg.Services) != 2 {
				t.Fatalf("%s: %d services", kind, len(tg.Services))
			}
			ro := tg.Services[1].Checks[0].Args[1]
			if !strings.Contains(ro, "PRIMARY=") || !strings.HasPrefix(ro, "( ") {
				t.Fatalf("%s: the primary does not serve readers without a replica: %s", kind, ro)
			}
		}
	}
	for _, kind := range app.StableKinds { // one server
		d := stableDB(kind)
		d.Replicas = 0
		tg := DBJob(d).TaskGroups[0]
		if n := tg.Networks[0]; len(n.DynamicPorts) != 0 || len(n.ReservedPorts) != 1 || n.ReservedPorts[0].Value != 11010 || n.ReservedPorts[0].To != app.Kinds[kind].Port {
			t.Fatalf("%s: ports %+v", kind, n)
		}
		if len(tg.Services) != 1 || *tg.Name != "db" {
			t.Fatalf("%s: not a single server: %+v", kind, tg)
		}
	}
	d := stableDB("postgres")
	d.MemberPort = 0
	if n := DBJob(d).TaskGroups[0].Networks[0]; len(n.ReservedPorts) != 0 {
		t.Fatal("a fixed port without a stable address")
	}
}

func TestStablePooler(t *testing.T) {
	d := stableDB("postgres")
	d.Pooler = &app.DBPooler{Mode: "transaction", PoolSize: 20, MaxClients: 100}
	tg := DBJob(d).TaskGroups[2]
	if tg.Networks[0].ReservedPorts[0].Value != 11011 {
		t.Fatalf("%+v", tg.Networks[0])
	}
	ini := *tg.Tasks[0].Templates[0].EmbeddedTmpl
	if !strings.Contains(ini, "* = host=shop--production--main.service.consul port=11010\n") || strings.Contains(ini, "{{") {
		t.Fatal(ini)
	}
	if tg.Tasks[0].Config["dns_servers"] == nil {
		t.Fatal("no resolver")
	}
}

// render the links of an app the way Nomad does, without Consul.
func renderLinks(t *testing.T, a *app.App) string {
	t.Helper()
	type v struct{ Value string }
	tpl := template.Must(template.New("").Funcs(template.FuncMap{
		"nomadVar":   func(string) map[string]v { return map[string]v{"shop--production--main": {"pw"}} },
		"service":    func(string) []any { t.Fatal("asks Consul"); return nil },
		"toJSON":     func(s any) string { return strconv.Quote(toString(s)) },
		"sprig_list": func(l ...any) []any { return l },
		"sprig_dict": func(kv ...any) map[string]any { return map[string]any{kv[0].(string): kv[1], kv[2].(string): kv[3]} },
	}).Parse(*linkTemplate(a, "p").EmbeddedTmpl))
	var b strings.Builder
	if err := tpl.Execute(&b, nil); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func toString(v any) string {
	if n, ok := v.(int); ok {
		return strconv.Itoa(n)
	}
	return v.(string)
}

func TestStableLinks(t *testing.T) {
	db := "shop--production--main"
	a := &app.App{ID: "shop--production--web", Project: "shop", Environment: "production", Name: "web", Image: "x:1", Databases: []app.DBLink{
		{DB: db, Name: "main", Kind: "postgres", Env: "DATABASE_URL", EnvParts: map[string]string{"host": "DB_HOST", "port": "DB_PORT"}, Port: 11010},
		{DB: db, Name: "main", Kind: "postgres", Env: "RO_URL", Replica: true, Port: 11010},
		{DB: db, Name: "main", Kind: "postgres", Env: "POOL_URL", Pooled: true, Port: 11010},
	}, Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64}}}
	got := renderLinks(t, a)
	for _, want := range []string{
		`DATABASE_URL="postgres://app:pw@shop--production--main.service.consul:11010/main`,
		`RO_URL="postgres://app:pw@shop--production--main--ro.service.consul:11010/main`,
		`POOL_URL="postgres://app:pw@shop--production--main--pool.service.consul:11011/main`,
		`DB_HOST="shop--production--main.service.consul"`, `DB_PORT="11010"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	check := func(task *api.Task, want bool) {
		t.Helper()
		if (task.Config["dns_servers"] != nil) != want || (task.Config["sysctl"] != nil) != want || (len(task.Constraints) == 1) != want {
			t.Errorf("task %s: %+v, constraints %d", task.Name, task.Config, len(task.Constraints))
		}
	}
	c := app.Cron{Name: "job", Schedule: "@daily", Command: []string{"x"}, CPU: 100, MemoryMB: 64}
	check(AppJob(a).TaskGroups[0].Tasks[0], true)
	check(CronJob(a, c).TaskGroups[0].Tasks[0], true)
	for i := range a.Databases {
		a.Databases[i].Port = 0
	}
	check(AppJob(a).TaskGroups[0].Tasks[0], false)
	check(CronJob(a, c).TaskGroups[0].Tasks[0], false)
}
