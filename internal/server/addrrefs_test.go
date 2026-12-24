package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// addrResolver is a resolver over fixed apps of s/production (no store).
func addrResolver(top *app.App, others ...*app.App) *envResolver {
	s := &Server{}
	r := s.newEnvResolver(top)
	for _, o := range append(others, top) {
		r.apps[o.Name], r.dbs[o.Name] = o, nil
	}
	r.dbs["gone"] = nil
	return r
}

func addrApp(name string, env map[string]string, svcs ...app.Service) *app.App {
	return &app.App{ID: app.MakeID("s", "production", name), Name: name, Project: "s", Environment: "production",
		Image: "busybox:1.37", Env: env, Services: svcs}
}

func TestResolveAddrRefs(t *testing.T) {
	api := addrApp("api", map[string]string{"PORT": "8080", "TOKEN": "t0k"},
		app.Service{Name: "worker"}, app.Service{Name: "web", Port: 8080, ExtraPorts: []app.ExtraPort{{Name: "smtp", Port: 1025}}}, app.Service{Name: "grpc", Port: 9090})
	top := addrApp("front", map[string]string{
		"API":      "http://${{api.HOSTPORT}}/v1?t=${{api.TOKEN}}",
		"SMTP":     "${{api.web--smtp.HOST}}:${{ api.web--smtp.PORT }}",
		"GRPC":     "${{api.grpc.HOSTPORT}}",
		"API_PORT": "${{api.PORT}}", // the app's env wins over the address
		"PLAIN":    "x",
	}, app.Service{Name: "web", Port: 80})
	r := addrResolver(top, api)
	env, links, addrs, err := r.s.resolveMap(r, top, top.Env, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 0 || env["PLAIN"] != "x" || env["API_PORT"] != "8080" || env["API"] != "" || env["GRPC"] != "" {
		t.Fatalf("env %v links %v", env, links)
	}
	if m := addrs["SMTP"]; m == nil || len(m.Refs) != 2 || m.Refs[0] != (app.AddrRef{Service: "s--production--api-web--smtp", Part: "host", App: "api", Svc: "web"}) || m.Refs[1].Part != "port" {
		t.Fatalf("SMTP %+v", m)
	}
	a := addrs["API"]
	if a == nil || len(a.Refs) != 1 || a.Refs[0] != (app.AddrRef{Service: "s--production--api-web", Part: "hostport", App: "api", Svc: "web"}) ||
		strings.Join(a.Segments, "|") != "http://|/v1?t=t0k" {
		t.Fatalf("API %+v", a)
	}
	g := addrs["GRPC"]
	if g == nil || g.Refs[0].Service != "s--production--api-grpc" || strings.Join(g.Segments, "|") != "|" {
		t.Fatalf("GRPC %+v", g)
	}
	// The variable item holds the text, the job only the services.
	item := render.AddrsItem(addrs)
	if !strings.Contains(item, "t0k") {
		t.Fatalf("item %s", item)
	}
}

func TestResolveAddrRefErrors(t *testing.T) {
	api := addrApp("api", map[string]string{"NEXT": "${{api.HOST}}"},
		app.Service{Name: "worker"}, app.Service{Name: "web", Port: 8080})
	worker := addrApp("bg", nil, app.Service{Name: "worker"})
	for v, want := range map[string]string{
		"${{api.worker.HOST}}": "has no port",
		"${{api.nope.HOST}}":   `has no service "nope"`,
		"${{api.web--x.HOST}}": `has no extra port "x"`,
		"${{api.no--x.HOST}}":  `has no service "no"`,
		"${{api.web.URL}}":     "a service's address has HOST, HOSTPORT, INTERNAL_URL, PORT",
		"${{bg.HOSTPORT}}":     "has no service with a port",
		"${{gone.web.HOST}}":   `no app "gone"`,
		"${{api.NEXT}}":        "service address, known only on the node",
		"${{api.HOST}}${{api.HOST}}${{api.HOST}}${{api.HOST}}${{api.HOST}}": "at most 4",
	} {
		top := addrApp("front", map[string]string{"X": v}, app.Service{Name: "web", Port: 80})
		r := addrResolver(top, api, worker)
		r.apps["gone"] = nil
		_, _, _, err := r.s.resolveMap(r, top, top.Env, "", nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", v, err, want)
		}
	}
}

func TestResolveAddrRefFiles(t *testing.T) {
	api := addrApp("api", nil, app.Service{Name: "web", Port: 8080})
	top := addrApp("front", nil, app.Service{Name: "web", Port: 80})
	r := addrResolver(top, api)
	rf := app.ResolvedFile{Path: "/etc/nginx/conf.d/default.conf", Key: app.FileKey("/etc/nginx/conf.d/default.conf")}
	if err := r.fileText(&rf, "upstream api { server ${{api.HOSTPORT}}; }", nil); err != nil {
		t.Fatal(err)
	}
	if len(rf.DBs) != 1 || rf.DBs[0].Addr == nil || rf.DBs[0].Addr.Service != "s--production--api-web" ||
		strings.Join(rf.Segments, "|") != "upstream api { server |; }" {
		t.Fatalf("resolved %+v", rf)
	}
	items := withFiles(&app.App{FilesResolved: &app.ResolvedFiles{Services: map[string][]app.ResolvedFile{"web": {rf}}}}, "web", nil)
	if _, ok := items[""]; ok || len(items) != 1 {
		t.Fatalf("items %v", items)
	}
}

func TestAppAddrItems(t *testing.T) {
	a := &app.App{Resolved: &app.ResolvedEnv{Addrs: map[string]*app.AddrEnv{"A": {Segments: []string{"x", ""}, Refs: []app.AddrRef{{Service: "s", Part: "host"}}}}}}
	if got := appAddrItems(a, map[string]string{"db": "pw"}); got["db"] != "pw" || got[render.ResolvedAddrsKey] != `{"A":["x",""]}` {
		t.Fatalf("items %v", got)
	}
	// A copy without the app's own: the first service's text goes.
	if got := appAddrItems(&app.App{}, map[string]string{render.ResolvedAddrsKey: "{}", "db": "pw"}); len(got) != 1 {
		t.Fatalf("items %v", got)
	}
}
