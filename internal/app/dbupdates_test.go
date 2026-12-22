package app

import (
	"strings"
	"testing"
	"time"
)

func TestDBUpdatesValidate(t *testing.T) {
	base := func(u *DBUpdates) *Database {
		d := &Database{ID: "p--e--db", Project: "p", Environment: "e", Name: "db", Kind: "postgres", Version: "16.4", Updates: u}
		d.Defaults()
		return d
	}
	win := &UpdateWindow{Cron: "0 3 * * 0", Duration: "2h"}
	for _, c := range []struct {
		u    *DBUpdates
		want string
	}{
		{&DBUpdates{Minor: "notify"}, ""},
		{&DBUpdates{Minor: "apply", Window: win}, ""},
		{&DBUpdates{Minor: "apply"}, "apply needs a maintenance window"},
		{&DBUpdates{Minor: "sometimes"}, "off, notify or apply"},
		{&DBUpdates{Minor: "apply", Window: &UpdateWindow{Cron: "0 3 * *", Duration: "2h"}}, "five fields"},
		{&DBUpdates{Minor: "apply", Window: &UpdateWindow{Cron: "0 3 * * 0", Duration: "5m"}}, "15m to 24h"},
		{&DBUpdates{Minor: "apply", Window: &UpdateWindow{Cron: "0 3 * * 0", Duration: "1h", TimeZone: "Mars/Base"}}, "time_zone"},
	} {
		err := base(c.u).Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%+v: %v", c.u, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%+v: %v, want %q", c.u, err, c.want)
		}
	}
	// Off without a window is no setting.
	if d := base(&DBUpdates{Minor: "OFF"}); d.Updates != nil {
		t.Fatalf("off kept: %+v", d.Updates)
	}
	// An extension's image follows the major on its own.
	d := base(&DBUpdates{Minor: "notify"})
	d.Extensions = []string{"vector"}
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "extension") {
		t.Fatalf("extension: %v", err)
	}
}

func TestMinorTarget(t *testing.T) {
	tags := []string{"16.4", "16.6", "17.2", "16.6-alpine", "8.4.3", "8.4.7", "8.5.1", "7.2.4", "7.4.1", "8.0.0"}
	for _, c := range []struct {
		kind, ver, want, why string
	}{
		{"postgres", "16.4", "16.6", ""},
		{"postgres", "16.6", "", ""},
		{"postgres", "17-alpine", "", "pin a full version such as 17.1-alpine"},
		{"mysql", "8.4.3", "8.4.7", ""},
		{"mysql", "8.4", "", "follows its series"},
		{"redis", "7.2.4", "7.4.1", ""},
		{"postgres", "latest", "", "not a version"},
	} {
		got, why := MinorTarget(&Database{Kind: c.kind, Version: c.ver}, tags)
		if got != c.want || c.why != "" && !strings.Contains(why, c.why) || c.why == "" && why != "" {
			t.Errorf("%s %s: %q %q", c.kind, c.ver, got, why)
		}
	}
	d := &Database{Kind: "mysql", Version: "8.4.3"}
	if !InSeries(d, "8.4.7", false) || InSeries(d, "8.5.0", false) || InSeries(d, "8.4.3", false) || !InSeries(d, "8.4.3", true) || InSeries(d, "8.4.2", true) {
		t.Fatal("InSeries")
	}
}

func TestMemberImage(t *testing.T) {
	d := &Database{Kind: "postgres", Version: "16.4", Replicas: 2, Primary: 1}
	if got := d.ReplicaMembers(); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("replicas %v", got)
	}
	d.Updating = &DBMemberUpdate{Version: "16.6", Members: d.ReplicaMembers()}
	if d.MemberImage(0) != "postgres:16.6" || d.MemberImage(1) != "postgres:16.4" || d.MemberImage(2) != "postgres:16.6" {
		t.Fatal(d.MemberImage(0), d.MemberImage(1), d.MemberImage(2))
	}
}

func TestUpdateWindowAt(t *testing.T) {
	w := &UpdateWindow{Cron: "0 3 * * *", Duration: "2h"}
	cur, next := w.At(time.Date(2026, 5, 1, 4, 0, 0, 0, time.UTC))
	if cur == nil || cur.Start.Hour() != 3 || cur.Until.Hour() != 5 || next == nil || next.Start.Day() != 2 {
		t.Fatalf("in: %+v %+v", cur, next)
	}
	if cur, _ := w.At(time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC)); cur != nil {
		t.Fatalf("out: %+v", cur)
	}
}
