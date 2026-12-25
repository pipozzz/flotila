package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestKeyAges(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ch := map[string]store.EnvKeyChange{
		"STRIPE_KEY":  {Time: now.Add(-100 * 24 * time.Hour)},
		"API_TOKEN":   {Time: now.Add(-10 * 24 * time.Hour)},
		"DB_PASSWORD": {Time: now.Add(-400 * 24 * time.Hour), Estimated: true},
		"PORT":        {Time: now.Add(-500 * 24 * time.Hour)},
	}
	pol := &app.SecretAge{MaxAgeDays: 90}
	all := keyAges(pol, nil, ch, now, false)
	if len(all) != 4 || all[0].Key != "API_TOKEN" || all[0].Stale || all[2].Key != "PORT" || all[2].Secret || all[2].Stale {
		t.Fatalf("%+v", all)
	}
	sec := keyAges(pol, nil, ch, now, true)
	if len(sec) != 3 || !sec[1].Stale || sec[1].AgeDays != 400 || !sec[1].Estimated || !sec[2].Stale || sec[2].AgeDays != 100 {
		t.Fatalf("%+v", sec)
	}
	for _, k := range keyAges(nil, nil, ch, now, false) { // no policy: ages, never stale
		if k.Stale {
			t.Fatal(k)
		}
	}
	rep := &staleReport{Apps: []staleOwner{{ID: "p--prod--web", Keys: sec[1:]}}, Groups: []staleOwner{{Name: "shared", Keys: sec[2:]}}}
	d := digestStaleSecrets(rep)
	if len(d) != 3 || d[0].Key != "DB_PASSWORD" || d[0].Owner != "p/prod/web" || d[2].Owner != "group shared" {
		t.Fatalf("%+v", d)
	}
}

// A stale key's earlier period stays firing while it is kept (the
// prefixes staleSecretObservations returns), and resolves once the key is
// no longer stale.
func TestStaleSecretPeriods(t *testing.T) {
	st := &store.NotifyState{}
	now := time.Now()
	c := func(n string) []condition {
		return []condition{{Key: "secret_stale/p--prod--web/API_KEY@" + n, Event: "secret_stale"}}
	}
	keep := []string{"secret_stale/p--prod--web/API_KEY@"}
	if _, ev := evalAlerts(st, c("1"), keep, now, nil); len(ev) != 1 || ev[0].Resolved {
		t.Fatal(ev)
	}
	if _, ev := evalAlerts(st, c("2"), keep, now.Add(time.Hour), nil); len(ev) != 1 || ev[0].Resolved || len(st.Firing) != 2 {
		t.Fatal(ev, st.Firing)
	}
	if _, ev := evalAlerts(st, nil, nil, now.Add(2*time.Hour), nil); len(ev) != 2 || !ev[0].Resolved || len(st.Firing) != 0 {
		t.Fatal(ev)
	}
}
