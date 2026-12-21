package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestCloneSpec(t *testing.T) {
	src := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "x:1",
		Build: "b1", Released: "x:1", Restarted: "now",
		Env:       map[string]string{"A": "1", "SECRET": "s"},
		EnvGroups: []string{"common", "prodonly"},
		Labels:    map[string]string{"tier": "front"},
		Backup:    &app.Backup{Kind: app.BackupVolumes},
		Cron:      []app.Cron{{Name: "nightly", Schedule: "0 3 * * *", Command: []string{"x"}}},
		Databases: []app.DBLink{{DB: "shop--prod--main", Name: "main", Kind: "postgres", Env: "DATABASE_URL", EnvParts: map[string]string{"host": "DB_HOST"}}, {DB: "shop--prod--cache", Env: "REDIS_URL"}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Domains: []string{"shop.example.com"}, SLO: &app.SLO{Availability: 99},
				Files:     []app.File{{Path: "/etc/a.conf", Content: "a"}, {Path: "/etc/key", Content: "k", Secret: true}},
				DependsOn: []app.Dependency{{Database: "main"}, {Database: "cache"}}},
			{Name: "api", Port: 9000, Domains: []string{"api.example.com"}},
			{Name: "worker"},
		},
		Source: &app.GitSource{Repo: "https://example.com/r.git", Ref: "main"},
	}
	dbIn := func(id string) bool { return id == "shop--staging--main" }
	groupIn := func(n string) bool { return n == "common" }
	b := cloneBody{Project: "shop", Environment: "staging", Name: "web2", Domains: map[string][]string{"api": {"api.staging.example.com"}}, SuspendCron: true}

	c, rep, err := cloneSpec(src, b, false, dbIn, groupIn)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "shop--staging--web2" || c.Name != "web2" || c.Environment != "staging" || c.Build != "" || c.Released != "" || c.Restarted != "" || c.Backup != nil {
		t.Fatalf("clone %+v", c)
	}
	if c.Env["A"] != "" || c.Env["SECRET"] != "" || len(c.Env) != 2 || !slices.Equal(rep.EnvKeys, []string{"A", "SECRET"}) || rep.EnvValues {
		t.Fatalf("env %v %+v", c.Env, rep)
	}
	if !slices.Equal(c.EnvGroups, []string{"common"}) || c.Labels["tier"] != "front" || !c.Cron[0].Suspended || src.Cron[0].Suspended {
		t.Fatalf("groups %v labels %v cron %v / %v", c.EnvGroups, c.Labels, c.Cron, src.Cron)
	}
	web, api := c.Service("web"), c.Service("api")
	if web.Domains != nil || web.SLO != nil || len(web.Files) != 1 || web.Files[0].Path != "/etc/a.conf" {
		t.Fatalf("web %+v", web)
	}
	if !slices.Equal(api.Domains, []string{"api.staging.example.com"}) || src.Service("api").Domains[0] != "api.example.com" {
		t.Fatalf("api %+v", api)
	}
	if len(src.Service("web").Files) != 2 || src.Service("web").SLO == nil {
		t.Fatal("the source changed")
	}
	if len(c.Databases) != 1 || c.Databases[0].DB != "shop--staging--main" || c.Databases[0].Name != "" || c.Databases[0].EnvParts["host"] != "DB_HOST" {
		t.Fatalf("links %+v", c.Databases)
	}
	if len(rep.Links) != 2 || rep.Links[0].Status != "linked" || rep.Links[1].Status != "dropped" || rep.Links[1].From != "shop--prod--cache" {
		t.Fatalf("report links %+v", rep.Links)
	}
	if len(web.DependsOn) != 1 || web.DependsOn[0].Database != "main" {
		t.Fatalf("depends_on %+v", web.DependsOn)
	}
	dropped := strings.Join(rep.Dropped, "; ")
	for _, d := range []string{"backup", "env group prodonly", "service web: slo", "service web: file /etc/key (secret)"} {
		if !strings.Contains(dropped, d) {
			t.Fatalf("dropped %q lacks %q", dropped, d)
		}
	}
	if c.Source == src.Source || c.Source.Repo != src.Source.Repo {
		t.Fatalf("source %+v", c.Source)
	}

	// The source project's admin: values and secret files come along.
	c, rep, err = cloneSpec(src, b, true, dbIn, groupIn)
	if err != nil || c.Env["SECRET"] != "s" || len(c.Service("web").Files) != 2 || !rep.EnvValues || strings.Contains(strings.Join(rep.Dropped, ";"), "secret") {
		t.Fatalf("admin clone %v %+v %v", c.Env, rep, err)
	}

	// Domains only for web services that exist.
	for _, d := range []map[string][]string{{"nope": {"a.example.com"}}, {"worker": {"a.example.com"}}} {
		if _, _, err := cloneSpec(src, cloneBody{Project: "shop", Environment: "staging", Name: "x", Domains: d}, false, dbIn, groupIn); err == nil {
			t.Fatalf("domains %v accepted", d)
		}
	}
}
