package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestTokenExpiry(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		in      string
		at      time.Time
		max     int
		want    time.Time
		wantErr string
	}{
		{want: time.Time{}},
		{in: "90d", want: now.Add(90 * 24 * time.Hour)},
		{in: "12h", want: now.Add(12 * time.Hour)},
		{in: "2w", want: now.Add(14 * 24 * time.Hour)},
		{at: now.Add(48 * time.Hour), want: now.Add(48 * time.Hour)},
		{in: "30m", wantErr: "at least an hour"},
		{in: "soon", wantErr: "expires_in"},
		{in: "1d", at: now.Add(time.Hour * 30), wantErr: "not both"},
		{at: now.Add(-time.Hour), wantErr: "at least an hour"},
		{max: 90, wantErr: "required"},
		{in: "91d", max: 90, wantErr: "maximum"},
		{in: "90d", max: 90, want: now.Add(90 * 24 * time.Hour)},
	}
	for _, c := range cases {
		got, err := tokenExpiry(c.in, c.at, c.max, now)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%q %v max %d: err %v, want %q", c.in, c.at, c.max, err, c.wantErr)
			}
			continue
		}
		if err != nil || !got.Equal(c.want) {
			t.Errorf("%q %v max %d: %v %v, want %v", c.in, c.at, c.max, got, err, c.want)
		}
	}
}

func TestTokenExpired(t *testing.T) {
	now := time.Now()
	if (auth.Token{}).Expired(now) {
		t.Error("a token without an expiry expired")
	}
	if !(auth.Token{ExpiresAt: now}).Expired(now) || (auth.Token{ExpiresAt: now.Add(time.Second)}).Expired(now) {
		t.Error("expiry edge")
	}
}

func TestTokenEvents(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	from := now.Add(-time.Minute)
	tok := func(id string, created, exp time.Time) store.UserToken {
		return store.UserToken{User: "eva", Token: auth.Token{ID: id, Name: "ci " + id, Created: created, ExpiresAt: exp}}
	}
	long := now.Add(-60 * 24 * time.Hour)
	all := []store.UserToken{
		tok("a", long, now.Add(7*24*time.Hour-30*time.Second)),                     // 7-day warning just passed
		tok("b", long, now.Add(24*time.Hour-10*time.Second)),                       // 1-day warning just passed
		tok("c", long, now.Add(-20*time.Second)),                                   // expired just now
		tok("d", long, now.Add(3*24*time.Hour)),                                    // nothing now
		tok("e", now.Add(-30*time.Second), now.Add(7*24*time.Hour-40*time.Second)), // made inside the window: no 7-day notice
		tok("f", long, time.Time{}),                                                // never expires
		tok("g", long, now.Add(-2*time.Hour)),                                      // expired before from: already told
	}
	evs := tokenEventsOf(all, from, now)
	got := map[string]string{}
	for _, e := range evs {
		got[e.Key] = e.Event
		if e.owner != "eva" || e.Name != "eva" || e.Project != "" {
			t.Errorf("%s: owner %q name %q project %q", e.Key, e.owner, e.Name, e.Project)
		}
	}
	want := map[string]string{"token/a/expiring-7d": "token_expiring", "token/b/expiring-1d": "token_expiring", "token/c/expired": "token_expired"}
	if len(got) != len(want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (all %v)", k, got[k], v, got)
		}
	}
	// A minute later (from moved on) nothing fires again.
	if evs := tokenEventsOf(all, now, now.Add(time.Second)); len(evs) != 0 {
		t.Errorf("again: %v", evs)
	}
}

func TestUnusedTokens(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	all := []store.UserToken{
		{User: "eva", Token: auth.Token{ID: "a", Created: now.Add(-100 * day), LastUsed: now.Add(-2 * day)}},
		{User: "eva", Token: auth.Token{ID: "b", Created: now.Add(-100 * day), LastUsed: now.Add(-40 * day)}},
		{User: "ci", Token: auth.Token{ID: "c", Created: now.Add(-31 * day)}},
		{User: "ci", Token: auth.Token{ID: "d", Created: now.Add(-5 * day)}},
		{User: "ci", Token: auth.Token{ID: "e", Created: now.Add(-50 * day), ExpiresAt: now.Add(-day)}},
	}
	got := unusedOf(all, 30, now)
	if len(got) != 3 || got[0].ID != "b" || got[0].IdleDays != 40 || got[1].ID != "c" || got[1].IdleDays != 31 || got[2].ID != "e" || !got[2].Expired {
		t.Errorf("%+v", got)
	}
	if got := unusedOf(all, 0, now); len(got) != 5 {
		t.Errorf("days 0: %d", len(got))
	}
}

func TestParseLifetime(t *testing.T) {
	for in, want := range map[string]time.Duration{"1d": 24 * time.Hour, "2w": 14 * 24 * time.Hour, "36h30m": 36*time.Hour + 30*time.Minute} {
		if got, err := auth.ParseLifetime(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "d", "-1d", "x"} {
		if _, err := auth.ParseLifetime(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
