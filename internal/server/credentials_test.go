package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/dotenv"
	"github.com/pipozzz/flotila/internal/store"
)

// ghTok is a GitHub-token-shaped test value built at run time.
func ghTok() string { return "gh" + "p_" + strings.Repeat("Ab3d", 9) }

// A credential under a key no pattern names is masked; not_secret_keys
// turns it off, secret_keys adds a key whatever its value.
func TestAppSecretsCredentials(t *testing.T) {
	a := &app.App{ID: "p--prod--web", Project: "p", Environment: "prod", Name: "web",
		Env: map[string]string{"GREETING": ghTok(), "DEMO_TOKEN": "demo-token-value", "PUBLIC_ID": "public-id-value"},
		Services: []app.Service{{Name: "web", Env: map[string]string{"UPSTREAM": "https://u:upstreampass@up.example.com/"}},
			{Name: "worker", Env: map[string]string{"QUEUE": "queue-name-value"}}},
	}
	keys := func() map[string]string {
		got := map[string]string{}
		for _, s := range appSecrets(a, &app.SecretAge{}, nil) {
			got[s.Value] = s.Key
		}
		return got
	}
	got := keys()
	if got[ghTok()] != "GREETING" || got["demo-token-value"] != "DEMO_TOKEN" || got["upstreampass"] != "UPSTREAM" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["public-id-value"]; ok {
		t.Fatal("PUBLIC_ID masked without secret_keys")
	}
	a.SecretKeys = []string{"PUBLIC_ID", "worker:QUEUE"}
	a.NotSecretKeys = []string{"GREETING", "DEMO_TOKEN"}
	got = keys()
	if got["public-id-value"] != "PUBLIC_ID" || got["queue-name-value"] != "QUEUE" {
		t.Fatalf("secret_keys: %v", got)
	}
	if _, ok := got[ghTok()]; ok {
		t.Fatal("not_secret_keys ignored for a detected key")
	}
	if _, ok := got["demo-token-value"]; ok {
		t.Fatal("not_secret_keys ignored for a pattern")
	}
}

func TestKeyAgesCredentials(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	old := now.Add(-200 * 24 * time.Hour)
	ch := map[string]store.EnvKeyChange{
		"GREETING":   {Time: old, Credential: "a GitHub token"},
		"API_TOKEN":  {Time: old, Credential: "a GitHub token"},
		"worker:URL": {Time: old, Credential: "a password in a URL"},
		"PLAIN":      {Time: old},
	}
	pol := &app.SecretAge{MaxAgeDays: 90}
	ks := keyAges(pol, nil, ch, now, true)
	if len(ks) != 3 || ks[1].Key != "GREETING" || !ks[1].Stale || ks[1].Credential != "a GitHub token" || ks[0].Credential != "" {
		t.Fatalf("%+v", ks) // API_TOKEN: the pattern names it, no credential noted
	}
	owner := &app.App{NotSecretKeys: []string{"GREETING"}, SecretKeys: []string{"PLAIN"}}
	ks = keyAges(pol, owner, ch, now, true)
	var names []string
	for _, k := range ks {
		names = append(names, k.Key)
	}
	if strings.Join(names, ",") != "API_TOKEN,PLAIN,worker:URL" {
		t.Fatalf("%v", names)
	}
}

func TestDotenvPreviewCredentials(t *testing.T) {
	owner := &app.App{NotSecretKeys: []string{"DEMO"}}
	res := dotenv.Parse([]byte("GREETING=" + ghTok() + "\nDEMO=" + ghTok() + "\nAPI_TOKEN=" + ghTok() + "\nPLAIN=x\n"))
	out := dotenvPreview(res, nil, func(env map[string]string) []app.CredentialFinding {
		return owner.UnnamedCredentials(&app.SecretAge{}, env)
	})
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), ghTok()) {
		t.Fatal("a value in the preview")
	}
	keys := out["keys"].([]dotenvKey)
	if keys[0].Credential != "a GitHub token" || keys[1].Credential != "" || keys[2].Credential != "" || keys[3].Credential != "" {
		t.Fatalf("%+v", keys)
	}
}
