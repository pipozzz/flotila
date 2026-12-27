package app

import (
	"encoding/json"
	"strings"
	"testing"
)

const oldSpecApp = `{"id":"p--e--web","name":"web","databases":[{"db":"p--e--pg","env":"DATABASE_URL"}],"services":[
	{"name":"web","port":8080,"depends_on":[{"database":"pg"},{"service":"worker"}]},
	{"name":"worker","autoscale":{"min":1,"max":3,"metric":{"target":5,"queue":{"database":"redis","name":"jobs"}}}}]}`

// checkSpec: the references of oldSpecApp were read, and are written with
// the new keys only.
func checkSpec(t *testing.T, what string, a App) {
	t.Helper()
	if len(a.Services) != 2 || len(a.Services[0].DependsOn) != 2 || a.Services[0].DependsOn[0].Database != "pg" ||
		a.Services[0].DependsOn[1].Service != "worker" {
		t.Fatalf("%s: depends_on: %+v", what, a.Services)
	}
	if q := a.Services[1].Autoscale.Metric.Queue; q == nil || q.Database != "redis" || q.Name != "jobs" {
		t.Fatalf("%s: queue: %+v", what, q)
	}
	b, _ := json.Marshal(a)
	if s := string(b); !strings.Contains(s, `"depends_on":[{"addon":"pg"`) || !strings.Contains(s, `"queue":{"addon":"redis"`) ||
		strings.Contains(s, `"database"`) || strings.Contains(s, `"databases"`) {
		t.Errorf("%s: written: %s", what, s)
	}
}

// depends_on and the scaling queue named an add-on "database" before #902.
func TestOldServiceKeys(t *testing.T) {
	var a App
	if err := json.Unmarshal([]byte(oldSpecApp), &a); err != nil {
		t.Fatal(err)
	}
	checkSpec(t, "app", a)

	// Nested in another record, next to its own fields.
	var rec struct {
		Note string `json:"note"`
		App  *App   `json:"app"`
	}
	if err := json.Unmarshal([]byte(`{"note":"n","app":`+oldSpecApp+`}`), &rec); err != nil || rec.Note != "n" {
		t.Fatalf("nested: %+v %v", rec, err)
	}
	checkSpec(t, "nested", *rec.App)

	// The generic form, a list and a PATCH by name. The new key wins.
	m := map[string]any{"services": map[string]any{"web": map[string]any{"depends_on": []any{
		map[string]any{"database": "old", "addon": "new"}, map[string]any{"database": "pg"}}}, "gone": nil}}
	UpgradeAppMap(m)
	b, _ := json.Marshal(m)
	if string(b) != `{"services":{"gone":null,"web":{"depends_on":[{"addon":"new"},{"addon":"pg"}]}}}` {
		t.Errorf("patch: %s", b)
	}
	// env_parts' "database" is a part of the URL, not the add-on.
	a = App{}
	json.Unmarshal([]byte(`{"databases":[{"db":"pg","env_parts":{"database":"DB_NAME"}}]}`), &a)
	if len(a.Databases) != 1 || a.Databases[0].EnvParts["database"] != "DB_NAME" {
		t.Errorf("env_parts: %+v", a.Databases)
	}
}

func TestOldPreviewDataKeys(t *testing.T) {
	var p Project
	if err := json.Unmarshal([]byte(`{"name":"p","previews":{"from":"staging","data":[{"db":"pg","mode":"backup"},{"addon":"new","db":"old","mode":"seed","command":["x"]}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Previews == nil || len(p.Previews.Data) != 2 || p.Previews.Data[0].DB != "pg" || p.Previews.Data[1].DB != "new" ||
		p.Previews.Data[1].Mode != "seed" {
		t.Fatalf("data: %+v", p.Previews)
	}
	if b, _ := json.Marshal(p); strings.Contains(string(b), `"db"`) || !strings.Contains(string(b), `"addon":"pg"`) {
		t.Errorf("written: %s", b)
	}
}

func TestOldDashboardKeys(t *testing.T) {
	var d Dashboard
	in := `{"title":"T","panels":[{"id":"a","kind":"db_metric","environment":"prod","database":"pg","chart":"cpu","w":4,"h":4},{"id":"b","kind":"app_metric","app":"web","w":4,"h":4}]}`
	dec := json.NewDecoder(strings.NewReader(string(UpgradeDashboard([]byte(in)))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatal(err)
	}
	if len(d.Panels) != 2 || d.Panels[0].Kind != PanelDBMetric || d.Panels[0].Database != "pg" || d.Panels[1].Kind != PanelAppMetric {
		t.Fatalf("panels: %+v", d.Panels)
	}
	if b, _ := json.Marshal(d); strings.Contains(string(b), `"database"`) || strings.Contains(string(b), "db_metric") {
		t.Errorf("written: %s", b)
	}
}

func TestOldRecordKeys(t *testing.T) {
	var ar Archive
	if err := json.Unmarshal([]byte(`{"by":"ann","databases":[{"id":"p--e--pg"}]}`), &ar); err != nil || ar.By != "ann" || len(ar.Databases) != 1 {
		t.Errorf("archive: %+v %v", ar, err)
	}
	var d Database
	if err := json.Unmarshal([]byte(`{"id":"p--e--copy","name":"copy","kind":"postgres","origin":{"db":"p--e--pg"}}`), &d); err != nil ||
		d.Name != "copy" || d.Origin == nil || d.Origin.DB != "p--e--pg" {
		t.Errorf("origin: %+v %v", d, err)
	}
	for in, want := range map[string]string{"db": "addon", "database": "addon", "addon": "addon", "app": "app", "": ""} {
		if got := AddonKind(in); got != want {
			t.Errorf("AddonKind(%q) = %q", in, got)
		}
	}
	for rec, want := range map[string]bool{`{"user":"u","rotate_with_db":true}`: true, `{"user":"u","rotate_with_addon":true}`: true,
		`{"user":"u","rotate_with_db":true,"rotate_with_addon":false}`: false} {
		u, err := DecodeManualDBUser(rec)
		if err != nil || u.RotateWithDB != want {
			t.Errorf("%s: %+v %v", rec, u, err)
		}
	}
}
