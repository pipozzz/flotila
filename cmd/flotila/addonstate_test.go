package main

import "testing"

func TestAddonState(t *testing.T) {
	for _, c := range []struct {
		status        string
		running, want int
		out           string
	}{{"running", 1, 1, "running"}, {"running", 0, 1, "down"}, {"running", 1, 2, "degraded"}, {"pending", 0, 1, "pending"}, {"dead", 0, 1, "dead"}} {
		if got := addonState(c.status, c.running, c.want); got != c.out {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestFnum(t *testing.T) {
	for f, want := range map[float64]string{0: "0", 25.62: "25.62", 0.065474605: "0.065", 0.0000123: "1.2e-05", 500: "500"} {
		if got := fnum(f); got != want {
			t.Errorf("%v: %s, want %s", f, got, want)
		}
	}
}
