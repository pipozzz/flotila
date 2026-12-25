package server

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/dotenv"
)

func TestEnvImportPatch(t *testing.T) {
	cur := map[string]string{"KEEP": "same", "CHANGE": "old", "GONE": "x"}
	file := "KEEP=same\nCHANGE=new\nNEW='n'\n"
	p, err := envImport{Dotenv: file}.patch(cur)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(p, map[string]any{"CHANGE": "new", "NEW": "n"}) {
		t.Fatalf("merge: %v", p)
	}
	p, _ = envImport{Dotenv: file, RemoveMissing: true}.patch(cur)
	if !maps.Equal(p, map[string]any{"CHANGE": "new", "NEW": "n", "GONE": nil}) {
		t.Fatalf("remove_missing: %v", p)
	}
	if _, err := (envImport{Dotenv: "A=1\nsecret-ish line\n"}).patch(cur); err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("errors: %v", err)
	}
	if _, err := (envImport{Dotenv: "# nothing\n", RemoveMissing: true}).patch(cur); err == nil {
		t.Fatal("an empty file must not clear the env")
	}
}

func TestDotenvPreview(t *testing.T) {
	res := dotenv.Parse([]byte("A=secret-a\nB=secret-b\nbad line\nC=secret-c\nA=secret-a2\n"))
	out := dotenvPreview(res, map[string]string{"A": "secret-a2", "B": "other", "Z": "z"}, noCreds)
	b, _ := json.Marshal(out)
	js := string(b)
	if strings.Contains(js, "secret") {
		t.Fatalf("values echoed: %s", js)
	}
	want := `{"duplicates":[{"key":"A","lines":[1,5]}],"errors":[{"line":3,"error":"expected KEY=value"}],` +
		`"keys":[{"key":"B","line":2,"status":"changed"},{"key":"C","line":4,"status":"added"},{"key":"A","line":5,"status":"unchanged"}],"missing":["Z"]}`
	if js != want {
		t.Fatalf("got  %s\nwant %s", js, want)
	}
	b, _ = json.Marshal(dotenvPreview(dotenv.Parse([]byte("A=1")), nil, noCreds))
	if string(b) != `{"duplicates":[],"errors":[],"keys":[{"key":"A","line":1}]}` {
		t.Fatalf("no target: %s", b)
	}
}

func noCreds(map[string]string) []app.CredentialFinding { return nil }
