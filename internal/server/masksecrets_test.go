package server

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/mask"
	"github.com/pipozzz/flotila/internal/render"
)

func TestAppSecrets(t *testing.T) {
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web",
		Env: map[string]string{
			"STRIPE_SECRET":   "sk_live_0123456789",
			"API_KEY":         "short", // too short
			"FEATURE_TOKEN":   "true",  // a boolean
			"PUBLIC_URL":      "https://shop.example.com",
			"CACHE_URL":       "redis://:hunter2hunter2@cache:6379/0",
			"HOST_KEY":        "shop.example.com", // the app's own domain
			"GITHUB_PAT":      "ghp_notmatchedbypattern",
			"WEBHOOK_SECRET":  "${{secret:vault:kv/x#y}}", // an unresolved reference
			"MY_DB_PASSWORD1": "abcdefgh1234",
		},
		Source:    &app.GitSource{BuildSecrets: []string{"GITHUB_PAT"}},
		Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL"}},
		Services: []app.Service{{Name: "web", Domains: []string{"shop.example.com"},
			Env: map[string]string{"SESSION_SECRET": "per-service-secret"}}},
	}
	resolved, _ := json.Marshal(map[string]string{"WEBHOOK_SECRET": "whsec_resolved_value", "PLAIN": "not-a-secret-value"})
	links := map[string]map[string]string{"web": {
		"shop--prod--pg":                  "pgpassword0123456789",
		app.LinkUserKey("shop--prod--pg"): "userpassword0123",
		render.ResolvedEnvKey:             string(resolved),
		render.ResolvedAddrsKey:           "api.internal:8080 and more",
		"shop--prod--other":               "otherdbpassword99",
	}}
	got := map[string]string{}
	for _, s := range appSecrets(a, &app.SecretAge{}, links) {
		if _, dup := got[s.Value]; !dup {
			got[s.Value] = s.Key
		}
	}
	want := map[string]string{
		"sk_live_0123456789":                   "STRIPE_SECRET",
		"redis://:hunter2hunter2@cache:6379/0": "CACHE_URL",
		"hunter2hunter2":                       "CACHE_URL",
		"ghp_notmatchedbypattern":              "GITHUB_PAT",
		"abcdefgh1234":                         "MY_DB_PASSWORD1",
		"per-service-secret":                   "SESSION_SECRET",
		"whsec_resolved_value":                 "WEBHOOK_SECRET",
		"pgpassword0123456789":                 "DATABASE_URL",
		"userpassword0123":                     "DATABASE_URL",
		"otherdbpassword99":                    "OTHER_PASSWORD",
	}
	for v, k := range want {
		if got[v] != k {
			t.Errorf("%q: got key %q, want %q", v, got[v], k)
		}
	}
	for _, v := range []string{"short", "true", "https://shop.example.com", "shop.example.com", "${{secret:vault:kv/x#y}}", "not-a-secret-value", "api.internal:8080 and more"} {
		if _, ok := got[v]; ok {
			t.Errorf("%q taken for a secret", v)
		}
	}
	// The project's own patterns add keys.
	extra := appSecrets(a, &app.SecretAge{Patterns: append(app.DefaultSecretPatterns, "GITHUB_*", "PUBLIC_*")}, nil)
	found := false
	for _, s := range extra {
		found = found || s.Value == "https://shop.example.com"
	}
	if !found {
		t.Error("project pattern PUBLIC_* not applied")
	}

	m := mask.New(appSecrets(a, &app.SecretAge{}, links))
	line := "boot: stripe=sk_live_0123456789 cache=redis://:hunter2hunter2@cache:6379/0 pg=" +
		url.QueryEscape("pgpassword0123456789") + " b64=" + base64.StdEncoding.EncodeToString([]byte("whsec_resolved_value"))
	out, keys := m.String(line)
	for _, v := range []string{"sk_live", "hunter2", "pgpassword", "whsec", base64.RawStdEncoding.EncodeToString([]byte("whsec_resolved_value"))} {
		if strings.Contains(out, v) {
			t.Errorf("%q left in %q", v, out)
		}
	}
	if !strings.Contains(out, "••••STRIPE_SECRET") || !strings.Contains(out, "••••CACHE_URL") || len(keys) != 4 {
		t.Errorf("got %q, keys %v", out, keys)
	}
}

func TestURLPassword(t *testing.T) {
	for v, want := range map[string]string{
		"postgres://u:p4ssw0rd!@db:5432/x": "p4ssw0rd!",
		"https://example.com/a@b":          "",
		"https://user@example.com":         "",
		"not a url":                        "",
	} {
		if got := urlPassword(v); got != want {
			t.Errorf("urlPassword(%q) = %q", v, got)
		}
	}
}

func TestLogEntryApp(t *testing.T) {
	for _, c := range []struct {
		e    logEntry
		want string
	}{
		{logEntry{Project: "p", Environment: "e", App: "a", Job: "p--e--a"}, "p--e--a"},
		{logEntry{Namespace: "default", Job: "p--e--a--cron-nightly/periodic-1700000000"}, "p--e--a"},
		{logEntry{Namespace: "default", Job: "p--e--a--run-abc"}, "p--e--a"},
		{logEntry{Namespace: render.SystemNamespace, Job: render.BuildJobID("p--e--a")}, "p--e--a"},
		{logEntry{Namespace: render.SystemNamespace, Job: "flotila-backup-p--e--db"}, ""},
		{logEntry{Namespace: "default", Job: "legacy"}, ""},
	} {
		if got := logEntryApp(c.e); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.e, got, c.want)
		}
	}
}

func TestMaskCast(t *testing.T) {
	m := mask.New([]mask.Secret{{Key: "API_TOKEN", Value: "tok_secret_123456"}})
	part := `{"height":24,"title":"alice in p--e--web (allocation 0123abcd)","version":2,"width":80}` + "\n" +
		`[0.5,"o","$ env\r\nAPI_TOKEN=tok_secret_123456\r\n"]` + "\n" + `[0.7,"r","100x30"]` + "\n" + `[0.9,"i","echo tok_secret_123456"]`
	out, keys := maskCast(m, part, nil)
	if strings.Contains(out, "tok_secret") || len(keys) != 1 || !strings.Contains(out, `"r","100x30"`) {
		t.Fatalf("got %q %v", out, keys)
	}
	for _, l := range strings.Split(out, "\n")[1:] {
		var ev []any
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
	}
	if got := recordingTitleTarget(part); got != "p--e--web" {
		t.Errorf("title target %q", got)
	}
}

func TestKeepLogsMaskSecrets(t *testing.T) {
	off := false
	old := &app.ProjectLogs{MaskSecrets: &off}
	if got := keepLogs(nil, old, nil); got == nil || got.MasksSecrets() {
		t.Fatal("omitted logs dropped mask_secrets: false")
	}
	if got := keepLogs(&app.ProjectLogs{Exclude: []app.LogExclusion{{Contains: "x"}}}, old, nil); got.MasksSecrets() {
		t.Fatal("omitted mask_secrets not kept")
	}
	on := true
	if got := keepLogs(&app.ProjectLogs{MaskSecrets: &on}, old, nil); got != nil {
		t.Fatalf("true is the default: %+v", got)
	}
	if !(*app.ProjectLogs)(nil).MasksSecrets() {
		t.Fatal("masking is not the default")
	}
}

func TestSecretOutputCheck(t *testing.T) {
	a := &app.App{ID: "p--e--a", Name: "a", Image: "x@sha256:abc", Services: []app.Service{{Name: "web"}}}
	sec := app.Security(a, app.SecurityFacts{Output: &app.OutputFacts{Masking: true}})
	if c := findCheck(sec.Checks, app.SecOutput); c == nil || c.Status != app.SecPass {
		t.Fatalf("%+v", c)
	}
	sec = app.Security(a, app.SecurityFacts{Output: &app.OutputFacts{Masking: true, Leaks: []app.SecretLeak{{Key: "API_KEY", Last: time.Now()}}}})
	if c := findCheck(sec.Checks, app.SecOutput); c == nil || c.Status != app.SecFail || !strings.Contains(c.Detail, "API_KEY") || len(sec.SecretLeaks) != 1 {
		t.Fatalf("%+v", c)
	}
	sec = app.Security(a, app.SecurityFacts{Output: &app.OutputFacts{}})
	if c := findCheck(sec.Checks, app.SecOutput); c == nil || c.Status != app.SecWarn {
		t.Fatalf("%+v", c)
	}
}

func findCheck(cs []app.SecurityCheck, id string) *app.SecurityCheck {
	for i := range cs {
		if cs[i].ID == id {
			return &cs[i]
		}
	}
	return nil
}

func TestAppMaskFromStore(t *testing.T) {
	s := newSecurityServer(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	a := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "x:1",
		Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL"}}, Services: []app.Service{{Name: "web"}}}
	putSecApp(t, s, a)
	s.store.PutVar("default", "nomad/jobs/"+a.ID, map[string]string{"STRIPE_SECRET": "sk_live_0123456789", "MODE": "production"})
	s.store.PutVar("default", render.LinkPath(a.ID, "web"), map[string]string{"shop--prod--pg": "pgpassword0123456789"})

	got := s.maskString(a.ID, "logs", "stripe sk_live_0123456789 pg pgpassword0123456789 mode production")
	if got != "stripe ••••STRIPE_SECRET pg ••••DATABASE_URL mode production" {
		t.Fatalf("got %q", got)
	}
	if s.appMask("shop--prod--none") != nil || s.appMask("") != nil {
		t.Fatal("matcher for no app")
	}
	// The project turns masking off.
	off := false
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}, Logs: &app.ProjectLogs{MaskSecrets: &off}}); err != nil {
		t.Fatal(err)
	}
	s.masks.entries = nil // the fake keeps every modify index at 1
	if s.appMask(a.ID) != nil {
		t.Fatal("masked with mask_secrets: false")
	}
}
