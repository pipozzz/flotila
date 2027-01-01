package render

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobServices(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "acme/api:1",
		Databases: []app.DBLink{{DB: app.MakeID("shop", "staging", "pg"), Name: "pg", Env: "DATABASE_URL", Kind: "postgres"}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 64, Health: "/up", Domains: []string{"api.example.com"}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Command: []string{"bin/jobs", "--queue", "default"},
				Volumes: []app.Volume{{Name: "q", Path: "/q"}}},
		}}
	job := AppJob(a)
	if *job.ID != a.ID || len(job.TaskGroups) != 2 {
		t.Fatalf("job %s groups %d", *job.ID, len(job.TaskGroups))
	}
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	if web.Services[0].Name != "shop--staging--api-web" || web.Services[0].Tags[1] != DomainTag+"api.example.com" {
		t.Fatalf("web service %+v", web.Services[0])
	}
	if len(worker.Services) != 0 || len(worker.Networks) != 0 || *worker.Update.HealthCheck != "task_states" {
		t.Fatal("worker should have no service, port or check")
	}
	task := worker.Tasks[0]
	if task.Config["command"] != "bin/jobs" || len(task.Config["args"].([]string)) != 2 {
		t.Fatalf("command %v", task.Config)
	}
	if worker.Volumes["q"].Source != "shop--staging--api.worker.q-data" || *worker.Update.Canary != 0 {
		t.Fatal("worker volume")
	}
	// Each group reads the link passwords from its own path.
	for _, tg := range job.TaskGroups {
		found := false
		for _, tp := range tg.Tasks[0].Templates {
			if *tp.DestPath == "secrets/links.env" {
				found = true
				want := `nomad/jobs/shop--staging--api/` + *tg.Name
				if !contains(*tp.EmbeddedTmpl, want) || !contains(*tp.EmbeddedTmpl, `/pg"`) {
					t.Errorf("%s link template: %s", *tg.Name, *tp.EmbeddedTmpl)
				}
			}
		}
		if !found {
			t.Errorf("%s: no link template", *tg.Name)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestCronJob(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "production", "web"), Name: "web", Project: "shop", Environment: "production",
		Image: "acme/web:2", Env: map[string]string{"A": "1"},
		Databases: []app.DBLink{{DB: app.MakeID("shop", "production", "pg"), Name: "pg", Env: "DATABASE_URL", Kind: "postgres"}}}
	c := app.Cron{Name: "report", Schedule: "0 6 * * 1", TimeZone: "Europe/Bratislava", Command: []string{"bin/report", "--weekly"}, CPU: 100, MemoryMB: 128, Suspended: true}
	job := CronJob(a, c)
	if *job.ID != "shop--production--web--cron-report" || *job.Type != "batch" || job.Periodic == nil {
		t.Fatalf("job %s %s", *job.ID, *job.Type)
	}
	p := job.Periodic
	if *p.Spec != c.Schedule || *p.TimeZone != c.TimeZone || *p.Enabled || !*p.ProhibitOverlap {
		t.Fatalf("periodic %+v", p)
	}
	if job.Meta["flotila"] != "cron" || job.Meta["flotila.app"] != a.ID || job.Meta["flotila.cron"] != "report" {
		t.Fatalf("meta %v", job.Meta)
	}
	tg := job.TaskGroups[0]
	task := tg.Tasks[0]
	if *tg.Name != CronGroup || *tg.RestartPolicy.Attempts != 0 || *tg.ReschedulePolicy.Attempts != 0 {
		t.Fatal("a run must not be retried")
	}
	if task.Config["image"] != "acme/web:2" || task.Config["command"] != "bin/report" || task.Config["args"].([]string)[0] != "--weekly" {
		t.Fatalf("task %v", task.Config)
	}
	if len(task.Templates) != 3 || !strings.Contains(*task.Templates[0].EmbeddedTmpl, `"nomad/jobs/`+*job.ID+`"`) ||
		!strings.Contains(*task.Templates[1].EmbeddedTmpl, LinkPath(*job.ID, CronGroup)) {
		t.Fatal("env and links must come from the cron job's own variables")
	}
	if !strings.Contains(*task.Templates[2].EmbeddedTmpl, `"`+PullAuthPath(*job.ID, CronGroup)+`"`) || task.Config["auth"] == nil {
		t.Fatal("pull credentials must come from the cron task's own path")
	}
}

func TestPullAuth(t *testing.T) {
	a := &app.App{ID: "shop--prod--web", Image: "ghcr.io/acme/web:1"}
	a.Services = []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 128}}
	task := AppJob(a).TaskGroups[0].Tasks[0]
	if len(task.Templates) != 1 || *task.Templates[0].DestPath != "secrets/registry.env" || !*task.Templates[0].Envvars {
		t.Fatalf("templates %v", task.Templates)
	}
	tmpl := *task.Templates[0].EmbeddedTmpl
	if !strings.Contains(tmpl, `nomadVarExists "nomad/jobs/shop--prod--web/web/app"`) || !strings.Contains(tmpl, `FLOTILA_REGISTRY_PASSWORD=""`) {
		t.Fatalf("template %s", tmpl)
	}
	auth := task.Config["auth"].([]map[string]any)[0]
	if auth["username"] != "${FLOTILA_REGISTRY_USERNAME}" || auth["password"] != "${FLOTILA_REGISTRY_PASSWORD}" {
		t.Fatalf("auth %v", auth)
	}
}

// Tasks whose templates look up Consul services need a consul block, or
// Nomad gives their templates no Consul token when Consul ACLs are on.
func TestConsulReaders(t *testing.T) {
	linked := &app.App{ID: app.MakeID("shop", "prod", "api"), Name: "api", Image: "acme/api:1",
		Databases: []app.DBLink{{DB: app.MakeID("shop", "prod", "pg"), Name: "pg", Env: "DATABASE_URL", Kind: "postgres"}},
		Services:  []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64}}}
	if AppJob(linked).TaskGroups[0].Tasks[0].Consul == nil {
		t.Error("app with a database link: no consul block")
	}
	cron := CronJob(linked, app.Cron{Name: "nightly", Schedule: "0 3 * * *", Command: []string{"true"}, CPU: 100, MemoryMB: 64})
	if cron.TaskGroups[0].Tasks[0].Consul == nil {
		t.Error("cron job with a database link: no consul block")
	}
	plain := &app.App{ID: "site", Name: "site", Image: "nginx", Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64}}}
	if AppJob(plain).TaskGroups[0].Tasks[0].Consul != nil {
		t.Error("app without links: consul block")
	}
	d := &app.Database{ID: app.MakeID("shop", "prod", "pg"), Name: "pg", Kind: "postgres", Backup: &app.DBBackup{Schedule: "@daily", KeepDaily: 7}}
	for _, tk := range DBBackupJob(d).TaskGroups[0].Tasks {
		if (tk.Name == "dump") != (tk.Consul != nil) {
			t.Errorf("backup task %s consul %v", tk.Name, tk.Consul)
		}
	}
	found := false
	for _, tk := range RestoreJob(d, "r1", "abc123", false, false).TaskGroups[0].Tasks {
		for _, tp := range tk.Templates {
			if strings.Contains(*tp.EmbeddedTmpl, "range service") {
				found = true
				if tk.Consul == nil {
					t.Errorf("restore task %s reads Consul without a consul block", tk.Name)
				}
			}
		}
	}
	if !found {
		t.Error("restore job: no Consul lookup found")
	}
}

func TestDBJobExtensions(t *testing.T) {
	d := &app.Database{ID: "shop--prod--pg", Name: "pg", Kind: "postgres", Version: "17-alpine", CPU: 500, MemoryMB: 512}
	if tasks := DBJob(d).TaskGroups[0].Tasks; len(tasks) != 1 || tasks[0].Config["image"] != "postgres:17-alpine" {
		t.Fatalf("plain postgres: %v", tasks)
	}
	d.Extensions = []string{"vector"}
	tasks := DBJob(d).TaskGroups[0].Tasks
	if len(tasks) != 2 || tasks[0].Config["image"] != "pgvector/pgvector:pg17" || tasks[1].Config["image"] != "pgvector/pgvector:pg17" {
		t.Fatalf("tasks %v", tasks)
	}
	setup := tasks[1]
	script := setup.Config["args"].([]string)[0]
	if setup.Lifecycle == nil || setup.Lifecycle.Hook != "poststart" || setup.Lifecycle.Sidecar ||
		!strings.Contains(script, `CREATE EXTENSION IF NOT EXISTS "vector";`) || !strings.Contains(script, `REINDEX DATABASE "pg"`) {
		t.Fatalf("setup %v %s", setup.Lifecycle, script)
	}
}

func TestMariaDB(t *testing.T) {
	d := &app.Database{ID: "shop--prod--maria", Name: "maria", Kind: "mariadb", Version: "11.4", CPU: 500, MemoryMB: 512,
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}
	task := DBJob(d).TaskGroups[0].Tasks[0]
	if task.Config["image"] != "mariadb:11.4" || task.Env["MARIADB_USER"] != "app" || task.Env["MARIADB_DATABASE"] != "maria" ||
		!strings.Contains(*task.Templates[0].EmbeddedTmpl, "MARIADB_ROOT_PASSWORD") {
		t.Fatalf("task %v %v", task.Config, task.Env)
	}
	var dump, load string
	for _, tg := range DBBackupJob(d).TaskGroups {
		for _, tk := range tg.Tasks {
			if a, ok := tk.Config["args"].([]string); ok {
				dump += strings.Join(a, " ")
			}
		}
	}
	for _, tg := range RestoreJob(d, "r1", "abcd1234", false, false).TaskGroups {
		for _, tk := range tg.Tasks {
			if a, ok := tk.Config["args"].([]string); ok {
				load += strings.Join(a, " ")
			}
		}
	}
	if !strings.Contains(dump, "mariadb-dump") || !strings.Contains(dump, "--single-transaction") || !strings.Contains(load, `mariadb -h "$DBHOST"`) || !strings.Contains(load, "dump.sql") {
		t.Fatalf("dump %q\nload %q", dump, load)
	}
}

func TestMongoDB(t *testing.T) {
	d := &app.Database{ID: "shop--prod--docs", Name: "docs", Kind: "mongodb", Version: "8.2", CPU: 500, MemoryMB: 1024,
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}
	task := DBJob(d).TaskGroups[0].Tasks[0]
	if task.Config["image"] != "mongo:8.2" || task.Env["MONGO_INITDB_ROOT_USERNAME"] != "app" ||
		!strings.Contains(*task.Templates[0].EmbeddedTmpl, "MONGO_INITDB_ROOT_PASSWORD=") {
		t.Fatalf("task %v %v", task.Config, task.Env)
	}
	args := func(j *api.Job) string {
		var s string
		for _, tg := range j.TaskGroups {
			for _, tk := range tg.Tasks {
				if a, ok := tk.Config["args"].([]string); ok {
					s += strings.Join(a, " ")
				}
			}
		}
		return s
	}
	dump, load := args(DBBackupJob(d)), args(RestoreJob(d, "r1", "abcd1234", false, false))
	if !strings.Contains(dump, `mongodump "$@"`) || !strings.Contains(dump, "--db docs --archive=/alloc/data/dump.archive") || strings.Contains(dump, "--password") {
		t.Fatalf("dump %q", dump)
	}
	if !strings.Contains(load, `--nsTo='docs.$coll$'`) || !strings.Contains(load, "--drop") || !strings.Contains(load, "dump.archive") {
		t.Fatalf("load %q", load)
	}
	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{{DB: d.ID, Name: "docs", Kind: "mongodb", Env: "MONGODB_URL"}}}
	if tmpl := *linkTemplate(a, "p").EmbeddedTmpl; !strings.Contains(tmpl, `mongodb://app:%s@%s/docs?authSource=admin`) {
		t.Fatalf("link %s", tmpl)
	}
}

func TestLibSQL(t *testing.T) {
	d := &app.Database{ID: "shop--prod--lite", Name: "lite", Kind: "libsql", Version: "v0.24.33", CPU: 500, MemoryMB: 256,
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}
	task := DBJob(d).TaskGroups[0].Tasks[0]
	if task.Config["image"] != "ghcr.io/tursodatabase/libsql-server:v0.24.33" || !strings.Contains(*task.Templates[0].EmbeddedTmpl, "SQLD_AUTH_JWT_KEY={{ .JWT_KEY.Value") ||
		strings.Contains(*task.Templates[0].EmbeddedTmpl, "PASSWORD") || !strings.Contains(task.Config["args"].([]string)[0], "chown sqld:sqld /var/lib/sqld") {
		t.Fatalf("task %v %s", task.Config, *task.Templates[0].EmbeddedTmpl)
	}
	for _, j := range []*api.Job{DBBackupJob(d), RestoreJob(d, "r1", "abcd1234", false, false)} {
		for _, tk := range j.TaskGroups[0].Tasks {
			if tk.Name == "dump" || tk.Name == "restore" {
				script := tk.Config["args"].([]string)[0]
				if tk.Config["image"] != curlImage || !strings.Contains(script, "/alloc/data/dump.libsql") || strings.Contains(script, "${") {
					t.Fatalf("%s: %v\n%s", tk.Name, tk.Config["image"], script)
				}
			}
		}
	}
	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{{DB: d.ID, Name: "lite", Kind: "libsql", Env: "LIBSQL_URL"}}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	if !strings.Contains(tmpl, `LIBSQL_AUTH_TOKEN={{ (index $v "shop--prod--lite").Value | toJSON }}`) || !strings.Contains(tmpl, `LIBSQL_URL={{ printf "http://%s:%d" .Address .Port`) {
		t.Fatalf("link %s", tmpl)
	}
}

func TestResolvedEnv(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "acme/api:1",
		Env:       map[string]string{"KEY": "${{auth.KEY}}"},
		EnvGroups: []string{"mail"},
		Services:  []app.Service{{Name: "web", Port: 8080, Count: 1}},
		Resolved: &app.ResolvedEnv{Env: map[string]string{"KEY": "k", "SMTP": "s"},
			Links: []app.DBLink{{DB: app.MakeID("shop", "staging", "pg"), Name: "pg", Kind: "postgres", EnvParts: map[string]string{"host": "PGHOST"}}}},
	}
	a.Resolved.SetDigest()
	job := AppJob(a)
	if job.Meta["flotila.envref"] != a.Resolved.Digest {
		t.Fatal("digest in meta")
	}
	tmpls := job.TaskGroups[0].Tasks[0].Templates
	env, links := *tmpls[0].EmbeddedTmpl, *tmpls[1].EmbeddedTmpl
	if !strings.Contains(env, `nomadVar "nomad/jobs/shop--staging--api/web"`) || !strings.Contains(env, `"_env"`) || strings.Contains(env, `nomadVar "nomad/jobs/shop--staging--api" `) {
		t.Fatalf("env template reads the resolved copy: %s", env)
	}
	// A reference to parts only: no URL line.
	if !strings.Contains(links, "PGHOST=") || strings.Contains(links, "}}=") {
		t.Fatalf("link template: %s", links)
	}
	// Cron jobs and releases get the resolved env as their own copy.
	a.Release = []string{"migrate"}
	if len(ReleaseJob(a, "1").TaskGroups[0].Tasks[0].Templates) < 2 {
		t.Fatal("release takes env and links")
	}
}

func TestAppJobTracing(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Name: "api", Project: "shop", Environment: "prod", Image: "x",
		Services: []app.Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: 64, Port: 8080}, {Name: "worker", Count: 1, CPU: 100, MemoryMB: 64}}}
	if env := AppJob(a).TaskGroups[0].Tasks[0].Env; env != nil {
		t.Fatalf("tracing off: %v", env)
	}
	a.Tracing = true
	job := AppJob(a)
	web, worker := job.TaskGroups[0].Tasks[0].Env, job.TaskGroups[1].Tasks[0].Env
	if web["OTEL_EXPORTER_OTLP_ENDPOINT"] != "http://${attr.driver.docker.bridge_ip}:4318" || web["OTEL_SERVICE_NAME"] != "api" ||
		web["OTEL_RESOURCE_ATTRIBUTES"] != "flotila.project=shop,flotila.environment=prod,flotila.app=api,flotila.service=web,deployment.environment.name=prod" {
		t.Fatalf("web env %v", web)
	}
	if worker["OTEL_SERVICE_NAME"] != "api-worker" || !strings.Contains(worker["OTEL_RESOURCE_ATTRIBUTES"], "flotila.service=worker") {
		t.Fatalf("worker env %v", worker)
	}
}

func TestAppJobStaged(t *testing.T) {
	w := 25
	a := &app.App{ID: "shop--prod--api", Name: "api", Project: "shop", Environment: "prod", Image: "x", Services: []app.Service{
		{Name: "web", Count: 3, CPU: 100, MemoryMB: 64, Port: 8080, Health: "/", Domains: []string{"api.example.com"}, Deploy: &app.DeployStrategy{Strategy: app.StrategyCanary, Weight: &w}},
		{Name: "green", Count: 3, CPU: 100, MemoryMB: 64, Port: 8080, Health: "/", Deploy: &app.DeployStrategy{Strategy: app.StrategyBlueGreen}},
		{Name: "plain", Count: 2, CPU: 100, MemoryMB: 64, Port: 8080, Health: "/"},
	}}
	job := AppJob(a)
	web, green, plain := job.TaskGroups[0], job.TaskGroups[1], job.TaskGroups[2]
	if *web.Update.Canary != 1 || *web.Update.AutoPromote || web.Services[0].Meta["flotila_weight"] != "25" ||
		!slices.Contains(web.Services[0].CanaryTags, CanaryTag) || !slices.Contains(web.Services[0].CanaryTags, DomainTag+"api.example.com") {
		t.Fatalf("canary: %+v %v %v", web.Update, web.Services[0].Meta, web.Services[0].CanaryTags)
	}
	if *green.Update.Canary != 3 || *green.Update.AutoPromote || green.Services[0].Meta["flotila_weight"] != "0" {
		t.Fatalf("blue-green: %+v %v", green.Update, green.Services[0].Meta)
	}
	if *plain.Update.Canary != 1 || !*plain.Update.AutoPromote || plain.Services[0].CanaryTags != nil || plain.Services[0].Meta != nil {
		t.Fatalf("rolling: %+v %v", plain.Update, plain.Services[0])
	}
}

func TestServiceKinds(t *testing.T) {
	db := func(kind, name string) *app.Database {
		d := &app.Database{ID: "shop--prod--" + name, Name: name, Kind: kind}
		d.Defaults()
		return d
	}
	ch := DBJob(db("clickhouse", "olap")).TaskGroups[0].Tasks[0]
	if ch.Config["image"] != "clickhouse/clickhouse-server:26.8-alpine" || ch.Env["CLICKHOUSE_USER"] != "app" || ch.Env["CLICKHOUSE_DB"] != "olap" ||
		!strings.Contains(*ch.Templates[0].EmbeddedTmpl, "CLICKHOUSE_PASSWORD=") {
		t.Fatalf("clickhouse %v %v", ch.Config, ch.Env)
	}
	ms := DBJob(db("meilisearch", "search")).TaskGroups[0].Tasks[0]
	if ms.Env["MEILI_ENV"] != "production" || !strings.Contains(*ms.Templates[0].EmbeddedTmpl, "MEILI_MASTER_KEY=") {
		t.Fatalf("meilisearch %v", ms.Env)
	}
	nt := DBJob(db("nats", "events")).TaskGroups[0].Tasks[0]
	if a := nt.Config["args"].([]string)[0]; !strings.Contains(a, "--jetstream --store_dir /data") || !strings.Contains(a, `--pass "$NATS_PASSWORD"`) {
		t.Fatalf("nats %q", a)
	}
	s3 := DBJob(db("s3", "uploads")).TaskGroups[0]
	if len(s3.Tasks) != 2 || s3.Tasks[1].Lifecycle == nil || s3.Tasks[1].Env["BUCKET"] != "uploads" ||
		!strings.Contains(*s3.Tasks[1].Templates[0].EmbeddedTmpl, `KEY_ID="GK{{ slice .PASSWORD.Value 0 24 }}"`) {
		t.Fatalf("s3 setup %+v", s3.Tasks)
	}
	if g := *s3.Tasks[0].Templates[0].EmbeddedTmpl; !strings.Contains(g, `rpc_secret = "{{ .RPC_SECRET.Value }}"`) || !strings.Contains(g, "replication_factor = 1") ||
		*s3.Tasks[0].Templates[0].DestPath != "secrets/garage.toml" {
		t.Fatalf("garage.toml %s", g)
	}

	rq := DBJob(db("rabbitmq", "queue")).TaskGroups[0]
	rt := rq.Tasks[0]
	if rt.Config["image"] != "rabbitmq:4.4-management-alpine" || rt.Env["RABBITMQ_DEFAULT_USER"] != "app" || rt.Env["RABBITMQ_DEFAULT_VHOST"] != "queue" ||
		rt.Config["hostname"] != "rabbitmq" || !strings.Contains(*rt.Templates[0].EmbeddedTmpl, "RABBITMQ_DEFAULT_PASS=") ||
		*rt.Templates[1].EmbeddedTmpl != "total_memory_available_override_value = 536870912\n" {
		t.Fatalf("rabbitmq %v %v", rt.Config, rt.Env)
	}
	if p := rq.Networks[0].DynamicPorts; len(p) != 2 || p[1].Label != "management" || p[1].To != 15672 ||
		len(rq.Services) != 2 || rq.Services[1].Name != "shop--prod--queue--management" || rq.Services[1].PortLabel != "management" {
		t.Fatalf("rabbitmq management %+v %+v", p, rq.Services)
	}

	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{
		{DB: "shop--prod--queue", Name: "queue", Kind: "rabbitmq", Env: "RABBITMQ_URL"},
		{DB: "shop--prod--olap", Name: "olap", Kind: "clickhouse", Env: "CLICKHOUSE_URL"},
		{DB: "shop--prod--search", Name: "search", Kind: "meilisearch", Env: "MEILI_URL"},
		{DB: "shop--prod--events", Name: "events", Kind: "nats", Env: "NATS_URL"},
		{DB: "shop--prod--uploads", Name: "uploads", Kind: "s3", Env: "AWS_ENDPOINT_URL", EnvParts: map[string]string{"database": "BUCKET"}},
	}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	for _, want := range []string{
		`CLICKHOUSE_URL={{ printf "http://app:%s@%s:%d/olap" (index $v "shop--prod--olap").Value .Address .Port | toJSON }}`,
		`MEILI_MASTER_KEY={{ (index $v "shop--prod--search").Value | toJSON }}`,
		`NATS_URL={{ printf "nats://app:%s@%s:%d" (index $v "shop--prod--events").Value .Address .Port | toJSON }}`,
		`AWS_ENDPOINT_URL={{ printf "http://%s:%d" .Address .Port | toJSON }}`,
		`AWS_ACCESS_KEY_ID={{ (printf "GK%s" (slice (index $v "shop--prod--uploads").Value 0 24)) | toJSON }}`,
		`AWS_SECRET_ACCESS_KEY={{ (slice (index $v "shop--prod--uploads").Value 24) | toJSON }}`,
		`AWS_BUCKET={{ "uploads" | toJSON }}`,
		`AWS_REGION={{ "garage" | toJSON }}`,
		`BUCKET={{ "uploads" | toJSON }}`,
		`RABBITMQ_URL={{ printf "amqp://app:%s@%s:%d/queue" (index $v "shop--prod--queue").Value .Address .Port | toJSON }}`,
		addrRange("shop--prod--queue--management") + `RABBITMQ_MANAGEMENT_URL={{ printf "http://app:%s@%s:%d" (index $v "shop--prod--queue").Value .Address .Port | toJSON }}`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("link template lacks %s\n%s", want, tmpl)
		}
	}
}

func TestStartTimeout(t *testing.T) {
	a := &app.App{ID: "web", Image: "nginx", Services: []app.Service{
		{Name: "web", Port: 80, Count: 1, Domains: []string{"a.example.com"}},
		{Name: "slow", Port: 80, Count: 1, StartTimeout: "20m"},
	}}
	deadlines := func() (h, p []time.Duration) {
		for _, tg := range AppJob(a).TaskGroups {
			h, p = append(h, *tg.Update.HealthyDeadline), append(p, *tg.Update.ProgressDeadline)
		}
		return
	}
	if h, p := deadlines(); h[0] != 3*time.Minute || p[0] != 10*time.Minute || h[1] != 20*time.Minute || p[1] != 25*time.Minute {
		t.Fatalf("later versions: %v %v", h, p)
	}
	a.FirstVersion = true
	if h, p := deadlines(); h[0] != 10*time.Minute || p[0] != 15*time.Minute || h[1] != 20*time.Minute {
		t.Fatalf("first version: %v %v", h, p)
	}
}

func TestStaticSiteBuild(t *testing.T) {
	s := &app.StaticSite{Dir: "dist", Command: "npm ci && npm run build", Image: "node:22-alpine", SPA: true,
		Redirects: []app.StaticRedirect{{From: "/old", To: "/new", Code: 301}}}
	df := StaticDockerfile(s)
	for _, want := range []string{"FROM node:22-alpine AS build", "npm ci && npm run build\nFLOTILA", "FROM " + StaticCaddyImage, "COPY --from=build /src/dist/ /srv/",
		"try_files {path} {path}/ /index.html", "redir /old /new 301", "immutable"} {
		if !strings.Contains(df, want) {
			t.Errorf("no %q in\n%s", want, df)
		}
	}
	plain := StaticDockerfile(&app.StaticSite{})
	if strings.Contains(plain, "AS build") || !strings.Contains(plain, "COPY ./ /srv/") || !strings.Contains(plain, "rewrite @page /404.html") {
		t.Errorf("plain site:\n%s", plain)
	}
	a := &app.App{ID: "site", Source: &app.GitSource{Repo: "https://github.com/acme/site", Ref: "main", Builder: app.BuilderStatic, Static: s},
		Services: []app.Service{{Name: "web", Port: 8080, Count: 1}}}
	script := BuildJob(a, "b1", "main", BuildOpts{Registry: "r.internal"}).TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	if !strings.Contains(script, "B='static'") || !strings.Contains(script, base64.StdEncoding.EncodeToString([]byte(df))) {
		t.Errorf("build script:\n%s", script)
	}
}

func TestBackupCopyAndRetention(t *testing.T) {
	d := &app.Database{ID: "shop--prod--db", Name: "db", Kind: "postgres",
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12}}
	script := func(j *api.Job) string {
		for _, tk := range j.TaskGroups[0].Tasks {
			if tk.Name == "restic" {
				return tk.Config["args"].([]string)[0]
			}
		}
		t.Fatal("no restic task")
		return ""
	}
	s := script(DBBackupJob(d))
	if !strings.Contains(s, "--keep-daily 7 --keep-weekly 4 --keep-monthly 12 --keep-tag flotila-pinned --prune") || strings.Contains(s, "COPY_RESTIC_REPOSITORY") {
		t.Fatalf("retention, no copy:\n%s", s)
	}
	d.Backup.Copy = true
	s = script(DBBackupJob(d))
	if strings.Count(s, "restic backup --json --quiet --host flotila --tag shop--prod--db ") != 1 || strings.Count(s, "restic backup --host flotila --tag shop--prod--db ") != 1 ||
		strings.Count(s, BackupStatsMark) != 1 || strings.Count(s, "--keep-monthly 12 --keep-tag flotila-pinned --prune") != 2 ||
		!strings.Contains(s, `(`+CopyRepoEnv) || !strings.Contains(s, "--prune)\n") || !strings.Contains(s, ResticLocks) {
		t.Fatalf("copy:\n%s", s)
	}
	cp := CopySnapshotsJob("shop--prod--db", "r1")
	if *cp.ID != "flotila-snapshots-shop--prod--db--copy" || !strings.HasPrefix(cp.TaskGroups[0].Tasks[0].Config["args"].([]string)[0], "(\nset -e; "+ResticLocks+CopyRepoEnv) ||
		!strings.Contains(*cp.TaskGroups[0].Tasks[0].Templates[0].EmbeddedTmpl, `nomadVarExists "nomad/jobs/flotila-snapshots-shop--prod--db--copy"`) {
		t.Fatalf("copy listing: %+v", cp.TaskGroups[0].Tasks[0])
	}
	if s := SnapshotsJob("shop--prod--db", "r1").TaskGroups[0].Tasks[0].Config["args"].([]string)[0]; strings.Contains(s, "COPY_") {
		t.Fatalf("primary listing: %s", s)
	}
	fetch := RestoreJob(d, "r1", "abcd1234", false, false).TaskGroups[0].Tasks[0]
	if !strings.Contains(fetch.Config["args"].([]string)[0], `if [ -n "$FLOTILA_REPO_COPY" ]; then `+CopyRepoEnv) {
		t.Fatalf("restore fetch: %v", fetch.Config["args"])
	}
}

func TestScheduledScaling(t *testing.T) {
	zero, three := 0, 3
	a := &app.App{ID: "w", Image: "busybox", Services: []app.Service{
		{Name: "worker", Count: 2, Schedule: []app.ScaleEntry{{Cron: "0 20 * * *", Count: &zero}, {Cron: "0 7 * * *", Count: &three}}},
		{Name: "api", Port: 80, Count: 2, Domains: []string{"a.example.com"}, Autoscale: &app.Autoscale{Min: 1, Max: 10, CPU: 70},
			Schedule: []app.ScaleEntry{{Cron: "0 20 * * *", Count: &zero}, {Cron: "0 7 * * *", Min: 4, Max: 6}}},
	}}
	groups := func() map[string]*api.TaskGroup {
		m := map[string]*api.TaskGroup{}
		for _, tg := range AppJob(a).TaskGroups {
			m[*tg.Name] = tg
		}
		return m
	}
	a.ApplySchedule(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	g := groups()
	if *g["worker"].Count != 3 || *g["api"].Count != 4 || *g["api"].Scaling.Min != 4 || *g["api"].Scaling.Max != 6 || !*g["api"].Scaling.Enabled {
		t.Fatalf("day: worker %d api %d %d-%d", *g["worker"].Count, *g["api"].Count, *g["api"].Scaling.Min, *g["api"].Scaling.Max)
	}
	a.ApplySchedule(time.Date(2026, 12, 16, 21, 0, 0, 0, time.UTC))
	g = groups()
	if *g["worker"].Count != 0 || *g["api"].Count != 0 || *g["api"].Scaling.Enabled || *g["api"].Scaling.Min != 0 {
		t.Fatalf("night: worker %d api %d", *g["worker"].Count, *g["api"].Count)
	}
	// Asleep wins over the schedule.
	a.ApplySchedule(time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC))
	a.Sleeping = map[string]time.Time{"api": time.Now()}
	if g = groups(); *g["api"].Count != 0 || *g["worker"].Count != 3 {
		t.Fatalf("asleep: api %d", *g["api"].Count)
	}
	// A paused app wins over everything: no instance, the autoscaler off.
	a.Sleeping = nil
	a.Paused = &app.Pause{At: time.Now()}
	if g = groups(); *g["api"].Count != 0 || *g["worker"].Count != 0 || *g["api"].Scaling.Enabled {
		t.Fatalf("paused: api %d worker %d", *g["api"].Count, *g["worker"].Count)
	}
}

func TestLinkTemplateRole(t *testing.T) {
	a := &app.App{ID: "shop--production--web", Name: "web", Image: "x",
		Databases: []app.DBLink{{DB: "shop--production--main", Name: "main", Kind: "postgres", Env: "DATABASE_URL", Role: "readwrite",
			EnvParts: map[string]string{"user": "DB_USER"}}}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	u := app.LinkUser(a.ID)
	if !strings.Contains(tmpl, `postgres://`+u+`:%s@`) || !strings.Contains(tmpl, `(index $v "user--shop--production--main").Value`) ||
		!strings.Contains(tmpl, `DB_USER={{ "`+u+`" | toJSON }}`) {
		t.Fatal(tmpl)
	}
}

func TestAppJobBuildMeta(t *testing.T) {
	a := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "reg/shop--prod--web:b1",
		Services: []app.Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: 64, Port: 8080}}}
	if m := AppJob(a).Meta; m["flotila.build"] != "" {
		t.Fatalf("image app has a build: %v", m)
	}
	a.Source, a.Build = &app.GitSource{Repo: "https://github.com/acme/web"}, "b1"
	if m := AppJob(a).Meta; m["flotila.build"] != "b1" || m["flotila.image"] != a.Image {
		t.Fatalf("meta %v", m)
	}
}

func TestTimescaleRestore(t *testing.T) {
	d := &app.Database{Kind: "postgres", Name: "metrics", Version: "17", Extensions: []string{"timescaledb"}}
	s := restoreScript(d)
	pre, rest, post := strings.Index(s, "timescaledb_pre_restore()"), strings.Index(s, `pgr "$PASSWORD"`), strings.Index(s, "timescaledb_post_restore()")
	if pre < 0 || rest < pre || post < rest || !strings.Contains(s, `|| rc=$?`) {
		t.Fatalf("restore:\n%s", s)
	}
	if c := upgradeCopy(d, d); !strings.Contains(c, "timescaledb_pre_restore()") || !strings.Contains(c, "pg_dump ") {
		t.Fatalf("upgrade copy:\n%s", c)
	}
	d.Extensions = []string{"postgis"}
	if strings.Contains(restoreScript(d), "timescaledb") {
		t.Fatal("pre_restore without timescaledb")
	}
}

func TestRedisSettings(t *testing.T) {
	d := &app.Database{ID: "shop--prod--cache", Name: "cache", Kind: "redis", Version: "7.4-alpine", CPU: 500, MemoryMB: 256}
	args := func() string { return DBJob(d).TaskGroups[0].Tasks[0].Config["args"].([]string)[0] }
	if a := args(); strings.Contains(a, "maxmemory") || !strings.HasSuffix(a, `--requirepass "$REDIS_PASSWORD"`) {
		t.Fatalf("plain redis: %s", a)
	}
	d.Redis = &app.RedisSettings{MaxMemory: "200mb", MaxMemoryPolicy: "allkeys-lru"}
	if a := args(); !strings.HasSuffix(a, `--requirepass "$REDIS_PASSWORD" --maxmemory 200mb --maxmemory-policy allkeys-lru`) {
		t.Fatalf("with settings: %s", a)
	}
}

func TestMyPerformanceSchema(t *testing.T) {
	on, off := true, false
	for _, c := range []struct {
		kind     string
		insights *bool
		want     string
	}{
		{"mysql", nil, ""}, {"mysql", &on, ""}, {"mysql", &off, "--performance-schema=OFF"},
		{"mariadb", nil, ""}, {"mariadb", &off, ""}, {"mariadb", &on, "--performance-schema=ON"},
	} {
		d := &app.Database{ID: "p--e--db", Name: "db", Kind: c.kind, Version: "11.4", CPU: 500, MemoryMB: 512, Insights: c.insights}
		a, _ := DBJob(d).TaskGroups[0].Tasks[0].Config["args"].([]string)
		if strings.Join(a, " ") != c.want {
			t.Errorf("%s %v: args %q", c.kind, c.insights, a)
		}
		// Replica members run the server from their start script.
		d.Replicas = 1
		d.Defaults()
		a, _ = DBJob(d).TaskGroups[0].Tasks[0].Config["args"].([]string)
		if has := slices.Contains(a, c.want); c.want != "" && !has {
			t.Errorf("%s %v member: args %q", c.kind, c.insights, a)
		}
	}
}

func TestMongoProfile(t *testing.T) {
	d := &app.Database{ID: "shop--prod--docs", Name: "docs", Kind: "mongodb", Version: "8.2", CPU: 500, MemoryMB: 1024}
	plain, err := json.Marshal(DBJob(d))
	if err != nil {
		t.Fatal(err)
	}
	// Without a profile the task is the image's own command, as before.
	if _, ok := DBJob(d).TaskGroups[0].Tasks[0].Config["args"]; ok {
		t.Fatal("args without a profile")
	}
	d.Profile = &app.MongoProfile{SlowMS: 150}
	a, _ := DBJob(d).TaskGroups[0].Tasks[0].Config["args"].([]string)
	if strings.Join(a, " ") != "mongod --profile=1 --slowms=150" {
		t.Fatalf("with a profile: %q", a)
	}
	d.Profile = nil
	if again, _ := json.Marshal(DBJob(d)); string(again) != string(plain) {
		t.Fatal("rendering changed without a profile")
	}
}

func TestAppJobMemoryMax(t *testing.T) {
	a := &app.App{ID: "api", Name: "api", Image: "acme/api:1", Services: []app.Service{
		{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 256, MemoryMaxMB: 1024},
		{Name: "worker", Count: 1, CPU: 100, MemoryMB: 256},
		{Name: "same", Count: 1, CPU: 100, MemoryMB: 256, MemoryMaxMB: 256},
	}}
	job := AppJob(a)
	for i, want := range []int{1024, 0, 0} {
		r := job.TaskGroups[i].Tasks[len(job.TaskGroups[i].Tasks)-1].Resources
		for _, tk := range job.TaskGroups[i].Tasks {
			if tk.Name == "app" {
				r = tk.Resources
			}
		}
		got := 0
		if r.MemoryMaxMB != nil {
			got = *r.MemoryMaxMB
		}
		if got != want || *r.MemoryMB != 256 {
			t.Errorf("%s: memory %d max %d, want max %d", *job.TaskGroups[i].Name, *r.MemoryMB, got, want)
		}
	}
}

func TestDBParamsRender(t *testing.T) {
	cfg := func(d *app.Database, task int) []string {
		a, _ := DBJob(d).TaskGroups[0].Tasks[task].Config["args"].([]string)
		return a
	}
	on := true
	pg := &app.Database{ID: "p--e--pg", Name: "pg", Kind: "postgres", Version: "17-alpine", CPU: 500, MemoryMB: 1024, Insights: &on,
		Params: app.DBParams{"max_connections": "200", "work_mem": "8MB"}}
	if a := strings.Join(cfg(pg, 0), " "); a != "postgres -c shared_preload_libraries=pg_stat_statements -c pg_stat_statements.track=top -c track_io_timing=on -c max_connections=200 -c work_mem=8MB" {
		t.Fatalf("postgres: %s", a)
	}
	// Replica members start from pg_ha_start.sh with FLOTILA_PG_ARGS.
	pg.Replicas = 1
	pg.Defaults()
	for _, tg := range DBJob(pg).TaskGroups {
		if e := tg.Tasks[0].Env["FLOTILA_PG_ARGS"]; !strings.HasSuffix(e, "-c max_connections=200 -c work_mem=8MB") {
			t.Fatalf("member %s: %q", *tg.Name, e)
		}
	}
	my := &app.Database{ID: "p--e--my", Name: "my", Kind: "mysql", Version: "8.4", CPU: 500, MemoryMB: 1024, Replicas: 1,
		Params: app.DBParams{"max_connections": "300"}}
	my.Defaults()
	for _, tg := range DBJob(my).TaskGroups {
		if a := tg.Tasks[0].Config["args"].([]string); !slices.Contains(a, "--max-connections=300") || !slices.Contains(a, "--gtid-mode=ON") {
			t.Fatalf("mysql member %s: %v", *tg.Name, a)
		}
	}
	rd := &app.Database{ID: "p--e--rd", Name: "rd", Kind: "redis", Version: "7.4-alpine", CPU: 500, MemoryMB: 256, Params: app.DBParams{"maxclients": "100"}}
	if a := cfg(rd, 0)[0]; !strings.HasSuffix(a, `--requirepass "$REDIS_PASSWORD" --maxclients '100'`) {
		t.Fatalf("redis: %s", a)
	}
}

func TestAppJobProfiling(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Name: "api", Project: "shop", Environment: "prod", Image: "x",
		Services: []app.Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: 64, Port: 8080}, {Name: "worker", Count: 1, CPU: 100, MemoryMB: 64}}}
	if env := AppJob(a).TaskGroups[1].Tasks[0].Env; env != nil {
		t.Fatalf("profiling off: %v", env)
	}
	a.Profiling = "http://10.0.0.5:4040"
	job := AppJob(a)
	web, worker := job.TaskGroups[0].Tasks[0].Env, job.TaskGroups[1].Tasks[0].Env
	if web["PYROSCOPE_SERVER_ADDRESS"] != "http://10.0.0.5:4040" || web["PYROSCOPE_APPLICATION_NAME"] != "shop--prod--api--web" ||
		web["PYROSCOPE_LABELS"] != "flotila_project=shop,flotila_environment=prod,flotila_app=api,flotila_service=web" {
		t.Fatalf("web env %v", web)
	}
	if worker["PYROSCOPE_APPLICATION_NAME"] != "shop--prod--api--worker" {
		t.Fatalf("worker env %v", worker)
	}
}

func TestCronJobChained(t *testing.T) {
	a := &app.App{ID: app.MakeID("shop", "production", "web"), Name: "web", Project: "shop", Environment: "production", Image: "acme/web:2"}
	c := app.Cron{Name: "report", Command: []string{"bin/report"}, CPU: 100, MemoryMB: 128,
		After: []app.CronAfter{{Entry: "load", On: "always"}, {Entry: "import", On: "success"}}}
	job := CronJob(a, c)
	if job.Periodic != nil || job.ParameterizedJob == nil || job.ParameterizedJob.Payload != "forbidden" {
		t.Fatalf("an entry without a schedule is a parameterized job: %+v %+v", job.Periodic, job.ParameterizedJob)
	}
	if !slices.Contains(job.ParameterizedJob.MetaOptional, CronAfterRunMeta) || !slices.Contains(job.ParameterizedJob.MetaOptional, CronAfterEntryMeta) {
		t.Fatalf("meta optional %v", job.ParameterizedJob.MetaOptional)
	}
	if job.Meta["flotila.after"] != "import:success,load:always" {
		t.Fatalf("meta %v", job.Meta)
	}
	c.Schedule = "0 3 * * *"
	job = CronJob(a, c)
	if job.Periodic == nil || job.ParameterizedJob != nil || job.Meta["flotila.after"] == "" {
		t.Fatal("a scheduled entry with after stays periodic")
	}
}

func TestSleepingChecks(t *testing.T) {
	for _, c := range []struct {
		sleep string
		check *app.HealthCheck
		want  time.Duration
	}{
		{"", nil, CheckInterval},
		{"30m", nil, WakeCheckInterval},
		{"30m", &app.HealthCheck{Type: "http", Path: "/", Interval: "20s"}, 20 * time.Second},
		{"30m", &app.HealthCheck{Type: "http", Path: "/", Failures: 3}, 10 * time.Second},
	} {
		a := &app.App{ID: "p--e--web", Image: "x:1", Services: []app.Service{{Name: "web", Port: 80, SleepAfter: c.sleep, Check: c.check}}}
		a.Defaults()
		if got := AppJob(a).TaskGroups[0].Services[0].Checks[0].Interval; got != c.want {
			t.Errorf("%q %+v: %v, want %v", c.sleep, c.check, got, c.want)
		}
	}
}
