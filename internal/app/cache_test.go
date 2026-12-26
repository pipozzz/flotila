package app

import (
	"strings"
	"testing"
)

func TestCacheValidate(t *testing.T) {
	web := func(c *Cache) *App {
		a := &App{ID: MakeID("p", "e", "web"), Project: "p", Environment: "e", Name: "web", Image: "nginx:1", Services: []Service{{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Cache: c}}}
		a.Defaults()
		return a
	}
	for _, c := range []*Cache{
		{Enabled: true},
		{Enabled: true, TTL: "30s", Exclude: []string{"/api/*", "*.json", "/login"}},
		{Enabled: true, TTL: "7d"},
		{Enabled: false, TTL: "1h"}, // kept while off
	} {
		if err := web(c).Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for c, want := range map[*Cache]string{
		{Enabled: true, TTL: "500ms"}:                "ttl: whole seconds, 1s-7d",
		{Enabled: true, TTL: "8d"}:                   "ttl: whole seconds, 1s-7d",
		{Enabled: true, TTL: "soon"}:                 "is not a duration",
		{Enabled: true, Exclude: []string{"/a {"}}:   "is not a path pattern",
		{Enabled: true, Exclude: []string{"/a/*/b"}}: "is not a path pattern",
		{Enabled: true, Exclude: strings.Split("/a /b /c /d /e /f /g /h /i /j /k", " ")}: "at most 10",
	} {
		err := web(c).Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", c, err, want)
		}
	}
	mt := web(&Cache{Enabled: true})
	mt.Services[0].ClientAuth = &ClientAuth{}
	if err := mt.Validate(); err == nil || !strings.Contains(err.Error(), "cache: not with client_auth") {
		t.Errorf("with client_auth: %v", err)
	}
	a := &App{ID: MakeID("p", "e", "w"), Project: "p", Environment: "e", Name: "w", Image: "busybox:1", Services: []Service{{Name: "worker", Cache: &Cache{Enabled: true}}}}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "cache: needs a web service with a domain") {
		t.Errorf("worker: %v", err)
	}
}

func TestCacheNormalizeEdge(t *testing.T) {
	sv := Service{Cache: &Cache{Enabled: true, TTL: " 1d ", Exclude: []string{" /a ", ""}}}
	sv.normalizeCache()
	if c := sv.Cache; c.TTL != "24h" || len(c.Exclude) != 1 || c.Exclude[0] != "/a" {
		t.Fatalf("%+v", c)
	}
	if e := sv.Cache.Edge("abc"); e != "24h abc" {
		t.Errorf("edge %q", e)
	}
	if e := (&Cache{Enabled: true}).Edge("v"); e != "5m v" {
		t.Errorf("default ttl %q", e)
	}
	if e := (&Cache{TTL: "1m"}).Edge("v"); e != "" {
		t.Errorf("off %q", e)
	}
	empty := Service{Cache: &Cache{}}
	empty.normalizeCache()
	if empty.Cache != nil {
		t.Errorf("empty cache kept: %+v", empty.Cache)
	}
	cl := Service{Port: 80, Domains: []string{"a.example.com"}, Cache: &Cache{Enabled: true}}
	if d := cl.DropDomainSettings(); len(d) != 1 || d[0] != "cache" || cl.Cache != nil {
		t.Errorf("clone drops %v, %+v", d, cl.Cache)
	}
}
