package server

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
	"golang.org/x/crypto/bcrypt"
)

func TestValidStorage(t *testing.T) {
	ok := s3check.Config{Endpoint: "https://acct.r2.cloudflarestorage.com", Region: "auto", Bucket: "images", AccessKey: "a", SecretKey: "b"}
	for name, c := range map[string]s3check.Config{"disk": {}, "r2": ok, "aws": {Bucket: "images", AccessKey: "a", SecretKey: "b"}} {
		if err := validStorage(c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]func(*s3check.Config){
		"no keys":       func(c *s3check.Config) { c.AccessKey, c.SecretKey = "", "" },
		"http endpoint": func(c *s3check.Config) { c.Endpoint = "http://s3.local" },
		"no bucket":     func(c *s3check.Config) { c.Bucket = "" },
		"quote":         func(c *s3check.Config) { c.Bucket = `a"b` },
	}
	for name, f := range bad {
		c := ok
		f(&c)
		if validStorage(c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStorageKeepsKeys(t *testing.T) {
	stored := map[string]string{"REGISTRY_STORAGE_S3_ACCESSKEY": "old-a", "REGISTRY_STORAGE_S3_SECRETKEY": "old-s"}
	c := registryBody{Bucket: " images "}.storage(stored)
	if c.Bucket != "images" || c.AccessKey != "old-a" || c.SecretKey != "old-s" {
		t.Fatalf("%+v", c)
	}
	empty := ""
	if c := (registryBody{AccessKey: &empty, SecretKey: &empty}).storage(stored); c.AccessKey != "" || c.SecretKey != "" {
		t.Fatalf("cleared: %+v", c)
	}
}

func TestBuildPushAuthTemplate(t *testing.T) {
	a := testBuildApp()
	job := render.BuildJob(a, "b1", "main", render.BuildOpts{Registry: "registry.example.com"})
	var tmpl string
	for _, tp := range job.TaskGroups[0].Tasks[0].Templates {
		if *tp.DestPath == "secrets/docker/config.json" {
			tmpl = *tp.EmbeddedTmpl
		}
	}
	if !strings.Contains(tmpl, `nomadVarExists "`+render.BuildPushAuthPath(a.ID)+`"`) || !strings.Contains(tmpl, `"registry.example.com":{"auth"`) {
		t.Fatal(tmpl)
	}
}

func testBuildApp() *app.App {
	a := &app.App{ID: "p--prod--web", Name: "web", Source: &app.GitSource{Repo: "https://github.com/acme/web"},
		Services: []app.Service{{Name: "web", Port: 3000}}}
	a.Defaults()
	return a
}

func TestValidPrivateAddr(t *testing.T) {
	for _, a := range []string{"10.250.0.1:5000", "192.168.1.2:5000", "172.16.0.9:443", "100.64.3.4:5000"} {
		if err := validPrivateAddr(a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"", "10.0.0.1", "203.0.113.5:5000", "8.8.8.8:5000", "127.0.0.1:5000", "10.0.0.1:0", "10.0.0.1:70000", "10.0.0.256:5000", "registry.example.com:5000", "10.0.0.1:5000/x"} {
		if validPrivateAddr(a) == nil {
			t.Errorf("%s: accepted", a)
		}
	}
}

func TestHtpasswdHas(t *testing.T) {
	h1, _ := bcrypt.GenerateFromPassword([]byte("push"), bcrypt.MinCost)
	h2, _ := bcrypt.GenerateFromPassword([]byte("pull"), bcrypt.MinCost)
	lines := "flotila:" + string(h1) + "\nflotila-pull:" + string(h2)
	if !htpasswdHas(lines, "flotila", "push") || !htpasswdHas(lines, "flotila-pull", "pull") {
		t.Fatal("hashes not found")
	}
	if htpasswdHas(lines, "flotila", "pull") || htpasswdHas(lines, "flotila-pull", "push") || htpasswdHas(lines, "other", "push") || htpasswdHas("", "flotila", "push") {
		t.Fatal("wrong login accepted")
	}
}

// What install.sh asks for (a private address) becomes two logins: the
// push one for builds and the control plane, the read-only one as the
// registry credentials apps pull with; builds push over plain HTTP.
func TestManagedRegistrySetup(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	const addr = "10.250.0.1:5000"
	if s.buildsOn() {
		t.Fatal("builds on without a registry")
	}
	put := func(rec string) {
		if _, _, err := nc.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": rec}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// A public address written by hand is never used for plain HTTP.
	put(`{"address":"203.0.113.5:5000"}`)
	if s.buildsOn() || s.buildOpts().Registry != "" {
		t.Fatalf("public address used: %+v", s.buildOpts())
	}
	put(`{"address":"` + addr + `"}`)
	if o := s.buildOpts(); o.Registry != addr || !o.Insecure || !s.buildsOn() {
		t.Fatalf("build opts: %+v", o)
	}
	if err := s.setupManagedRegistry(); err != nil {
		t.Fatal(err)
	}
	m, err := s.managedRegistry()
	if err != nil || m.Username != registryUser || m.PullUsername != registryPullUser || len(m.Password) != 48 || len(m.PullPassword) != 48 || m.Password == m.PullPassword {
		t.Fatalf("logins: %+v %v", m, err)
	}
	items, _ := s.store.GetVar("default", registryVarPath)
	if !htpasswdHas(items["HTPASSWD"], m.Username, m.Password) || !htpasswdHas(items["HTPASSWD"], m.PullUsername, m.PullPassword) {
		t.Fatalf("htpasswd: %q", items["HTPASSWD"])
	}
	// Nodes and app tasks get the read-only login; the control plane pushes.
	if g, err := s.store.GetRegistry(addr); err != nil || g.Username != registryPullUser || g.Password != m.PullPassword {
		t.Fatalf("pull credentials: %+v %v", g, err)
	}
	if u, p := s.registryAuth(addr); u != registryUser || p != m.Password {
		t.Fatalf("control plane auth: %s", u)
	}
	if c := s.registryClient(); len(c.Insecure) != 1 || c.Insecure[0] != addr {
		t.Fatalf("client: %+v", c.Insecure)
	}
	if err := s.syncBuildPushAuth("p--prod--web"); err != nil {
		t.Fatal(err)
	}
	if pa, _ := s.store.GetVar(render.SystemNamespace, render.BuildPushAuthPath("p--prod--web")); pa["REGISTRY_AUTH"] != base64.StdEncoding.EncodeToString([]byte(registryUser+":"+m.Password)) {
		t.Fatalf("push auth: %v", pa)
	}
	// Again: the logins and their hashes stay (no zot restart).
	if err := s.setupManagedRegistry(); err != nil {
		t.Fatal(err)
	}
	again, _ := s.store.GetVar("default", registryVarPath)
	if m2, _ := s.managedRegistry(); again["HTPASSWD"] != items["HTPASSWD"] || m2.Password != m.Password || m2.PullPassword != m.PullPassword {
		t.Fatal("logins changed on a second run")
	}
	// FLOTILA_REGISTRY wins: builds push there, the managed login is not given.
	s.build = render.BuildOpts{Registry: "registry.example.com"}
	if s.buildOpts().Registry != "registry.example.com" || s.buildOpts().Insecure {
		t.Fatalf("env registry: %+v", s.buildOpts())
	}
	if err := s.syncBuildPushAuth("p--prod--web"); err != nil {
		t.Fatal(err)
	}
	if pa, _ := s.store.GetVar(render.SystemNamespace, render.BuildPushAuthPath("p--prod--web")); pa != nil {
		t.Fatalf("push auth kept: %v", pa)
	}
}

// The builds error names the fix.
func TestNoRegistryError(t *testing.T) {
	if !strings.Contains(errNoRegistry.Error(), "Components page") || !strings.HasPrefix(errNoRegistry.Error(), "builds are off: no build registry") {
		t.Fatal(errNoRegistry)
	}
}

// The Components form cannot move the registry off the address builds push
// to, nor bind plain HTTP on a public address.
func TestCheckRegistryVars(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.checkRegistryVars("registry.example.com", ""); err != nil {
		t.Fatalf("no record, a domain: %v", err)
	}
	if s.checkRegistryVars("", "") == nil {
		t.Fatal("neither a domain nor an address")
	}
	for _, a := range []string{"203.0.113.5:5000", "10.0.0.2:5000"} {
		if s.checkRegistryVars("registry.example.com", a) == nil {
			t.Errorf("no record: %s accepted", a)
		}
	}
	if _, _, err := nc.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": `{"address":"10.0.0.1:5000"}`}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.checkRegistryVars("", "10.0.0.1:5000"); err != nil {
		t.Fatalf("the recorded address: %v", err)
	}
	for _, a := range []string{"", "10.0.0.2:5000", "203.0.113.5:5000"} {
		if s.checkRegistryVars("registry.example.com", a) == nil {
			t.Errorf("recorded 10.0.0.1:5000: %q accepted", a)
		}
	}
}
