package app

import "testing"

func TestRateLimit(t *testing.T) {
	web := func(rl *RateLimit) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, RateLimit: rl}
	}
	ok := web(&RateLimit{Requests: 100, Per: " 60s ", Paths: []string{" /api/* ", "/login", "*.php"}})
	ok.normalizeEdge()
	if errs := ok.validateRateLimit(""); len(errs) > 0 || ok.RateLimit.Per != "1m" || ok.RateLimit.Paths[0] != "/api/*" {
		t.Fatalf("%v %+v", errs, ok.RateLimit)
	}
	for name, sv := range map[string]Service{
		"no domain":   {Name: "w", Port: 80, RateLimit: &RateLimit{Requests: 1, Per: "1s"}},
		"worker":      {Name: "w", RateLimit: &RateLimit{Requests: 1, Per: "1s"}},
		"zero":        web(&RateLimit{Requests: 0, Per: "1m"}),
		"short":       web(&RateLimit{Requests: 5, Per: "500ms"}),
		"long":        web(&RateLimit{Requests: 5, Per: "48h"}),
		"bad per":     web(&RateLimit{Requests: 5, Per: "a minute"}),
		"brace":       web(&RateLimit{Requests: 5, Per: "1m", Paths: []string{"/{env.X}"}}),
		"space":       web(&RateLimit{Requests: 5, Per: "1m", Paths: []string{"/a b"}}),
		"middle star": web(&RateLimit{Requests: 5, Per: "1m", Paths: []string{"/a/*/b"}}),
		"relative":    web(&RateLimit{Requests: 5, Per: "1m", Paths: []string{"api"}}),
	} {
		if errs := sv.validateRateLimit(""); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
