package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func drillDB(kind, check string) *app.Database {
	d := &app.Database{ID: "shop--production--main", Project: "shop", Environment: "production", Name: "main", Kind: kind,
		Backup: &app.DBBackup{Schedule: "0 3 * * *", Drill: &app.DBDrill{Schedule: "0 5 * * 0", Check: check}}}
	d.Defaults()
	return d
}

func TestDrillJob(t *testing.T) {
	j := DrillJob(drillDB("postgres", ""))
	if *j.ID != "flotila-drill-shop--production--main" || *j.Namespace != SystemNamespace || *j.Periodic.Spec != "0 5 * * 0" {
		t.Fatalf("job: %s %s %s", *j.ID, *j.Namespace, *j.Periodic.Spec)
	}
	tg := j.TaskGroups[0]
	fetch := taskNamed(t, tg.Tasks, "fetch")
	if fetch.Lifecycle.Hook != "prestart" || fetch.Lifecycle.Sidecar {
		t.Fatal("fetch must run to completion before the drill")
	}
	fs := fetch.Config["args"].([]string)[0]
	for _, want := range []string{"--tag shop--production--main --latest 1", `restic -q --retry-lock 5m dump $id /alloc/data/dump.pgc`, "restic -q --retry-lock 5m snapshots", `echo "flotila: snapshot $snap"`} {
		if !strings.Contains(fs, want) {
			t.Errorf("fetch lacks %q:\n%s", want, fs)
		}
	}
	db := taskNamed(t, tg.Tasks, "postgres")
	if db.Lifecycle == nil || !db.Lifecycle.Sidecar || db.Config["ports"] != nil || len(db.VolumeMounts) != 0 {
		t.Fatalf("throwaway database: sidecar without ports or volumes: %+v", db)
	}
	if v := db.Config["volumes"].([]string); v[0] != "local/data:/var/lib/postgresql/data" {
		t.Fatalf("data: %v", v)
	}
	if !strings.Contains(*db.Templates[0].EmbeddedTmpl, `nomadVar "nomad/jobs/flotila-drill-shop--production--main"`) {
		t.Fatal("the throwaway database reads the drill's copy of the password")
	}
	drill := taskNamed(t, tg.Tasks, "drill")
	if drill.Config["network_mode"] != "container:postgres-${NOMAD_ALLOC_ID}" || drill.Env["DBHOST"] != "127.0.0.1" || drill.Env["DBPORT"] != "5432" {
		t.Fatalf("drill reaches the database over its loopback: %v %v", drill.Config["network_mode"], drill.Env)
	}
	s := drill.Config["args"].([]string)[0]
	for _, want := range []string{"pg_isready", "pgr \"$PASSWORD\" -h \"$DBHOST\"", "--single-transaction", `CHECK='SELECT count(*) FROM pg_catalog.pg_tables`, `-v ON_ERROR_STOP=1 -tA -c "$CHECK"`, `echo "flotila: check: `} {
		if !strings.Contains(s, want) {
			t.Errorf("drill lacks %q:\n%s", want, s)
		}
	}
	if *tg.RestartPolicy.Attempts != 0 {
		t.Fatal("a failed drill is reported, not retried")
	}
}

func TestDrillCheckQuoted(t *testing.T) {
	j := DrillJob(drillDB("mysql", `SELECT 1/count(*) FROM users WHERE name <> 'it''s ${HOME}'`))
	s := taskNamed(t, j.TaskGroups[0].Tasks, "drill").Config["args"].([]string)[0]
	if !strings.Contains(s, `CHECK='SELECT 1/count(*) FROM users WHERE name <> '\''it'\'''\''s $${HOME}'\'''`) {
		t.Fatalf("check must be shell-quoted and escaped from Nomad:\n%s", s)
	}
	if !strings.Contains(s, `mysql -h "$DBHOST" -P "$DBPORT" -u app --default-character-set=utf8mb4 -N -B main -e "$CHECK"`) {
		t.Fatalf("mysql check:\n%s", s)
	}
}

func TestDrillKinds(t *testing.T) {
	for _, kind := range []string{"mysql", "mariadb", "mongodb", "libsql", "redis"} {
		j := DrillJob(drillDB(kind, ""))
		tasks := j.TaskGroups[0].Tasks
		drill := taskNamed(t, tasks, "drill")
		s := drill.Config["args"].([]string)[0]
		if !strings.Contains(s, "CHECK="+literal(shellQuote(DefaultCheck[kind]))) {
			t.Errorf("%s: default check missing:\n%s", kind, s)
		}
		switch kind {
		case "redis":
			if len(tasks) != 2 || drill.Config["network_mode"] != nil || !strings.Contains(s, "redis-server --bind 127.0.0.1") {
				t.Errorf("redis: the drill loads the RDB itself: %d tasks\n%s", len(tasks), s)
			}
		case "mongodb":
			db := taskNamed(t, tasks, "mongodb")
			if a := db.Config["args"].([]string); strings.Join(a, " ") != "mongod --port 27018" || drill.Env["DBPORT"] != "27018" {
				t.Errorf("mongodb: away from the entrypoint's temporary server: %v %v", a, drill.Env)
			}
		case "libsql":
			if drill.Config["image"] != curlImage || !strings.Contains(s, "/v2/pipeline") {
				t.Errorf("libsql: curl client")
			}
		}
	}
}

func TestServiceBackups(t *testing.T) {
	ch := drillDB("clickhouse", "")
	ch.Name = "olap-db"
	s3 := drillDB("s3", "uploads/")

	b := DBBackupJob(ch)
	dump := taskNamed(t, b.TaskGroups[0].Tasks, "dump")
	ds := dump.Config["args"].([]string)[0]
	if dump.Config["image"] != curlImage || !strings.Contains(ds, "DB=olap_db\n") || !strings.Contains(ds, "SHOW CREATE TABLE") || *b.TaskGroups[0].EphemeralDisk.SizeMB != 2048 {
		t.Fatalf("clickhouse dump:\n%s", ds)
	}
	r := RestoreJob(ch, "r1", "abcd1234", false, false)
	fs := taskNamed(t, r.TaskGroups[0].Tasks, "fetch").Config["args"].([]string)[0]
	if !strings.Contains(fs, "restic restore abcd1234:/alloc/data/clickhouse --target /alloc/data/clickhouse") {
		t.Fatalf("clickhouse fetch: %s", fs)
	}
	rs := taskNamed(t, r.TaskGroups[0].Tasks, "restore")
	if rs.Config["image"] != curlImage || !strings.Contains(rs.Config["args"].([]string)[0], "INSERT INTO") {
		t.Fatalf("clickhouse restore: %v", rs.Config)
	}
	j := DrillJob(ch)
	db := taskNamed(t, j.TaskGroups[0].Tasks, "clickhouse")
	if _, ok := db.Env["CLICKHOUSE_DB"]; ok {
		t.Fatal("the throwaway ClickHouse must not run the entrypoint's temporary server")
	}
	drill := taskNamed(t, j.TaskGroups[0].Tasks, "drill")
	if drill.Env["DB"] != "olap_db" || !strings.Contains(drill.Config["args"].([]string)[0], "X-ClickHouse-Key") {
		t.Fatalf("clickhouse drill: %v", drill.Env)
	}

	b = DBBackupJob(s3)
	dump = taskNamed(t, b.TaskGroups[0].Tasks, "dump")
	ds = dump.Config["args"].([]string)[0]
	if dump.Config["image"] != rcloneImage || !strings.Contains(ds, `rclone sync "s3:$BUCKET" /alloc/data/s3`) || !strings.Contains(ds, "BUCKET='main'") {
		t.Fatalf("s3 dump:\n%s", ds)
	}
	r = RestoreJob(s3, "r1", "abcd1234", false, false)
	if s := taskNamed(t, r.TaskGroups[0].Tasks, "restore").Config["args"].([]string)[0]; !strings.Contains(s, `rclone sync /alloc/data/s3 "s3:$BUCKET"`) {
		t.Fatalf("s3 restore:\n%s", s)
	}
	j = DrillJob(s3)
	tasks := j.TaskGroups[0].Tasks
	garage := taskNamed(t, tasks, "s3")
	if v := garage.Config["volumes"].([]string); len(v) != 2 || !strings.HasPrefix(v[0], "secrets/garage.toml") || !strings.Contains(*garage.Templates[0].EmbeddedTmpl, "flotila-drill-") {
		t.Fatalf("throwaway garage: %v", v)
	}
	setup := taskNamed(t, tasks, "setup")
	if !strings.Contains(*setup.Templates[0].EmbeddedTmpl, `nomadVar "nomad/jobs/flotila-drill-shop--production--main"`) {
		t.Fatal("the drill's setup reads the drill's own variable")
	}
	s := taskNamed(t, tasks, "drill").Config["args"].([]string)[0]
	if !strings.Contains(s, `rclone size "s3:$BUCKET/$CHECK" --json`) || !strings.Contains(s, "CHECK='uploads/'") {
		t.Fatalf("s3 drill:\n%s", s)
	}

	// RabbitMQ: the vhost's definitions through the management API.
	rq := drillDB("rabbitmq", "")
	b = DBBackupJob(rq)
	dump = taskNamed(t, b.TaskGroups[0].Tasks, "dump")
	ds = dump.Config["args"].([]string)[0]
	if dump.Config["image"] != curlImage || !strings.Contains(ds, "VHOST='main'") || !strings.Contains(ds, `/api/definitions/$VHOST" -o /alloc/data/definitions.json`) ||
		!strings.Contains(*dump.Templates[len(dump.Templates)-1].EmbeddedTmpl, `service "shop--production--main--management"`) {
		t.Fatalf("rabbitmq dump:\n%s", ds)
	}
	r = RestoreJob(rq, "r1", "abcd1234", false, false)
	rs = taskNamed(t, r.TaskGroups[0].Tasks, "restore")
	if s := rs.Config["args"].([]string)[0]; rs.Config["image"] != curlImage || !strings.Contains(s, `--data-binary @/alloc/data/definitions.json "http://$DBHOST:$DBPORT/api/definitions/$VHOST"`) ||
		!strings.Contains(*rs.Templates[0].EmbeddedTmpl, `service "shop--production--main--management"`) {
		t.Fatalf("rabbitmq restore:\n%s", s)
	}
	if fs := taskNamed(t, r.TaskGroups[0].Tasks, "fetch").Config["args"].([]string)[0]; !strings.Contains(fs, "restic dump abcd1234 /alloc/data/definitions.json") {
		t.Fatalf("rabbitmq fetch: %s", fs)
	}
	j = DrillJob(rq)
	tasks = j.TaskGroups[0].Tasks
	if v := taskNamed(t, tasks, "rabbitmq").Config["volumes"].([]string); len(v) != 2 || v[1] != "local/data:/var/lib/rabbitmq" {
		t.Fatalf("throwaway rabbitmq: %v", v)
	}
	drill = taskNamed(t, tasks, "drill")
	s = drill.Config["args"].([]string)[0]
	if drill.Env["DBPORT"] != "15672" || !strings.Contains(s, "CHECK='queues'") || !strings.Contains(s, "/api/$${CHECK#/}") || !strings.Contains(s, "/api/vhosts/$VHOST") {
		t.Fatalf("rabbitmq drill: %v\n%s", drill.Env, s)
	}
}

// The default check looks into the databases of single apps, too; one of
// the owner's runs once.
func TestDrillInnerDatabases(t *testing.T) {
	script := func(kind, check string) string {
		return taskNamed(t, DrillJob(drillDB(kind, check)).TaskGroups[0].Tasks, "drill").Config["args"].([]string)[0]
	}
	for _, kind := range []string{"postgres", "mysql", "mariadb"} {
		if s := script(kind, ""); !strings.Contains(s, `all="$all, $db: $out"`) || strings.Count(s, `"$CHECK")`) != 2 {
			t.Errorf("%s:\n%s", kind, s)
		}
		if s := script(kind, "SELECT 1"); strings.Contains(s, "$all") || strings.Count(s, `"$CHECK")`) != 1 {
			t.Errorf("%s, own check:\n%s", kind, s)
		}
	}
}
