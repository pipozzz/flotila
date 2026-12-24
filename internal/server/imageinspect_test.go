package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/registry"
)

func TestImageHints(t *testing.T) {
	h := imageHints(&registry.ImageConfig{
		ExposedPorts: []string{"53/udp", "8080/tcp", "9090/tcp"},
		Volumes:      []string{"/data"},
		User:         "1000:1000",
		Healthcheck:  &registry.Healthcheck{Test: []string{"CMD-SHELL", "wget -qO- http://127.0.0.1:8080/healthz || exit 1"}},
	})
	if h.Port != 8080 || !slices.Equal(h.ExtraPorts, []int{9090}) || !slices.Equal(h.UDPPorts, []int{53}) {
		t.Fatalf("ports %+v", h)
	}
	if h.UID == nil || *h.UID != 1000 || h.RunsAsRoot || h.HealthPath != "/healthz" || h.HealthPort != 8080 {
		t.Fatalf("%+v", h)
	}
	if got := strings.Join(h.Summary, ", "); got != "port 8080, port 9090, port 53/udp, volume /data, runs as uid 1000, health check /healthz" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		user string
		root bool
		test []string
		path string
	}{
		{"", true, []string{"CMD", "curl", "-f", "http://localhost/"}, "/"},
		{"root", true, []string{"CMD", "curl", "-f", "http://localhost"}, "/"},
		{"node", false, []string{"CMD", "/bin/check"}, ""},
		{"0:0", true, []string{"CMD-SHELL", "curl http://example.com/health"}, ""},
	} {
		h := imageHints(&registry.ImageConfig{User: tc.user, Healthcheck: &registry.Healthcheck{Test: tc.test}})
		if h.RunsAsRoot != tc.root || h.HealthPath != tc.path || h.UID != nil {
			t.Fatalf("%q %v: %+v", tc.user, tc.test, h)
		}
	}
}

func TestCanInspect(t *testing.T) {
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	dee := identity{Name: "d", Role: auth.Deployer, Projects: []string{"shop"}, base: auth.Deployer, baseIn: []string{"shop"}}
	const build = "10.0.0.5:5000"
	for _, tc := range []struct {
		id      identity
		image   string
		project string
		ok      bool
	}{
		{dee, "nginx:1.27", "", true},
		{dee, "nginx:1.27", "shop", true},
		{dee, "nginx:1.27", "blog", false},
		{dee, build + "/shop--prod--web:1", "shop", true},
		{dee, build + "/blog--prod--web:1", "shop", false},
		{dee, build + "/blog--prod--web:1", "", false},
		{dee, build + "/oldapp:1", "", false},
		{admin, build + "/oldapp:1", "", true},
		{admin, build + "/blog--prod--web:1", "", true},
	} {
		err := canInspect(tc.id, build, tc.image, tc.project)
		if (err == nil) != tc.ok {
			t.Errorf("%s %s %q: %v", tc.id.Name, tc.image, tc.project, err)
		}
	}
}
