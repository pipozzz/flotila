package render

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Databases with replicas (postgres, mysql, mariadb; mongodb's at the end
// of the file, which elects its primary itself). Every member is a task group with its own volume
// and runs the same start script; which one is the primary is not in the
// job but in the database's variable (PrimaryKey), so a promote changes no
// job: the members' templates see the new value and their change script
// (pg_ha_role.sh, my_ha_role.sh) promotes the named member and turns the
// old primary into a replica (it restarts and copies the data from the new
// one).
//
// Each member registers two Consul services whose script checks follow the
// role: <id> passes only on the primary (links and the replicas' upstream
// follow it), <id>--ro only on a replica that is replicating (the
// read-only endpoint, and where backups are taken from).

// PrimaryKey in nomad/jobs/<db id> names the primary's task group;
// ResyncKey(group) holds a token that makes that replica copy the data
// again when it changes.
const PrimaryKey = "PRIMARY"

func ResyncKey(group string) string { return "RESYNC_" + strings.ReplaceAll(group, "-", "_") }

//go:embed pg_ha_start.sh
var pgHAStart string

//go:embed pg_ha_role.sh
var pgHARole string

//go:embed my_ha_start.sh
var myHAStart string

//go:embed my_ha_role.sh
var myHARole string

// haSlot is a member's replication slot on the primary.
func haSlot(group string) string { return "flotila_" + strings.ReplaceAll(group, "-", "_") }

// haMember is member i of a database with replicas.
func haMember(d *app.Database, i int) *api.TaskGroup {
	group := app.MemberGroup(i)
	tg := dbGroup(d, group, d.MemberVolume(i))
	// A minor update moves the replicas before the primary.
	for _, t := range tg.Tasks {
		if t.Name == d.Kind {
			t.SetConfig("image", d.MemberImage(i))
		}
	}
	// A new replica copies the whole database before its checks pass.
	tg.Update.HealthyDeadline = ptr(2 * time.Hour)
	tg.Update.ProgressDeadline = ptr(3 * time.Hour)
	// A role change restarts the task (the start script decides what it
	// becomes); a few in a row must not fail the allocation.
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(20), Interval: ptr(30 * time.Minute), Delay: ptr(5 * time.Second), Mode: ptr("delay")}
	if d.Failover != nil {
		// Fencing for automatic failover: a member whose Nomad client has
		// lost the servers stops itself before the servers, which see its
		// node down, may promote another one (app.MinFailoverSeconds).
		tg.Disconnect = &api.DisconnectStrategy{StopOnClientAfter: ptr(app.FenceSeconds * time.Second)}
	}

	roleCheck := func(name, script string) api.ServiceCheck {
		return api.ServiceCheck{
			Name: name, Type: "script", TaskName: d.Kind, Command: "/bin/sh", Args: []string{"-c", script},
			Interval: 5 * time.Second, Timeout: 4 * time.Second,
			// The role decides, not the deployment's health.
			OnUpdate: "ignore",
		}
	}
	// The primary check: the member the variable names, and it is one.
	primary, replica, roleScript := pgRoleChecks()
	if d.Kind != "postgres" {
		primary, replica, roleScript = myRoleChecks(d.Kind)
	}
	primaryCheck := `p=$(sed -n 's/^PRIMARY=//p' /secrets/role.env); [ -n "$p" ] || p=db
[ "$p" = "$NOMAD_GROUP_NAME" ] && ` + primary + ` || exit 2`
	if d.Kind == "mongodb" {
		primaryCheck, replica = mongoIs("primary")+" || exit 2", mongoIs("secondary")
	}
	ro := replica + " || exit 2"
	if d.Stable() {
		// While no replica follows the primary, it serves the readers too:
		// their address must lead somewhere.
		fixedPort(tg, "db", d.MemberPort, app.Kinds[d.Kind].Port)
		ro = "( " + replica + " ) || { " + strings.TrimSuffix(primaryCheck, " || exit 2") + " && " + noReplica(d.Kind) + "; } || exit 2"
	}
	tags := []string{DBTag, "flotila.kind=" + d.Kind, "flotila.member=" + group}
	tg.Services = []*api.Service{{
		Name: d.ID, PortLabel: "db", Provider: "consul", Tags: tags,
		Checks: []api.ServiceCheck{
			{Type: "tcp", Interval: CheckInterval, Timeout: 3 * time.Second},
			roleCheck("primary", primaryCheck),
		},
	}, {
		Name: app.ReplicaService(d.ID), PortLabel: "db", Provider: "consul", Tags: tags,
		Checks: []api.ServiceCheck{roleCheck("replicating", ro)},
	}}

	if d.Kind == "mongodb" {
		mongoMember(d, tg, i)
		return tg
	}
	if d.Stable() {
		stableServices(tg)
	}
	task := tg.Tasks[0]
	onChange := &api.ChangeScript{Command: ptr("/bin/sh"), Args: []string{"/local/role.sh"}, Timeout: ptr(5 * time.Minute), FailOnError: ptr(false)}
	task.Templates = append(task.Templates, haTemplates(d, group, roleScript)...)
	task.Templates = append(task.Templates, &api.Template{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ range service %q }}PRIMARY_HOST={{ .Address }}
PRIMARY_PORT={{ .Port }}
{{ end }}`, d.ID)),
		DestPath:     ptr("secrets/primary.env"),
		ChangeMode:   ptr("script"),
		ChangeScript: onChange,
	})
	for _, t := range task.Templates {
		if *t.DestPath == "secrets/role.env" {
			t.ChangeMode, t.ChangeScript = ptr("script"), onChange
		}
	}
	consulReader(task)
	if d.Kind == "postgres" {
		pgMember(d, tg, group)
	} else {
		myMember(d, tg, i)
	}
	return tg
}

// pgRoleChecks are a postgres member's check scripts (primary, streaming
// replica) and its role script.
func pgRoleChecks() (string, string, string) {
	psql := `psql -h /var/run/postgresql -U "$POSTGRES_USER" -d postgres -qAtc`
	return `[ "$(` + psql + ` 'SELECT pg_is_in_recovery()')" = f ]`,
		`[ "$(` + psql + ` "SELECT pg_is_in_recovery() AND EXISTS (SELECT 1 FROM pg_stat_wal_receiver WHERE status = 'streaming')")" = t ]`,
		pgHARole
}

// noReplica is the check of a primary that no replica follows.
func noReplica(kind string) string {
	if kind == "postgres" {
		return `[ "$(psql -h /var/run/postgresql -U "$POSTGRES_USER" -d postgres -qAtc "SELECT count(*) FROM pg_replication_slots WHERE active AND slot_name LIKE 'flotila\_db%'")" = 0 ]`
	}
	return `[ "$(` + myClient(kind) + ` -NBe "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE COMMAND LIKE 'Binlog Dump%'")" = 0 ]`
}

// pgMember makes the group a postgres member: the start script, the
// replication slots, and the setup task's part.
func pgMember(d *app.Database, tg *api.TaskGroup, group string) {
	var slots []string
	for m := range d.Members() {
		slots = append(slots, "'"+haSlot(app.MemberGroup(m))+"'")
	}
	pg := tg.Tasks[0]
	pg.Env["PGDATA"] = app.Kinds[d.Kind].DataDir
	pg.Env["FLOTILA_SLOTS"] = strings.Join(slots, ",")
	pg.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	pg.SetConfig("args", []string{literal(pgHAStart)})

	setup := tg.Tasks[1]
	setup.Env = map[string]string{"POSTGRES_USER": app.DBUser, "FLOTILA_SLOTS": pg.Env["FLOTILA_SLOTS"]}
	setup.Templates = append(setup.Templates, haTemplates(d, group, pgHARole)...)
}

// myClient is the command-line client of a MySQL or MariaDB image, with
// the root login the start script writes.
func myClient(kind string) string {
	if kind == "mariadb" {
		return "mariadb --defaults-extra-file=/tmp/flotila-my.cnf"
	}
	return "mysql --defaults-extra-file=/tmp/flotila-my.cnf"
}

// MyMemberStatus prints a MySQL or MariaDB member's role|replicating|
// seconds behind (for the members list): a writable server that does not
// replicate is the primary, unless it is still loading its copy.
func MyMemberStatus(kind string) string {
	return `[ ! -f /tmp/flotila-copying ] || { echo 'replica|false|0'; exit 0; }
c="` + myClient(kind) + `"; ro=$($c -NBe 'SELECT @@global.read_only') || exit 1
s=$($c -e 'SHOW REPLICA STATUS\G') || exit 1
if [ "$ro" = 0 ] && [ -z "$s" ]; then echo 'primary|false|0'; exit 0; fi
r=false; echo "$s" | grep -Eq '_IO_Running: Yes' && echo "$s" | grep -Eq '_SQL_Running: Yes' && r=true
l=$(echo "$s" | sed -nE 's/^ *Seconds_Behind_(Source|Master): ([0-9]+)$/\2/p')
echo "replica|$r|${l:-0}"`
}

// MyFailoverStatus prints a MySQL or MariaDB member's replication status
// when it can take over for the primary: it has the copy of that primary
// and applies what it receives. The control plane reads from it how much
// each replica has (server.gtidCount).
func MyFailoverStatus(kind string) string {
	return `. /secrets/role.env; [ ! -f /tmp/flotila-copying ] || { echo "still copying the data" >&2; exit 1; }
[ "$(cat ` + app.Kinds[kind].DataDir + `/flotila-replica 2>/dev/null)" = "${PRIMARY:-db} $RESYNC" ] || { echo "not a replica of the primary" >&2; exit 1; }
s=$(` + myClient(kind) + ` -e 'SHOW REPLICA STATUS\G') || exit 1
echo "$s" | grep -Eq '_SQL_Running: Yes' || { echo "does not apply what it receives (resync it)" >&2; exit 1; }
echo "$s"`
}

// myRoleChecks are a MySQL or MariaDB member's check scripts (primary:
// writable; replica: both replication threads run) and its role script.
func myRoleChecks(kind string) (string, string, string) {
	c := myClient(kind)
	return `[ "$(` + c + ` -NBe 'SELECT @@global.read_only')" = 0 ]`,
		`s=$(` + c + ` -e 'SHOW REPLICA STATUS\G') && echo "$s" | grep -Eq '_IO_Running: Yes' && echo "$s" | grep -Eq '_SQL_Running: Yes'`,
		myHARole
}

// myMember makes the group member i of a MySQL or MariaDB database: the
// start script runs the server with binary logs and GTIDs, a server ID per
// member, and no replication until the role script sets it up.
func myMember(d *app.Database, tg *api.TaskGroup, i int) {
	t := tg.Tasks[0]
	server, client, dump := "mysqld", "mysql", "mysqldump"
	// Binary logs for a week: a replica down longer copies again.
	// The net timeout (default a minute) bounds how long a replica takes a
	// dead primary for a silent one, and how long its connecting thread
	// holds up a promote; an idle primary sends heartbeats at half of it.
	opts := []string{"--replica-net-timeout=10", "--gtid-mode=ON", "--enforce-gtid-consistency=ON", "--log-replica-updates=ON", "--skip-replica-start", "--binlog-expire-logs-seconds=604800"}
	if d.Kind == "mariadb" {
		server, client, dump = "mariadbd", "mariadb", "mariadb-dump"
		opts = []string{"--slave-net-timeout=10", "--log-slave-updates=ON", "--binlog-format=ROW", "--skip-slave-start", "--expire-logs-days=7"}
	}
	opts = append(opts, d.MyArgs()...) // performance_schema
	t.Env["FLOTILA_MY"], t.Env["FLOTILA_CLIENT"], t.Env["FLOTILA_DUMP"] = d.Kind, client, dump
	// The relay log's name must not follow the container's host name,
	// which changes with every allocation.
	args := append([]string{literal(myHAStart), "flotila", server, fmt.Sprintf("--server-id=%d", i+1), "--log-bin=binlog", "--relay-log=relay-bin"}, opts...)
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", args)
}

//go:embed mongo_ha_start.sh
var mongoHAStart string

//go:embed mongo_ha_hello.sh
var mongoHAHello string

// MongoHello runs a MongoDB member's hello script (role|answer).
var MongoHello = []string{"bash", "/local/hello.sh"}

func mongoIs(role string) string { return `bash /local/hello.sh | grep -q "^` + role + `|"` }

// mongoMember makes the group member i of a MongoDB replica set: a fixed
// port and the start script. The control plane puts the members together
// (server/mongoha.go).
func mongoMember(d *app.Database, tg *api.TaskGroup, i int) {
	n := tg.Networks[0]
	n.DynamicPorts = nil
	n.ReservedPorts = []api.Port{{Label: "db", Value: d.MemberPort + i, To: app.Kinds[d.Kind].Port}}
	t := tg.Tasks[0]
	args := []string{literal(mongoHAStart), "flotila"}
	if opts := d.MongoArgs(); opts != nil {
		args = append(args, opts[1:]...) // without "mongod"
	}
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", args)
	t.Templates = append(t.Templates, &api.Template{
		EmbeddedTmpl: ptr(mongoHAHello),
		DestPath:     ptr("local/hello.sh"),
		ChangeMode:   ptr("noop"),
		LeftDelim:    ptr("[[flotila["), RightDelim: ptr("]flotila]]"),
	})
}

// haTemplates are the role file (PRIMARY, RESYNC) and the role script, in
// the database task (and postgres's setup task).
func haTemplates(d *app.Database, group, roleScript string) []*api.Template {
	return []*api.Template{{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ if eq .K %q }}PRIMARY={{ .V }}
{{ else if eq .K %q }}RESYNC={{ .V }}
{{ end }}{{ end }}{{ end }}`, d.ID, PrimaryKey, ResyncKey(group))),
		DestPath:   ptr("secrets/role.env"),
		ChangeMode: ptr("noop"),
	}, {
		EmbeddedTmpl: ptr(roleScript),
		DestPath:     ptr("local/role.sh"),
		ChangeMode:   ptr("noop"),
		// The script is plain shell; keep Go template delimiters out of it.
		LeftDelim: ptr("[[flotila["), RightDelim: ptr("]flotila]]"),
	}}
}

// pgSetupHA starts the setup task of a member: it promotes the member if
// it is the primary but still in recovery (it was promoted while it was
// down) and stops there on a replica, whose data comes from the primary.
const pgSetupHA = `FLOTILA_SETUP=1 sh /local/role.sh
if [ "$(psql -tAc 'SELECT pg_is_in_recovery()')" = t ]; then echo "flotila: a replica; nothing to set up"; exit 0; fi
`
