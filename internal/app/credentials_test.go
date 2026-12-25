package app

import (
	"slices"
	"strings"
	"testing"
)

// tok builds a token-shaped test value at run time, so the source holds
// no string a secret scanner takes for a real credential.
func tok(prefix string, n int) string { return prefix + strings.Repeat("a1B2", n/4+1)[:n] }

func TestCredentialKind(t *testing.T) {
	yes := map[string]string{
		"AK" + "IA" + "QWERTYUIOP234567":                          "an AWS access key",
		tok("gh"+"p_", 36):                                        "a GitHub token",
		tok("github"+"_pat_", 40):                                 "a GitHub token",
		tok("gl"+"pat-", 20):                                      "a GitLab token",
		tok("xo"+"xb-", 24):                                       "a Slack token",
		"https://hooks.slack.com/services/" + tok("T", 30):        "a Slack webhook URL",
		tok("sk"+"_live_", 24):                                    "a Stripe key",
		tok("sk"+"_test_", 24):                                    "a Stripe key",
		tok("AI"+"za", 35):                                        "a Google API key",
		tok("np"+"m_", 36):                                        "an npm token",
		tok("eyJ", 20) + "." + tok("eyJ", 20) + "." + tok("", 20): "a JWT",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nb3Blbn...\n":        "a private key",
		"postgres://app:hunter2hunter2@db:5432/app":               "a password in a URL",
		"host=db user=app password=s3cretPassw0rd":                "a password or key",
	}
	for v, want := range yes {
		if got := CredentialKind(v); got != want {
			t.Errorf("CredentialKind(%.12q…) = %q, want %q", v, got, want)
		}
	}
	for _, v := range []string{
		"", "short", "production", "https://shop.example.com", "redis://cache:6379/0",
		"${{db.DATABASE_URL}}", "postgres://app:${{db.PASSWORD}}@db/app", "sealed:v1:" + tok("", 40),
		"0123456789abcdef0123456789abcdef", // a random hex value: no known format
		"postgres://app:${PASS}@db/app", "max_tokens = 100000000",
	} {
		if got := CredentialKind(v); got != "" {
			t.Errorf("CredentialKind(%q) = %q, want none", v, got)
		}
	}
	if CredentialKind(strings.Repeat("x", 200<<10)+tok("gh"+"p_", 36)) != "" { // past the cut
		t.Error("looked past 64 KiB")
	}
}

func TestSecretKeysOverride(t *testing.T) {
	a := &App{SecretKeys: []string{"PUBLIC_ID", "worker:QUEUE_URL"}, NotSecretKeys: []string{"DEMO_TOKEN", "web:STRIPE_KEY"}}
	pol := &SecretAge{}
	cases := []struct {
		svc, key, cred string
		want           bool
	}{
		{"", "PUBLIC_ID", "", true},              // secret_keys
		{"", "DEMO_TOKEN", "", false},            // not_secret_keys beats the pattern *_TOKEN
		{"", "API_TOKEN", "", true},              // the pattern
		{"", "GREETING", "a GitHub token", true}, // detected
		{"", "GREETING", "", false},
		{"worker", "QUEUE_URL", "", true}, // one service's
		{"web", "QUEUE_URL", "", false},
		{"web", "STRIPE_KEY", "", false},
		{"worker", "STRIPE_KEY", "", true},
		{"worker", "PUBLIC_ID", "", true}, // a bare key covers every service
	}
	for _, c := range cases {
		if got := a.IsSecretEnv(pol, c.svc, c.key, c.cred); got != c.want {
			t.Errorf("IsSecretEnv(%q, %q, %q) = %v", c.svc, c.key, c.cred, got)
		}
	}
	var none *App
	if !none.IsSecretEnv(pol, "", "X", "a JWT") || none.IsSecretEnv(pol, "", "X", "") {
		t.Error("nil app")
	}

	env := map[string]string{
		"GREETING":            tok("gh"+"p_", 36),
		"DEMO_TOKEN":          tok("gh"+"p_", 36),               // overridden
		"API_TOKEN":           tok("gh"+"p_", 36),               // a pattern names it
		"PUBLIC_ID":           "AK" + "IA" + "QWERTYUIOP234567", // confirmed
		"PLAIN":               "hello world",
		"worker:BROKER":       "amqp://app:rabbitpass99@mq:5672/",
		"web:STRIPE_KEY":      tok("sk"+"_live_", 24),
		"worker:STRIPE_KEYS1": tok("sk"+"_live_", 24),
	}
	got := a.UnnamedCredentials(pol, env)
	want := []CredentialFinding{{"GREETING", "a GitHub token"}, {"worker:BROKER", "a password in a URL"}, {"worker:STRIPE_KEYS1", "a Stripe key"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	w := CredentialWarnings(got[:1], AppCredentialOverride)
	if len(w) != 1 || !strings.Contains(w[0], "GREETING") || !strings.Contains(w[0], "a GitHub token") || strings.Contains(w[0], env["GREETING"]) {
		t.Fatalf("%v", w)
	}
}

func TestSecretKeysValidate(t *testing.T) {
	a := &App{ID: "web", Name: "web", Image: "nginx:1", SecretKeys: []string{" A ", "A", "web:B"}, NotSecretKeys: []string{"C"}}
	a.Normalize()
	if !slices.Equal(a.SecretKeys, []string{"A", "web:B"}) {
		t.Fatalf("%v", a.SecretKeys)
	}
	if err := a.validSecretKeys(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*App{
		{SecretKeys: []string{"1BAD"}},
		{SecretKeys: []string{"Bad Svc:KEY"}},
		{SecretKeys: []string{"A"}, NotSecretKeys: []string{"A"}},
		{NotSecretKeys: slices.Repeat([]string{"K"}, MaxSecretKeys+1)},
	} {
		if bad.validSecretKeys() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestSecurityEnvCredentials(t *testing.T) {
	a := &App{ID: "web", Name: "web", Image: "x:1", Services: []Service{{Name: "web"}}}
	sec := Security(a, SecurityFacts{EnvRead: true})
	c := sec.Checks[len(sec.Checks)-1]
	if c.ID != SecEnvCreds || c.Status != SecPass {
		t.Fatalf("%+v", c)
	}
	sec = Security(a, SecurityFacts{EnvRead: true, Credentials: []CredentialFinding{{"GREETING", "a GitHub token"}}})
	c = sec.Checks[len(sec.Checks)-1]
	if c.Status != SecWarn || !strings.Contains(c.Detail, "GREETING (a GitHub token)") || c.Patch != nil {
		t.Fatalf("%+v", c)
	}
	if sec := Security(a, SecurityFacts{}); slices.ContainsFunc(sec.Checks, func(c SecurityCheck) bool { return c.ID == SecEnvCreds }) {
		t.Fatal("env not read: check left out")
	}
}
