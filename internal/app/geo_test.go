package app

import "testing"

func TestGeo(t *testing.T) {
	web := func(g *Geo) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Geo: g}
	}
	ok := web(&Geo{Allow: []string{" de", "AT", "de"}})
	ok.normalizeEdge()
	if errs := ok.validateGeo(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := ok.Geo.Edge(); got != "allow AT DE" {
		t.Fatalf("edge %q", got)
	}
	empty := web(&Geo{Allow: []string{" "}})
	if empty.normalizeEdge(); empty.Geo != nil || (*Geo)(nil).Edge() != "" {
		t.Fatalf("empty %+v", empty.Geo)
	}
	for name, sv := range map[string]Service{
		"both":      web(&Geo{Allow: []string{"DE"}, Deny: []string{"RU"}}),
		"unknown":   web(&Geo{Deny: []string{"XX"}}),
		"continent": web(&Geo{Allow: []string{"EU"}}),
		"inject":    web(&Geo{Allow: []string{"DE }"}}),
		"no domain": {Name: "w", Port: 80, Geo: &Geo{Deny: []string{"RU"}}},
		"tcp":       {Name: "w", Port: 22, TCPPort: 10022, Domains: []string{"a.example.com"}, Geo: &Geo{Deny: []string{"RU"}}},
	} {
		sv.normalizeEdge()
		if errs := sv.validateGeo(""); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	a := &App{Services: []Service{web(&Geo{Deny: []string{"RU"}})}}
	old := &App{Services: []Service{web(&Geo{Deny: []string{"RU"}})}}
	if GeoChanged(a, old) || !GeoChanged(a, nil) {
		t.Error("GeoChanged")
	}
	old.Services[0].Geo = nil
	if !GeoChanged(a, old) || GeoChanged(old, a) {
		t.Error("GeoChanged: added / removed")
	}
}
