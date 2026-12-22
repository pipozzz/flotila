package app

import (
	"strings"
	"testing"
)

func TestNormalizeLegacy(t *testing.T) {
	a := App{Name: "web", Image: "nginx", Port: 80, Domains: []string{"a.example.com"}, Project: "shop"}
	a.Normalize()
	a.Defaults()
	if a.ID != "web" || a.Project != "shop" || a.Environment != "production" {
		t.Fatalf("ids: %+v", a)
	}
	if len(a.Services) != 1 || a.Services[0].Name != "web" || a.Services[0].Count != 2 || a.Services[0].Port != 80 {
		t.Fatalf("services: %+v", a.Services)
	}
	if a.ConsulName("web") != "web" || a.VolumeName("web", "data") != "web.data-data" {
		t.Fatal("legacy names changed")
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateIDs(t *testing.T) {
	ok := App{ID: MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "x",
		Services: []Service{{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 64, Health: "/"}, {Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Command: []string{"run", "jobs"}}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if ok.ConsulName("web") != "shop--staging--api-web" || ok.VolumeName("worker", "q") != "shop--staging--api.worker.q-data" {
		t.Fatal("names")
	}
	for name, mut := range map[string]func(*App){
		"id mismatch":   func(a *App) { a.ID = MakeID("shop", "production", "api") },
		"double dash":   func(a *App) { a.Name = "a--b"; a.ID = MakeID("shop", "staging", "a--b") },
		"no services":   func(a *App) { a.Services = nil },
		"worker domain": func(a *App) { a.Services[1].Domains = []string{"x.example.com"} },
		"dup service":   func(a *App) { a.Services[1].Name = "web" },
		"vol count":     func(a *App) { a.Services[0].Volumes = []Volume{{Name: "d", Path: "/d"}} },
		"reserved":      func(a *App) { a.Project = "flotila"; a.ID = MakeID("flotila", "staging", "api") },
	} {
		a := ok
		a.Services = append([]Service(nil), ok.Services...)
		mut(&a)
		if err := a.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestDatabaseIDs(t *testing.T) {
	d := Database{Name: "kv", Kind: "redis"}
	d.Normalize()
	d.Defaults()
	if d.ID != "kv" || d.VolumeName() != "kv-data" || d.Validate() != nil {
		t.Fatalf("%+v %v", d, d.Validate())
	}
	d2 := Database{ID: MakeID("shop", "staging", "kv"), Name: "kv", Project: "shop", Environment: "staging", Kind: "postgres"}
	d2.Defaults()
	if err := d2.Validate(); err != nil || !strings.HasPrefix(d2.VolumeName(), "shop--staging--kv") {
		t.Fatal(err)
	}
}

func TestCronValidate(t *testing.T) {
	base := func(c Cron) App {
		a := App{ID: MakeID("shop", "production", "web"), Name: "web", Project: "shop", Environment: "production", Image: "x",
			Services: []Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64, Health: "/"}}, Cron: []Cron{c}}
		a.Defaults()
		return a
	}
	ok := base(Cron{Name: "cleanup", Schedule: "*/15 * * * *", TimeZone: "Europe/Bratislava", Command: []string{"bin/cleanup"}})
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if c := ok.Cron[0]; c.CPU != 200 || c.MemoryMB != 256 {
		t.Fatalf("defaults: %+v", c)
	}
	for name, c := range map[string]Cron{
		"schedule fields": {Name: "a", Schedule: "0 3 * *", Command: []string{"x"}},
		"schedule value":  {Name: "a", Schedule: "61 3 * * *", Command: []string{"x"}},
		"seconds":         {Name: "a", Schedule: "0 0 3 * * *", Command: []string{"x"}},
		"time zone":       {Name: "a", Schedule: "0 3 * * *", TimeZone: "Mars/Olympus", Command: []string{"x"}},
		"no command":      {Name: "a", Schedule: "0 3 * * *"},
		"name":            {Name: "Bad_Name", Schedule: "0 3 * * *", Command: []string{"x"}},
	} {
		a := base(c)
		if err := a.Validate(); err == nil {
			t.Errorf("%s: no error for %+v", name, c)
		}
	}
	dup := base(Cron{Name: "a", Schedule: "0 3 * * *", Command: []string{"x"}})
	dup.Cron = append(dup.Cron, dup.Cron[0])
	if err := dup.Validate(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate: %v", err)
	}
	if id := CronJobID(ok.ID, "cleanup"); id != "shop--production--web--cron-cleanup" {
		t.Fatal(id)
	}
}

func TestDatabaseExtensions(t *testing.T) {
	d := Database{ID: MakeID("shop", "prod", "pg"), Name: "pg", Project: "shop", Environment: "prod", Kind: "postgres", Extensions: []string{"vector"}}
	d.Defaults()
	if err := d.Validate(); err != nil || d.Image() != "pgvector/pgvector:pg17" {
		t.Fatalf("%v %s", err, d.Image())
	}
	d.Version = "16.4"
	if d.Image() != "pgvector/pgvector:pg16" {
		t.Fatal(d.Image())
	}
	for ext, want := range map[string]string{"postgis": "postgis/postgis:16-3.6", "timescaledb": "timescale/timescaledb:latest-pg16"} {
		x := d
		x.Extensions = []string{ext}
		if err := x.Validate(); err != nil || x.Image() != want {
			t.Fatalf("%s: %v %s", ext, err, x.Image())
		}
	}
	x := d
	x.Extensions, x.Version = []string{"postgis"}, "13"
	if x.Image() != "postgis/postgis:13-3.5" {
		t.Fatal(x.Image())
	}
	x.Extensions = []string{"timescaledb"}
	if a := strings.Join(x.PGArgs(), " "); a != "-c shared_preload_libraries=timescaledb -c timescaledb.telemetry_level=off" {
		t.Fatal(a)
	}
	on := true
	x.Insights = &on
	if a := strings.Join(x.PGArgs(), " "); !strings.HasPrefix(a, "-c shared_preload_libraries=timescaledb,pg_stat_statements -c timescaledb.telemetry_level=off") {
		t.Fatal(a)
	}
	for _, bad := range []Database{
		{Kind: "postgres", Version: "12-alpine", Extensions: []string{"vector"}},
		{Kind: "postgres", Version: "latest", Extensions: []string{"vector"}},
		{Kind: "postgres", Version: "17", Extensions: []string{"pg_cron"}},
		{Kind: "postgres", Version: "17", Extensions: []string{"vector", "vector"}},
		{Kind: "postgres", Version: "17", Extensions: []string{"postgis", "timescaledb"}},
		{Kind: "postgres", Version: "14", Extensions: []string{"timescaledb"}},
		{Kind: "postgres", Version: "19", Extensions: []string{"postgis"}},
		{Kind: "redis", Version: "7", Extensions: []string{"vector"}},
	} {
		bad.ID, bad.Name, bad.Project, bad.Environment = d.ID, d.Name, d.Project, d.Environment
		bad.MemoryMB = 256
		if bad.Validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

func TestUploadSource(t *testing.T) {
	a := &App{ID: "p--prod--web", Project: "p", Environment: "prod", Name: "web", Source: &GitSource{Upload: true}, Services: []Service{{Name: "web", Port: 8080, Count: 1}}}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	a.Source.Repo = "https://github.com/acme/web"
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "source.upload") {
		t.Fatalf("upload with a repo: %v", err)
	}
	a.Source = &GitSource{}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "source.repo") {
		t.Fatalf("no repo and no upload: %v", err)
	}
}

func TestCronAlertBounds(t *testing.T) {
	for _, tc := range []struct {
		max, grace string
		ok         bool
	}{{"", "", true}, {"30m", "10m", true}, {"5s", "", false}, {"", "30s", false}, {"200h", "", false}, {"soon", "", false}} {
		c := Cron{Name: "x", Schedule: "0 * * * *", Command: []string{"true"}, CPU: 100, MemoryMB: 64, MaxDuration: tc.max, Grace: tc.grace}
		if errs := c.validate(); (len(errs) == 0) != tc.ok {
			t.Errorf("%q %q: %v", tc.max, tc.grace, errs)
		}
	}
}
