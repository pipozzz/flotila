package server

import (
	"testing"
	"time"
)

func TestComputeDORA(t *testing.T) {
	to := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	from := to.Add(-14 * 24 * time.Hour)
	at := func(d float64) time.Time { return from.Add(time.Duration(d * 24 * float64(time.Hour))) }
	evs := []doraEvent{
		{Time: at(-1), Type: "deploy_succeeded", Project: "shop", Name: "shop--prod--web"}, // before the window
		{Time: at(1), Type: "deploy_succeeded", Project: "shop", Name: "shop--prod--web", Lead: 3600},
		{Time: at(2), Type: "deploy_succeeded", Project: "shop", Name: "shop--prod--web", Lead: 7200},
		{Time: at(3), Type: "deploy_succeeded", Project: "shop", Name: "shop--staging--web", Lead: 600},
		{Time: at(4), Type: "deploy_failed", Project: "shop", Name: "shop--prod--web"},
		{Time: at(5), Type: "deploy_succeeded", Project: "shop", Name: "shop--prod--db"}, // a database
		{Time: at(8), Type: "audit", Project: "shop", Name: "shop--prod--web", Path: "/api/apps/shop--prod--web/rollback"},
		{Time: at(9), Type: "service_down", Project: "shop", Name: "shop--prod--web/web"},
		{Time: at(9).Add(30 * time.Minute), Type: "service_down", Project: "shop", Name: "shop--prod--web/web", Resolved: true},
		{Time: at(10), Type: "deploy_succeeded", Project: "other", Name: "other--prod--web"},
	}
	total, envs, weeks := computeDORA(evs, map[string]bool{"shop--prod--db": true}, "shop", from, to)
	if total.Deploys != 3 || total.Failures != 1 || total.Rollbacks != 1 {
		t.Fatalf("counts: %+v", total)
	}
	if total.FailureRate != 0.5 { // (1 failure + 1 rollback) / 4 attempts
		t.Fatalf("failure rate %v", total.FailureRate)
	}
	if total.LeadMedian != 3600 || total.LeadSamples != 3 || total.Ratings["lead_time"] != "elite" {
		t.Fatalf("lead: %+v", total)
	}
	if total.RestoreMean != 1800 || total.Restores != 1 || total.Ratings["time_to_restore"] != "elite" {
		t.Fatalf("restore: %+v", total)
	}
	if total.PerDay != 0.21 || total.Ratings["deploy_frequency"] != "high" || total.Ratings["change_failure_rate"] != "low" {
		t.Fatalf("rates: %+v", total)
	}
	if envs["prod"].Deploys != 2 || envs["staging"].Deploys != 1 || envs["staging"].LeadMedian != 600 {
		t.Fatalf("envs: %+v %+v", envs["prod"], envs["staging"])
	}
	if len(weeks) != 2 || weeks[0].Deploys != 3 || weeks[0].Failures != 1 || weeks[1].Failures != 1 || weeks[1].RestoreMean != 1800 {
		t.Fatalf("weeks: %+v", weeks)
	}
}

func TestCommitTimeLine(t *testing.T) {
	out := []byte("flotila: commit abc\nflotila-commit-time: 1766100000\nbuilding\n")
	if ts, ok := commitTimeLine(out); !ok || ts.Unix() != 1766100000 {
		t.Fatal(ts, ok)
	}
	if _, ok := commitTimeLine([]byte("nothing\n")); ok {
		t.Fatal("found in nothing")
	}
}
