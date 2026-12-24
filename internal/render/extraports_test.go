package render

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestExtraPorts(t *testing.T) {
	a := pathApp(t, "cast", app.Service{Name: "web", Domains: []string{"cast.example.com"}, AllowIPs: []string{"10.0.0.0/8"},
		ExtraPorts: []app.ExtraPort{{Name: "rtmp", Port: 1935, TCPPort: 10935}, {Name: "smtp-in", Port: 1025}}})
	tg := AppJob(a).TaskGroups[0]
	ports := tg.Networks[0].DynamicPorts
	if len(ports) != 3 || ports[1].Label != "x_rtmp" || ports[1].To != 1935 || ports[2].Label != "x_smtp_in" || ports[2].To != 1025 {
		t.Fatalf("ports %+v", ports)
	}
	if got := tg.Tasks[len(tg.Tasks)-1].Config["ports"]; !slices.Equal(got.([]string), []string{"http", "x_rtmp", "x_smtp_in"}) {
		t.Fatalf("task ports %v", got)
	}
	if len(tg.Services) != 3 {
		t.Fatalf("services %d", len(tg.Services))
	}
	rtmp, smtp := tg.Services[1], tg.Services[2]
	if rtmp.Name != "shop--prod--cast-web--rtmp" || rtmp.PortLabel != "x_rtmp" || len(rtmp.Checks) != 0 ||
		!slices.Contains(rtmp.Tags, Tag) || !slices.Contains(rtmp.Tags, "flotila.tcp=10935") || rtmp.Meta["flotila_allow"] != "10.0.0.0/8" {
		t.Fatalf("rtmp %+v", rtmp)
	}
	if smtp.Name != "shop--prod--cast-web--smtp-in" || slices.Contains(smtp.Tags, Tag) || smtp.Meta != nil {
		t.Fatalf("smtp %+v", smtp)
	}
	// The main service keeps its domain and check.
	if m := tg.Services[0]; !slices.Contains(m.Tags, DomainTag+"cast.example.com") || len(m.Checks) != 1 {
		t.Fatalf("main %+v", m)
	}

	// The edge listens on the extra port's tcp_port next to the site.
	cat := &edgeCatalog{}
	edgeInsts(t, cat, a, "10.0.0.1")
	out := renderEdge(t, cat, nil)
	_, l4, ok := strings.Cut(out, "  layer4 {\n")
	if !ok {
		t.Fatalf("no layer4:\n%s", out)
	}
	if want := "    :10935 {\n      @flotila_allowed remote_ip 10.0.0.0/8\n      route @flotila_allowed {\n        proxy 10.0.0.1:20000 \n"; !strings.Contains(l4, want) {
		t.Errorf("missing %q in:\n%s", want, l4)
	}
	if !strings.Contains(out, "cast.example.com") {
		t.Errorf("no site:\n%s", out)
	}
}
