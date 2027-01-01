package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestCompareEnvs(t *testing.T) {
	stagingWeb := &app.App{ID: "shop--staging--web", Name: "web", Image: "ghcr.io/acme/shop:1.15",
		Env:       map[string]string{"SAME": "x", "DIFF": "staging-secret", "NEW": "n"},
		Databases: []app.DBLink{{DB: "shop--staging--main", Env: "DATABASE_URL"}},
		Services:  []app.Service{{Name: "web", Port: 8080, Count: 1, CPU: 200, MemoryMB: 256, Domains: []string{"staging.shop.example.com"}}, {Name: "worker", Count: 1}},
		Sleeping:  map[string]time.Time{"web": time.Now()}}
	prodWeb := &app.App{ID: "shop--production--web", Name: "web", Image: "ghcr.io/acme/shop:1.14",
		Env:       map[string]string{"SAME": "x", "DIFF": "prod-secret", "OLD": "o"},
		Databases: []app.DBLink{{DB: "shop--production--main", Env: "DATABASE_URL"}},
		Services:  []app.Service{{Name: "web", Port: 8080, Count: 3, CPU: 500, MemoryMB: 512, Domains: []string{"shop.example.com"}}}}
	stagingAPI := &app.App{ID: "shop--staging--api", Name: "api", Image: "reg/shop--staging--api:b2", Source: &app.GitSource{Repo: "https://git.example.com/api.git", Ref: "main"},
		Services: []app.Service{{Name: "api", Count: 1}}}
	prodAPI := &app.App{ID: "shop--production--api", Name: "api", Image: "reg/shop--production--api:b9", Source: &app.GitSource{Repo: "https://git.example.com/api.git", Ref: "main"},
		Services: []app.Service{{Name: "api", Count: 1}}}
	onlyStaging := &app.App{ID: "shop--staging--lab", Name: "lab", Image: "lab:1", Services: []app.Service{{Name: "lab", Count: 1}}}
	commits := map[string]string{"shop--staging--api": "abc", "shop--production--api": "abc"}
	apps, dbs := compareEnvs([]*app.App{stagingWeb, stagingAPI, onlyStaging}, []*app.App{prodWeb, prodAPI},
		[]*app.Database{{ID: "shop--staging--main", Name: "main", Kind: "postgres", Version: "17", Project: "shop", Environment: "staging"}},
		[]*app.Database{{ID: "shop--production--main", Name: "main", Kind: "postgres", Version: "16", Replicas: 1, Project: "shop", Environment: "production"}},
		func(a *app.App) string { return commits[a.ID] })
	byName := map[string]appCompare{}
	for _, a := range apps {
		byName[a.Name] = a
	}
	if got := byName["lab"]; got.Status != "only_from" || got.To != nil {
		t.Errorf("lab: %+v", got)
	}
	if got := byName["api"]; got.Status != "same" || got.Image != "same" || got.From.Commit != "abc" {
		t.Errorf("api (same commit): %+v", got)
	}
	web := byName["web"]
	if web.Status != "different" || web.Image != "different" {
		t.Fatalf("web: %+v", web)
	}
	ch := map[string]envChange{}
	for _, c := range web.Changes {
		ch[c.Path] = c
	}
	want := map[string]string{
		"env.DIFF":              "different",
		"env.NEW":               "only_from",
		"env.OLD":               "only_to",
		"services[web].cpu":     "different",
		"services[web].count":   "different",
		"services[web].domains": "different",
		"services[worker]":      "only_from",
	}
	for p, k := range want {
		if ch[p].Kind != k {
			t.Errorf("%s: got %+v, want %s", p, ch[p], k)
		}
	}
	for p, c := range ch {
		if strings.HasPrefix(p, "env.") && (c.From != "" || c.To != "") {
			t.Errorf("%s: an env value leaked: %+v", p, c)
		}
		if strings.HasPrefix(p, "addons") || strings.HasPrefix(p, "services[worker].") || strings.HasPrefix(p, "sleeping") || p == "image" || p == "env.SAME" {
			t.Errorf("%s should not differ: %+v", p, c)
		}
	}
	if len(dbs) != 1 || dbs[0].Status != "different" {
		t.Fatalf("dbs: %+v", dbs)
	}
	dch := map[string]envChange{}
	for _, c := range dbs[0].Changes {
		dch[c.Path] = c
	}
	if dch["version"].From != "17" || dch["version"].To != "16" || dch["replicas"].Kind != "only_to" || len(dch) != 2 {
		t.Errorf("db changes: %+v", dbs[0].Changes)
	}
}

func TestPromotePatch(t *testing.T) {
	src := &app.App{ID: "shop--staging--web", Name: "web", Image: "acme/web:2",
		Env:      map[string]string{"A": "1", "NEW": "secret"},
		Services: []app.Service{{Name: "web", CPU: 300, MemoryMB: 512}, {Name: "extra", CPU: 1}}}
	dst := &app.App{ID: "shop--production--web", Name: "web", Image: "acme/web:1",
		Env:      map[string]string{"A": "2"},
		Services: []app.Service{{Name: "web", CPU: 100, MemoryMB: 512}, {Name: "worker", CPU: 100}}}

	patch, res := promotePatch(src, dst, promoteBody{}, "", "")
	if len(patch) != 1 || patch["image"] != "acme/web:2" || res.Image.From != "acme/web:1" {
		t.Fatalf("image only: %v %+v", patch, res)
	}
	no := false
	patch, res = promotePatch(src, dst, promoteBody{Image: &no, Resources: true, Env: "keys"}, "", "")
	svcs, _ := patch["services"].(map[string]any)
	if len(svcs) != 1 || svcs["web"] == nil || patch["image"] != nil || strings.Join(res.Services, ",") != "web" {
		t.Errorf("resources: %v %+v", patch, res)
	}
	env, _ := patch["env"].(map[string]any)
	if len(env) != 1 || env["NEW"] != "" || strings.Join(res.EnvKeys, ",") != "NEW" {
		t.Errorf("env keys: %v", env)
	}
	patch, _ = promotePatch(src, dst, promoteBody{Image: &no, Env: "values"}, "", "")
	if env, _ := patch["env"].(map[string]any); env["NEW"] != "secret" || len(env) != 1 {
		t.Errorf("env values: %v", patch)
	}
	// Git builds of one commit: nothing to promote.
	dst2 := *dst
	dst2.Image = "reg/other:b1"
	if patch, _ := promotePatch(src, &dst2, promoteBody{}, "abc", "abc"); len(patch) != 0 {
		t.Errorf("same commit: %v", patch)
	}
}

func TestImageRepo(t *testing.T) {
	for in, want := range map[string]string{
		"reg:5000/shop--staging--api:b2":       "reg:5000/shop--staging--api",
		"reg:5000/shop--staging--api@sha256:1": "reg:5000/shop--staging--api",
		"nginx:1.27":                           "nginx",
		"nginx":                                "nginx",
		"ghcr.io/a/b:1@sha256:ff":              "ghcr.io/a/b",
	} {
		if got := imageRepo(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// TestCompareAutoNames: automatic names and edge ports are no difference,
// names given by hand are.
func TestCompareAutoNames(t *testing.T) {
	mk := func(env, domain string, port app.EdgePortNum) *app.App {
		a := &app.App{ID: "shop--" + env + "--web", Name: "web", Project: "shop", Environment: env, Image: "web:1",
			Services: []app.Service{{Name: "web", Port: 80, Count: 1, Domains: []string{domain}}, {Name: "mqtt", Port: 1883, Count: 1, TCPPort: port}}}
		autoNames(a, "apps.example.com")
		return a
	}
	status := func(a, b *app.App) string {
		apps, _ := compareEnvs([]*app.App{a}, []*app.App{b}, nil, nil, func(*app.App) string { return "" })
		return apps[0].Status
	}
	prod := mk("prod", "web-prod-shop.apps.example.com", 10000)
	if got := status(mk("qa", "web-qa-shop.apps.example.com", 10001), prod); got != "same" {
		t.Errorf("automatic names: %s", got)
	}
	if got := status(mk("qa", "qa.apps.example.com", 10001), prod); got != "different" {
		t.Errorf("a name by hand: %s", got)
	}
}
