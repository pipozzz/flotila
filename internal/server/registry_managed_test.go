package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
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
