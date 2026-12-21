package server

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestBadgeSVG(t *testing.T) {
	svg := string(badgeSVG(`<x> & "y"`, "99.9%", badgeGreen))
	if strings.Contains(svg, "<x>") || !strings.Contains(svg, "&lt;x&gt; &amp; &#34;y&#34;") {
		t.Fatalf("text not escaped: %s", svg)
	}
	// Well-formed XML whatever the text.
	for _, l := range []string{"deploy", `<script>alert(1)</script>`, "]]>", "ünïcødé 漢字", strings.Repeat("w", 80)} {
		if err := xml.Unmarshal(badgeSVG(l, l, badgeRed), new(any)); err != nil {
			t.Errorf("%q: %v", l, err)
		}
	}
	if !strings.HasPrefix(svg, `<svg xmlns="http://www.w3.org/2000/svg" width="`) || !strings.Contains(svg, `fill="#4c1"`) {
		t.Fatalf("svg: %s", svg)
	}
	// Long text is clipped.
	if s := string(badgeSVG(strings.Repeat("a", 100), "x", badgeGrey)); strings.Contains(s, strings.Repeat("a", 41)) || !strings.Contains(s, "…") {
		t.Fatal("not clipped")
	}
}

func TestTextWidth(t *testing.T) {
	if !(textWidth("iiii") < textWidth("aaaa") && textWidth("aaaa") < textWidth("AAAA") && textWidth("AAAA") < textWidth("MMMM")) {
		t.Fatal("character classes out of order")
	}
	if textWidth("") != 0 || textWidth("deploy") < 300 || textWidth("deploy") > 450 {
		t.Fatalf("deploy: %d", textWidth("deploy"))
	}
}

func TestUptimeBadge(t *testing.T) {
	for _, c := range []struct {
		u          float64
		val, color string
	}{{100, "100%", badgeGreen}, {99.996, "99.99%", badgeGreen}, {99.5, "99.5%", badgeLightGreen}, {97, "97%", badgeYellow}, {91.234, "91.23%", badgeOrange}, {50, "50%", badgeRed}} {
		if v, col := uptimeBadge(c.u); v != c.val || col != c.color {
			t.Errorf("%v: %s %s", c.u, v, col)
		}
	}
	v := &checkView{Status: "up", Uptime: map[string]float64{"30d": 99.95}}
	if val, _ := checkBadge(v, "7d"); val != "no data" {
		t.Errorf("7d: %s", val)
	}
	if val, col := checkBadge(v, "status"); val != "up" || col != badgeGreen {
		t.Errorf("status: %s", val)
	}
	v.Status = "paused"
	if val, _ := checkBadge(v, "30d"); val != "paused" {
		t.Errorf("paused: %s", val)
	}
}

func TestAppBadge(t *testing.T) {
	a := &app.App{ID: "p--prod--web", Image: "ghcr.io/acme/web:1.4.2", Services: []app.Service{{Name: "web"}}}
	ptr := func(s string) *string { return &s }
	cnt := func(n int) []*api.TaskGroup { return []*api.TaskGroup{{Count: &n}} }
	job := &api.Job{Status: ptr("running"), TaskGroups: cnt(2)}
	for _, c := range []struct {
		name    string
		job     *api.Job
		dep     *api.Deployment
		running int
		want    string
	}{
		{"none", nil, nil, -1, "not deployed"},
		{"running", job, &api.Deployment{Status: "successful"}, 2, "running"},
		{"deploying", job, &api.Deployment{Status: "running"}, 1, "deploying"},
		{"failed", job, &api.Deployment{Status: "failed"}, 0, "failed"},
		{"down", job, nil, 0, "down"},
		{"dead", &api.Job{Status: ptr("dead")}, nil, 0, "stopped"},
		{"scaled", &api.Job{Status: ptr("running"), TaskGroups: cnt(0)}, nil, 0, "scaled to 0"},
	} {
		if got, _ := appBadge(a, c.job, c.dep, c.running); got != c.want {
			t.Errorf("%s: %s", c.name, got)
		}
	}
	a.Sleeping = map[string]time.Time{"web": time.Now()}
	if got, _ := appBadge(a, &api.Job{Status: ptr("running"), TaskGroups: cnt(0)}, nil, 0); got != "sleeping" {
		t.Errorf("sleeping: %s", got)
	}
	a.Paused = &app.Pause{At: time.Now()}
	if got, _ := appBadge(a, &api.Job{Status: ptr("running"), TaskGroups: cnt(0)}, &api.Deployment{Status: "running"}, 0); got != "paused" {
		t.Errorf("paused: %s", got)
	}
	git := &app.App{Source: &app.GitSource{}}
	if got, _ := appBadge(git, nil, nil, -1); got != "awaiting build" {
		t.Errorf("git: %s", got)
	}
	for img, want := range map[string]string{"nginx": "latest", "r:5000/a/b:v2": "v2", "r:5000/a/b": "latest", "a@sha256:0123456789abcdef0123": "sha256:0123456789ab", "": "none"} {
		if got := imageVersion(img); got != want {
			t.Errorf("%s: %s", img, got)
		}
	}
}

func TestBadgeLabels(t *testing.T) {
	if defaultBadgeLabel(store.BadgeCheck, "90d") != "uptime 90d" || defaultBadgeLabel(store.BadgeApp, "status") != "deploy" || defaultBadgeLabel(store.BadgePage, "status") != "status" {
		t.Fatal("default labels")
	}
	for l, ok := range map[string]bool{"deploy": true, "": false, "a\nb": false, strings.Repeat("x", 41): false, "ünïcødé": true} {
		if (validBadgeLabel(l) == nil) != ok {
			t.Errorf("%q", l)
		}
	}
}
