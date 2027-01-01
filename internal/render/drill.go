package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// A restore drill proves a database's backups restore: on its own schedule
// it fetches the latest backup, starts a throwaway copy of the database
// (same image and settings, no volume, no published port), loads the backup
// with the same script a real restore uses and runs a check against it.
// The drill task joins the throwaway database's network namespace, so they
// talk over 127.0.0.1 and nothing is reachable from outside.

// DrillJobID is the periodic drill job of a database.
func DrillJobID(name string) string { return "flotila-drill-" + name }

// DrillLine prefixes the lines of the drill's output the control plane
// reads back: "snapshot <restic JSON>" and "check: <result>".
const DrillLine = "flotila: "

// DefaultCheck is the check a drill runs without one of its own: it counts
// the tables (collections, keys), so the output shows what came back. An
// add-on with databases inside it (innerdb.go) gets it in each of them.
var DefaultCheck = map[string]string{
	"postgres":   `SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')`,
	"mysql":      `SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE()`,
	"mariadb":    `SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE()`,
	"mongodb":    `db.getCollectionNames().length`,
	"libsql":     `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'libsql_%'`,
	"redis":      `DBSIZE`,
	"valkey":     `DBSIZE`,
	"clickhouse": `SELECT count() FROM system.tables WHERE database = currentDatabase()`,
	// s3: the check is a prefix in the bucket (empty: all of it); the
	// drill prints the count and size of the objects under it.
	"s3": ``,
	// rabbitmq: the check is a management API path; the drill prints the
	// names in its answer.
	"rabbitmq": `queues`,
	// qdrant: the check is a REST API path; the drill prints the names
	// (collections) and point counts in its answer.
	"qdrant": `collections`,
}

// drillPort is where the throwaway database listens. MongoDB's entrypoint
// runs a temporary server on 27017 while it creates the user; the real one
// listens elsewhere, so the drill never talks to the temporary one.
func drillPort(kind string) int {
	switch kind {
	case "mongodb":
		return 27018
	case "rabbitmq": // the management API
		return app.RabbitMQManagementPort
	}
	return app.Kinds[kind].Port
}

// drillReady waits until the throwaway database accepts connections.
var drillReady = map[string]string{
	"postgres":   `pg_isready -q -h "$DBHOST" -p "$DBPORT"`,
	"mysql":      `mysqladmin ping -h "$DBHOST" -P "$DBPORT" -u ` + app.DBUser + ` --silent`,
	"mariadb":    `mariadb-admin ping -h "$DBHOST" -P "$DBPORT" -u ` + app.DBUser + ` --silent`,
	"mongodb":    `mongosh --host "$DBHOST" --port "$DBPORT" --quiet --eval 'db.runCommand({ping: 1}).ok'`,
	"libsql":     `curl -fsS "http://$DBHOST:$DBPORT/health"`,
	"redis":      `[ "$(redis-cli -h "$DBHOST" -p "$DBPORT" ping 2>/dev/null)" = PONG ]`,
	"valkey":     `[ "$(valkey-cli -h "$DBHOST" -p "$DBPORT" ping 2>/dev/null)" = PONG ]`,
	"clickhouse": `curl -fsS "http://$DBHOST:$DBPORT/ping"`,
	// The setup task has made the bucket and given the key access to it.
	"s3": `rclone lsf "s3:$BUCKET" --max-depth 1`,
	// The vhost exists once the broker has booted.
	"rabbitmq": `curl -fsS -u "` + app.DBUser + `:$PASSWORD" "http://$DBHOST:$DBPORT/api/vhosts/$VHOST"`,
	"qdrant":   `curl -fsS "http://$DBHOST:$DBPORT/readyz"`,
}

// drillCheckAll is the default check: in the main database and in each one
// inside the add-on, as "main: 3, blog: 12".
func drillCheckAll(d *app.Database) string {
	if !hasInner(d.Kind) {
		return drillCheck(d, d.Name)
	}
	return fmt.Sprintf(`%s
dbs=$(%s)
all="%s: $out"
for db in $dbs; do
  %s
  all="$all, $db: $out"
done
[ -z "$dbs" ] || out=$all`, drillCheck(d, d.Name), listInner(d.Kind, "DB", "PASSWORD", d.Name), d.Name, drillCheck(d, `"$db"`))
}

// drillCheck runs $CHECK in the database name into $out; an error fails the
// drill.
func drillCheck(d *app.Database, name string) string {
	switch d.Kind {
	case "postgres":
		return fmt.Sprintf(`out=$(PGPASSWORD="$PASSWORD" psql -h "$DBHOST" -p "$DBPORT" -U %s -d %s -v ON_ERROR_STOP=1 -tA -c "$CHECK")`, app.DBUser, name)
	case "mysql", "mariadb":
		cli := "mysql"
		if d.Kind == "mariadb" {
			cli = "mariadb"
		}
		return fmt.Sprintf(`out=$(MYSQL_PWD="$PASSWORD" %s -h "$DBHOST" -P "$DBPORT" -u %s --default-character-set=utf8mb4 -N -B %s -e "$CHECK")`, cli, app.DBUser, name)
	case "mongodb":
		return fmt.Sprintf(`out=$(mongosh --host "$DBHOST" --port "$DBPORT" -u %s -p "$PASSWORD" --authenticationDatabase admin --quiet %s --eval "$CHECK")`, app.DBUser, d.Name)
	case "libsql":
		return `esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
out=$(curl -fsS -H "Authorization: Bearer $PASSWORD" -H 'content-type: application/json' "http://$DBHOST:$DBPORT/v2/pipeline" \
  -d "{\"requests\":[{\"type\":\"execute\",\"stmt\":{\"sql\":\"$(esc "$CHECK")\"}},{\"type\":\"close\"}]}")
case "$out" in *'"type":"error"'*) echo "check failed: $out" >&2; exit 1 ;; esac
vals=$(printf '%s' "$out" | grep -o '"value":"\([^"\\]\|\\.\)*"' | sed 's/^"value":"//; s/"$//' || true)
[ -z "$vals" ] || out=$vals`
	case "clickhouse":
		return `out=$(curl -sS --fail-with-body -H "X-ClickHouse-User: ` + app.DBUser + `" -H "X-ClickHouse-Key: $PASSWORD" "http://$DBHOST:$DBPORT/" --url-query "database=$DB" --data-binary "$CHECK") || { echo "check failed: $out" >&2; exit 1; }`
	case "s3":
		return `out=$(rclone size "s3:$BUCKET/$CHECK" --json)`
	case "rabbitmq":
		return `out=$(curl -fsS -u "` + app.DBUser + `:$PASSWORD" "http://$DBHOST:$DBPORT/api/${CHECK#/}")
out=$(printf '%s' "$out" | grep -o '"name":"[^"]*"' | cut -d'"' -f4)`
	case "qdrant":
		return `out=$(curl -fsS -H "api-key: $PASSWORD" "http://$DBHOST:$DBPORT/${CHECK#/}")
out=$(printf '%s' "$out" | { grep -oE '"name":"[^"]*"|"points_count":[0-9]+' || true; } | cut -d: -f2 | tr -d '"')`
	case "redis", "valkey":
		return redisBins(d.Kind, `out=$(redis-cli -h "$DBHOST" -p "$DBPORT" $CHECK)
case "$out" in ERR*|WRONGTYPE*|NOAUTH*|"(error)"*) echo "check failed: $out" >&2; exit 1 ;; esac`)
	}
	return ""
}

// DrillJob is the periodic drill of a database with backups. The check's
// output and the snapshot go to stdout behind DrillLine.
func DrillJob(d *app.Database) *api.Job {
	id := DrillJobID(d.ID)
	job := api.NewBatchJob(id, id, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "drill", "flotila.app": d.ID}
	job.AddPeriodicConfig(&api.PeriodicConfig{
		Enabled:         ptr(true),
		Spec:            ptr(d.Backup.Drill.Schedule),
		SpecType:        ptr("cron"),
		ProhibitOverlap: ptr(true),
	})
	tg := api.NewTaskGroup("drill", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
	job.TaskGroups = []*api.TaskGroup{tg}

	// The latest snapshot of the database's own tag, by ID: a backup
	// finishing meanwhile does not change what is restored.
	fetch := resticTask("fetch", fmt.Sprintf(`snap=$(restic snapshots --json --host flotila --tag %[1]s --latest 1)
id=$(printf '%%s' "$snap" | sed -n 's/.*"short_id":"\([0-9a-f]*\)".*/\1/p')
[ -n "$id" ] || { echo "flotila: no backup of %[1]s yet"; exit 1; }
echo "%[2]ssnapshot $snap"
%[3]s`, d.ID, DrillLine, fetchBackup("$id", d.Kind)), repoCreds)
	// A backup's prune holds the repository lock exclusively for a while;
	// -q keeps restic's "waiting for the lock" off stdout (the dump).
	fetch.Config["args"] = []string{strings.ReplaceAll(fetch.Config["args"].([]string)[0], "restic ", "restic -q --retry-lock 5m ")}
	fetch.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
	tg.Tasks = []*api.Task{fetch}

	image := toolImage(d)
	var load string
	if app.RedisLike(d.Kind) {
		// The RDB file is the database: a redis started on it is the restore.
		load = app.RedisServer(d.Kind) + ` --bind 127.0.0.1 --port "$DBPORT" --dir /alloc/data --dbfilename ` + DumpFile[d.Kind] + ` --appendonly no --save "" --daemonize yes --logfile /alloc/data/redis.log`
	} else {
		db := dbTask(d, id)
		db.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: true})
		// The data lives in the allocation and goes away with it.
		vols := []string{"local/data:" + app.Kinds[d.Kind].DataDir}
		if v, ok := db.Config["volumes"].([]string); ok {
			vols = append(v, vols...) // garage.toml
		}
		db.SetConfig("volumes", vols)
		switch d.Kind {
		case "mongodb":
			db.SetConfig("args", []string{"mongod", "--port", fmt.Sprint(drillPort(d.Kind))})
		case "clickhouse":
			// Without CLICKHOUSE_DB the entrypoint starts no temporary
			// server on 127.0.0.1 (the drill could load into that one);
			// the restore creates the database.
			delete(db.Env, "CLICKHOUSE_DB")
		}
		tg.Tasks = append(tg.Tasks, db)
		if d.Kind == "s3" {
			tg.Tasks = append(tg.Tasks, s3SetupTask(d, id))
		}
		load = restoreScript(d)
	}
	check, run := d.Backup.Drill.Check, drillCheck(d, d.Name)
	if strings.TrimSpace(check) == "" {
		check, run = DefaultCheck[d.Kind], drillCheckAll(d)
	}
	pre, post := "", load
	switch d.Kind {
	case "redis", "valkey":
		pre, post = load, ""
	case "s3":
		pre = rcloneEnv
	case "rabbitmq":
		pre = rabbitVhost(d)
	}
	script := fmt.Sprintf(`set -e
echo "flotila: restore drill of %[1]s"
CHECK=%[7]s
%[2]s
i=0; until %[3]s >/dev/null 2>&1; do i=$((i+1)); [ $i -lt 300 ] || { echo "flotila: the throwaway database did not start"; [ -f /alloc/data/redis.log ] && tail -5 /alloc/data/redis.log; exit 1; }; sleep 2; done
%[4]s
echo "flotila: backup loaded; running the check"
%[5]s
echo "%[6]scheck: $(printf '%%s' "$out" | tr '\n' ' ' | cut -c1-500)"`,
		d.ID, pre, drillReady[d.Kind], post, run, DrillLine, shellQuote(check))
	drill := api.NewTask("drill", "docker").
		SetConfig("image", image).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(script)))
	if !app.RedisLike(d.Kind) {
		drill.SetConfig("network_mode", "container:"+d.Kind+"-${NOMAD_ALLOC_ID}")
	}
	drill.Env = map[string]string{"DBHOST": "127.0.0.1", "DBPORT": fmt.Sprint(drillPort(d.Kind))}
	switch d.Kind {
	case "clickhouse":
		drill.Env["DB"] = app.EngineDB(d.Kind, d.Name)
	case "s3":
		drill.Env["BUCKET"] = d.Name
	}
	drill.Templates = []*api.Template{{EmbeddedTmpl: ptr(ownVar(id)), DestPath: ptr("secrets/db.env"), Envvars: ptr(true)}}
	burst(drill, 500, 512)
	if app.RedisLike(d.Kind) {
		drill.Resources.MemoryMB = ptr(max(512, d.MemoryMB))
	}
	tg.Tasks = append(tg.Tasks, drill)
	return job
}
