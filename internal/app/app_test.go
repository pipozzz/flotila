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
