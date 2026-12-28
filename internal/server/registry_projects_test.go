package server

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// zotCan is zot's decision (pkg/api/authz.go): the longest pattern that
// matches the repository decides; a user is allowed by a policy naming
// it or by the default policy. Repository names here have no "/", so
// path.Match stands in for doublestar.
func zotCan(t *testing.T, acl, user, action, repo string) bool {
	t.Helper()
	var a zotAccess
	if err := json.Unmarshal([]byte(acl), &a); err != nil {
		t.Fatal(err)
	}
	longest := ""
	for p := range a.Repositories {
		glob := p
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			glob = p[1 : len(p)-1]
		}
		if ok, _ := path.Match(glob, repo); ok && len(p) > len(longest) {
			longest = p
		}
	}
	pg, ok := a.Repositories[longest]
	if !ok {
		return false
	}
	for _, pol := range pg.Policies {
		for _, u := range pol.Users {
			if u == user {
				for _, act := range pol.Actions {
					if act == action {
						return true
					}
				}
			}
		}
	}
	for _, act := range pg.DefaultPolicy {
		if act == action {
			return true
		}
	}
	return false
}

func testRegistryProject(p string) *store.RegistryProject {
	return &store.RegistryProject{Project: p, PushUser: projectPushUser(p), PullUser: projectPullUser(p), PushHash: "$2a$push-" + p, PullHash: "$2a$pull-" + p}
}

func TestZotAccessControl(t *testing.T) {
	m := &managedRegistry{Username: registryUser, PullUsername: registryPullUser}
	projects := []*store.RegistryProject{testRegistryProject("shop"), testRegistryProject("shop-eu"), testRegistryProject("ab")}
	acl := zotAccessControl(m, projects, map[string][]string{"shop": {"legacy"}, "ab": {"x1"}})
	if again := zotAccessControl(m, projects, map[string][]string{"ab": {"x1"}, "shop": {"legacy"}}); again != acl {
		t.Fatal("not deterministic")
	}
	cases := []struct {
		user, action, repo string
		want               bool
	}{
		// A project's push login: read, create and update its own repositories.
		{"prj-shop-push", "create", "shop--prod--web", true},
		{"prj-shop-push", "update", "shop--pr-12--web", true},
		{"prj-shop-push", "read", "shop--prod--web", true},
		{"prj-shop-push", "delete", "shop--prod--web", false},
		{"prj-shop-push", "create", "legacy", true}, // its app from before project IDs
		// ... never another project's, even one whose name starts the same.
		{"prj-shop-push", "create", "shop-eu--prod--web", false},
		{"prj-shop-push", "read", "shop-eu--prod--web", false},
		{"prj-shop-push", "create", "ab--prod--web", false},
		{"prj-shop-push", "read", "x1", false},
		{"prj-shop-push", "create", "other", false},
		// A pull login only reads, only its project.
		{"prj-shop-pull", "read", "shop--prod--web", true},
		{"prj-shop-pull", "create", "shop--prod--web", false},
		{"prj-shop-pull", "read", "shop-eu--prod--web", false},
		{"prj-shop-eu-pull", "read", "shop--prod--web", false},
		{"prj-shop-eu-pull", "read", "shop-eu--prod--web", true},
		{"prj-ab-pull", "read", "x1", true}, // a two-letter legacy name beats "**"
		{"prj-ab-pull", "read", "legacy", false},
		// The shared logins: the control plane everywhere, scans read.
		{registryUser, "delete", "shop--prod--web", true},
		{registryUser, "create", "unknown", true},
		{registryUser, "delete", "x1", true},
		{registryPullUser, "read", "shop-eu--prod--web", true},
		{registryPullUser, "read", "legacy", true},
		{registryPullUser, "create", "shop--prod--web", false},
		// Anybody else: nothing.
		{"someone", "read", "shop--prod--web", false},
		{"someone", "read", "other", false},
	}
	for _, c := range cases {
		if got := zotCan(t, acl, c.user, c.action, c.repo); got != c.want {
			t.Errorf("%s %s %s: %v, want %v", c.user, c.action, c.repo, got, c.want)
		}
	}
	// Login names never collide between projects (segRe names).
	if projectPushUser("a-pull") == projectPullUser("a") || projectPullUser("a-push") == projectPushUser("a") {
		t.Fatal("login names collide")
	}
}

func TestSetRegistryAccess(t *testing.T) {
	h1, _ := bcrypt.GenerateFromPassword([]byte("push"), bcrypt.MinCost)
	m := &managedRegistry{Username: registryUser, Password: "push", PullUsername: registryPullUser, PullPassword: "pull"}
	items := map[string]string{"HTPASSWD": registryUser + ":" + string(h1), "REGISTRY_STORAGE_S3_BUCKET": "b"}
	shop := testRegistryProject("shop")
	changed, err := setRegistryAccess(items, m, []*store.RegistryProject{shop}, nil, true)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	lines := strings.Split(items["HTPASSWD"], "\n")
	if len(lines) != 4 || lines[0] != registryUser+":"+string(h1) || !strings.HasPrefix(lines[1], registryPullUser+":$2") ||
		lines[2] != "prj-shop-push:$2a$push-shop" || lines[3] != "prj-shop-pull:$2a$pull-shop" {
		t.Fatalf("htpasswd: %q", lines)
	}
	if items["REGISTRY_STORAGE_S3_BUCKET"] != "b" || !strings.Contains(items[registryACLItem], `"shop--**"`) {
		t.Fatalf("items: %v", items)
	}
	// Again: nothing to write (no new salts, no reload).
	if changed, err := setRegistryAccess(items, m, []*store.RegistryProject{shop}, nil, true); err != nil || changed {
		t.Fatal("changed on a second run", err)
	}
	// A shared line that no longer matches its password is hashed again.
	m.Password = "new"
	if changed, _ := setRegistryAccess(items, m, []*store.RegistryProject{shop}, nil, true); !changed || !htpasswdHas(items["HTPASSWD"], registryUser, "new") {
		t.Fatal("stale shared line kept")
	}
	// A project gone: its lines and pattern go.
	setRegistryAccess(items, m, nil, nil, false)
	if strings.Contains(items["HTPASSWD"], "prj-shop") || strings.Contains(items[registryACLItem], "shop") {
		t.Fatalf("removed project kept: %v", items)
	}
}

// registryTemplate is one template of the registry job file, as the
// <<-EOT heredoc gives it to Nomad.
func registryTemplate(t *testing.T, dest string) string {
	t.Helper()
	c, _ := componentByKey("registry")
	src := componentFile(c)
	_, part, ok := strings.Cut(src, `destination = "`+dest+`"`)
	if !ok {
		t.Fatalf("no %s template", dest)
	}
	_, part, _ = strings.Cut(part, "data        = <<-EOT\n")
	part, _, _ = strings.Cut(part, "\n        EOT\n")
	lines := strings.Split(part, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, "        ")
	}
	return strings.Join(lines, "\n")
}

type zotScratch map[string]any

func (s zotScratch) Key(k string) bool          { _, ok := s[k]; return ok }
func (s zotScratch) Get(k string) any           { return s[k] }
func (s zotScratch) Set(k string, v any) string { s[k] = v; return "" }

// renderRegistryTemplate renders it with Go's text/template and
// stand-ins for consul-template's functions over the job's variable.
func renderRegistryTemplate(t *testing.T, dest string, items map[string]string) string {
	t.Helper()
	type tuple struct{ K, V string }
	type nv struct{ Tuples []tuple }
	sc := zotScratch{}
	fns := template.FuncMap{
		"nomadVarExists": func(string) bool { return items != nil },
		"nomadVar": func(string) nv {
			var v nv // consul-template's tuples are sorted by key
			for _, k := range slices.Sorted(maps.Keys(items)) {
				v.Tuples = append(v.Tuples, tuple{k, items[k]})
			}
			return v
		},
		"scratch":   func() zotScratch { return sc },
		"toJSON":    func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err },
		"sha256Hex": func(s string) string { return "h(" + s + ")" },
	}
	tm, err := template.New(dest).Funcs(fns).Parse(registryTemplate(t, dest))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tm.Execute(&b, nil); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The job file renders the access control flotila writes, and the old
// one without it; storage changes restart zot, the logins do not.
func TestRegistryJobTemplates(t *testing.T) {
	m := &managedRegistry{Username: registryUser, PullUsername: registryPullUser}
	acl := zotAccessControl(m, []*store.RegistryProject{testRegistryProject("shop")}, nil)
	parse := func(items map[string]string) map[string]any {
		var cfg map[string]any
		out := renderRegistryTemplate(t, "local/config.json", items)
		if err := json.Unmarshal([]byte(out), &cfg); err != nil {
			t.Fatalf("config.json: %v\n%s", err, out)
		}
		return cfg
	}
	cfg := parse(map[string]string{"HTPASSWD": "x:y", registryACLItem: acl, "REGISTRY_STORAGE_S3_BUCKET": "b", "REGISTRY_STORAGE_S3_ACCESSKEY": "a", "REGISTRY_STORAGE_S3_SECRETKEY": "s"})
	got, _ := json.Marshal(cfg["http"].(map[string]any)["accessControl"])
	var want any
	json.Unmarshal([]byte(acl), &want)
	wantB, _ := json.Marshal(want)
	if string(got) != string(wantB) {
		t.Fatalf("accessControl: %s", got)
	}
	// Without the item: the old rules (flotila pushes, others read).
	cfg = parse(map[string]string{"HTPASSWD": "x:y"})
	if ac := cfg["http"].(map[string]any)["accessControl"].(map[string]any); ac["repositories"].(map[string]any)["**"].(map[string]any)["defaultPolicy"].([]any)[0] != "read" {
		t.Fatalf("fallback: %v", ac)
	}
	// Without auth: no access control.
	if _, ok := parse(map[string]string{})["http"].(map[string]any)["accessControl"]; ok {
		t.Fatal("access control without auth")
	}
	// The restart trigger: storage (hashed) and auth on, never the logins
	// or the access rules.
	items := map[string]string{"HTPASSWD": "x:y", registryACLItem: acl, "REGISTRY_STORAGE_S3_BUCKET": "b"}
	r1 := renderRegistryTemplate(t, "secrets/restart.env", items)
	if !strings.Contains(r1, "AUTH=on") || !strings.Contains(r1, "REGISTRY_STORAGE_S3_BUCKET=h(b)") || strings.Contains(r1, "x:y") || strings.Contains(r1, "shop") {
		t.Fatalf("restart.env: %q", r1)
	}
	items["HTPASSWD"], items[registryACLItem] = "x:y\nprj-a-push:z", zotAccessControl(m, []*store.RegistryProject{testRegistryProject("a")}, nil)
	if r2 := renderRegistryTemplate(t, "secrets/restart.env", items); r2 != r1 {
		t.Fatal("a new project login restarts zot")
	}
	items["REGISTRY_STORAGE_S3_BUCKET"] = "c"
	if renderRegistryTemplate(t, "secrets/restart.env", items) == r1 {
		t.Fatal("a storage change does not restart zot")
	}
	// The job file is what the mode looks for.
	if !strings.Contains(registryTemplate(t, "local/config.json"), `"`+registryACLItem+`"`) {
		t.Fatal("marker missing from the job file")
	}
}

// fakeRegistryNomad: fakeVars plus the registry job (nil: not installed).
func fakeRegistryNomad(t *testing.T, job **api.Job) (*api.Client, func()) {
	vc, done := fakeVars(t)
	u, _ := url.Parse(vc.Address())
	proxy := httputil.NewSingleHostReverseProxy(u)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/job/") {
			if *job == nil {
				http.Error(w, "job not found", 404)
				return
			}
			json.NewEncoder(w).Encode(*job)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() { ts.Close(); done() }
}

func registryJobWith(tmpl string) *api.Job {
	j := api.NewServiceJob("flotila-registry", "flotila-registry", "", 50)
	tg := api.NewTaskGroup("registry", 1)
	tg.Disconnect = &api.DisconnectStrategy{}
	tg.Tasks = []*api.Task{{Name: "registry", Templates: []*api.Template{{EmbeddedTmpl: &tmpl}}}}
	j.TaskGroups = []*api.TaskGroup{tg}
	return j
}

// The flow: off while the registry job predates it (shared logins), then
// every project gets its logins, the apps' copies move to them, builds
// push with them, rotation and removal.
func TestRegistryProjectUsers(t *testing.T) {
	var job *api.Job
	nc, done := fakeRegistryNomad(t, &job)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	const addr = "10.250.0.1:5000"
	if _, _, err := nc.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": `{"address":"` + addr + `"}`}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.setupManagedRegistry(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"shop", "blog"} {
		if err := s.store.PutProject(&app.Project{Name: p, Environments: []string{"prod"}}); err != nil {
			t.Fatal(err)
		}
	}
	web := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: addr + "/shop--prod--web:b1",
		Services: []app.Service{{Name: "web", Port: 3000}}}
	if err := s.store.Put(web); err != nil {
		t.Fatal(err)
	}
	copyOf := func() map[string]string {
		v, _ := s.store.GetVar("default", render.PullAuthPath(web.ID, "web"))
		return v
	}
	pushAuth := func() string {
		v, _ := s.store.GetVar(render.SystemNamespace, render.BuildPushAuthPath(web.ID))
		b, _ := base64.StdEncoding.DecodeString(v["REGISTRY_AUTH"])
		user, _, _ := strings.Cut(string(b), ":")
		return user
	}

	// Not installed: off, the shared logins.
	if _, on, reason := s.registryProjectsMode(); on || !strings.Contains(reason, "not installed") {
		t.Fatalf("mode: %v %q", on, reason)
	}
	if err := s.syncPullAuth(web, nil); err != nil || copyOf()["username"] != registryPullUser {
		t.Fatalf("shared pull: %v %v", copyOf(), err)
	}
	if err := s.syncBuildPushAuthFor(web.ID, "shop"); err != nil || pushAuth() != registryUser {
		t.Fatalf("shared push: %s %v", pushAuth(), err)
	}
	// A job from before: still off, the reason names the fix.
	job = registryJobWith(`{{ scratch.Get "HTPASSWD" }}`)
	if _, on, reason := s.registryProjectsMode(); on || !strings.Contains(reason, "Components page") {
		t.Fatalf("old job: %v %q", on, reason)
	}
	if v := s.registryProjectsSummary(); v.Enabled || v.Projects != 0 {
		t.Fatalf("summary: %+v", v)
	}

	// This release's job: the loop gives each project its logins and moves
	// the apps' copies.
	job = registryJobWith(registryTemplate(t, "local/config.json"))
	if err := s.reconcileRegistryProjects(); err != nil {
		t.Fatal(err)
	}
	shop, err := s.store.GetRegistryProject("shop")
	if err != nil || shop.PushUser != "prj-shop-push" || shop.PullUser != "prj-shop-pull" || len(shop.PushPassword) != 48 || shop.PushPassword == shop.PullPassword {
		t.Fatalf("shop: %+v %v", shop, err)
	}
	if _, err := s.store.GetRegistryProject("blog"); err != nil {
		t.Fatal("blog has no logins", err)
	}
	items, _ := s.store.GetVar("default", registryVarPath)
	if !htpasswdHas(items["HTPASSWD"], shop.PushUser, shop.PushPassword) || !htpasswdHas(items["HTPASSWD"], shop.PullUser, shop.PullPassword) ||
		!zotCan(t, items[registryACLItem], shop.PushUser, "create", web.ID) || zotCan(t, items[registryACLItem], "prj-blog-pull", "read", web.ID) {
		t.Fatalf("registry access: %v", items)
	}
	if c := copyOf(); c["username"] != shop.PullUser || c["password"] != shop.PullPassword {
		t.Fatalf("app copy: %v", c)
	}
	if m, _ := s.managedRegistry(); !m.PerProject {
		t.Fatal("mode not recorded")
	}
	if err := s.syncBuildPushAuthFor(web.ID, "shop"); err != nil || pushAuth() != shop.PushUser {
		t.Fatalf("project push: %s %v", pushAuth(), err)
	}
	if s.syncBuildPushAuthFor(web.ID, "") == nil {
		t.Fatal("a build without a project got a login")
	}
	if v := s.registryProjectsSummary(); !v.Enabled || v.Projects != 2 {
		t.Fatalf("summary: %+v", v)
	}
	// Another pass: nothing changes (no reload of zot).
	before, _ := s.store.GetVar("default", registryVarPath)
	if err := s.reconcileRegistryProjects(); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.store.GetVar("default", registryVarPath); after["HTPASSWD"] != before["HTPASSWD"] || after[registryACLItem] != before[registryACLItem] {
		t.Fatal("rewritten on a second pass")
	}
	// A new project gets its logins at its first app save, before the loop.
	if err := s.store.PutProject(&app.Project{Name: "new", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	api2 := &app.App{ID: "new--prod--api", Project: "new", Environment: "prod", Name: "api", Image: addr + "/new--prod--api:b1", Services: []app.Service{{Name: "api"}}}
	if err := s.syncPullAuth(api2, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.store.GetVar("default", render.PullAuthPath(api2.ID, "api")); v["username"] != "prj-new-pull" {
		t.Fatalf("new project: %v", v)
	}
	if items, _ := s.store.GetVar("default", registryVarPath); !strings.Contains(items["HTPASSWD"], "prj-new-pull:") {
		t.Fatal("new project's login not in the registry")
	}
	// An image of another project's repository: a warning at save; the
	// copy is the app's own project's login (the registry refuses it).
	thief := &app.App{ID: "blog--prod--x", Project: "blog", Image: addr + "/shop--prod--web:b1"}
	if w := s.appImageProjectWarning(thief); !strings.Contains(w, "shop--prod--web") {
		t.Fatalf("warning: %q", w)
	}
	if s.appImageProjectWarning(web) != "" || s.appImageProjectWarning(&app.App{Project: "blog", Image: "ghcr.io/shop--x/y:1"}) != "" {
		t.Fatal("warning for an own or external image")
	}

	// The view: users and repositories, never passwords.
	call := func(h http.HandlerFunc, method, project string) (int, string) {
		r := httptest.NewRequest(method, "/x", nil)
		r.SetPathValue("project", project)
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code, w.Body.String()
	}
	code, body := call(s.getRegistryProject, "GET", "shop")
	if code != 200 || !strings.Contains(body, `"push_user":"prj-shop-push"`) || !strings.Contains(body, `"shop--**"`) || strings.Contains(body, shop.PushPassword) || strings.Contains(body, shop.PullPassword) {
		t.Fatalf("view: %d %s", code, body)
	}
	if code, _ := call(s.getRegistryProject, "GET", "nope"); code != 404 {
		t.Fatalf("unknown project: %d", code)
	}
	// Rotation: new passwords, the registry and the apps' copies follow.
	code, body = call(s.rotateRegistryProject, "POST", "shop")
	rot, _ := s.store.GetRegistryProject("shop")
	if code != 200 || rot.PushPassword == shop.PushPassword || rot.PullPassword == shop.PullPassword || rot.Rotated.IsZero() || strings.Contains(body, rot.PullPassword) {
		t.Fatalf("rotate: %d %s", code, body)
	}
	items, _ = s.store.GetVar("default", registryVarPath)
	if htpasswdHas(items["HTPASSWD"], shop.PullUser, shop.PullPassword) || !htpasswdHas(items["HTPASSWD"], rot.PullUser, rot.PullPassword) {
		t.Fatal("registry kept the old password")
	}
	if c := copyOf(); c["password"] != rot.PullPassword {
		t.Fatal("app copy kept the old password")
	}
	if code, _ := call(s.rotateRegistryProject, "POST", "nope"); code != 404 {
		t.Fatalf("rotate unknown: %d", code)
	}
	// A removed project's logins go (and its lines).
	if err := s.removeRegistryProject("blog"); err != nil {
		t.Fatal(err)
	}
	if items, _ := s.store.GetVar("default", registryVarPath); strings.Contains(items["HTPASSWD"], "prj-blog") || strings.Contains(items[registryACLItem], "blog--") {
		t.Fatal("removed project kept")
	}
	// The loop drops logins of projects that are gone (after a while).
	s.store.DeleteProject("new")
	if err := s.reconcileRegistryProjects(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.GetRegistryProject("new"); err != nil {
		t.Fatal("a fresh record of a project not seen yet removed")
	}
	old, _ := s.store.GetRegistryProject("new")
	old.Created = time.Now().Add(-time.Hour)
	if err := s.store.PutRegistryProject(old); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileRegistryProjects(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.GetRegistryProject("new"); err == nil {
		t.Fatal("logins of a removed project kept")
	}
	// Rotation while off: 409.
	job = registryJobWith("old")
	if code, _ := call(s.rotateRegistryProject, "POST", "shop"); code != 409 {
		t.Fatalf("rotate while off: %d", code)
	}
}
