package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCurrentKeys(t *testing.T) {
	out := "repository 1234 opened\n" +
		"flotila: the new key is there already\n" +
		`flotila: old [{"current":true,"id":"aaaa1111","userName":"root","hostName":"x","created":"2026-01-01 10:00:00"},{"current":false,"id":"bbbb2222","userName":"flotila","hostName":"flotila","created":"2026-12-22 10:00:00"}]` + "\n" +
		`flotila: new [{"current":false,"id":"aaaa1111","userName":"root"},{"current":true,"id":"bbbb2222","userName":"flotila"}]` + "\n"
	old, cur := currentKeys(out)
	if old != "aaaa1111" || cur != "bbbb2222" {
		t.Fatalf("keys %q %q", old, cur)
	}
	if old, cur := currentKeys("flotila: old \nflotila: new []\n"); old != "" || cur != "" {
		t.Fatalf("empty lists: %q %q", old, cur)
	}
}

func TestCheckSettings(t *testing.T) {
	on, sched, pct := checkSettings(store.RepoCheckSettings{})
	if !on || sched != render.DefaultRepoCheckSchedule || pct != render.DefaultRepoCheckPercent {
		t.Fatalf("defaults %v %q %d", on, sched, pct)
	}
	zero := 0
	on, sched, pct = checkSettings(store.RepoCheckSettings{Disabled: true, Schedule: "0 2 * * *", ReadDataPercent: &zero})
	if on || sched != "0 2 * * *" || pct != 0 {
		t.Fatalf("set %v %q %d", on, sched, pct)
	}
}

func TestValidCheckSchedule(t *testing.T) {
	for _, ok := range []string{"0 4 * * 0", "@weekly", "@daily", "0 * * * *", "30 3 1 * *"} {
		if err := validCheckSchedule(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "nope", "*/5 * * * *", "* * * * *"} {
		if err := validCheckSchedule(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestResticJob(t *testing.T) {
	sys := render.SystemNamespace
	cases := []struct {
		ns, id, typ string
		want        bool
	}{
		{sys, "flotila-backup-p--e--db/periodic-1", "batch", true},
		{sys, "flotila-repokey-primary", "batch", false},
		{sys, "flotila-wal-p--e--db", "service", true},
		{sys, "flotila-crowdsec", "service", false},
		{"default", "flotila-pitr-p--e--db2", "batch", true},
		{"default", "p--e--web", "service", false},
		{render.OpsNamespace, "flotila-snapshot/periodic-1", "batch", true},
		{render.OpsNamespace, "something-else", "batch", false},
	}
	for _, c := range cases {
		if got := resticJob(c.ns, c.id, c.typ); got != c.want {
			t.Errorf("%s %s %s: %v", c.ns, c.id, c.typ, got)
		}
	}
}

func TestKeyRotationViewHidesPasswords(t *testing.T) {
	now := time.Now()
	k := &store.KeyRotation{Repo: "primary", ID: "r1", Status: "failed", Start: now, Update: now, NewPassword: "new-secret-value", OldPassword: "old-secret-value", Error: "boom"}
	b, _ := json.Marshal(keyRotationViewOf(k))
	if strings.Contains(string(b), "secret-value") || !strings.Contains(string(b), `"retry":true`) {
		t.Fatalf("view %s", b)
	}
	if !(&store.KeyRotation{Status: "draining"}).Active() || (&store.KeyRotation{Status: "done"}).Active() || (*store.KeyRotation)(nil).Active() {
		t.Fatal("Active")
	}
}

func TestErrSummary(t *testing.T) {
	if s := errSummary("using temporary cache\nFatal: repository contains errors\n\n"); s != "Fatal: repository contains errors" {
		t.Fatalf("%q", s)
	}
	if s := errSummary(""); s != "no output" {
		t.Fatalf("%q", s)
	}
}
