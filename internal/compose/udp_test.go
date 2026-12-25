package compose

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestUDPPorts(t *testing.T) {
	pf, warnings, err := Convert([]byte(`services:
  dns:
    image: example/dns
    ports: ["53:53/udp", "53:53/tcp", {target: 8053, protocol: udp, published: 8053}]
  web:
    image: example/web
    ports: ["8080:80", "443:443/udp", "7359:7359/udp"]
    expose: ["9999/udp"]
`), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	svc := func(name string) app.Service {
		var out []app.Service
		b, _ := json.Marshal(pf.Environments["production"].Apps[name]["services"])
		if err := json.Unmarshal(b, &out); err != nil || len(out) != 1 {
			t.Fatalf("%s: %s %v", name, b, err)
		}
		return out[0]
	}
	dns := svc("dns")
	if dns.Port != 53 || dns.UDPPort != app.AutoPort || len(dns.ExtraPorts) != 1 || dns.ExtraPorts[0].Name != "port-8053-udp" || dns.ExtraPorts[0].UDPPort != app.AutoPort {
		t.Errorf("dns: %+v", dns)
	}
	web := svc("web")
	if web.Port != 80 || web.UDPPort != 0 || len(web.ExtraPorts) != 2 {
		t.Fatalf("web: %+v", web)
	}
	if ep := web.ExtraPorts[0]; ep.Name != "port-7359-udp" || ep.UDPPort != app.AutoPort {
		t.Errorf("published udp: %+v", ep)
	}
	if ep := web.ExtraPorts[1]; ep.Name != "port-9999-udp" || ep.UDPPort != 0 {
		t.Errorf("exposed udp stays inside the cluster: %+v", ep)
	}
	all := strings.Join(warnings, "\n")
	for _, w := range []string{"HTTP/3 is the edge's", "UDP ports 53, 8053 published", "UDP ports 7359 published"} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in:\n%s", w, all)
		}
	}
	if strings.Contains(all, "routes HTTP only") {
		t.Errorf("old warning:\n%s", all)
	}
}
