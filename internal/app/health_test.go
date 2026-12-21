package app

import (
	"strings"
	"testing"
)

func TestHealthValidate(t *testing.T) {
	cmd := []string{"/bin/sh", "-c", "test -f /tmp/ok"}
	for _, c := range []struct {
		sv   Service
		want string
	}{
		{Service{Name: "web", Port: 80, Health: "/"}, ""},
		{Service{Name: "web", Port: 80, Health: "up"}, "health_path must start"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Path: "/up", Headers: map[string]string{"X-A": "b"}, Host: "a.example", Interval: "5s", Timeout: "2s", Failures: 3, Grace: "1m"}}, ""},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "udp"}}, "type"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Path: "up"}}, "path must start"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Path: "/", Headers: map[string]string{"Host": "x"}}}, "Host is set with host"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Path: "/", Headers: map[string]string{"X-A": "a\nb"}}}, "single line"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Path: "/"}}, "belong to an http check"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "grpc", GRPCService: "a.B"}}, ""},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "grpc", GRPCService: "a b"}}, "grpc_service"},
		{Service{Name: "worker", Check: &HealthCheck{Type: "tcp"}}, "needs the service's port"},
		{Service{Name: "worker", Check: &HealthCheck{Type: "command", Command: cmd}}, ""},
		{Service{Name: "worker", Check: &HealthCheck{Type: "command"}}, "command: what to run"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Command: cmd}}, "belongs to a command check"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Interval: "1s"}}, "interval"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Timeout: "2m"}}, "timeout: a duration"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Interval: "5s", Timeout: "5s"}}, "shorter than the interval"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Failures: 21}}, "failures"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Grace: "10s"}}, "set failures too"},
		{Service{Name: "web", Port: 80, Check: &HealthCheck{Type: "tcp", Failures: 1, Grace: "1h"}}, "grace: a duration"},
	} {
		errs := c.sv.validateHealth("")
		got := ""
		if len(errs) > 0 {
			got = errs[0].Error()
		}
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.sv.Check, got, c.want)
		}
	}
}

func TestHealthNormalize(t *testing.T) {
	a := &App{Services: []Service{
		{Name: "web", Port: 80, Check: &HealthCheck{Type: "http"}},
		{Name: "b", Port: 80, Health: "/old", Check: &HealthCheck{Path: "/new"}},
		{Name: "c", Port: 80, Health: "/old", Check: &HealthCheck{Type: "tcp"}},
		{Name: "d", Port: 80},
		{Name: "e"},
	}}
	a.Defaults()
	s := a.Services
	if s[0].Check.Type != "" || s[0].Check.Path != "/" || s[0].Health != "/" {
		t.Fatalf("web %+v %+v", s[0], s[0].Check)
	}
	if s[1].Health != "/new" || s[1].Check.Path != "/new" {
		t.Fatal("health.path wins over health_path")
	}
	if s[2].Health != "" {
		t.Fatal("health_path cleared for tcp")
	}
	kinds := []string{"http", "http", "tcp", "http", ""}
	for i, sv := range s {
		if sv.CheckKind() != kinds[i] {
			t.Errorf("%s: kind %q", sv.Name, sv.CheckKind())
		}
	}
	if (&HealthCheck{Grace: "0s", Failures: 1}).GracePeriod() != 0 {
		t.Fatal("grace 0s is no grace")
	}
}
