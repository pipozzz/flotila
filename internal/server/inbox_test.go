package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestInboxWants(t *testing.T) {
	ana := identity{Name: "ana", base: auth.Deployer, baseAll: true, Projects: []string{"shop"}, baseIn: []string{"shop"}}
	none := &inboxView{s: &Server{}, id: ana, prefs: &store.NotifyPrefs{}}
	subs := &inboxView{s: &Server{}, id: ana, prefs: &store.NotifyPrefs{Subscriptions: []store.NotifySub{
		{Project: "*", Events: []string{"deploy_failed"}, OnlyMine: true},
		{Project: "shop", Events: []string{prefAlerts, "build_failed"}},
	}}}
	for _, c := range []struct {
		v    *inboxView
		e    store.Event
		want bool
	}{
		// Without subscriptions: own deploys and decisions only.
		{none, store.Event{Type: "deploy_failed", Project: "shop", User: "ana"}, true},
		{none, store.Event{Type: "deploy_failed", Project: "shop", User: "bob"}, false},
		{none, store.Event{Type: "deploy_failed", Project: "shop"}, false},
		{none, store.Event{Type: "approval_decided", Project: "shop", User: "ana"}, true},
		{none, store.Event{Type: "build_failed", Project: "shop", User: "ana"}, false},
		{none, store.Event{Type: "deploy_failed", Project: "blog", User: "ana"}, false}, // not in her projects
		// Personal ones, subscriptions or not.
		{none, store.Event{Type: "token_expiring", Name: "ana", User: "ana"}, true},
		{none, store.Event{Type: "token_expiring", Name: "bob", User: "bob"}, false},
		{none, store.Event{Type: "invite_accepted", Name: "eva", User: "ana"}, true},
		{none, store.Event{Type: "auth_new_device", Name: "ana"}, true},
		{subs, store.Event{Type: "auth_failures", Name: "bob"}, false},
		// Never: audit, and what the live records show.
		{none, store.Event{Type: "audit", Project: "shop", User: "ana"}, false},
		{subs, store.Event{Type: "approval_requested", Project: "shop"}, false},
		{subs, store.Event{Type: "incident_opened", Project: "shop"}, false},
		// Subscriptions decide.
		{subs, store.Event{Type: "deploy_failed", Project: "shop", User: "ana"}, true},
		{subs, store.Event{Type: "deploy_failed", Project: "shop", User: "bob"}, false}, // only_mine
		{subs, store.Event{Type: "build_failed", Project: "shop"}, true},
		{subs, store.Event{Type: "service_down", Project: "shop"}, true},
		{subs, store.Event{Type: "deploy_succeeded", Project: "shop", User: "ana"}, false},
		{subs, store.Event{Type: "build_failed", Project: "blog"}, false},
	} {
		if got := c.v.wants(&c.e); got != c.want {
			t.Errorf("subs=%d %+v: %v, want %v", len(c.v.prefs.Subscriptions), c.e, got, c.want)
		}
	}
}

func TestInboxLink(t *testing.T) {
	for _, c := range []struct {
		e    store.Event
		want string
	}{
		{store.Event{Type: "deploy_failed", Project: "shop", Name: "shop--prod--web"}, "#/apps/shop--prod--web"},
		{store.Event{Type: "db_updated", Project: "shop", Name: "shop--prod--main"}, "#/addons/shop--prod--main"},
		{store.Event{Type: "backup_failed", Project: "shop", Name: "shop--prod--main"}, "#/addons/shop--prod--main"},
		{store.Event{Type: "drill_failed", Project: "shop", Name: "shop--prod--main", Detail: "the restore drill failed: x"}, "#/addons/shop--prod--main"},
		{store.Event{Type: "drill_failed", Project: "shop", Name: "shop--prod--cms", Detail: volumeDrillMark + "the restore drill failed: x"}, "#/apps/shop--prod--cms/backups"},
		{store.Event{Type: "token_expired", Name: "ana"}, "#/account"},
		{store.Event{Type: "invite_accepted", Name: "eva"}, "#/users"},
		{store.Event{Type: "approval_decided", Project: "shop", Name: "shop--prod--web"}, "#/approvals"},
		{store.Event{Type: "gitops_failed", Project: "shop", Name: "shop"}, "#/events?project=shop"},
	} {
		if got := inboxLink(&c.e); got != c.want {
			t.Errorf("%+v: %s, want %s", c.e, got, c.want)
		}
	}
}

func TestInboxRead(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	st := &store.InboxState{LastRead: 10, ReadAt: at, Read: []string{"e15", "approval/x"}}
	for _, c := range []struct {
		seq  uint64
		id   string
		t    time.Time
		want bool
	}{
		{10, "e10", at.Add(time.Hour), true},
		{11, "e11", at.Add(-time.Hour), false}, // events go by number
		{15, "e15", at, true},
		{0, "access/y", at, true},
		{0, "access/y", at.Add(time.Second), false},
		{0, "approval/x", at.Add(time.Hour), true},
	} {
		if got := st.IsRead(c.seq, c.id, c.t); got != c.want {
			t.Errorf("%d %s %s: %v, want %v", c.seq, c.id, c.t, got, c.want)
		}
	}
	for id, ok := range map[string]bool{"e12": true, "approval/ap-3f9c21a0b7d4": true, "incident/shop--inc-7f3a91c2": true,
		"access/a1": true, "e": false, "x/1": false, "approval/": false, "approval/a b": false, "e1;2": false} {
		if inboxIDRe.MatchString(id) != ok {
			t.Errorf("%q: valid %v", id, !ok)
		}
	}
}
