package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestDailyOrMore(t *testing.T) {
	for s, want := range map[string]bool{"0 3 * * *": true, "@daily": true, "*/30 * * * *": true, "0 0 3 * * *": true,
		"0 3 * * 0": false, "@weekly": false, "0 3 1 * *": false} {
		if got := dailyOrMore(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
}

func TestRecordHealth(t *testing.T) {
	st := &store.HealthState{Statuses: map[string]string{}, Notified: map[string]time.Time{}}
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	rep := &healthReport{Checks: []healthCheck{{ID: "raft", Status: "fail", Finding: "x"}, {ID: "disk", Status: "warn"}}}
	recordHealth(st, rep, t0)
	if len(st.Failures) != 1 || st.Failures[0].Check != "raft" {
		t.Fatalf("first run: %+v", st.Failures)
	}
	recordHealth(st, rep, t0.Add(time.Hour)) // still failing: no new report
	if len(st.Failures) != 1 {
		t.Fatalf("still failing reported again: %+v", st.Failures)
	}
	rep.Checks[0].Status = "ok"
	recordHealth(st, rep, t0.Add(2*time.Hour))
	rep.Checks[0].Status = "fail"
	recordHealth(st, rep, t0.Add(3*time.Hour)) // flapped within a day
	if len(st.Failures) != 1 {
		t.Fatalf("flap within a day reported: %+v", st.Failures)
	}
	rep.Checks[0].Status = "ok"
	recordHealth(st, rep, t0.Add(30*time.Hour))
	rep.Checks[0].Status = "fail"
	recordHealth(st, rep, t0.Add(31*time.Hour))
	if len(st.Failures) != 2 {
		t.Fatalf("a day later not reported: %+v", st.Failures)
	}
}

func TestCheckVersionsAndNodes(t *testing.T) {
	cl := clusterView{
		Servers: []clusterServer{{Name: "a", Version: "1.11.1"}},
		Nodes: []clusterNode{{Name: "a", Status: "ready", DockerOK: true, Nomad: "1.11.1", Consul: "1.21.0"},
			{Name: "b", Status: "ready", DockerOK: true, Nomad: "1.11.0", Consul: "1.21.0"},
			{Name: "c", Status: "down", Nomad: "1.10.0"}},
	}
	if c := checkVersions(cl, nil); c.Status != "warn" {
		t.Fatalf("skew not found: %+v", c)
	}
	if c := checkNodes(cl, nil); c.Status != "warn" || len(c.Items) != 1 || c.Items[0] != "c" {
		t.Fatalf("down node: %+v", c)
	}
	cl.Nodes[1].DockerOK = false
	if c := checkNodes(cl, nil); c.Status != "fail" {
		t.Fatalf("docker: %+v", c)
	}
	cl.Nodes = cl.Nodes[:1]
	if c := checkVersions(cl, nil); c.Status != "ok" || c.Finding != "Nomad 1.11.1 (2), Consul 1.21.0 (1)" {
		t.Fatalf("same versions: %+v", c)
	}
}

func TestStagingIssuer(t *testing.T) {
	for issuer, want := range map[string]bool{
		"(STAGING) Counterfeit Cashew R10": true,
		"(STAGING) Pretend Pear X1":        true,
		"R11":                              false,
		"Caddy Local Authority - ECC Intermediate": false,
		"": false,
	} {
		if got := stagingIssuer(issuer); got != want {
			t.Errorf("stagingIssuer(%q) = %v", issuer, got)
		}
	}
}
