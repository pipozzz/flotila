package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestQdrant(t *testing.T) {
	d := drillDB("qdrant", "")
	g := DBJob(d).TaskGroups[0]
	q := g.Tasks[0]
	if q.Config["image"] != "qdrant/qdrant:v1.21.0" || q.Env["QDRANT__TELEMETRY_DISABLED"] != "true" ||
		!strings.Contains(*q.Templates[0].EmbeddedTmpl, "QDRANT__SERVICE__API_KEY=") || q.VolumeMounts[0].Destination == nil || *q.VolumeMounts[0].Destination != "/qdrant/storage" {
		t.Fatalf("qdrant task %v %v", q.Config, q.Env)
	}
	if p := g.Networks[0].DynamicPorts; len(p) != 2 || p[0].To != 6333 || p[1].Label != "grpc" || p[1].To != 6334 ||
		len(g.Services) != 2 || g.Services[1].Name != "shop--production--main--grpc" || g.Services[1].PortLabel != "grpc" {
		t.Fatalf("qdrant ports %+v %+v", p, g.Services)
	}
	if ports := q.Config["ports"].([]string); len(ports) != 2 || ports[1] != "grpc" {
		t.Fatalf("ports %v", ports)
	}

	// Backups: a snapshot per collection, a directory in restic.
	b := DBBackupJob(d)
	dump := taskNamed(t, b.TaskGroups[0].Tasks, "dump")
	ds := dump.Config["args"].([]string)[0]
	if dump.Config["image"] != curlImage || !strings.Contains(ds, `"$U/collections/$e/snapshots?wait=true"`) || !strings.Contains(ds, `-X DELETE`) ||
		!strings.Contains(*dump.Templates[len(dump.Templates)-1].EmbeddedTmpl, `service "shop--production--main"`) || strings.Contains(ds, "${") {
		t.Fatalf("qdrant dump:\n%s", ds)
	}
	r := RestoreJob(d, "r1", "abcd1234", false, false)
	rs := taskNamed(t, r.TaskGroups[0].Tasks, "restore")
	if s := rs.Config["args"].([]string)[0]; rs.Config["image"] != curlImage || !strings.Contains(s, `snapshots/upload?priority=snapshot&wait=true" -F "snapshot=@$D/$i.snapshot"`) ||
		!strings.Contains(s, "create_alias") || strings.Contains(s, "${") {
		t.Fatalf("qdrant restore:\n%s", s)
	}
	if fs := taskNamed(t, r.TaskGroups[0].Tasks, "fetch").Config["args"].([]string)[0]; !strings.Contains(fs, "restic restore abcd1234:/alloc/data/qdrant --target /alloc/data/qdrant") {
		t.Fatalf("qdrant fetch: %s", fs)
	}

	// Drills: a throwaway Qdrant in the allocation, the check a REST path.
	j := DrillJob(d)
	tasks := j.TaskGroups[0].Tasks
	if v := taskNamed(t, tasks, "qdrant").Config["volumes"].([]string); len(v) != 1 || v[0] != "local/data:/qdrant/storage" {
		t.Fatalf("throwaway qdrant: %v", v)
	}
	drill := taskNamed(t, tasks, "drill")
	s := drill.Config["args"].([]string)[0]
	if drill.Env["DBPORT"] != "6333" || !strings.Contains(s, "CHECK='collections'") || !strings.Contains(s, "/readyz") || !strings.Contains(s, "/$${CHECK#/}") {
		t.Fatalf("qdrant drill: %v\n%s", drill.Env, s)
	}

	// Links: the URL without a secret, the API key next to it.
	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{{DB: "shop--prod--vectors", Name: "vectors", Kind: "qdrant", Env: "QDRANT_URL"}}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	for _, want := range []string{
		`QDRANT_URL={{ printf "http://%s:%d" .Address .Port | toJSON }}`,
		`QDRANT_API_KEY={{ (index $v "shop--prod--vectors").Value | toJSON }}`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("link template lacks %s\n%s", want, tmpl)
		}
	}
}
