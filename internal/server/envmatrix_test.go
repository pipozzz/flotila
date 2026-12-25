package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func matrixFixture() (*app.Project, map[string]*app.App, func(env, name string) *app.EnvGroup) {
	p := &app.Project{Name: "shop", Environments: []string{"dev", "staging", "production"},
		Protected: []app.ProtectedEnv{{Environment: "production"}}}
	apps := map[string]*app.App{
		"dev": {ID: "shop--dev--web", Name: "web", Project: "shop", Environment: "dev",
			Env:       map[string]string{"LOG": "debug", "API_KEY": "dev-key", "EMPTY": ""},
			EnvGroups: []string{"common"},
			Services:  []app.Service{{Name: "web"}, {Name: "worker", Env: map[string]string{"QUEUE": "low"}}}},
		"staging": {ID: "shop--staging--web", Name: "web", Project: "shop", Environment: "staging",
			Env:       map[string]string{"LOG": "info", "API_KEY": "shared-key", "REGION": "eu", "TOKEN_REF": "${{secret:vault:kv/x#y}}"},
			EnvGroups: []string{"common"},
			Databases: []app.DBLink{{Name: "main", DB: "shop--staging--main", Env: "DATABASE_URL"}},
			Services:  []app.Service{{Name: "web"}, {Name: "worker", Env: map[string]string{"QUEUE": "low"}}}},
		"production": {ID: "shop--production--web", Name: "web", Project: "shop", Environment: "production",
			Env:       map[string]string{"LOG": "info", "API_KEY": "shared-key", "SENTRY": "on"},
			Databases: []app.DBLink{{Name: "main", DB: "shop--production--main", Env: "DATABASE_URL"}},
			Services:  []app.Service{{Name: "web"}}},
	}
	groups := map[string]*app.EnvGroup{
		"/common":        {Project: "shop", Name: "common", Env: map[string]string{"SENTRY": "on", "LOG": "warn"}},
		"staging/common": {Project: "shop", Environment: "staging", Name: "common", Env: map[string]string{"SENTRY": "off"}},
	}
	group := func(env, name string) *app.EnvGroup {
		if g := groups[env+"/"+name]; g != nil {
			return g
		}
		return groups["/"+name]
	}
	return p, apps, group
}

func TestBuildEnvMatrix(t *testing.T) {
	p, apps, group := matrixFixture()
	m := buildEnvMatrix(p, "web", apps, group)
	rows := map[string]matrixRow{}
	var order []string
	for _, r := range m.Keys {
		rows[r.Key] = r
		order = append(order, r.Key)
	}
	// App keys first (sorted), then each service's.
	if want := []string{"API_KEY", "DATABASE_URL", "EMPTY", "LOG", "REGION", "SENTRY", "TOKEN_REF", "worker:QUEUE"}; !slices.Equal(order, want) {
		t.Fatalf("rows %v, want %v", order, want)
	}
	k := rows["API_KEY"]
	if !k.Secret || k.Same {
		t.Errorf("API_KEY: secret by pattern, values differ: %+v", k)
	}
	if s, p := k.Cells["staging"], k.Cells["production"]; s.Class == 0 || s.Class != p.Class || !slices.Equal(s.SameAs, []string{"production"}) {
		t.Errorf("API_KEY staging/production share a class: %+v %+v", s, p)
	}
	if d := k.Cells["dev"]; d.Class == k.Cells["staging"].Class || d.SameAs != nil {
		t.Errorf("API_KEY dev differs: %+v", d)
	}
	if l := rows["LOG"].Cells["dev"]; l.Source != "app" || l.Group != "common" || !l.Overrides {
		t.Errorf("LOG in dev overrides the group: %+v", l)
	}
	if s := rows["SENTRY"]; s.Cells["dev"].Source != "group" || s.Cells["staging"].Group != "common" || s.Cells["production"].Source != "app" ||
		s.Cells["staging"].Class == s.Cells["dev"].Class || s.Cells["dev"].Class != s.Cells["production"].Class {
		t.Errorf("SENTRY: groups per environment: %+v", s)
	}
	if d := rows["DATABASE_URL"]; d.Cells["staging"].Source != "link" || d.Cells["staging"].Database != "main" || d.Cells["staging"].Class != 0 || d.Cells["dev"].State != "missing" {
		t.Errorf("DATABASE_URL: %+v", d)
	}
	if e := rows["EMPTY"].Cells["dev"]; e.State != "empty" {
		t.Errorf("EMPTY: %+v", e)
	}
	if r := rows["TOKEN_REF"]; !r.Secret || !r.Cells["staging"].Ref {
		t.Errorf("a secret store reference is a secret: %+v", r)
	}
	q := rows["worker:QUEUE"]
	if q.Service != "worker" || q.Name != "QUEUE" || !q.Same || q.Cells["production"].State != "no_service" || q.Cells["dev"].Source != "service" {
		t.Errorf("worker:QUEUE: %+v", q)
	}
	if !m.Environments[2].Protected || m.Environments[0].App != "shop--dev--web" || m.Environments[0].Missing == 0 {
		t.Errorf("environments: %+v", m.Environments)
	}
	// Values never leave the server.
	b, _ := json.Marshal(m)
	for _, v := range []string{"dev-key", "shared-key", "debug", "vault", "low"} {
		if strings.Contains(string(b), v) {
			t.Errorf("the matrix carries the value %q: %s", v, b)
		}
	}
}

func TestBuildEnvMatrixMissingApp(t *testing.T) {
	p, apps, group := matrixFixture()
	delete(apps, "dev")
	m := buildEnvMatrix(p, "web", apps, group)
	for _, r := range m.Keys {
		if r.Cells["dev"].State != "no_app" {
			t.Errorf("%s in dev: %+v", r.Key, r.Cells["dev"])
		}
	}
	if m.Environments[0].App != "" || m.Environments[0].Set != 0 {
		t.Errorf("dev: %+v", m.Environments[0])
	}
}

func TestMatrixCopy(t *testing.T) {
	_, apps, _ := matrixFixture()
	if v, err := matrixSource(apps["staging"], "API_KEY"); err != nil || v != "shared-key" {
		t.Errorf("source: %q %v", v, err)
	}
	if v, err := matrixSource(apps["dev"], "worker:QUEUE"); err != nil || v != "low" {
		t.Errorf("service source: %q %v", v, err)
	}
	for _, bad := range []string{"DATABASE_URL", "SENTRY", "NOPE", "api:QUEUE"} {
		if _, err := matrixSource(apps["staging"], bad); err == nil {
			t.Errorf("%s copied", bad)
		}
	}
	if _, st, _ := matrixCopyPatch(apps["production"], "API_KEY", "shared-key"); st != "unchanged" {
		t.Errorf("same value: %s", st)
	}
	if _, st, _ := matrixCopyPatch(apps["production"], "DATABASE_URL", "x"); st != "skipped" {
		t.Errorf("a link's key: %s", st)
	}
	if _, st, _ := matrixCopyPatch(apps["production"], "worker:QUEUE", "x"); st != "skipped" {
		t.Errorf("no service: %s", st)
	}
	patch, st, _ := matrixCopyPatch(apps["dev"], "REGION", "eu")
	if b, _ := json.Marshal(patch); st != "" || string(b) != `{"env":{"REGION":"eu"}}` {
		t.Errorf("patch %s %s", b, st)
	}
	patch, _, _ = matrixCopyPatch(apps["staging"], "worker:QUEUE", "high")
	if b, _ := json.Marshal(patch); string(b) != `{"services":{"worker":{"env":{"QUEUE":"high"}}}}` {
		t.Errorf("service patch %s", b)
	}
}
