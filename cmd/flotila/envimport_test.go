package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvImport(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/import/dotenv":         `{"keys":[{"key":"A","line":1,"status":"changed"},{"key":"B","line":2,"status":"unchanged"}],"errors":[],"duplicates":[],"missing":["OLD"]}`,
		"PATCH /api/apps/shop--prod--web": `{"app":"shop--prod--web","eval_id":"e1"}`,
	})
	file := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(file, []byte("A=1\nB=2\n"), 0o600)
	if err := cmdEnv([]string{"import", "-a", "shop/prod/web", "-dry-run", file}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, ",") != "POST /api/import/dotenv" {
		t.Fatalf("dry run calls %v", f.calls)
	}
	if err := cmdEnv([]string{"import", file, "-a", "shop/prod/web", "-replace"}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		EnvImport struct {
			Dotenv        string `json:"dotenv"`
			RemoveMissing bool   `json:"remove_missing"`
		} `json:"env_import"`
	}
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &got)
	if got.EnvImport.Dotenv != "A=1\nB=2\n" || !got.EnvImport.RemoveMissing {
		t.Fatalf("patch body %+v", got)
	}
	if f.body["POST /api/import/dotenv"] != "A=1\nB=2\n" {
		t.Fatalf("preview body %q", f.body["POST /api/import/dotenv"])
	}
}

func TestEnvImportErrors(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/import/dotenv": `{"keys":[{"key":"A","line":1,"status":"added"}],"errors":[{"line":2,"error":"expected KEY=value"}],"duplicates":[],"missing":[]}`,
	})
	file := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(file, []byte("A=1\nbad\n"), 0o600)
	err := cmdEnv([]string{"import", "-g", "shop/prod/mail", file})
	if err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Fatalf("err %v", err)
	}
	if strings.Join(f.calls, ",") != "POST /api/import/dotenv" {
		t.Fatalf("calls %v", f.calls)
	}
	if err := cmdEnv([]string{"import", "-a", "shop/prod/web"}); err == nil {
		t.Fatal("no file")
	}
}
