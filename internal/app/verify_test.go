package app

import (
	"strings"
	"testing"
	"time"
)

func TestVerifyValidate(t *testing.T) {
	ok := Service{Name: "web", Port: 80}
	for _, c := range []struct {
		sv   Service
		want string
	}{
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/healthz"}}, ""},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", Status: 204, Body: "ok", For: "2m", Every: "5s", Failures: 2, OnFailure: "notify"}}, ""},
		{Service{Name: "worker", Verify: &Verify{Path: "/"}}, "needs a port"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "healthz"}}, "path must start"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", Status: 42}}, "HTTP status"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", For: "5s"}}, "for: a duration"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", Every: "1h"}}, "every: a duration"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", For: "10s", Every: "30s"}}, "every must not be longer"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", Failures: 21}}, "failures"},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", OnFailure: "pray"}}, "on_failure"},
		{Service{Name: "worker", Verify: &Verify{Alerts: &VerifyAlerts{}}}, ""},
		{Service{Name: "web", Port: 80, Verify: &Verify{Path: "/", Alerts: &VerifyAlerts{Window: "30m", Kinds: []string{"crash_loop", "my-rule"}, Action: "notify"}}}, ""},
		{Service{Name: "web", Port: 80, Verify: &Verify{}}, "path must start"},
		{Service{Name: "worker", Verify: &Verify{Failures: 2, Alerts: &VerifyAlerts{}}}, "need a path"},
		{Service{Name: "worker", Verify: &Verify{Alerts: &VerifyAlerts{Window: "30s"}}}, "window: a duration"},
		{Service{Name: "worker", Verify: &Verify{Alerts: &VerifyAlerts{Window: "3h"}}}, "window: a duration"},
		{Service{Name: "worker", Verify: &Verify{Alerts: &VerifyAlerts{Kinds: []string{"a b"}}}}, "not an alert kind"},
		{Service{Name: "worker", Verify: &Verify{Alerts: &VerifyAlerts{Action: "pray"}}}, "action"},
		{Service{Name: "worker", Verify: &Verify{OnFailure: "notify", Alerts: &VerifyAlerts{}}}, "alerts.action"},
		{ok, ""},
	} {
		errs := c.sv.validateVerify("")
		got := ""
		if len(errs) > 0 {
			got = errs[0].Error()
		}
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.sv.Verify, got, c.want)
		}
	}
}

func TestVerifyAccepts(t *testing.T) {
	v := &Verify{Path: "/"}
	if v.Accepts(200, nil) != nil || v.Accepts(302, nil) != nil || v.Accepts(500, nil) == nil || v.Accepts(404, nil) == nil {
		t.Fatal("default: 2xx and 3xx pass")
	}
	v = &Verify{Path: "/", Status: 204, Body: "ready"}
	if v.Accepts(200, []byte("ready")) == nil || v.Accepts(204, []byte("not yet")) == nil || v.Accepts(204, []byte("all ready")) != nil {
		t.Fatal("status and body")
	}
	if v.Window() != time.Minute || v.Interval() != 10*time.Second || v.MaxFailures() != 3 || !v.RollsBack() {
		t.Fatal("defaults")
	}
}

func TestVerifyAlertsDefaults(t *testing.T) {
	va := &VerifyAlerts{}
	if va.Watch() != 10*time.Minute || !va.RollsBack() || !va.Matches("error_rate", "error_rate") || va.Matches("memory_high", "memory_high") {
		t.Fatalf("defaults: %v %v", va.Watch(), va.Watches())
	}
	va = &VerifyAlerts{Window: "1h", Kinds: []string{"slow-checkout"}, Action: "notify"}
	if va.Watch() != time.Hour || va.RollsBack() || !va.Matches("latency_high", "slow-checkout") || va.Matches("latency_high", "latency_high") {
		t.Fatal("custom")
	}
	if (&Verify{Alerts: va}).Requests() || !(&Verify{Path: "/"}).Requests() {
		t.Fatal("requests")
	}
}
