package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

// A save checks env_schema against the app's env, its env groups and
// links: problems are warnings without values, a required key that the
// save leaves missing is refused, one already missing only warns.
func TestEnvSchemaSave(t *testing.T) {
	s, _ := setupNomad(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutEnvGroup(&app.EnvGroup{Project: "shop", Name: "common", Env: map[string]string{"LOG_LEVEL": "loud"}}); err != nil {
		t.Fatal(err)
	}
	deployer := identity{Name: "dev", Role: auth.Deployer, Via: "session", base: auth.Deployer, baseAll: true}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/apps/{name}", func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, deployer))
		s.gate("app.put", s.putApp)(w, r)
	})
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/apps/shop--production--web?dry_run=true", strings.NewReader(body)))
		return w
	}
	schema := `"env_schema":{"API_KEY":{"required":true,"description":"the payment key"},"PORT":{"type":"int"},"LOG_LEVEL":{"type":"enum","enum":["debug","info"]}}`
	w := put(`{"image":"nginx:1.27","env":{"PORT":"eighty"},"env_groups":["common"],` + schema + `,"services":[{"name":"web","port":80,"count":1}]}`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "API_KEY") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = put(`{"image":"nginx:1.27","env":{"PORT":"eighty","API_KEY":"sealed:v1:abc"},"env_groups":["common"],` + schema + `,"services":[{"name":"web","port":80,"count":1}]}`)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out struct {
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	all := strings.Join(out.Warnings, "\n")
	if !strings.Contains(all, "PORT: not an integer") || !strings.Contains(all, "LOG_LEVEL: not one of debug, info (in env group common)") {
		t.Fatalf("%s", w.Body)
	}
	if strings.Contains(w.Body.String(), "eighty") || strings.Contains(w.Body.String(), "loud") {
		t.Fatalf("a value in the answer: %s", w.Body)
	}

	// A stored app that already misses the key: a save only warns.
	a := &app.App{ID: "shop--production--web", Project: "shop", Environment: "production", Name: "web", Image: "nginx:1.27",
		Services:  []app.Service{{Name: "web", Port: 80, Count: 1}},
		EnvSchema: map[string]*app.EnvSchemaKey{"API_KEY": {Required: true}}}
	warn, err := s.checkEnvSchema(a, a)
	if err != nil || len(warn) != 1 || !strings.Contains(warn[0], "API_KEY is required") {
		t.Fatal(warn, err)
	}
	// A secret is checked for presence only: no pattern tells about it.
	a.Env = map[string]string{"PAY_TOKEN": "tok-abc", "PLAIN": "abc"}
	a.EnvSchema = map[string]*app.EnvSchemaKey{"PAY_TOKEN": {Type: "regexp", Pattern: "x.*"}, "PLAIN": {Type: "regexp", Pattern: "x.*"}}
	if ps := s.envSchemaProblems(a); len(ps) != 1 || ps[0].Key != "PLAIN" {
		t.Fatalf("%+v", ps)
	}
	a.SecretKeys = []string{"PLAIN"}
	if ps := s.envSchemaProblems(a); len(ps) != 0 {
		t.Fatalf("secret_keys: %+v", ps)
	}
	a.Env, a.SecretKeys = nil, nil
	a.EnvSchema = map[string]*app.EnvSchemaKey{"API_KEY": {Required: true}}
	// A link gives the key.
	a.Databases = []app.DBLink{{Name: "db", Env: "API_KEY"}}
	if ps := s.envSchemaProblems(a); len(ps) != 0 {
		t.Fatal(ps)
	}
}

// Export and plans carry env_schema.
func TestEnvSchemaCanon(t *testing.T) {
	a := &app.App{Services: []app.Service{{Name: "web"}}, EnvSchema: map[string]*app.EnvSchemaKey{"PORT": {Type: "int", Required: true}}}
	c := canonApp(a, "")
	if get, _ := c["env_schema"].(map[string]any); get["PORT"].(map[string]any)["type"] != "int" {
		t.Fatalf("%v", c)
	}
	b := &app.App{Services: []app.Service{{Name: "web"}}, EnvSchema: map[string]*app.EnvSchemaKey{"PORT": {Type: "int"}}}
	if f := diff(c, canonApp(b, "")); len(f) == 0 {
		t.Fatal("no diff")
	}
}

// {} (Terraform) and no schema are the same: a token without the env
// scope may send it.
func TestEnvSchemaChanged(t *testing.T) {
	empty := map[string]*app.EnvSchemaKey{}
	one := map[string]*app.EnvSchemaKey{"A": {Required: true}}
	if schemaChanged(empty, nil) || schemaChanged(nil, empty) || schemaChanged(one, map[string]*app.EnvSchemaKey{"A": {Required: true}}) {
		t.Fatal("unchanged reported")
	}
	if !schemaChanged(one, nil) || !schemaChanged(empty, one) {
		t.Fatal("change missed")
	}
}
