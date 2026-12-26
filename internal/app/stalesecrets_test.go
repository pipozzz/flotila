package app

import "testing"

func TestSecretAge(t *testing.T) {
	p := &SecretAge{MaxAgeDays: 90}
	for k, want := range map[string]bool{"STRIPE_KEY": true, "api_secret": true, "GH_TOKEN": true, "DB_PASSWORD_FILE": true,
		"PASSWORD": true, "KEYS": false, "PORT": false, "TOKEN": false} {
		if p.Matches(k) != want {
			t.Errorf("%s: %v", k, !want)
		}
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.Patterns = []string{"SENTRY_DSN", "x-y"}
	if !p.Matches("sentry_dsn") || p.Matches("STRIPE_KEY") {
		t.Fatal("own patterns")
	}
	if p.Validate() == nil {
		t.Fatal("x-y accepted")
	}
	for _, d := range []int{0, -1, MaxSecretAgeDays + 1} {
		if (&SecretAge{MaxAgeDays: d, Patterns: []string{"X_*"}}).Validate() == nil {
			t.Fatal(d, "accepted")
		}
	}
	if !(&SecretAge{}).Empty() || (*SecretAge)(nil).Validate() != nil {
		t.Fatal("empty")
	}
}
