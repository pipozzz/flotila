package main

import (
	"encoding/json"
	"testing"

	"github.com/pipozzz/flotila/internal/detect"
	"github.com/pipozzz/flotila/internal/yamlx"
)

func TestInitProjectFile(t *testing.T) {
	p := initPlan{Project: "shop", Env: "production", Name: "web", Domain: "shop.example.com", DBName: "db",
		Stack: detect.Stack{Kind: "node", Port: 3000, Builder: "auto", DB: "postgres"}}
	b, err := p.projectFile()
	if err != nil {
		t.Fatal(err)
	}
	j, err := yamlx.ToJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(j, &doc)
	env := doc["environments"].(map[string]any)["production"].(map[string]any)
	a := env["apps"].(map[string]any)["web"].(map[string]any)
	if doc["project"] != "shop" || env["addons"].(map[string]any)["db"].(map[string]any)["kind"] != "postgres" ||
		env["addons"].(map[string]any)["db"].(map[string]any)["backup"] == nil ||
		a["source"].(map[string]any)["upload"] != true || a["addons"].([]any)[0].(map[string]any)["addon"] != "db" {
		t.Fatalf("file:\n%s", b)
	}
	// The API body links the database by its ID; a repo replaces upload.
	p.Repo, p.Ref = "https://github.com/acme/shop", "main"
	body := p.appBody()
	if body["addons"].([]any)[0].(map[string]any)["addon"] != "shop--production--db" || body["source"].(map[string]any)["repo"] != p.Repo || body["source"].(map[string]any)["upload"] != nil {
		t.Fatalf("body: %v", body)
	}
}
