package render

import (
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// pgbouncerImage runs PgBouncer (the image also has psql).
const pgbouncerImage = "edoburu/pgbouncer:v1.26.1-p1"

// poolerGroup is a postgres database's PgBouncer: a task group of the
// database job with no volume, so it runs on any node. Its upstream is the
// primary as Consul sees it (the <id> service passes only on the primary),
// so after a promote the pooler reloads its configuration (SIGHUP) and new
// server connections go to the new primary. Clients log in as the app user
// with the database's password, which PgBouncer also uses upstream; the
// app user may read the pooler's stats (SHOW POOLS on database pgbouncer).
// PoolGroup is the task group of a database's PgBouncer.
const PoolGroup = "pool"

func poolerGroup(d *app.Database) *api.TaskGroup {
	p := d.Pooler
	tg := api.NewTaskGroup(PoolGroup, 1)
	tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "pool", To: app.PoolerPort}}}}
	tg.Services = []*api.Service{{
		Name:      app.PoolService(d.ID),
		PortLabel: "pool",
		Provider:  "consul",
		Tags:      []string{DBTag, "flotila.kind=pgbouncer"},
		Checks: []api.ServiceCheck{{
			Type:     "tcp",
			Interval: 10 * time.Second,
			Timeout:  3 * time.Second,
		}},
	}}
	task := api.NewTask("pgbouncer", "docker").
		SetConfig("image", pgbouncerImage).
		SetConfig("ports", []string{"pool"}).
		SetConfig("entrypoint", []string{"pgbouncer"}).
		SetConfig("args", []string{"/local/pgbouncer.ini"})
	task.Resources = &api.Resources{CPU: ptr(app.PoolerCPU), MemoryMB: ptr(app.PoolerMemoryMB)}
	// Prepared statements work in transaction mode too (PgBouncer tracks
	// them per server connection).
	ini := fmt.Sprintf(`[databases]
{{ with service %q }}{{ with index . 0 }}* = host={{ .Address }} port={{ .Port }}
{{ end }}{{ end }}
[pgbouncer]
listen_addr = 0.0.0.0
listen_port = %d
auth_type = scram-sha-256
auth_file = /secrets/userlist.txt
pool_mode = %s
default_pool_size = %d
max_client_conn = %d
max_prepared_statements = 200
ignore_startup_parameters = extra_float_digits,options
server_check_query = select 1
stats_users = %s
`, d.ID, app.PoolerPort, p.Mode, p.PoolSize, p.MaxClients, app.DBUser)
	task.Templates = []*api.Template{
		{
			EmbeddedTmpl: ptr(ini),
			DestPath:     ptr("local/pgbouncer.ini"),
			ChangeMode:   ptr("signal"),
			ChangeSignal: ptr("SIGHUP"),
		},
		{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}"%s" "{{ .PASSWORD.Value | replaceAll "\"" "\"\"" }}"
{{ end }}`, d.ID, app.DBUser)),
			DestPath:     ptr("secrets/userlist.txt"),
			ChangeMode:   ptr("signal"),
			ChangeSignal: ptr("SIGHUP"),
		},
	}
	tg.Tasks = []*api.Task{task}
	return tg
}
