package server

import (
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/crypto/bcrypt"
)

// An environment copy leaves out the source's domains, so the settings
// that need one must go too (or the copy's PUT is refused); a preview
// gets its own domain and keeps them, but not another app's names.
func TestCopyServicesDomainSettings(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("secret-pass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	src := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "x:1",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Domains: []string{"shop.example.com"}, Path: "/shop", StripPrefix: true,
				RedirectFrom: []string{"www.shop.example.com"}, SLO: &app.SLO{Availability: 99.9},
				CORS:      &app.CORS{Origins: []string{"https://example.com"}},
				RateLimit: &app.RateLimit{Requests: 10, Per: "1s"}, WAF: &app.WAF{Mode: "detect"},
				Headers: &app.Headers{Set: map[string]string{"X-A": "1"}}, BasicAuth: []app.BasicAuth{{User: "u", PasswordHash: string(hash)}},
				AllowIPs: []string{"10.0.0.0/8"}, SleepAfter: "30m",
				Autoscale: &app.Autoscale{Min: 1, Max: 3, RPS: 20}},
			{Name: "worker"},
		}}
	valid := func(svcs []app.Service) {
		t.Helper()
		c := *src
		c.ID, c.Environment, c.Services = "shop--copy--web", "copy", svcs
		c.Defaults()
		if err := c.Validate(); err != nil {
			t.Fatalf("copy refused: %v", err)
		}
	}

	svcs, dropped := copyServices(src, copyOpts{})
	valid(svcs)
	web := svcs[0]
	if web.Domains != nil || web.CORS != nil || web.RateLimit != nil || web.SLO != nil || web.WAF != nil || web.Autoscale != nil {
		t.Fatalf("web %+v", web)
	}
	for _, d := range []string{"service web: path", "service web: redirect_from", "service web: cors", "service web: rate_limit",
		"service web: slo", "service web: waf", "service web: headers", "service web: basic_auth", "service web: allow_ips",
		"service web: sleep_after", "service web: autoscale"} {
		if !slices.Contains(dropped, d) {
			t.Fatalf("dropped %q lacks %q", dropped, d)
		}
	}
	if src.Services[0].CORS == nil || src.Services[0].Path != "/shop" || len(src.Services[0].Domains) != 1 {
		t.Fatal("the source changed")
	}

	// A preview's own domain keeps what needs one.
	svcs, dropped = copyServices(src, copyOpts{Domains: func(a, s string) []string { return []string{"pr-1-" + a + "-" + s + ".preview.example.com"} }})
	valid(svcs)
	web = svcs[0]
	if len(web.Domains) != 1 || web.CORS == nil || web.RateLimit == nil || web.SLO == nil || web.WAF == nil || web.Autoscale == nil || web.SleepAfter != "30m" {
		t.Fatalf("preview web %+v", web)
	}
	if !slices.Equal(dropped, []string{"service web: path", "service web: redirect_from"}) || web.RedirectFrom != nil || web.Path != "" {
		t.Fatalf("preview dropped %v", dropped)
	}
}

// TestEnvCopyAutoDomains: with an apps domain a copy's web service that
// had a domain gets an automatic one and keeps what needs a domain.
func TestEnvCopyAutoDomains(t *testing.T) {
	src := &app.App{ID: "shop--prod--web", Name: "web", Services: []app.Service{
		{Name: "web", Port: 80, Count: 1, Domains: []string{"shop.example.com", "www.example.com"}, SleepAfter: "30m"},
		{Name: "api", Port: 81, Count: 1},
		{Name: "worker", Count: 1},
	}}
	svcs, dropped := copyServices(src, copyOpts{AutoDomains: true})
	if !slices.Equal(svcs[0].Domains, []string{app.AutoDomain}) || svcs[0].SleepAfter != "30m" || len(dropped) != 0 {
		t.Fatalf("web %+v dropped %v", svcs[0], dropped)
	}
	if svcs[1].Domains != nil || svcs[2].Domains != nil || len(src.Services[0].Domains) != 2 {
		t.Fatalf("others %+v, source %+v", svcs[1:], src.Services[0])
	}
}
