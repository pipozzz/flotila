package server

import (
	"regexp"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRouteConflict(t *testing.T) {
	mk := func(project, name string, svcs ...app.Service) *app.App {
		for i := range svcs {
			svcs[i].Port = 80
		}
		return &app.App{ID: app.MakeID(project, "prod", name), Name: name, Project: project, Services: svcs}
	}
	front := mk("shop", "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, RedirectFrom: []string{"www.shop.example.com"}})
	api := mk("shop", "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api"})
	others := []*app.App{front, api}
	for _, c := range []struct {
		a    *app.App
		want string
	}{
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/docs"}), ""},
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/API"}), "shop.example.com/API is used by shop--prod--api"},
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"shop.example.com"}}), "only at distinct paths"},
		{mk("blog", "docs", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/docs"}), "only within one project"},
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"www.shop.example.com"}, Path: "/docs"}), "redirects to another domain"},
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"docs.example.com"}, RedirectFrom: []string{"shop.example.com"}}), "redirect_from: shop.example.com is a domain of"},
		{mk("shop", "docs", app.Service{Name: "web", Domains: []string{"docs.example.com"}, RedirectFrom: []string{"www.shop.example.com"}}), "already redirects"},
	} {
		err := routeConflict(c.a, nil, nil, others)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: got %v, want %q", c.a.Services, err, c.want)
		}
	}
	// What the app had stays (grandfathered), even when it clashes.
	dup := mk("shop", "docs", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api"})
	if err := routeConflict(dup, []string{"shop.example.com/api"}, nil, others); err != nil {
		t.Errorf("kept route: %v", err)
	}
}

func TestTrafficFilter(t *testing.T) {
	if got := trafficFilter([]app.Route{{Domain: "a.example.com"}}); got != `request.host:~"^(a\\.example\\.com)(:[0-9]+)?$"` {
		t.Errorf("whole domain: %s", got)
	}
	got := trafficFilter([]app.Route{{Domain: "a.example.com", Path: "/api.v1"}, {Domain: "b.example.com"}, {Domain: "b.example.com", Path: "/x"}})
	want := `(request.host:~"^(b\\.example\\.com)(:[0-9]+)?$" or (request.host:~"^(a\\.example\\.com)(:[0-9]+)?$" request.uri:~"^(?i)/api\\.v1([/?]|$)"))`
	if got != want {
		t.Errorf("paths:\n%s\nwant\n%s", got, want)
	}
	re := regexp.MustCompile(`^(?i)/api\.v1([/?]|$)`)
	for uri, ok := range map[string]bool{"/api.v1": true, "/API.v1/x": true, "/api.v1?q=1": true, "/api.v10": false, "/x/api.v1": false} {
		if re.MatchString(uri) != ok {
			t.Errorf("%s: want %v", uri, ok)
		}
	}
}
