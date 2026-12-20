package templates

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func sampleApp() (*app.App, map[string]*app.Database) {
	a := &app.App{ID: "p--production--shop", Name: "shop", Project: "p", Environment: "production",
		Image:  "ghcr.io/acme/shop:1.4",
		Env:    map[string]string{"LOG_LEVEL": "info", "API_KEY": "s3cret", "PUBLIC_URL": "https://shop.example.com", "DEBUG": "0"},
		Labels: map[string]string{"tier": "web", "template": "old"},
		Cron:   []app.Cron{{Name: "nightly", Schedule: "0 2 * * *", Command: []string{"bin/cleanup"}}},
		Databases: []app.DBLink{{DB: "p--production--shop-db", Name: "shop-db", Kind: "postgres",
			Env: "DATABASE_URL", EnvParts: map[string]string{"host": "PGHOST"}}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Domains: []string{"shop.example.com"}, RedirectFrom: []string{"www.shop.example.com"},
				Count: 2, CPU: 200, MemoryMB: 256, Health: "/healthz",
				BasicAuth: []app.BasicAuth{{User: "u", PasswordHash: "$2a$10$abc"}}},
			{Name: "worker", Command: []string{"sh", "-c", "echo ${foo}"}, Count: 1, MemoryMB: 128,
				Volumes:   []app.Volume{{Name: "data", Path: "/data"}},
				DependsOn: []app.Dependency{{Service: "web"}, {Database: "shop-db"}}},
		},
	}
	dbs := map[string]*app.Database{"p--production--shop-db": {ID: "p--production--shop-db", Name: "shop-db",
		Project: "p", Environment: "production", Kind: "postgres", Version: "16", MemoryMB: 512,
		Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}}
	return a, dbs
}

// Expanding the template made from an app gives the same app under a new
// name, with new domains and generated secrets.
func TestFromAppRoundTrip(t *testing.T) {
	a, dbs := sampleApp()
	d, err := FromApp(a, dbs, FromAppOptions{IncludeValues: true, Env: map[string]string{"DEBUG": EnvOmit}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.YAML, "s3cret") || strings.Contains(d.YAML, "$2a$10") {
		t.Fatalf("secret in the template:\n%s", d.YAML)
	}
	tp, err := Parse([]byte(d.YAML))
	if err != nil {
		t.Fatalf("%v\n%s", err, d.YAML)
	}
	if tp.Name != "shop" {
		t.Fatalf("name %q", tp.Name)
	}
	dbsOut, apps, _, err := tp.Expand("copy", map[string]string{"domain": "copy.example.com", "domain_2": "www.copy.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	var got app.App
	b, _ := json.Marshal(apps["copy"])
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := a.Services
	want[0].Domains, want[0].RedirectFrom, want[0].BasicAuth = []string{"copy.example.com"}, []string{"www.copy.example.com"}, nil
	want[1].DependsOn = []app.Dependency{{Service: "web"}, {Database: "copy-db"}}
	if !reflect.DeepEqual(got.Services, want) {
		t.Fatalf("services\n got %+v\nwant %+v", got.Services, want)
	}
	if got.Image != a.Image || !reflect.DeepEqual(got.Cron, a.Cron) {
		t.Fatalf("image %q cron %+v", got.Image, got.Cron)
	}
	if got.Env["LOG_LEVEL"] != "info" || got.Env["PUBLIC_URL"] != "https://shop.example.com" ||
		len(got.Env["API_KEY"]) != 64 || got.Env["API_KEY"] == "s3cret" {
		t.Fatalf("env %v", got.Env)
	}
	if _, ok := got.Env["DEBUG"]; ok {
		t.Fatal("omitted env key DEBUG kept")
	}
	if got.Labels["template"] != "shop" || got.Labels["tier"] != "web" {
		t.Fatalf("labels %v", got.Labels)
	}
	if len(got.Databases) != 1 || got.Databases[0].DB != "copy-db" || got.Databases[0].EnvParts["host"] != "PGHOST" {
		t.Fatalf("links %+v", got.Databases)
	}
	var db app.Database
	b, _ = json.Marshal(dbsOut["copy-db"])
	json.Unmarshal(b, &db)
	if db.Kind != "postgres" || db.Version != "16" || db.MemoryMB != 512 || db.Backup == nil || db.Backup.KeepDaily != 7 {
		t.Fatalf("database %+v", db)
	}
	if len(d.Notes) == 0 {
		t.Fatal("no note about basic_auth")
	}
}

// Without IncludeValues no env value reaches the template.
func TestFromAppNoValues(t *testing.T) {
	a, dbs := sampleApp()
	d, err := FromApp(a, dbs, FromAppOptions{Name: "my-shop", Env: map[string]string{"LOG_LEVEL": EnvSecret}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range a.Env {
		if len(v) > 3 && strings.Contains(d.YAML, v) {
			t.Fatalf("value %q in the template:\n%s", v, d.YAML)
		}
	}
	kinds := map[string]string{}
	for _, in := range d.Inputs {
		kinds[in.Key] = in.Kind
	}
	if kinds["LOG_LEVEL"] != "secret" || kinds["API_KEY"] != "secret" || kinds["PUBLIC_URL"] != "env" || kinds["shop.example.com"] != "domain" {
		t.Fatalf("inputs %v", kinds)
	}
	if _, err := FromApp(a, dbs, FromAppOptions{Env: map[string]string{"NOPE": EnvOmit}}); err == nil {
		t.Fatal("unknown env key: no error")
	}
	if _, err := FromApp(a, nil, FromAppOptions{}); err == nil {
		t.Fatal("missing database: no error")
	}
}

func TestSecretKey(t *testing.T) {
	for k, want := range map[string]bool{"API_KEY": true, "DB_PASSWORD": true, "jwt_secret": true, "SENTRY_DSN": true,
		"GITHUB_TOKEN": true, "SMTP_PASS": true, "LOG_LEVEL": false, "PORT": false, "url": false, "PASSENGER_MODE": false} {
		if SecretKey(k) != want {
			t.Errorf("%s: %v", k, !want)
		}
	}
}
