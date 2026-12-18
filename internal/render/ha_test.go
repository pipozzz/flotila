package render

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func haDB() *app.Database {
	d := &app.Database{ID: "shop--production--main", Project: "shop", Environment: "production", Name: "main", Kind: "postgres",
		Replicas: 2, Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
	d.Defaults()
	return d
}

func TestHAJob(t *testing.T) {
	d := haDB()
	j := DBJob(d)
	if len(j.TaskGroups) != 3 {
		t.Fatalf("groups: %d", len(j.TaskGroups))
	}
	for i, tg := range j.TaskGroups {
		g := app.MemberGroup(i)
		if *tg.Name != g || tg.Volumes["data"].Source != d.MemberVolume(i) {
			t.Fatalf("member %d: %s on %s", i, *tg.Name, tg.Volumes["data"].Source)
		}
		if len(tg.Services) != 2 || tg.Services[0].Name != d.ID || tg.Services[1].Name != d.ID+"--ro" {
			t.Fatalf("member %d services: %+v", i, tg.Services)
		}
		// The role checks must not fail a deployment: a replica never
		// passes the primary's.
		for _, sv := range tg.Services {
			for _, c := range sv.Checks {
				if c.Type == "script" && (c.OnUpdate != "ignore" || c.TaskName != "postgres") {
					t.Fatalf("check %s: on_update %q task %q", c.Name, c.OnUpdate, c.TaskName)
				}
			}
		}
		pg := taskNamed(t, tg.Tasks, "postgres")
		if !strings.Contains(pg.Config["args"].([]string)[0], "pg_basebackup") {
			t.Fatal("no start script")
		}
		if pg.Env["FLOTILA_SLOTS"] != "'flotila_db','flotila_db_1','flotila_db_2'" {
			t.Fatalf("slots: %s", pg.Env["FLOTILA_SLOTS"])
		}
		var role, primary bool
		for _, tm := range pg.Templates {
			switch *tm.DestPath {
			case "secrets/role.env":
				role = *tm.ChangeMode == "script" && strings.Contains(*tm.EmbeddedTmpl, `"`+ResyncKey(g)+`"`)
			case "secrets/primary.env":
				primary = *tm.ChangeMode == "script" && strings.Contains(*tm.EmbeddedTmpl, `service "`+d.ID+`"`)
			case "local/role.sh":
				if *tm.LeftDelim == "{{" {
					t.Fatal("the role script is rendered as a template")
				}
			}
		}
		if !role || !primary {
			t.Fatalf("member %d: role template %v, primary template %v", i, role, primary)
		}
		setup := taskNamed(t, tg.Tasks, "setup")
		if !strings.Contains(setup.Config["args"].([]string)[0], "FLOTILA_SETUP=1 sh /local/role.sh") || setup.Env["FLOTILA_SLOTS"] == "" {
			t.Fatal("setup does not run the role script")
		}
	}
	// Backups prefer a streaming replica.
	bj := DBBackupJob(d)
	if s := allTemplates(bj); !strings.Contains(s, `service "`+d.ID+`--ro"`) {
		t.Fatalf("backup address: %s", s)
	}
	// Without replicas: one group, as before.
	d.Replicas = 0
	if j := DBJob(d); len(j.TaskGroups) != 1 || len(j.TaskGroups[0].Services) != 1 || len(j.TaskGroups[0].Tasks) != 1 {
		t.Fatal("a database without replicas changed")
	}
}

func TestReplicaLink(t *testing.T) {
	a := &app.App{ID: "shop--production--web", Databases: []app.DBLink{
		{DB: "shop--production--main", Name: "main", Kind: "postgres", Env: "DATABASE_URL"},
		{DB: "shop--production--main", Name: "main", Kind: "postgres", Env: "DATABASE_REPLICA_URL", Replica: true},
	}}
	s := *linkTemplate(a, "x").EmbeddedTmpl
	if !strings.Contains(s, `range service "shop--production--main"`) || !strings.Contains(s, `range service "shop--production--main--ro"`) {
		t.Fatal(s)
	}
}

func allTemplates(j *api.Job) string {
	var b strings.Builder
	for _, tg := range j.TaskGroups {
		for _, tk := range tg.Tasks {
			for _, tm := range tk.Templates {
				b.WriteString(*tm.EmbeddedTmpl)
			}
		}
	}
	return b.String()
}

func TestHAFencing(t *testing.T) {
	d := &app.Database{ID: "p--e--main", Name: "main", Kind: "postgres", Version: "17-alpine", CPU: 500, MemoryMB: 512, Replicas: 1}
	if DBJob(d).TaskGroups[0].Disconnect != nil {
		t.Fatal("fenced without automatic failover")
	}
	d.Failover = &app.DBFailover{AfterSeconds: 60}
	for _, tg := range DBJob(d).TaskGroups {
		if tg.Disconnect == nil || *tg.Disconnect.StopOnClientAfter != app.FenceSeconds*time.Second {
			t.Fatalf("%s: no fencing", *tg.Name)
		}
	}
}
