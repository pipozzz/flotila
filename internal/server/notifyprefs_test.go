package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestInQuiet(t *testing.T) {
	night := &store.QuietHours{From: "22:00", To: "07:00", TimeZone: "Europe/Bratislava"} // UTC+1 in December
	lunch := &store.QuietHours{From: "12:00", To: "13:00"}
	for _, c := range []struct {
		q    *store.QuietHours
		at   time.Time
		want bool
	}{
		{nil, time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), false},
		{night, time.Date(2026, 12, 20, 20, 59, 0, 0, time.UTC), false}, // 21:59 local
		{night, time.Date(2026, 12, 20, 21, 0, 0, 0, time.UTC), true},   // 22:00 local
		{night, time.Date(2026, 12, 21, 5, 59, 0, 0, time.UTC), true},   // 06:59 local
		{night, time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC), false},   // 07:00 local
		{lunch, time.Date(2026, 12, 20, 12, 30, 0, 0, time.UTC), true},
		{lunch, time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC), false},
		{&store.QuietHours{From: "bad", To: "07:00"}, time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), false},
	} {
		if got := inQuiet(c.q, c.at); got != c.want {
			t.Errorf("%+v at %s: %v, want %v", c.q, c.at, got, c.want)
		}
	}
}

func TestSubMatches(t *testing.T) {
	sub := store.NotifySub{Project: "shop", Events: []string{"deploy_failed", prefAlerts}}
	all := store.NotifySub{Project: "*", Events: []string{"approval_requested"}}
	for _, c := range []struct {
		sub  store.NotifySub
		e    event
		want bool
	}{
		{sub, event{Event: "deploy_failed", Project: "shop"}, true},
		{sub, event{Event: "deploy_failed", Project: "blog"}, false},
		{sub, event{Event: "deploy_succeeded", Project: "shop"}, false},
		{sub, event{Event: "service_down", Project: "shop"}, true}, // an alert kind
		{all, event{Event: "approval_requested", Project: "blog"}, true},
		{all, event{Event: "approval_decided", Project: "blog"}, false},
	} {
		if got := subMatches(c.sub, c.e); got != c.want {
			t.Errorf("%+v / %+v: %v, want %v", c.sub, c.e, got, c.want)
		}
	}
}

func TestValidPrefs(t *testing.T) {
	s := &Server{}
	id := identity{Name: "ana", base: auth.Viewer, baseAll: true}
	ok := &store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "*", Events: []string{"deploy_failed", "deploy_failed", "alerts"}}},
		Quiet: &store.QuietHours{From: "22:00", To: "07:00", TimeZone: "Europe/Bratislava"}}
	if err := s.validPrefs(id, ok, 2); err != nil {
		t.Fatal(err)
	}
	if sub := ok.Subscriptions[0]; !slices.Equal(sub.Events, []string{"alerts", "deploy_failed"}) || !slices.Equal(sub.Via, []string{"email"}) {
		t.Errorf("normalized: %+v", sub)
	}
	for _, c := range []struct {
		p    store.NotifyPrefs
		want string
	}{
		{store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "", Events: []string{"deploy_failed"}}}}, "project"},
		{store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "*"}}}, "events"},
		{store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "*", Events: []string{"auth_new_device"}}}}, "event"},
		{store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "*", Events: []string{"deploy_failed"}, Via: []string{"contact-3"}}}}, "2 contact methods"},
		{store.NotifyPrefs{Subscriptions: []store.NotifySub{{Project: "*", Events: []string{"deploy_failed"}, Via: []string{"sms"}}}}, "via"},
		{store.NotifyPrefs{Quiet: &store.QuietHours{From: "22:00", To: "22:00"}}, "quiet"},
		{store.NotifyPrefs{Quiet: &store.QuietHours{From: "22:00", To: "07:00", TimeZone: "Mars/Base"}}, "time_zone"},
	} {
		if err := s.validPrefs(id, &c.p, 2); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want an error with %q", c.p, err, c.want)
		}
	}
}

func TestHeldSummary(t *testing.T) {
	at := time.Date(2026, 12, 20, 23, 5, 0, 0, time.UTC)
	e, via := heldSummary([]store.HeldNotice{
		{Time: at, Event: "deploy_failed", Name: "shop--production--web", Project: "shop", Detail: "version 3: failed", Via: []string{"email"}},
		{Time: at.Add(time.Minute), Event: "deploy_succeeded", Name: "shop--production--web", Project: "shop", Via: []string{"contact-1", "email"}},
	}, at.Add(8*time.Hour))
	if e.Event != "digest" || !strings.Contains(e.Name, "2 notices") || !slices.Equal(via, []string{"contact-1", "email"}) {
		t.Fatalf("%+v %v", e, via)
	}
	if !strings.Contains(e.Detail, "2026-12-20 23:05 ❌ flotila: deploy failed: shop/production/web") || !strings.Contains(e.Detail, "\n    version 3: failed") {
		t.Errorf("detail:\n%s", e.Detail)
	}
}

func TestPrefEvents(t *testing.T) {
	if slices.Contains(prefEvents, "auth_new_device") || !slices.Contains(prefEvents, "deploy_failed") || !slices.Contains(prefEvents, "alerts") {
		t.Errorf("%v", prefEvents)
	}
}
