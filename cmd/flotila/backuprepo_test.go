package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupsSet(t *testing.T) {
	repoTestPoll = time.Millisecond
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("topsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/backups/repository": `{"configured":true,"repository":"s3:https://h/old","access_key_id":"AK","region":"eu","test":{"req":"r2","status":"ok"}}`,
		"PUT /api/backups/repository": `{"configured":true,"password":"gen-pass","test":{"req":"r2","status":"running"}}`,
		"GET /api/backups/copy":       `{"configured":false}`,
	})
	out, code := runArgs(t, "backups", "set", "s3:https://h/new", "-secret-key-file", key, "-generate-password", "-init")
	if code != 0 || !strings.Contains(out, "gen-pass") || !strings.Contains(out, "test: ok") || strings.Contains(out, "topsecret") {
		t.Fatalf("exit %d: %s", code, out)
	}
	// Omitted settings are sent as they are, the secrets not at all.
	body := f.body["PUT /api/backups/repository"]
	for _, want := range []string{`"repository":"s3:https://h/new"`, `"access_key_id":"AK"`, `"region":"eu"`, `"secret_access_key":"topsecret"`, `"generate_password":true`, `"init":true`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	if _, code := runArgs(t, "backups", "set", "-region", "us"); code != 0 {
		t.Fatalf("region alone: exit %d", code)
	}
	if b := f.body["PUT /api/backups/repository"]; strings.Contains(b, "password") || strings.Contains(b, "secret") || !strings.Contains(b, `"s3:https://h/old"`) {
		t.Errorf("region alone sent %s", b)
	}
	if _, code := runArgs(t, "backups", "set", "-copy"); code == 0 {
		t.Error("a copy without an address accepted")
	}
}

func TestBackupsTestFails(t *testing.T) {
	repoTestPoll = time.Millisecond
	newFakeAPI(t, map[string]string{
		"GET /api/backups/repository":       `{"configured":true,"repository":"s3:https://h/b","test":{"req":"r1","status":"failed","error":"wrong password"}}`,
		"POST /api/backups/repository/test": `{"test":{"req":"r1","status":"running"}}`,
	})
	if _, code := runArgs(t, "backups", "test"); code != 1 {
		t.Fatalf("exit %d", code)
	}
}
