package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestCronChainValidate(t *testing.T) {
	entry := func(name, schedule string, after ...CronAfter) Cron {
		return Cron{Name: name, Schedule: schedule, Command: []string{"bin/" + name}, After: after}
	}
	check := func(cron []Cron) error {
		a := App{ID: MakeID("shop", "production", "web"), Name: "web", Project: "shop", Environment: "production", Image: "x",
			Services: []Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64, Health: "/"}}, Cron: cron}
		a.Defaults()
		return a.Validate()
	}
	ok := []Cron{entry("import", "0 2 * * *"), entry("aggregate", "", CronAfter{Entry: "import"}),
		entry("report", "0 6 * * *", CronAfter{Entry: "aggregate", On: "always"}, CronAfter{Entry: "import", On: "failure"})}
	if err := check(ok); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		cron []Cron
		want string
	}{
		{"no schedule, no after", []Cron{entry("a", "")}, "schedule: five fields"},
		{"itself", []Cron{entry("a", "0 * * * *", CronAfter{Entry: "a"})}, "after itself"},
		{"unknown", []Cron{entry("a", "", CronAfter{Entry: "b"})}, `no cron entry "b"`},
		{"twice", []Cron{entry("a", "0 * * * *"), entry("b", "", CronAfter{Entry: "a"}, CronAfter{Entry: "a", On: "failure"})}, `"a" twice`},
		{"bad on", []Cron{entry("a", "0 * * * *"), entry("b", "", CronAfter{Entry: "a", On: "done"})}, "on: success, failure or always"},
		{"cycle", []Cron{entry("a", "0 * * * *", CronAfter{Entry: "c"}), entry("b", "", CronAfter{Entry: "a"}), entry("c", "", CronAfter{Entry: "b"})}, "cycle"},
		{"grace without schedule", []Cron{entry("a", "0 * * * *"), {Name: "b", Command: []string{"x"}, Grace: "5m", After: []CronAfter{{Entry: "a"}}}}, "grace needs a schedule"},
	}
	for _, tc := range cases {
		err := check(tc.cron)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	// depth: a path of CronChainDepth entries is fine, one more is not
	path := func(n int) []Cron {
		cron := []Cron{entry("e0", "0 * * * *")}
		for i := 1; i < n; i++ {
			cron = append(cron, entry(fmt.Sprintf("e%d", i), "", CronAfter{Entry: fmt.Sprintf("e%d", i-1)}))
		}
		return cron
	}
	if err := check(path(CronChainDepth)); err != nil {
		t.Fatal(err)
	}
	if err := check(path(CronChainDepth + 1)); err == nil || !strings.Contains(err.Error(), "deep") {
		t.Fatalf("depth: %v", err)
	}
	// size: a fan-out of CronChainMax entries is fine, one more is not
	fan := func(n int) []Cron {
		cron := []Cron{entry("root", "0 * * * *")}
		for i := 1; i < n; i++ {
			cron = append(cron, entry(fmt.Sprintf("f%d", i), "", CronAfter{Entry: "root"}))
		}
		return cron
	}
	if err := check(fan(CronChainMax)); err != nil {
		t.Fatal(err)
	}
	if err := check(fan(CronChainMax + 1)); err == nil || !strings.Contains(err.Error(), "at most 10 entries") {
		t.Fatalf("size: %v", err)
	}
	// on defaults to success
	a := App{Cron: []Cron{entry("a", "0 * * * *"), entry("b", "", CronAfter{Entry: "a"})}}
	a.Defaults()
	if a.Cron[1].After[0].On != CronOnSuccess || a.Cron[1].AfterSpec() != "a:success" {
		t.Fatalf("after %+v", a.Cron[1].After)
	}
	if got := a.Downstream("a"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("downstream %v", got)
	}
}

func TestCronAfterTriggers(t *testing.T) {
	for _, tc := range []struct {
		on, status string
		want       bool
	}{
		{"", "succeeded", true}, {"", "failed", false},
		{"failure", "failed", true}, {"failure", "lost", true}, {"failure", "succeeded", false},
		{"always", "succeeded", true}, {"always", "lost", true}, {"always", "running", false},
	} {
		if got := (CronAfter{Entry: "x", On: tc.on}).Triggers(tc.status); got != tc.want {
			t.Errorf("on %q status %s: %v", tc.on, tc.status, got)
		}
	}
}
