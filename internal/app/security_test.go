package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func secCheck(t *testing.T, s AppSecurity, svc, id string) SecurityCheck {
	t.Helper()
	list := s.Checks
	if svc != "" {
		list = nil
		for _, ss := range s.Services {
			if ss.Service == svc {
				list = ss.Checks
			}
		}
	}
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s/%s in %+v", svc, id, s)
	return SecurityCheck{}
}

func TestUserIsRoot(t *testing.T) {
	for u, want := range map[string]bool{"": true, "root": true, "0": true, "0:0": true, "root:root": true,
		"1000": false, "1000:1000": false, "node": false, "nobody:nogroup": false, " 0 ": true} {
		if got := UserIsRoot(u); got != want {
			t.Errorf("UserIsRoot(%q) = %v", u, got)
		}
	}
}

func TestSecurityNonRoot(t *testing.T) {
	a := &App{ID: "p--e--web", Image: "nginx:1", Services: []Service{{Name: "web"}}}
	cases := []struct {
		c    *Container
		f    SecurityFacts
		want string
	}{
		{nil, SecurityFacts{ImageRead: true, ImageUser: ""}, SecFail},
		{nil, SecurityFacts{ImageRead: true, ImageUser: "101"}, SecPass},
		{nil, SecurityFacts{ImageError: "not found"}, SecWarn},
		{&Container{User: "1000:1000"}, SecurityFacts{ImageRead: true}, SecPass},
		{&Container{User: "1000"}, SecurityFacts{ImageError: "x"}, SecPass},
		{&Container{User: "0:0"}, SecurityFacts{ImageRead: true, ImageUser: "1000"}, SecFail},
	}
	for i, tc := range cases {
		a.Services[0].Container = tc.c
		c := secCheck(t, Security(a, tc.f), "web", SecNonRoot)
		if c.Status != tc.want {
			t.Errorf("%d: %s (%s), want %s", i, c.Status, c.Detail, tc.want)
		}
		if c.Patch != nil {
			t.Errorf("%d: non-root must not have a one-click fix", i)
		}
	}
	c := secCheck(t, Security(&App{Services: []Service{{Name: "web"}}}, SecurityFacts{ImageError: "denied"}), "web", SecNonRoot)
	if !strings.Contains(c.Detail, "unknown") || !strings.Contains(c.Detail, "denied") {
		t.Errorf("unknown detail: %q", c.Detail)
	}
}

func TestSecurityContainerOptions(t *testing.T) {
	on := true
	a := &App{Image: "x:1", Services: []Service{{Name: "web"}}}
	s := Security(a, SecurityFacts{})
	for _, id := range []string{SecReadOnly, SecNNP, SecCapDrop} {
		if c := secCheck(t, s, "web", id); c.Status != SecWarn || c.Fix == "" {
			t.Errorf("%s: %+v", id, c)
		}
	}
	nnp := secCheck(t, s, "web", SecNNP)
	b, _ := json.Marshal(nnp.Patch)
	if string(b) != `{"services":{"web":{"container":{"no_new_privileges":true}}}}` {
		t.Errorf("nnp patch: %s", b)
	}
	if secCheck(t, s, "web", SecReadOnly).Patch != nil || secCheck(t, s, "web", SecCapDrop).Patch != nil {
		t.Error("read_only and cap_drop are not safe one-click fixes")
	}
	a.Services[0].Container = &Container{ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: &on}
	s = Security(a, SecurityFacts{})
	for _, id := range []string{SecReadOnly, SecNNP, SecCapDrop} {
		if c := secCheck(t, s, "web", id); c.Status != SecPass || c.Patch != nil {
			t.Errorf("%s: %+v", id, c)
		}
	}
	a.Services[0].Container = &Container{CapDrop: []string{"NET_RAW"}, NoNewPrivileges: new(bool)}
	s = Security(a, SecurityFacts{})
	if c := secCheck(t, s, "web", SecCapDrop); c.Status != SecWarn || !strings.Contains(c.Detail, "NET_RAW") {
		t.Errorf("partial cap drop: %+v", c)
	}
	if c := secCheck(t, s, "web", SecNNP); c.Status != SecWarn {
		t.Errorf("explicit false: %+v", c)
	}
}

func TestLooksSecret(t *testing.T) {
	secret := map[string]string{
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE...":        "a private key",
		"-----BEGIN PRIVATE KEY-----":                     "a private key",
		"aws_key = AKIAABCDEFGHIJKLMNOP":                  "an AWS access key",
		"token: ghp_abcdefghijklmnopqrstuvwxyz0123456789": "a GitHub token",
		"url = postgres://app:hunter22@db:5432/app":       "a password in a URL",
		"password = s3cretPassw0rd":                       "a password or key",
		`"api_key": "abcd1234efgh5678"`:                   "a password or key",
		"SECRET_KEY=0123456789abcdef":                     "a password or key",
		"slack: xoxb-1234567890-abcdefghij":               "a Slack token",
		"stripe=sk_live_abcdefghijklmnop1234":             "a Stripe key",
	}
	for in, want := range secret {
		if got := LooksSecret(in); got != want {
			t.Errorf("LooksSecret(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{
		"server { listen 80; }",
		"password = ${DB_PASSWORD}",
		"password: {{ .Password }}",
		"token = <your token>",
		"password = changeme123",
		"url = postgres://app:${PASS}@db/app",
		"api_key: short",
		"password_file = /run/secrets/pw",
		"max_tokens = 100000000",
	} {
		if got := LooksSecret(in); got != "" {
			t.Errorf("LooksSecret(%q) = %q, want none", in, got)
		}
	}
}

func TestSecuritySecretFiles(t *testing.T) {
	a := &App{Image: "x:1", Services: []Service{{Name: "web", Files: []File{
		{Path: "/etc/app.conf", Content: "password = hunter2hunter2"},
		{Path: "/etc/key.pem", Content: "-----BEGIN PRIVATE KEY-----", Secret: true},
		{Path: "/etc/nginx.conf", Content: "server {}"},
	}}}}
	c := secCheck(t, Security(a, SecurityFacts{}), "web", SecSecrets)
	if c.Status != SecFail || !strings.Contains(c.Detail, "/etc/app.conf") || strings.Contains(c.Detail, "key.pem") || strings.Contains(c.Detail, "hunter2") {
		t.Errorf("secret files: %+v", c)
	}
	a.Services[0].Files[0].Secret = true
	if c := secCheck(t, Security(a, SecurityFacts{}), "web", SecSecrets); c.Status != SecPass {
		t.Errorf("all secret: %+v", c)
	}
}

func TestSecurityEdge(t *testing.T) {
	a := &App{Image: "x:1", Services: []Service{{Name: "web", Domains: []string{"a.example.com"}}, {Name: "worker"}}}
	s := Security(a, SecurityFacts{})
	c := secCheck(t, s, "web", SecEdge)
	b, _ := json.Marshal(c.Patch)
	if c.Status != SecWarn || string(b) != `{"services":{"web":{"headers":{"security":{}}}}}` {
		t.Errorf("edge: %+v %s", c, b)
	}
	for _, ss := range s.Services {
		if ss.Service == "worker" && len(ss.Checks) != 5 {
			t.Errorf("worker has no edge check: %+v", ss.Checks)
		}
	}
	a.Services[0].Headers = &Headers{Security: &SecurityHeaders{}}
	if c := secCheck(t, Security(a, SecurityFacts{}), "web", SecEdge); c.Status != SecPass || c.Patch != nil {
		t.Errorf("edge on: %+v", c)
	}
}

func TestSecurityImage(t *testing.T) {
	a := &App{Image: "nginx:1.27"}
	if c := secCheck(t, Security(a, SecurityFacts{}), "", SecPinned); c.Status != SecWarn {
		t.Errorf("tag: %+v", c)
	}
	a.Image = "nginx@sha256:" + strings.Repeat("a", 64)
	if c := secCheck(t, Security(a, SecurityFacts{}), "", SecPinned); c.Status != SecPass {
		t.Errorf("digest: %+v", c)
	}
	a.Image = "nginx:1.27"
	a.Signature = &ImageCheck{Image: a.Image, Digest: "sha256:abc"}
	if c := secCheck(t, Security(a, SecurityFacts{}), "", SecPinned); c.Status != SecPass {
		t.Errorf("signed: %+v", c)
	}
	a.Signature.Error = "no signature"
	if c := secCheck(t, Security(a, SecurityFacts{}), "", SecPinned); c.Status != SecWarn {
		t.Errorf("failed signature: %+v", c)
	}

	for _, tc := range []struct {
		f    SecurityFacts
		want string
	}{
		{SecurityFacts{}, SecWarn},
		{SecurityFacts{ScanEnabled: true}, SecWarn},
		{SecurityFacts{Scan: &ScanFacts{Error: "boom"}}, SecWarn},
		{SecurityFacts{Scan: &ScanFacts{High: 2}}, SecFail},
		{SecurityFacts{Scan: &ScanFacts{Critical: 1}}, SecFail},
		{SecurityFacts{Scan: &ScanFacts{}}, SecPass},
	} {
		if c := secCheck(t, Security(a, tc.f), "", SecScanned); c.Status != tc.want {
			t.Errorf("%+v: %+v", tc.f, c)
		}
	}
	if c := secCheck(t, Security(&App{}, SecurityFacts{Scan: &ScanFacts{}}), "", SecScanned); c.Status != SecWarn {
		t.Errorf("no image: %+v", c)
	}
}

func TestSecurityScore(t *testing.T) {
	on := true
	a := &App{Image: "x@sha256:" + strings.Repeat("b", 64), Services: []Service{{Name: "web", Domains: []string{"x.example.com"},
		Headers:   &Headers{Security: &SecurityHeaders{}},
		Container: &Container{User: "1000", ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: &on}}}}
	s := Security(a, SecurityFacts{Scan: &ScanFacts{}})
	if s.Score != 100 || s.Grade != "A" || s.Fail != 0 || s.Warn != 0 || s.Pass != 8 || s.Fixes != 0 {
		t.Errorf("hardened: %+v", s)
	}
	a.Services[0].Container = nil
	a.Services[0].Headers = nil
	s = Security(a, SecurityFacts{ImageRead: true, Scan: &ScanFacts{}})
	// pinned, scanned, secrets pass (3); read_only, nnp, cap_drop, edge warn (4 x 0.5); root fail: 5/8
	if s.Score != 63 || s.Grade != "C" || s.Fail != 1 || s.Warn != 4 || s.Fixes != 2 {
		t.Errorf("defaults: %+v", s)
	}
	for score, g := range map[int]string{100: "A", 90: "A", 89: "B", 75: "B", 60: "C", 40: "D", 39: "F", 0: "F"} {
		if SecurityGrade(score) != g {
			t.Errorf("grade %d", score)
		}
	}
}
