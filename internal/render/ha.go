package render

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Postgres with replicas. Every member is a task group with its own volume
// and runs the same start script; which one is the primary is not in the
// job but in the database's variable (PrimaryKey), so a promote changes no
// job: the members' templates see the new value and their change script
// (pg_ha_role.sh) promotes the named member and turns the old primary into
// a replica (it restarts and copies the data from the new one).
//
// Each member registers two Consul services whose script checks follow the
// role: <id> passes only on the primary (links and the replicas' upstream
// follow it), <id>--ro only on a replica that is streaming (the read-only
// endpoint, and where backups are taken from).

// PrimaryKey in nomad/jobs/<db id> names the primary's task group;
// ResyncKey(group) holds a token that makes that replica copy the data
// again when it changes.
const PrimaryKey = "PRIMARY"

func ResyncKey(group string) string { return "RESYNC_" + strings.ReplaceAll(group, "-", "_") }

//go:embed pg_ha_start.sh
var pgHAStart string

//go:embed pg_ha_role.sh
var pgHARole string

// haSlot is a member's replication slot on the primary.
func haSlot(group string) string { return "flotila_" + strings.ReplaceAll(group, "-", "_") }

// haMember is member i of a postgres database with replicas.
func haMember(d *app.Database, i int) *api.TaskGroup {
	group := app.MemberGroup(i)
	tg := dbGroup(d, group, d.MemberVolume(i))
	dataDir := app.Kinds[d.Kind].DataDir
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

	psql := `psql -h /var/run/postgresql -U "$POSTGRES_USER" -d postgres -qAtc`
	roleCheck := func(name, script string) api.ServiceCheck {
		return api.ServiceCheck{
			Name: name, Type: "script", TaskName: d.Kind, Command: "/bin/sh", Args: []string{"-c", script},
			Interval: 5 * time.Second, Timeout: 4 * time.Second,
			// The role decides, not the deployment's health.
			OnUpdate: "ignore",
		}
	}
	tags := []string{DBTag, "flotila.kind=" + d.Kind, "flotila.member=" + group}
	tg.Services = []*api.Service{{
		Name: d.ID, PortLabel: "db", Provider: "consul", Tags: tags,
		Checks: []api.ServiceCheck{
			{Type: "tcp", Interval: 10 * time.Second, Timeout: 3 * time.Second},
			roleCheck("primary", `p=$(sed -n 's/^PRIMARY=//p' /secrets/role.env); [ -n "$p" ] || p=db
[ "$p" = "$NOMAD_GROUP_NAME" ] && [ "$(`+psql+` 'SELECT pg_is_in_recovery()')" = f ] || exit 2`),
		},
	}, {
		Name: app.ReplicaService(d.ID), PortLabel: "db", Provider: "consul", Tags: tags,
		Checks: []api.ServiceCheck{
			roleCheck("streaming replica", `[ "$(`+psql+` "SELECT pg_is_in_recovery() AND EXISTS (SELECT 1 FROM pg_stat_wal_receiver WHERE status = 'streaming')")" = t ] || exit 2`),
		},
	}}

	var slots []string
	for m := range d.Members() {
		slots = append(slots, "'"+haSlot(app.MemberGroup(m))+"'")
	}
	pg := tg.Tasks[0]
	pg.Env["PGDATA"] = dataDir
	pg.Env["FLOTILA_SLOTS"] = strings.Join(slots, ",")
	pg.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	pg.SetConfig("args", []string{literal(pgHAStart)})
	onChange := &api.ChangeScript{Command: ptr("/bin/sh"), Args: []string{"/local/role.sh"}, Timeout: ptr(5 * time.Minute), FailOnError: ptr(false)}
	pg.Templates = append(pg.Templates, haTemplates(d, group)...)
	pg.Templates = append(pg.Templates, &api.Template{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ range service %q }}PRIMARY_HOST={{ .Address }}
PRIMARY_PORT={{ .Port }}
{{ end }}`, d.ID)),
		DestPath:     ptr("secrets/primary.env"),
		ChangeMode:   ptr("script"),
		ChangeScript: onChange,
	})
	for _, t := range pg.Templates {
		if *t.DestPath == "secrets/role.env" {
			t.ChangeMode, t.ChangeScript = ptr("script"), onChange
		}
	}
	consulReader(pg)

	setup := tg.Tasks[1]
	setup.Env = map[string]string{"POSTGRES_USER": app.DBUser, "FLOTILA_SLOTS": pg.Env["FLOTILA_SLOTS"]}
	setup.Templates = append(setup.Templates, haTemplates(d, group)...)
	return tg
}

// haTemplates are the role file (PRIMARY, RESYNC) and the role script, in
// the postgres and the setup task.
func haTemplates(d *app.Database, group string) []*api.Template {
	return []*api.Template{{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ if eq .K %q }}PRIMARY={{ .V }}
{{ else if eq .K %q }}RESYNC={{ .V }}
{{ end }}{{ end }}{{ end }}`, d.ID, PrimaryKey, ResyncKey(group))),
		DestPath:   ptr("secrets/role.env"),
		ChangeMode: ptr("noop"),
	}, {
		EmbeddedTmpl: ptr(pgHARole),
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
