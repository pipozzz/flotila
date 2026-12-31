package render

import (
	_ "embed"
	"fmt"
	"maps"
	neturl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// LinkPath holds {db id: password} for an app's linked databases. Nomad lets
// the tasks of a task group (a service) read nomad/jobs/<job>/<group>, so
// flotila writes one copy per service.
func LinkPath(appID, service string) string { return "nomad/jobs/" + appID + "/" + service }

// DBTag marks database services (the edge ignores them: no "flotila" tag).
const DBTag = "flotila-db"

// DBJob renders a database on a dynamic host volume. The volume pins it to
// one node: losing that node means restoring from backup, unless the
// database (postgres) has replicas: then each member is a task group on its
// own volume (haMember) and another member can be promoted.
func DBJob(d *app.Database) *api.Job {
	job := api.NewServiceJob(d.ID, d.ID, "", PriorityData)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "db", "flotila.kind": d.Kind,
		"flotila.project": d.Project, "flotila.environment": d.Environment, "flotila.name": d.Name}
	if d.HA() {
		for i := range d.Members() {
			job.TaskGroups = append(job.TaskGroups, haMember(d, i))
		}
	} else {
		job.TaskGroups = []*api.TaskGroup{dbGroup(d, "db", d.VolumeName())}
		if d.MongoSet() {
			mongoMember(d, job.TaskGroups[0], 0)
		} else if d.Stable() {
			fixedPort(job.TaskGroups[0], "db", d.MemberPort, app.Kinds[d.Kind].Port)
		}
	}
	if d.Kind == "postgres" && d.Pooler != nil {
		job.TaskGroups = append(job.TaskGroups, poolerGroup(d))
	}
	if d.Move.Between() {
		// Each server follows its volume, whatever the pool; the pooler,
		// which has none, stays in the database's pool.
		pools := ""
		if d.JobPools != nil {
			pools = *d.JobPools
		} else if d.Placement != nil {
			pools = d.Placement.Pool
		}
		job.NodePool = ptr("all")
		setPools(job, pools)
		for i, tg := range job.TaskGroups {
			switch {
			case len(tg.Volumes) == 0:
				placeGroup(tg, d.Placement)
			case d.Move.Holds(i):
				tg.Count = ptr(0)
			}
		}
	} else if d.Placement != nil {
		ps := make([]*app.Placement, len(job.TaskGroups))
		for i := range ps {
			ps[i] = d.Placement
		}
		placeJob(job, ps)
		if d.JobPools != nil {
			setPools(job, *d.JobPools)
		}
	}
	return job
}

// dbGroup is one database server on the volume vol.
func dbGroup(d *app.Database, name, vol string) *api.TaskGroup {
	k := app.Kinds[d.Kind]
	tg := api.NewTaskGroup(name, 1)
	tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "db", To: k.Port}}}}
	tg.Volumes = map[string]*api.VolumeRequest{"data": {
		Name:           "data",
		Type:           "host",
		Source:         vol,
		AccessMode:     "single-node-single-writer",
		AttachmentMode: "file-system",
	}}
	// One writer: no canary, the old alloc stops before the new one starts.
	tg.Update = &api.UpdateStrategy{
		MaxParallel:      ptr(1),
		Canary:           ptr(0),
		AutoRevert:       ptr(true),
		HealthCheck:      ptr("checks"),
		MinHealthyTime:   ptr(MinHealthyTime),
		HealthyDeadline:  ptr(5 * time.Minute),
		ProgressDeadline: ptr(10 * time.Minute),
	}
	tg.Services = []*api.Service{{
		Name:      d.ID,
		PortLabel: "db",
		Provider:  "consul",
		Tags:      []string{DBTag, "flotila.kind=" + d.Kind},
		Checks: []api.ServiceCheck{{
			Type:     "tcp",
			Interval: CheckInterval,
			Timeout:  3 * time.Second,
		}},
	}}

	task := dbTask(d, d.ID)
	task.SetConfig("ports", []string{"db"})
	switch d.Kind {
	case "rabbitmq":
		rabbitManagement(tg, task, d.ID)
	case "qdrant":
		qdrantGRPC(tg, task, d.ID)
	case "clickhouse":
		clickhouseNative(tg, task, d.ID)
	case "redpanda":
		// The proxy listener: published for the control plane's tunnel
		// (flotila proxy), not registered in Consul.
		tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: "proxy", To: app.RedpandaProxyPort})
		task.SetConfig("ports", []string{"db", "proxy"})
	}
	task.VolumeMounts = []*api.VolumeMount{{Volume: ptr("data"), Destination: ptr(k.DataDir)}}
	tg.Tasks = []*api.Task{task}
	if d.Kind == "postgres" && (len(d.Extensions) > 0 || d.PITR() || d.Origin != nil || d.HA()) {
		tg.Tasks = append(tg.Tasks, pgSetupTask(d))
	}
	if d.Kind == "s3" {
		tg.Tasks = append(tg.Tasks, s3SetupTask(d, d.ID))
	}
	return tg
}

// dbTask is the database server; its secrets come from nomad/jobs/<varID>
// (the database's own variable, or a restore drill's copy).
func dbTask(d *app.Database, varID string) *api.Task {
	k := app.Kinds[d.Kind]
	task := api.NewTask(d.Kind, "docker").SetConfig("image", d.Image())
	task.Resources = &api.Resources{CPU: ptr(d.CPU), MemoryMB: ptr(d.MemoryMB)}

	var env string
	switch d.Kind {
	case "postgres":
		task.Env = map[string]string{"POSTGRES_USER": app.DBUser, "POSTGRES_DB": d.Name}
		if v := app.PostgresMajor(d.Version); v == 0 || v >= 18 {
			// The images of 18+ keep the data in /var/lib/postgresql/<major>/docker
			// and refuse to start with a volume at the old place, unless PGDATA
			// names it. Older versions do without: their jobs stay as they are.
			task.Env["PGDATA"] = k.DataDir
		}
		env = "POSTGRES_PASSWORD"
		if args := d.PGArgs(); args != nil { // the image's CMD with options
			task.SetConfig("args", append([]string{"postgres"}, args...))
			task.Env["FLOTILA_PG_ARGS"] = strings.Join(args, " ") // replica members (pg_ha_start.sh)
		}
	case "mysql":
		task.Env = map[string]string{"MYSQL_USER": app.DBUser, "MYSQL_DATABASE": d.Name}
		env = "MYSQL_PASSWORD={{ $p }}\nMYSQL_ROOT_PASSWORD"
		if args := d.MyArgs(); args != nil { // performance_schema
			task.SetConfig("args", args)
		}
	case "mongodb":
		// The app user is a root user in the admin database (authSource=admin
		// in the URL); the database itself appears on the first write.
		task.Env = map[string]string{"MONGO_INITDB_ROOT_USERNAME": app.DBUser, "MONGO_INITDB_DATABASE": d.Name}
		env = "MONGO_INITDB_ROOT_PASSWORD"
		if args := d.MongoArgs(); args != nil { // the profiler
			task.SetConfig("args", args)
		}
	case "mariadb":
		task.Env = map[string]string{"MARIADB_USER": app.DBUser, "MARIADB_DATABASE": d.Name}
		env = "MARIADB_PASSWORD={{ $p }}\nMARIADB_ROOT_PASSWORD"
		if args := d.MyArgs(); args != nil { // performance_schema
			task.SetConfig("args", args)
		}
	case "redis", "valkey":
		env = "REDIS_PASSWORD"
		task.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
		cmd := `exec docker-entrypoint.sh ` + app.RedisServer(d.Kind) + ` --appendonly yes --requirepass "$REDIS_PASSWORD"`
		if a := d.RedisArgs(); a != "" {
			cmd += " " + a
		}
		task.SetConfig("args", []string{cmd})
	case "clickhouse":
		task.Env = map[string]string{"CLICKHOUSE_USER": app.DBUser, "CLICKHOUSE_DB": app.EngineDB(d.Kind, d.Name), "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT": "1"}
		env = "CLICKHOUSE_PASSWORD"
	case "meilisearch":
		task.Env = map[string]string{"MEILI_ENV": "production", "MEILI_NO_ANALYTICS": "true", "MEILI_DB_PATH": k.DataDir + "/data.ms"}
		env = "MEILI_MASTER_KEY"
	case "nats":
		env = "NATS_PASSWORD"
		task.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
		task.SetConfig("args", []string{fmt.Sprintf(`exec nats-server --jetstream --store_dir %s --port %d --user %s --pass "$NATS_PASSWORD"`, k.DataDir, k.Port, app.DBUser)})
	case "rabbitmq":
		task.Env = map[string]string{"RABBITMQ_DEFAULT_USER": app.DBUser, "RABBITMQ_DEFAULT_VHOST": d.Name}
		env = "RABBITMQ_DEFAULT_PASS"
		// RabbitMQ keeps its data under the node name, rabbit@<hostname>:
		// a fixed hostname finds it again after a restart.
		task.SetConfig("hostname", "rabbitmq")
		// The memory alarm (publishers blocked at 40 %) against the
		// task's limit, not the node's memory.
		task.SetConfig("volumes", []string{"local/flotila.conf:/etc/rabbitmq/conf.d/90-flotila.conf"})
	case "qdrant":
		// The API key guards REST and gRPC; /healthz and /readyz stay open.
		task.Env = map[string]string{"QDRANT__TELEMETRY_DISABLED": "true"}
		env = "QDRANT__SERVICE__API_KEY"
	case "redpanda":
		redpandaTask(task, d, varID)
		return task
	case "s3":
		// Garage reads /etc/garage.toml; its secrets make it a secret file.
		task.SetConfig("volumes", []string{"secrets/garage.toml:/etc/garage.toml"})
		task.Templates = []*api.Template{{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}metadata_dir = "%[2]s/meta"
data_dir = "%[2]s/data"
db_engine = "lmdb"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_public_addr = "127.0.0.1:3901"
rpc_secret = "{{ .RPC_SECRET.Value }}"

[s3_api]
s3_region = "%[3]s"
api_bind_addr = "[::]:%[4]d"

[admin]
api_bind_addr = "[::]:3903"
admin_token = "{{ .ADMIN_TOKEN.Value }}"
{{ end }}`, varID, k.DataDir, app.S3Region, k.Port)),
			DestPath: ptr("secrets/garage.toml"),
		}}
		return task
	}
	tmpl := fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ $p := .PASSWORD.Value | toJSON }}%s={{ $p }}
{{ end }}`, varID, env)
	if d.Kind == "libsql" {
		// The image's wrapper chowns only the database below the data
		// directory, then runs sqld as uid 666, which needs the directory
		// itself too (a new host volume belongs to root, mode 0700).
		task.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
		task.SetConfig("args", []string{"chown sqld:sqld " + k.DataDir + " && exec /usr/local/bin/docker-wrapper.sh /bin/sqld"})
		// sqld checks tokens (Ed25519 JWTs) against the public key; the
		// token itself (PASSWORD) is only for clients.
		tmpl = fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}SQLD_AUTH_JWT_KEY={{ .JWT_KEY.Value | toJSON }}
{{ end }}`, varID)
	}
	task.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(tmpl),
		DestPath:     ptr("secrets/db.env"),
		Envvars:      ptr(true),
	}}
	if d.Kind == "rabbitmq" {
		task.Templates = append(task.Templates, &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf("total_memory_available_override_value = %d\n", d.MemoryMB<<20)),
			DestPath:     ptr("local/flotila.conf"),
		})
	}
	if d.Rotate != nil {
		// The password is set in the running database when it rotates;
		// the env only matters when the data directory is created.
		task.Templates[0].ChangeMode = ptr("noop")
	}
	return task
}

// pgSetupTask runs after Postgres starts, on every start (idempotent): it
// finishes a point-in-time restore (pgSetupOrigin), allows the WAL stream
// (pgSetupPITR), creates the extensions, and after a switch between the
// alpine (musl) and the Debian (glibc) image, whose text collations sort
// differently, it rebuilds the indexes once and records the new collation
// version (Postgres 15+ tracks it; older ones skip the step). The record is
// written directly: ALTER DATABASE … REFRESH COLLATION VERSION refuses to go
// from no version (musl reports none) to one.
func pgSetupTask(d *app.Database) *api.Task {
	dataDir := app.Kinds["postgres"].DataDir
	var script strings.Builder
	// A restore replays WAL before it accepts connections: wait longer.
	wait := 90
	if d.Origin != nil {
		wait = 3600
	}
	if d.HA() { // a new replica copies the whole database first
		wait = 1 << 30
	}
	fmt.Fprintf(&script, `set -e
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=%[1]s PGDATABASE=postgres PGPASSWORD="$POSTGRES_PASSWORD"
i=0; until pg_isready -q; do i=$((i+1)); [ $i -lt %[2]d ] || { echo "postgres not ready"; exit 1; }; sleep 2; done
`, app.DBUser, wait)
	if d.HA() {
		script.WriteString(pgSetupHA)
	}
	if d.Origin != nil {
		script.WriteString(pgSetupOrigin(d, dataDir))
	}
	if d.PITR() || d.HA() { // the WAL stream, the replicas
		script.WriteString(pgSetupPITR(dataDir))
	}
	if len(d.Extensions) > 0 {
		var sql strings.Builder
		for _, e := range d.Extensions {
			fmt.Fprintf(&sql, "CREATE EXTENSION IF NOT EXISTS %q;", e)
		}
		fmt.Fprintf(&script, `export PGDATABASE=%[1]s
psql -v ON_ERROR_STOP=1 -qc %[2]s
if [ "$(psql -tAc 'SHOW server_version_num')" -ge 150000 ] && [ "$(psql -tAc 'SELECT datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid) FROM pg_database WHERE datname = current_database()')" = t ]; then
  echo "flotila: collation version changed (new image); reindexing %[1]s"
  psql -v ON_ERROR_STOP=1 -qc 'REINDEX DATABASE %[3]s' -c "UPDATE pg_database SET datcollversion = pg_database_collation_actual_version(oid) WHERE datname = current_database()"
fi
echo "flotila: extensions ready: %[4]s"`, d.Name, shellQuote(sql.String()), pgIdent(d.Name), strings.Join(d.Extensions, ", "))
	}
	t := api.NewTask("setup", "docker").
		SetConfig("image", d.Image()).
		// Postgres's own network namespace: localhost, whatever addresses
		// the node gives allocations.
		SetConfig("network_mode", "container:"+d.Kind+"-${NOMAD_ALLOC_ID}").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{literal(script.String())})
	if d.PITR() || d.Origin != nil || d.HA() { // edits pg_hba.conf, removes the restored WAL
		t.VolumeMounts = []*api.VolumeMount{{Volume: ptr("data"), Destination: ptr(dataDir)}}
	}
	t.Lifecycle = &api.TaskLifecycle{Hook: api.TaskLifecycleHookPoststart}
	t.Resources = &api.Resources{CPU: ptr(100), MemoryMB: ptr(64)}
	t.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}POSTGRES_PASSWORD={{ .PASSWORD.Value | toJSON }}
{{ end }}`, d.ID)),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	return t
}

// rabbitManagement publishes RabbitMQ's management port (label
// "management") and registers it as its own Consul service, which links,
// backups and restores look up.
func rabbitManagement(tg *api.TaskGroup, task *api.Task, id string) {
	tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: "management", To: app.RabbitMQManagementPort})
	task.SetConfig("ports", []string{"db", "management"})
	tg.Services = append(tg.Services, &api.Service{
		Name:      app.ManagementService(id),
		PortLabel: "management",
		Provider:  "consul",
		Tags:      []string{DBTag, "flotila.kind=rabbitmq-management"},
		Checks: []api.ServiceCheck{{
			Type:     "tcp",
			Interval: CheckInterval,
			Timeout:  3 * time.Second,
		}},
	})
}

// qdrantGRPC publishes Qdrant's gRPC port (label "grpc") and registers it
// as its own Consul service for gRPC clients and flotila proxy -grpc.
func qdrantGRPC(tg *api.TaskGroup, task *api.Task, id string) {
	tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: "grpc", To: app.QdrantGRPCPort})
	task.SetConfig("ports", []string{"db", "grpc"})
	tg.Services = append(tg.Services, &api.Service{
		Name:      app.GRPCService(id),
		PortLabel: "grpc",
		Provider:  "consul",
		Tags:      []string{DBTag, "flotila.kind=qdrant-grpc"},
		Checks: []api.ServiceCheck{{
			Type:     "tcp",
			Interval: CheckInterval,
			Timeout:  3 * time.Second,
		}},
	})
}

// clickhouseNative publishes ClickHouse's native TCP port (label
// "native") and registers it as its own Consul service for links'
// CLICKHOUSE_NATIVE_URL and flotila proxy -native.
func clickhouseNative(tg *api.TaskGroup, task *api.Task, id string) {
	tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: "native", To: app.ClickHouseNativePort})
	task.SetConfig("ports", []string{"db", "native"})
	tg.Services = append(tg.Services, &api.Service{
		Name:      app.NativeService(id),
		PortLabel: "native",
		Provider:  "consul",
		Tags:      []string{DBTag, "flotila.kind=clickhouse-native"},
		Checks: []api.ServiceCheck{{
			Type:     "tcp",
			Interval: CheckInterval,
			Timeout:  3 * time.Second,
		}},
	})
}

//go:embed garage_setup.sh
var garageSetup string

// s3SetupTask runs after Garage starts, on every start: it assigns the
// node's layout once, imports the access key and creates the bucket.
// varID is the job whose variable holds the secrets (a drill has its own).
func s3SetupTask(d *app.Database, varID string) *api.Task {
	t := api.NewTask("setup", "docker").
		SetConfig("image", curlImage).
		SetConfig("network_mode", "container:"+d.Kind+"-${NOMAD_ALLOC_ID}").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{literal(garageSetup)})
	t.Lifecycle = &api.TaskLifecycle{Hook: api.TaskLifecycleHookPoststart}
	t.Resources = &api.Resources{CPU: ptr(50), MemoryMB: ptr(32)}
	t.Env = map[string]string{"BUCKET": d.Name}
	t.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}ADMIN_TOKEN={{ .ADMIN_TOKEN.Value | toJSON }}
KEY_ID="GK{{ slice .PASSWORD.Value 0 24 }}"
SECRET="{{ slice .PASSWORD.Value 24 }}"
{{ end }}`, varID)),
		DestPath: ptr("secrets/setup.env"),
		Envvars:  ptr(true),
	}}
	return t
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// pgIdent quotes a Postgres identifier (database names are [a-z0-9-]).
func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// DBBackupJob dumps the database over the network (address from Consul) and
// ships the dump with restic. PASSWORD is in the backup job's own variable.
func DBBackupJob(d *app.Database) *api.Job { return dbBackupJob(d, true) }

// dbBackupJob is DBBackupJob, with the databases inside the add-on or
// (a dump for download) only its main one.
func dbBackupJob(d *app.Database, inner bool) *api.Job {
	bj := newBackup(BackupJobID(d.ID), d.ID, d.Backup.Schedule)
	addr := fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, d.ID)
	if d.HA() {
		// From a streaming replica, so the dump does not load the primary;
		// from the primary while none streams.
		addr = fmt.Sprintf(`{{ $ro := service %q }}{{ if $ro }}{{ with index $ro 0 }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}{{ else }}{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}{{ end }}`, app.ReplicaService(d.ID), d.ID)
	}
	var script string
	switch d.Kind {
	case "postgres":
		script = dumpOne(d.Kind, "DB", "PASSWORD", d.Name, "/alloc/data/dump.pgc")
		if inner {
			script += dumpInner(d.Kind, "DB", "PASSWORD", d.Name)
		}
		if d.PITR() {
			// The dumps are one snapshot; the base backup is a
			// snapshot of its own (BaseTag), with the same retention.
			bj.dump(d.Image(), script+"\n"+baseBackup, addr)
			bj.also = fmt.Sprintf(`restic backup --host flotila --tag %[1]s /alloc/data/base; restic forget --host flotila --tag %[1]s %[2]s `+KeepPinned+`; `, BaseTag(d.ID), d.Backup.Retention())
			// Snapshots from before the databases inside held one path:
			// retention goes over both together.
			return bj.finishPolicy("/alloc/data --exclude /alloc/data/base", d.Backup.Retention()+" --group-by host", d.Backup.Copy)
		}
	case "mysql", "mariadb":
		script = dumpOne(d.Kind, "DB", "PASSWORD", d.Name, "/alloc/data/dump.sql")
		if inner {
			script += dumpInner(d.Kind, "DB", "PASSWORD", d.Name)
		}
	case "libsql":
		// sqld's own /dump stops silently at a table whose name needs
		// quotes; this dump is plain Hrana queries in one read transaction.
		bj.dump(curlImage, libsqlDump+"\n} > /alloc/data/"+DumpFile["libsql"], addr)
		return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
	case "mongodb":
		script = mongoAuth + fmt.Sprintf(`mongodump "$@" --host "$DBHOST" --port "$DBPORT" --db %s --archive=/alloc/data/dump.archive`, d.Name)
	case "redis", "valkey":
		script = app.RedisCLI(d.Kind) + ` -h "$DBHOST" -p "$DBPORT" -a "$PASSWORD" --no-auth-warning --rdb /alloc/data/dump.rdb`
	case "clickhouse":
		bj.dump(curlImage, "DB="+app.EngineDB(d.Kind, d.Name)+"\n"+strings.TrimSpace(clickhouseDump), addr)
		bj.tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
		return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
	case "rabbitmq":
		// The vhost's definitions from the management API: the broker's
		// layout, not its messages.
		addr = fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, app.ManagementService(d.ID))
		bj.dump(curlImage, rabbitVhost(d)+`curl -fsS -u "`+app.DBUser+`:$PASSWORD" "http://$DBHOST:$DBPORT/api/definitions/$VHOST" -o /alloc/data/`+DumpFile["rabbitmq"]+`
echo "flotila: exported the definitions of vhost $VHOST ($(wc -c < /alloc/data/`+DumpFile["rabbitmq"]+`) bytes)"`, addr)
		return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
	case "qdrant":
		// A snapshot per collection through the API (qdrant_backup.sh).
		bj.dump(curlImage, strings.TrimSpace(qdrantBackup), addr)
		bj.tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
		return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
	case "s3":
		// A copy of the bucket as files: restic keeps the unchanged ones
		// once, so each backup stores only what changed.
		bj.dump(rcloneImage, "BUCKET="+shellQuote(d.Name)+"\n"+rcloneEnv+`mkdir -p /alloc/data/s3
rclone sync "s3:$BUCKET" /alloc/data/s3
echo "flotila: copied $(find /alloc/data/s3 -type f | wc -l) objects of $BUCKET"`, addr)
		bj.tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
		return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
	}
	bj.dump(d.Image(), script, addr)
	return bj.finishPolicy("/alloc/data", d.Backup.Retention(), d.Backup.Copy)
}

// libsql dump and restore run in a curl image (sqld's has no client);
// so do ClickHouse's (over its HTTP interface).
const curlImage = "curlimages/curl:8.11.1"

// rabbitVhost sets $VHOST to a RabbitMQ service's vhost, escaped for a
// management API path.
func rabbitVhost(d *app.Database) string {
	return "VHOST=" + shellQuote(neturl.PathEscape(d.Name)) + "\n"
}

// rcloneImage copies an s3 service's bucket to and from files.
const rcloneImage = "rclone/rclone:1.71.2"

// rcloneEnv configures the remote "s3:" for the s3 service at
// $DBHOST:$DBPORT; the access key comes from $PASSWORD (app.S3Key).
const rcloneEnv = `touch /tmp/rclone.conf
export RCLONE_CONFIG=/tmp/rclone.conf RCLONE_CONFIG_S3_TYPE=s3 RCLONE_CONFIG_S3_PROVIDER=Other RCLONE_CONFIG_S3_ENDPOINT="http://$DBHOST:$DBPORT" RCLONE_CONFIG_S3_REGION=` + app.S3Region + ` RCLONE_CONFIG_S3_FORCE_PATH_STYLE=true
export RCLONE_CONFIG_S3_ACCESS_KEY_ID="GK$(printf %s "$PASSWORD" | cut -c1-24)" RCLONE_CONFIG_S3_SECRET_ACCESS_KEY="$(printf %s "$PASSWORD" | cut -c25-)"
`

//go:embed qdrant_backup.sh
var qdrantBackup string

//go:embed qdrant_restore.sh
var qdrantRestore string

//go:embed clickhouse_dump.sh
var clickhouseDump string

//go:embed clickhouse_restore.sh
var clickhouseRestore string

//go:embed libsql_dump.sh
var libsqlDumpScript string

//go:embed libsql_restore.sh
var libsqlRestore string

// libsqlDump is the dump script opened as a group, so one redirect takes
// all of its output.
var libsqlDump = "{\n" + strings.TrimSpace(libsqlDumpScript)

// mongoAuth puts the password in a config file instead of the command line
// (the generated password is hex, so it needs no YAML escaping); "$@"-style
// tools then take --config.
const mongoAuth = `printf 'password: "%s"\n' "$PASSWORD" > /tmp/mongo.yaml
set -- --config /tmp/mongo.yaml --username ` + app.DBUser + ` --authenticationDatabase admin
`

// linkService is the Consul service a link connects to.
func linkService(l app.DBLink) string {
	switch {
	case l.Pooled: // PgBouncer in front of the primary
		return app.PoolService(l.DB)
	case l.Replica: // the read-only endpoint: one of the streaming replicas
		return app.ReplicaService(l.DB)
	}
	return l.DB
}

// linkExprs are the template expressions of a link's URL and parts,
// inside {{ range service }} (the address) of a template that set $v to
// the link variable (the password).
func linkExprs(a *app.App, l app.DBLink) (url string, parts map[string]string) {
	dbName := l.Name // the database inside the engine
	if dbName == "" {
		dbName = l.DB
	}
	dbName = app.EngineDB(l.Kind, dbName)
	if l.Database != "" { // one of its own inside the add-on
		dbName = l.Database
	}
	pw := fmt.Sprintf(`(index $v %q).Value`, l.DB)
	dbUser := app.DBUser
	if l.Role != "" { // the app's own user (server/dbusers.go)
		dbUser = app.LinkUser(a.ID)
		pw = fmt.Sprintf(`(index $v %q).Value`, app.LinkUserKey(l.DB))
	}
	user := fmt.Sprintf("%q", dbUser)
	k := app.Kinds[l.Kind]
	switch l.Kind {
	case "redis", "valkey":
		url = `printf "redis://default:%s@%s:%d/0" ` + pw + ` .Address .Port`
		user, dbName = `"default"`, "0"
	case "nats":
		url = fmt.Sprintf(`printf "nats://%s:%%s@%%s:%%d" %s .Address .Port`, app.DBUser, pw)
	case "rabbitmq":
		// The vhost is the service's name (a path segment, escaped).
		url = fmt.Sprintf(`printf "amqp://%s:%%s@%%s:%%d/%s" %s .Address .Port`, app.DBUser, strings.ReplaceAll(neturl.PathEscape(dbName), "%", "%%"), pw)
	case "redpanda":
		// Kafka clients take host:port; the credentials go next to it.
		url = `printf "%s:%d" .Address .Port`
	case "libsql", "meilisearch", "s3", "qdrant":
		// The URL carries no secret; it goes next to it (Companions).
		url = `printf "http://%s:%d" .Address .Port`
		if l.Kind == "s3" {
			user = fmt.Sprintf(`(printf "GK%%s" (slice %s 0 24))`, pw)
			pw = fmt.Sprintf(`(slice %s 24)`, pw)
		}
	default:
		url = fmt.Sprintf(`printf "%s://%s:%%s@%%s:%%d/%s%s" %s .Address .Port`, k.Scheme, dbUser, dbName, k.URLQuery, pw)
		if l.Kind == "mongodb" { // after mongoHosts
			query := k.URLQuery
			if l.Replica {
				query += "&readPreference=secondaryPreferred"
			}
			url = fmt.Sprintf(`printf "%s://%s:%%s@%%s/%s%s" %s $h`, k.Scheme, dbUser, dbName, query, pw)
		}
	}
	parts = map[string]string{
		"host":     `.Address`,
		"port":     `.Port`,
		"hostport": `printf "%s:%d" .Address .Port`,
		"user":     user,
		"password": pw,
		"database": fmt.Sprintf("%q", dbName),
		"region":   fmt.Sprintf("%q", app.S3Region),
		// mechanism: redpanda's SASL mechanism.
		"mechanism": fmt.Sprintf("%q", app.RedpandaMechanism),
		// native_*: ClickHouse's native protocol, inside a range over
		// its own service (app.PartService).
		"native_url":      fmt.Sprintf(`printf "clickhouse://%s:%%s@%%s:%%d/%s" %s .Address .Port`, dbUser, dbName, pw),
		"native_hostport": `printf "%s:%d" .Address .Port`,
	}
	return url, parts
}

// mongoHosts sets $h to the hosts of a MongoDB link's URL: every member of
// a replica set, passing or not, so the URL stays the same when another one
// becomes the primary (drivers find it themselves); else the one server.
func mongoHosts(l app.DBLink) string {
	return fmt.Sprintf(`{{ $h := "" }}{{ range service "%s|any" }}{{ if $h }}{{ $h = printf "%%s,%%s:%%d" $h .Address .Port }}{{ else }}{{ $h = printf "%%s:%%d" .Address .Port }}{{ end }}{{ end }}`+
		`{{ if not $h }}%s{{ $h = printf "%%s:%%d" .Address .Port }}{{ end }}{{ end }}`, app.ReplicaService(l.DB), addrRange(l.DB))
}

// linkTemplate renders each linked database's URL from its current Consul
// address and the password in LinkPath. A moved/restarted database changes
// the address, so instances restart (spread over a splay window).
func linkTemplate(a *app.App, path string) *api.Template {
	return linksTemplate(a, a.Links(), path)
}

// linksTemplate is linkTemplate of the given links (a service's:
// App.ServiceLinks).
func linksTemplate(a *app.App, links []app.DBLink, path string) *api.Template {
	var b strings.Builder
	fmt.Fprintf(&b, `{{ with nomadVar %q }}{{ $v := . }}`, path)
	for _, l := range links {
		url, parts := linkExprs(a, l)
		if l.Kind == "mongodb" && l.Env != "" {
			fmt.Fprintf(&b, "%s{{ if $h }}%s={{ %s | toJSON }}\n{{ end }}", mongoHosts(l), l.Env, url)
			l.Env = ""
		}
		b.WriteString(linkRange(l))
		if l.Env != "" { // a database reference may take only parts
			fmt.Fprintf(&b, "%s={{ %s | toJSON }}\n", l.Env, url)
		}
		// line writes one variable; a part of another service (the
		// native protocol's) ranges over that service.
		line := func(env, part, expr string) {
			if svc := app.PartService(l.DB, part); svc != "" {
				fmt.Fprintf(&b, "%s%s={{ %s | toJSON }}\n{{ end }}", addrRange(svc), env, expr)
				return
			}
			fmt.Fprintf(&b, "%s={{ %s | toJSON }}\n", env, expr)
		}
		for _, c := range l.Companions() {
			if c[1] == "management" { // the management API's own service
				fmt.Fprintf(&b, `%s%s={{ printf "http://%s:%%s@%%s:%%d" %s .Address .Port | toJSON }}
{{ end }}`, addrRange(app.ManagementService(l.DB)), c[0], app.DBUser, parts["password"])
				continue
			}
			line(c[0], c[1], parts[c[1]])
		}
		for _, part := range slices.Sorted(maps.Keys(l.EnvParts)) {
			if expr, ok := parts[part]; ok && part != "region" && part != "mechanism" {
				line(l.EnvParts[part], part, expr)
			}
		}
		b.WriteString("{{ end }}")
	}
	b.WriteString(`{{ end }}`)
	return &api.Template{
		EmbeddedTmpl: ptr(b.String()),
		DestPath:     ptr("secrets/links.env"),
		Envvars:      ptr(true),
		ChangeMode:   ptr("restart"),
		Splay:        ptr(30 * time.Second),
	}
}
