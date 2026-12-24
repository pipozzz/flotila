package app

import (
	"slices"
	"testing"
)

func TestDropDomainSettings(t *testing.T) {
	sv := Service{Name: "web", Port: 8080, Count: 1, Path: "/api", StripPrefix: true, SleepAfter: "30m",
		RedirectFrom: []string{"www.x.com"}, AllowIPs: []string{"10.0.0.0/8"}, SLO: &SLO{Availability: 99.9},
		CORS: &CORS{Origins: []string{"*"}}, RateLimit: &RateLimit{Requests: 10, Per: "1s"},
		Autoscale: &Autoscale{Min: 2, Max: 5, RPS: 50}}
	got := sv.DropDomainSettings()
	want := []string{"path", "sleep_after", "redirect_from", "allow_ips", "slo", "cors", "rate_limit", "autoscale"}
	if !slices.Equal(got, want) {
		t.Fatalf("dropped %v, want %v", got, want)
	}
	if sv.Path != "" || sv.StripPrefix || sv.SLO != nil || sv.CORS != nil || sv.Autoscale != nil || sv.Count != 2 {
		t.Fatalf("left %+v", sv)
	}
	a := &App{ID: "p--e--a", Name: "a", Project: "p", Environment: "e", Image: "x:1", Services: []Service{sv}}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatalf("validate after drop: %v", err)
	}

	// Autoscaling on CPU too keeps the CPU target; a TCP service keeps its allowlist.
	tcp := Service{Name: "ssh", Port: 22, TCPPort: 10001, AllowIPs: []string{"10.0.0.0/8"},
		Autoscale: &Autoscale{Min: 1, Max: 3, CPU: 70, RPS: 5}}
	if got := tcp.DropDomainSettings(); !slices.Equal(got, []string{"autoscale.requests_per_second"}) || len(tcp.AllowIPs) != 1 || tcp.Autoscale.CPU != 70 || tcp.Autoscale.RPS != 0 {
		t.Fatalf("tcp: %v %+v", got, tcp)
	}
	udp := Service{Name: "wg", Port: 51820, UDPPort: 10820, AllowIPs: []string{"10.0.0.0/8"}}
	if got := udp.DropDomainSettings(); len(got) != 0 || len(udp.AllowIPs) != 1 {
		t.Fatalf("udp: %v %+v", got, udp)
	}
	var plain Service
	if got := plain.DropDomainSettings(); len(got) != 0 {
		t.Fatalf("nothing to drop: %v", got)
	}
}

func TestDropSecretFiles(t *testing.T) {
	sv := Service{Files: []File{{Path: "/a", Content: "x"}, {Path: "/b", Content: "s", Secret: true}}}
	orig := sv.Files
	if got := sv.SecretFiles(); !slices.Equal(got, []string{"/b"}) {
		t.Fatalf("secret files %v", got)
	}
	sv.DropSecretFiles()
	if len(sv.Files) != 1 || sv.Files[0].Path != "/a" || len(orig) != 2 || orig[1].Path != "/b" {
		t.Fatalf("files %v, original %v", sv.Files, orig)
	}
	sv.DropSecretFiles()
	only := Service{Files: []File{{Path: "/s", Secret: true}}}
	if only.DropSecretFiles(); only.Files != nil {
		t.Fatalf("files %v", only.Files)
	}
}

func TestEdgePorts(t *testing.T) {
	sv := Service{TCPPort: 10053, UDPPort: 10054}
	if got := sv.EdgePorts(); !sv.Layer4() || !slices.Equal(got, []EdgePort{{"tcp", 10053, "", 0}, {"udp", 10054, "", 0}}) || got[1].Field() != "udp_port" {
		t.Fatalf("edge ports %v", got)
	}
	var web Service
	if web.Layer4() || web.EdgePorts() != nil {
		t.Fatal("a web service has no edge ports")
	}
}
