package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestGeoMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Geo: &app.Geo{Allow: []string{"DE", "AT"}}}
	if m := edgeMeta(&sv); len(m) != 1 || m["flotila_geo"] != "allow DE AT" {
		t.Fatalf("meta %v", m)
	}
	sv.Geo = &app.Geo{Deny: []string{"XX", "RU"}} // invalid codes never reach the edge
	if m := edgeMeta(&sv); m["flotila_geo"] != "deny RU" {
		t.Fatalf("meta %v", m)
	}
}

// TestGeoTemplate renders the edge template (edgetmpl_test.go): the
// country matcher inside the service's route after the IP allowlist,
// only while the task has the database (meta flotila_geo); without it an
// allow list refuses everyone and a deny list no one.
func TestGeoTemplate(t *testing.T) {
	cat := &edgeCatalog{}
	shop := pathApp(t, "shop", app.Service{Name: "web", Domains: []string{"shop.example.com"}, AllowIPs: []string{"10.0.0.0/8"},
		Geo: &app.Geo{Allow: []string{"DE", "AT"}}})
	blog := pathApp(t, "blog", app.Service{Name: "web", Domains: []string{"blog.example.com"}, Geo: &app.Geo{Deny: []string{"RU"}}})
	edgeInsts(t, cat, shop, "10.0.0.1")
	edgeInsts(t, cat, blog, "10.0.0.2")

	edgeTestEnv["NOMAD_META_flotila_geo"] = "1"
	t.Cleanup(func() { delete(edgeTestEnv, "NOMAD_META_flotila_geo") })
	out := renderEdge(t, cat, nil)
	site := edgeSite(t, out, "shop.example.com")
	matcher := "@flotila_geo0 {\n" +
		"        not {\n" +
		"          maxmind_geolocation {\n" +
		"            db_path /local/geo/country.mmdb\n" +
		"            allow_countries AT DE\n" +
		"          }\n" +
		"        }\n" +
		"      }\n" +
		"      respond @flotila_geo0 \"forbidden\" 403"
	ia, ig, ip := strings.Index(site, "@flotila_denied0"), strings.Index(site, matcher), strings.Index(site, "reverse_proxy")
	if ia < 0 || ig < ia || ip < ig {
		t.Fatalf("allowlist, countries, proxy (%d %d %d):\n%s", ia, ig, ip, site)
	}
	if b := edgeSite(t, out, "blog.example.com"); !strings.Contains(b, "deny_countries RU") {
		t.Errorf("blog:\n%s", b)
	}

	delete(edgeTestEnv, "NOMAD_META_flotila_geo")
	out = renderEdge(t, cat, nil)
	if strings.Contains(out, "maxmind_geolocation") {
		t.Fatalf("matcher without the database:\n%s", out)
	}
	if s := edgeSite(t, out, "shop.example.com"); !strings.Contains(s, "      respond \"forbidden\" 403") {
		t.Errorf("allow list without the database must refuse:\n%s", s)
	}
	if b := edgeSite(t, out, "blog.example.com"); strings.Contains(b, "forbidden") {
		t.Errorf("deny list without the database must serve:\n%s", b)
	}

	// Bad meta (not from the control plane) never reaches the Caddyfile.
	edgeTestEnv["NOMAD_META_flotila_geo"] = "1"
	cat.svcs[shop.ConsulName("web")][0].ServiceMeta["flotila_geo"] = "allow DE }"
	out = renderEdge(t, cat, nil)
	if s := edgeSite(t, out, "shop.example.com"); strings.Contains(s, "maxmind") || !strings.Contains(s, "respond \"forbidden\" 403") {
		t.Errorf("bad meta:\n%s", s)
	}
}
