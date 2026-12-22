package render

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestUDPService(t *testing.T) {
	a := edgeApp(app.Service{UDPPort: 10053, AllowIPs: []string{"10.0.0.0/8"}})
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	if a.Services[0].Health != "" {
		t.Fatalf("health %q", a.Services[0].Health)
	}
	s := AppJob(a).TaskGroups[0].Services[0]
	if !slices.Contains(s.Tags, "flotila.udp=10053") || slices.ContainsFunc(s.Tags, func(t string) bool {
		return strings.HasPrefix(t, DomainTag) || strings.HasPrefix(t, TCPTag)
	}) {
		t.Fatalf("tags %v", s.Tags)
	}
	// Nomad cannot check UDP: no check unless the service has its own.
	if len(s.Checks) != 0 {
		t.Fatalf("checks %+v", s.Checks)
	}
	if s.Meta["flotila_allow"] != "10.0.0.0/8" {
		t.Fatalf("meta %v", s.Meta)
	}

	// TCP and UDP together: the TCP check.
	b := edgeApp(app.Service{TCPPort: 10053, UDPPort: 10054})
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	s = AppJob(b).TaskGroups[0].Services[0]
	if !slices.Contains(s.Tags, "flotila.tcp=10053") || !slices.Contains(s.Tags, "flotila.udp=10054") || len(s.Checks) != 1 || s.Checks[0].Type != "tcp" {
		t.Fatalf("tags %v checks %+v", s.Tags, s.Checks)
	}

	// Its own check wins.
	c := edgeApp(app.Service{UDPPort: 10053, Check: &app.HealthCheck{Type: app.CheckCommand, Command: []string{"true"}}})
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if s = AppJob(c).TaskGroups[0].Services[0]; len(s.Checks) != 1 || s.Checks[0].Type != "script" {
		t.Fatalf("checks %+v", s.Checks)
	}
}

func TestUDPServiceInvalid(t *testing.T) {
	for name, sv := range map[string]app.Service{
		"below range":    {UDPPort: 9999},
		"above range":    {UDPPort: 11000},
		"same as tcp":    {UDPPort: 10022, TCPPort: 10022},
		"with domain":    {UDPPort: 10022, Domains: []string{"dns.example.com"}},
		"with redirect":  {UDPPort: 10022, RedirectFrom: []string{"a.example.com"}},
		"with auth":      {UDPPort: 10022, BasicAuth: []app.BasicAuth{{User: "u", PasswordHash: "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"}}},
		"rps autoscaled": {UDPPort: 10022, Autoscale: &app.Autoscale{Min: 1, Max: 2, RPS: 10}},
	} {
		if err := edgeApp(sv).Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// One edge port per service: another service's tcp_port is taken.
	a := edgeApp(app.Service{TCPPort: 10022})
	w := a.Services[0]
	w.Name, w.TCPPort, w.UDPPort = "other", 0, 10022
	a.Services = append(a.Services, w)
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "udp_port 10022 twice") {
		t.Fatalf("duplicate port: %v", err)
	}
	b := edgeApp(app.Service{UDPPort: 10022})
	b.Services[0].Port = 0
	if err := b.Validate(); err == nil {
		t.Fatal("worker with udp_port: no error")
	}
}

// TestLayer4Template renders the edge template (edgetmpl_test.go) with a
// TCP, a UDP and a TCP+UDP service: caddy-l4 listeners "udp/:<port>" with
// "udp/" upstreams, the allowlist on both.
func TestLayer4Template(t *testing.T) {
	cat := &edgeCatalog{}
	git := pathApp(t, "git", app.Service{Name: "ssh", TCPPort: 10022})
	dns := pathApp(t, "dns", app.Service{Name: "dns", TCPPort: 10053, UDPPort: 10054, AllowIPs: []string{"10.0.0.0/8"}})
	wg := pathApp(t, "wg", app.Service{Name: "wg", UDPPort: 10820})
	edgeInsts(t, cat, git, "10.0.0.1")
	edgeInsts(t, cat, dns, "10.0.0.2")
	edgeInsts(t, cat, wg, "10.0.0.3")
	// A second WireGuard instance, and a failing one left out.
	n := cat.svcs[wg.ConsulName("wg")][0]
	n.Address = "10.0.0.4"
	f := n
	f.Address, f.Status = "10.0.0.5", "critical"
	cat.svcs[wg.ConsulName("wg")] = append(cat.svcs[wg.ConsulName("wg")], n, f)
	// A later app claiming the same UDP port: the first one keeps it.
	dup := pathApp(t, "dup", app.Service{Name: "wg", UDPPort: 10820})
	edgeInsts(t, cat, dup, "10.0.0.6")

	out := renderEdge(t, cat, nil)
	_, l4, ok := strings.Cut(out, "  layer4 {\n")
	if !ok {
		t.Fatalf("no layer4:\n%s", out)
	}
	l4, _, _ = strings.Cut(l4, "\n  }\n")
	for _, want := range []string{
		"    :10022 {\n      route {\n        proxy 10.0.0.1:20000 \n",
		"    :10053 {\n      @flotila_allowed remote_ip 10.0.0.0/8\n      route @flotila_allowed {\n        proxy 10.0.0.2:20000 \n",
		"    udp/:10054 {\n      @flotila_allowed remote_ip 10.0.0.0/8\n      route @flotila_allowed {\n        proxy udp/10.0.0.2:20000 \n",
		"    udp/:10820 {\n      route {\n        proxy udp/10.0.0.3:20000 udp/10.0.0.4:20000 \n",
	} {
		if !strings.Contains(l4, want) {
			t.Errorf("missing %q in:\n%s", want, l4)
		}
	}
	if strings.Count(l4, "udp/:10820 {") != 1 || strings.Contains(l4, "10.0.0.6") || strings.Contains(l4, "10.0.0.5") {
		t.Errorf("duplicate port or failing instance:\n%s", l4)
	}

	// No TCP or UDP service: no layer4 block (older images lack caddy-l4).
	t.Run("none", func(t *testing.T) {
		web := pathApp(t, "web", app.Service{Name: "web", Domains: []string{"shop.example.com"}})
		cat := &edgeCatalog{}
		edgeInsts(t, cat, web, "10.0.0.1")
		if out := renderEdge(t, cat, nil); strings.Contains(out, "layer4") {
			t.Errorf("layer4 without a service:\n%s", out)
		}
	})
}
