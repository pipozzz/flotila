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
	for _, want := range []string{"pg_isready", "pg_restore -h \"$DBHOST\"", "--single-transaction", `CHECK='SELECT count(*) FROM pg_catalog.pg_tables`, `-v ON_ERROR_STOP=1 -tA -c "$CHECK"`, `echo "flotila: check: `} {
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
	if !strings.Contains(s, `mysql -h "$DBHOST" -P "$DBPORT" -u app -N -B main -e "$CHECK"`) {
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
