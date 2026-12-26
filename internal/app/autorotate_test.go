package app

import (
	"strings"
	"testing"
	"time"
)

func TestAutoRotateValidate(t *testing.T) {
	ok := &SecretAge{AutoRotate: []AutoRotateRule{{EveryDays: 30}, {Patterns: []string{"SESSION_*"}, EveryDays: 7, Environments: []string{"prod"}, Format: "hex:64"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err) // max_age_days may be 0 with rules
	}
	if ok.Empty() {
		t.Fatal("rules only: not empty")
	}
	for _, r := range []AutoRotateRule{
		{EveryDays: 0}, {EveryDays: MaxAutoRotateDays + 1},
		{EveryDays: 1, Patterns: []string{"a-b"}}, {EveryDays: 1, Patterns: []string{"A", "A"}},
		{EveryDays: 1, Environments: []string{"Bad Env"}}, {EveryDays: 1, Environments: []string{"x", "x"}},
		{EveryDays: 1, Format: "emoji"}, {EveryDays: 1, Format: "hex:3"},
	} {
		if err := (&SecretAge{AutoRotate: []AutoRotateRule{r}}).Validate(); err == nil {
			t.Errorf("%+v accepted", r)
		} else if !strings.Contains(err.Error(), "secrets.auto_rotate[0]") {
			t.Errorf("%+v: %v", r, err)
		}
	}
	many := &SecretAge{AutoRotate: make([]AutoRotateRule, MaxAutoRotateRules+1)}
	for i := range many.AutoRotate {
		many.AutoRotate[i].EveryDays = 1
	}
	if many.Validate() == nil {
		t.Fatal("too many rules accepted")
	}
}

func TestRotateRule(t *testing.T) {
	p := &SecretAge{Patterns: []string{"*_TOKEN"}, AutoRotate: []AutoRotateRule{
		{Patterns: []string{"session_*"}, EveryDays: 7, Environments: []string{"prod"}},
		{EveryDays: 30}, // the policy's patterns
	}}
	for _, c := range []struct {
		env, key string
		want     int
	}{
		{"prod", "SESSION_SECRET", 0},
		{"staging", "SESSION_SECRET", -1}, // rule 0 is prod only, rule 1's patterns are *_TOKEN
		{"staging", "GH_TOKEN", 1},
		{"prod", "gh_token", 1},
		{"prod", "PORT", -1},
	} {
		if i, _ := p.RotateRule(c.env, c.key); i != c.want {
			t.Errorf("%s %s: rule %d, want %d", c.env, c.key, i, c.want)
		}
	}
	if i, r := (*SecretAge)(nil).RotateRule("prod", "X_TOKEN"); i != -1 || r != nil {
		t.Fatal("nil policy")
	}
	def := &SecretAge{AutoRotate: []AutoRotateRule{{EveryDays: 1}}}
	if i, _ := def.RotateRule("x", "API_KEY"); i != 0 {
		t.Fatal("default patterns")
	}
}

func TestRotationDue(t *testing.T) {
	d := func(n int) time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n) }
	var zero time.Time
	if got := NextRotation(d(0), zero, zero, 30); !got.Equal(d(30)) {
		t.Fatal("from the change:", got)
	}
	if got := NextRotation(d(0), d(10), zero, 30); !got.Equal(d(40)) {
		t.Fatal("from the last rotation:", got)
	}
	if got := NextRotation(d(10), d(0), zero, 30); !got.Equal(d(40)) {
		t.Fatal("a later change by hand counts:", got)
	}
	if got := NextRotation(d(0), zero, d(45), 30); !got.Equal(d(45)) {
		t.Fatal("a retry waits:", got)
	}
	if RotationDue(d(0), zero, zero, 30, d(29)) || !RotationDue(d(0), zero, zero, 30, d(30)) {
		t.Fatal("due at every_days")
	}
	if RotationDue(zero, zero, zero, 30, d(0)) != true {
		t.Fatal("an unknown change time is due") // the store always gives one; zero means very old
	}
}

func TestRotateSkip(t *testing.T) {
	a := &App{NotSecretKeys: []string{"PUBLIC_KEY"}}
	if a.RotateSkip("", "PUBLIC_KEY", "abcdefghijklmnop1234", "") == "" {
		t.Fatal("not_secret_keys skipped")
	}
	for v, skip := range map[string]bool{
		"0123456789abcdef0123456789abcdef": false,
		"${{db.URL}}":                      true,
		"${{secret:vault:x#y}}":            true,
		"sealed:v1:abc":                    true,
		"-----BEGIN PRIVATE KEY-----":      true,
		"short":                            true,
	} {
		if got := a.RotateSkip("", "API_KEY", v, ""); (got != "") != skip {
			t.Errorf("%q: skip %q", v, got)
		}
	}
	if a.RotateSkip("", "API_KEY", "short", "hex:32") != "" {
		t.Fatal("a format rotates a short value")
	}
}
