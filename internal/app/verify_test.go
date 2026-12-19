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
