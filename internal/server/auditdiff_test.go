package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func flat(t *testing.T, v any) map[string]string {
	t.Helper()
	m, ok := flatSnap(v, nil)
	if !ok {
		t.Fatal("flatSnap failed")
	}
	return m
}

func TestAuditChangesApp(t *testing.T) {
	old := &app.App{ID: "shop--prod--web", Image: "nginx:1.27", Env: map[string]string{"API_KEY": "hunter2", "MODE": "a"},
		Services: []app.Service{{Name: "web", CPU: 100, MemoryMB: 128, Env: map[string]string{"SVC_SECRET": "x"}}}}
	nw := &app.App{ID: "shop--prod--web", Image: "nginx:1.28", Env: map[string]string{"API_KEY": "hunter3", "NEW": "v"},
		Services: []app.Service{{Name: "web", CPU: 200, MemoryMB: 128, Env: map[string]string{"SVC_SECRET": "y"}}}}
	cs := flatChanges(flat(t, deploySpec(old)), flat(t, deploySpec(nw)))
	got := map[string]store.Change{}
	for _, c := range cs {
		got[c.Path] = c
	}
	want := map[string]store.Change{
		"image":                        {Path: "image", Kind: "changed", From: "nginx:1.27", To: "nginx:1.28"},
		"services[web].cpu":            {Path: "services[web].cpu", Kind: "changed", From: "100", To: "200"},
		"env.API_KEY":                  {Path: "env.API_KEY", Kind: "changed", To: "(changed)"},
		"env.MODE":                     {Path: "env.MODE", Kind: "removed"},
		"env.NEW":                      {Path: "env.NEW", Kind: "added", To: "(set)"},
		"services[web].env.SVC_SECRET": {Path: "services[web].env.SVC_SECRET", Kind: "changed", To: "(changed)"},
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: %+v, want %+v", k, got[k], w)
		}
	}
	if len(cs) != len(want) {
		t.Errorf("changes %+v", cs)
	}
	b, _ := json.Marshal(cs)
	for _, secret := range []string{"hunter", `"v"`, `"x"`, `"y"`} {
		if strings.Contains(string(b), secret) {
			t.Errorf("a secret value in the change set: %s", b)
		}
	}
}

func TestAuditChangesSecretFields(t *testing.T) {
	a := &auth.User{Name: "ana", Role: auth.Deployer, Hash: "pbkdf2$1$a$b", TOTP: "JBSWY3DP"}
	b := &auth.User{Name: "ana", Role: auth.Admin, Hash: "pbkdf2$1$c$d", Recovery: []string{"r1"}}
	cs := flatChanges(flat(t, a), flat(t, b))
	out, _ := json.Marshal(cs)
	for _, s := range []string{"pbkdf2", "JBSWY3DP", "r1"} {
		if strings.Contains(string(out), s) {
			t.Errorf("secret %q in %s", s, out)
		}
	}
	if !strings.Contains(string(out), `"path":"role","kind":"changed","from":"deployer","to":"admin"`) {
		t.Errorf("role change missing: %s", out)
	}
	for _, p := range []string{"services[web].basic_auth.password_hash", "source.token", "services[web].files[/etc/x].content_sha256", "secrets.api_key", "env.X", "totp"} {
		if !secretPath(p) {
			t.Errorf("%s: not secret", p)
		}
	}
	for _, p := range []string{"services[web]", "image", "services[web].cpu", "signatures.keys[k].public_key", "budget.monthly"} {
		if secretPath(p) {
			t.Errorf("%s: secret", p)
		}
	}
}

func TestAuditDiffFinish(t *testing.T) {
	d := &auditDiff{before: map[string]string{"image": "a"}, snap: func(*Server, *http.Request) (any, error) { return nil, store.ErrNotFound }}
	r := httptest.NewRequest("DELETE", "/api/apps/x", nil)
	if cs := d.finish(nil, r, 200); len(cs) != 1 || cs[0].Kind != "removed" {
		t.Errorf("deleted: %+v", cs)
	}
	if cs := d.finish(nil, r, 202); cs != nil {
		t.Errorf("held for approval: %+v", cs)
	}
	if cs := d.finish(nil, r, 422); cs != nil {
		t.Errorf("refused: %+v", cs)
	}
	var none *auditDiff
	if cs := none.finish(nil, r, 200); cs != nil {
		t.Errorf("not covered: %+v", cs)
	}
	ev := store.Event{Changes: []store.Change{{Path: "services[web].memory_mb"}}}
	if !changeMatches(&ev, "Memory") || changeMatches(&ev, "cpu") {
		t.Error("changeMatches")
	}
}

func TestAuditChangesNestedSecrets(t *testing.T) {
	old := &app.App{Services: []app.Service{{Name: "web", BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: "$2a$10$abcdefghijklmnopqrstuv0123456789"}}}}}
	nw := &app.App{Services: []app.Service{{Name: "web", BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: "$2a$10$zzzzzzzzzzzzzzzzzzzzzz9876543210"}}}}}
	cs := flatChanges(flat(t, deploySpec(old)), flat(t, deploySpec(nw)))
	b, _ := json.Marshal(cs)
	if len(cs) != 1 || strings.Contains(string(b), "$2a$") || strings.Contains(string(b), "sha256") {
		t.Errorf("basic auth: %s", b)
	}
	m := flat(t, map[string]any{"health": map[string]any{"headers": map[string]any{"Authorization": "Bearer abc"}}})
	if cs := flatChanges(nil, m); len(cs) != 1 || cs[0].To != "(set)" {
		t.Errorf("health headers: %+v", cs)
	}
}
