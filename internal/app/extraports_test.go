package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEdgePortNumJSON(t *testing.T) {
	var sv Service
	if err := json.Unmarshal([]byte(`{"name":"web","tcp_port":"auto","udp_port":"10002","extra_ports":[{"name":"smtp","port":1025,"tcp_port":"AUTO"}]}`), &sv); err != nil {
		t.Fatal(err)
	}
	if sv.TCPPort != AutoPort || sv.UDPPort != 10002 || sv.ExtraPorts[0].TCPPort != AutoPort || sv.ExtraPorts[0].UDPPort != 0 {
		t.Fatalf("%+v", sv)
	}
	b, _ := json.Marshal(sv)
	if !strings.Contains(string(b), `"tcp_port":"auto","udp_port":10002`) || strings.Contains(string(b), `"udp_port":0`) {
		t.Fatalf("%s", b)
	}
	if err := json.Unmarshal([]byte(`{"tcp_port":"many"}`), &sv); err == nil {
		t.Fatal("many accepted")
	}
	a := &App{Services: []Service{sv}}
	if !a.HasAutoPort() {
		t.Fatal("no auto port")
	}
	if got := sv.EdgePorts(); len(got) != 1 || got[0].Port != 10002 {
		t.Fatalf("auto ports listed: %v", got)
	}
}

func TestExtraPortsValidate(t *testing.T) {
	ok := Service{Name: "web", Port: 8080, ExtraPorts: []ExtraPort{
		{Name: "smtp", Port: 1025, TCPPort: 10025},
		{Name: "rtmp", Port: 1935, TCPPort: AutoPort, UDPPort: 10026},
	}}
	if errs := ok.validateExtraPorts(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, c := range []struct {
		sv   Service
		want string
	}{
		{Service{Port: 0, ExtraPorts: []ExtraPort{{Name: "a", Port: 1}}}, "need the service's port"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "A_b", Port: 1}}}, "extra port name"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "a", Port: 1}, {Name: "a", Port: 2}}}, "twice"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "a", Port: 80}}}, "the service's port or another"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "a", Port: 70000}}}, "1-65535"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "a", Port: 1, TCPPort: 80}}}, "tcp_port must be"},
		{Service{Port: 80, ExtraPorts: []ExtraPort{{Name: "a", Port: 1, TCPPort: 10001, UDPPort: 10001}}}, "must differ"},
	} {
		errs := c.sv.validateExtraPorts("")
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.sv.ExtraPorts, errs, c.want)
		}
	}
	// Edge ports are unique in the app, extra ones included.
	a := App{ID: "p--e--a", Project: "p", Environment: "e", Name: "a", Image: "x", Services: []Service{
		{Name: "web", Port: 80, TCPPort: 10001, ExtraPorts: []ExtraPort{{Name: "b", Port: 81, TCPPort: 10001}}},
	}}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "10001 twice") {
		t.Fatalf("duplicate edge port: %v", err)
	}
	if got := a.ExtraConsulName("web", "smtp"); got != "p--e--a-web--smtp" {
		t.Fatal(got)
	}
	if s, p := SplitExtraRef("web--smtp"); s != "web" || p != "smtp" {
		t.Fatal(s, p)
	}
}

func TestOldEdgePort(t *testing.T) {
	old := &App{Services: []Service{{Name: "web", TCPPort: 10005, ExtraPorts: []ExtraPort{{Name: "smtp", UDPPort: 10007}}}}}
	sv := Service{Name: "web", ExtraPorts: []ExtraPort{{Name: "smtp"}}}
	got := map[string]int{}
	for _, s := range sv.EdgePortSlots() {
		got[s.Field()] = OldEdgePort(old, "web", s)
	}
	if got["tcp_port"] != 10005 || got["udp_port"] != 0 || got["extra port smtp: udp_port"] != 10007 {
		t.Fatal(got)
	}
}
