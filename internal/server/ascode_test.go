package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

func asCodeCall(t *testing.T, s *Server, token, body string) (int, asCodeResult, string) {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/as-code", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Pattern = "POST /api/as-code"
	w := httptest.NewRecorder()
	s.needAny(auth.Deployer, s.showAsCode)(w, r)
	var res asCodeResult
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, res, w.Body.String()
}

func asCodeServer(t *testing.T) *Server {
	t.Helper()
	s := writableNomad(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Description: "The shop", Environments: []string{"production", "staging"}}); err != nil {
		t.Fatal(err)
	}
	a := &app.App{
		ID: app.MakeID("shop", "production", "web"), Project: "shop", Environment: "production", Name: "web",
		Image: "ghost:5", Env: map[string]string{"API_KEY": "s3cret-value", "DB": "${{db.URL}}"},
		Databases: []app.DBLink{{DB: app.MakeID("shop", "production", "db"), Kind: "postgres"}},
		Services:  []app.Service{{Name: "web", Port: 2368, Count: 2, Domains: []string{"blog.example.com"}}},
	}
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	return s
}

func noSecret(t *testing.T, raw string, secrets ...string) {
	t.Helper()
	for _, sec := range secrets {
		if strings.Contains(raw, sec) {
			t.Errorf("secret %q printed: %s", sec, raw)
		}
	}
}

func TestAsCodeSavedApp(t *testing.T) {
	s := asCodeServer(t)
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"app","id":"shop--production--web"}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	noSecret(t, raw, "s3cret-value")
	for _, want := range []string{"project: shop", "description: The shop", "API_KEY: null", "image: ghost:5", "- addon: db"} {
		if !strings.Contains(res.YAML, want) {
			t.Errorf("yaml lacks %q:\n%s", want, res.YAML)
		}
	}
	if !strings.Contains(res.Curl, `"$FLOTILA_URL/api/apps/shop--production--web"`) || strings.Contains(res.Curl, `"env"`) ||
		!strings.Contains(res.Curl, `"addon": "shop--production--db"`) || !strings.Contains(res.Curl, "$FLOTILA_TOKEN") {
		t.Errorf("curl:\n%s", res.Curl)
	}
	if !strings.Contains(res.CLI, "flotila export shop -o flotila.yaml") || !strings.Contains(res.CLI, "flotila env set -a shop/production/web API_KEY='<set me>'") {
		t.Errorf("cli:\n%s", res.CLI)
	}
	for _, want := range []string{`resource "flotila_app" "web"`, `variable "api_key"`, "API_KEY = var.api_key", "sensitive = true", `DB      = "$${{db.URL}}"`, "  project     = \"shop\""} {
		if !strings.Contains(res.Terraform, want) {
			t.Errorf("terraform lacks %q:\n%s", want, res.Terraform)
		}
	}
	if len(res.Secrets) != 1 || res.Secrets[0] != "API_KEY" {
		t.Errorf("secrets %v", res.Secrets)
	}
}

func TestAsCodeSpecApp(t *testing.T) {
	s := asCodeServer(t)
	spec := `{"image":"nginx:1","env":{"TOKEN":"tok-123","URL":"${{api.INTERNAL_URL}}"},
		"source":null,
		"services":[{"name":"web","port":80,"count":1,"env":{"QUEUE":"q-secret"},
			"basic_auth":[{"user":"ann","password":"pw-123"}],
			"files":[{"path":"/etc/x.conf","content":"file-secret","secret":true}]}],
		"cron":[{"name":"nightly","schedule":"0 3 * * *","command":["true"]}]}`
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"app","id":"shop--staging--api","spec":`+spec+`}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	noSecret(t, raw, "tok-123", "q-secret", "pw-123", "file-secret")
	for _, want := range []string{"TOKEN: ${TOKEN}", "QUEUE: ${WEB_QUEUE}", "URL: ${{api.INTERNAL_URL}}", "staging:"} {
		if !strings.Contains(res.YAML, want) {
			t.Errorf("yaml lacks %q:\n%s", want, res.YAML)
		}
	}
	if !strings.Contains(res.YAML, "password: ${WEB_PASSWORD_ANN}") || !res.CLIOnly || !strings.Contains(res.Terraform, "password = var.web_password_ann") {
		t.Errorf("basic auth password:\n%s\n%s", res.YAML, res.Terraform)
	}
	if !strings.Contains(res.Curl, `"TOKEN": "<set me>"`) {
		t.Errorf("curl:\n%s", res.Curl)
	}
	if !strings.Contains(res.CLI, "export TOKEN='<set me>'") || !strings.Contains(res.CLI, "export WEB_QUEUE='<set me>'") || !strings.Contains(res.CLI, "export WEB_PASSWORD_ANN=") {
		t.Errorf("cli:\n%s", res.CLI)
	}
	if strings.Contains(res.Terraform, "cron") || len(res.Notes) == 0 {
		t.Errorf("terraform should drop cron with a note:\n%s\n%v", res.Terraform, res.Notes)
	}
	if !strings.Contains(res.Terraform, "QUEUE = var.web_queue") {
		t.Errorf("terraform:\n%s", res.Terraform)
	}
}

func TestAsCodeScope(t *testing.T) {
	s := asCodeServer(t)
	if err := s.store.PutUser(&auth.User{Name: "bob", Role: auth.Deployer, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	secret, rec := auth.NewToken("bob", "t")
	rec.Role, rec.Projects = auth.Deployer, []string{"other"}
	if err := s.store.PutToken("bob", rec); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"kind":"app","id":"shop--production--web"}`, `{"kind":"project","id":"shop"}`} {
		if code, _, raw := asCodeCall(t, s, secret, body); code != 404 {
			t.Errorf("%s: %d %s", body, code, raw)
		}
	}
	// A spec reads nothing, but the project's own settings stay out for
	// someone who does not see it.
	code, res, raw := asCodeCall(t, s, secret, `{"kind":"addon","id":"shop--production--cache","spec":{"kind":"redis"}}`)
	if code != 200 || strings.Contains(res.YAML, "The shop") {
		t.Errorf("%d %s", code, raw)
	}
	if code, _, _ := asCodeCall(t, s, "root-token", `{"kind":"nope"}`); code != 422 {
		t.Errorf("bad kind: %d", code)
	}
	if code, _, _ := asCodeCall(t, s, "root-token", `{"kind":"app","id":"missing--x--y"}`); code != 404 {
		t.Errorf("missing app: %d", code)
	}
}

func TestAsCodeOtherKinds(t *testing.T) {
	s := asCodeServer(t)
	// Database.
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"addon","id":"shop--production--db","spec":{"kind":"postgres","backup":{"schedule":"0 3 * * *"}}}`)
	if code != 200 || !strings.Contains(res.YAML, "kind: postgres") || !strings.Contains(res.Terraform, `resource "flotila_addon" "db"`) ||
		!strings.Contains(res.Curl, "/api/addons/shop--production--db") {
		t.Errorf("database: %d %s", code, raw)
	}
	// Saved project.
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"project","id":"shop"}`)
	if code != 200 || !strings.Contains(res.YAML, "staging: {}") || !strings.Contains(res.Terraform, `environments = ["production", "staging"]`) ||
		!strings.Contains(res.Curl, "/api/projects/shop") {
		t.Errorf("project: %d %s", code, raw)
	}
	// Env group of an environment.
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"env_group","id":"shop/staging/mail","spec":{"description":"Mail","env":{"SMTP_PASSWORD":"smtp-secret","HOST":"${{secret:vault:mail#host}}"}}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	noSecret(t, raw, "smtp-secret")
	if !strings.Contains(res.YAML, "SMTP_PASSWORD: ${SMTP_PASSWORD}") || !strings.Contains(res.Curl, "env-groups/mail?environment=staging") ||
		!strings.Contains(res.CLI, "flotila env set -g shop/staging/mail") || !strings.Contains(res.Terraform, `resource "flotila_env_group" "mail_staging"`) {
		t.Errorf("env group: %s", raw)
	}
	// Alert rule: of every project, API only; of a project, in its file.
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"alert_rule","id":"cpu","spec":{"kind":"memory_high","threshold":90,"for_seconds":300}}`)
	if code != 200 || res.YAML != "" || res.Terraform != "" || !strings.Contains(res.Curl, "/api/alerts/rules/cpu") || len(res.Notes) == 0 {
		t.Errorf("alert rule: %d %s", code, raw)
	}
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"alert_rule","id":"shop-cpu","spec":{"kind":"memory_high","threshold":90,"project":"shop"}}`)
	if d, err := parseDoc([]byte(res.YAML)); code != 200 || err != nil || d.Alerts["shop-cpu"]["threshold"] == nil || d.Alerts["shop-cpu"]["project"] != nil {
		t.Errorf("a project's rule: %d %v %s", code, err, raw)
	}
	// Check: secret headers, bodies and the heartbeat token stay out.
	spec := `{"type":"http-steps","token":"hb-token","target":"https://x.example.com","interval_seconds":60,"steps":[
		{"method":"POST","url":"https://x.example.com/login","body":"pw=body-secret","body_secret":true,
		 "headers":[{"name":"Authorization","value":"Bearer auth-secret"},{"name":"X-Key","value":"key-secret","secret":true},{"name":"Accept","value":"text/html"}]}]}`
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"check","id":"shop--login","spec":`+spec+`}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	noSecret(t, raw, "hb-token", "body-secret", "auth-secret", "key-secret")
	if d, err := parseDoc([]byte(res.YAML)); err != nil || d.Checks["login"]["steps"] == nil {
		t.Errorf("check in the file: %v\n%s", err, res.YAML)
	}
	if !strings.Contains(res.Curl, "/api/checks/shop--login") || !strings.Contains(res.Curl, "text/html") {
		t.Errorf("check: %s", res.Curl)
	}
}

func TestHCLString(t *testing.T) {
	for in, want := range map[string]string{
		`a"b`:         `"a\"b"`,
		"${{db.URL}}": `"$${{db.URL}}"`,
		"%{ if }":     `"%%{ if }"`,
		"$5 \\ x\n":   `"$5 \\ x\n"`,
	} {
		if got := hclString(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
	if shq("it's") != `'it'\''s'` || shq("shop/production/web") != "shop/production/web" {
		t.Error("shq")
	}
}

// A form that keeps the env leaves it out: the saved keys stay null in the
// file (keep) and out of the API body.
func TestAsCodeSpecKeepsEnv(t *testing.T) {
	s := asCodeServer(t)
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"app","id":"shop--production--web","spec":{"image":"ghost:6","services":[{"name":"web","port":2368,"count":2}]}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	noSecret(t, raw, "s3cret-value")
	if !strings.Contains(res.YAML, "API_KEY: null") || !strings.Contains(res.YAML, "image: ghost:6") {
		t.Errorf("yaml:\n%s", res.YAML)
	}
	if strings.Contains(res.Curl, `"env"`) || strings.Contains(res.CLI, "export API_KEY") || !strings.Contains(res.CLI, "flotila env set -a shop/production/web API_KEY=") {
		t.Errorf("curl/cli:\n%s\n%s", res.Curl, res.CLI)
	}
	if !strings.Contains(res.Terraform, "API_KEY = var.api_key") {
		t.Errorf("terraform must keep the kept keys as variables:\n%s", res.Terraform)
	}
	code, res, raw = asCodeCall(t, s, "root-token", `{"kind":"env_group","id":"shop/mail","spec":{"description":"Mail","env":{"SMTP_PASSWORD":null,"NEW":"x"}}}`)
	if code != 200 || !strings.Contains(res.YAML, "SMTP_PASSWORD: null") || strings.Contains(res.Curl, `"env"`) ||
		strings.Contains(res.CLI, "SMTP_PASSWORD=") || !strings.Contains(res.CLI, "NEW=") {
		t.Errorf("env group keep: %d %s", code, raw)
	}
}

// Review findings: sidecar env is not a secret, literal ${X} survives the
// CLI, a saved project's PUT keeps preview environments, env group keys
// are checked, colliding names get suffixes.
func TestAsCodeEdges(t *testing.T) {
	s := asCodeServer(t)
	spec := `{"image":"nginx:1","env":{"A_B":"1"},"services":[{"name":"a","port":80,"count":1,"env":{"B":"2"},
		"command":["sh","-c","echo ${HOME}"],
		"sidecars":[{"name":"log","image":"busybox:1","env":{"LEVEL":"debug"}}]}]}`
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"app","id":"shop--staging--x","spec":`+spec+`}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if !strings.Contains(res.YAML, "LEVEL: debug") || !strings.Contains(res.YAML, "echo $${HOME}") {
		t.Errorf("yaml:\n%s", res.YAML)
	}
	if !strings.Contains(res.YAML, "A_B: ${A_B}") || !strings.Contains(res.YAML, "B: ${A_B_2}") {
		t.Errorf("names must not collide:\n%s", res.YAML)
	}
	s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production", "staging", "pr-1"}})
	_, res, _ = asCodeCall(t, s, "root-token", `{"kind":"project","id":"shop"}`)
	if !strings.Contains(res.Curl, `"pr-1"`) || strings.Contains(res.YAML, "pr-1") {
		t.Errorf("project:\n%s\n%s", res.Curl, res.YAML)
	}
	if code, _, _ := asCodeCall(t, s, "root-token", `{"kind":"env_group","id":"shop/mail","spec":{"env":{"X;rm -rf ~":"1"}}}`); code != 422 {
		t.Errorf("bad env key: %d", code)
	}
}

// Env variables named like the fields scrubSecrets removes stay (#913).
func TestAsCodeEnvNamedToken(t *testing.T) {
	s := asCodeServer(t)
	a, err := s.store.Get("shop--production--web")
	if err != nil {
		t.Fatal(err)
	}
	a.Env = map[string]string{"token": "s3cret-token", "password": "s3cret-pw", "secret": "true"}
	a.Services[0].Env = map[string]string{"token": "s3cret-svc"}
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	code, res, raw := asCodeCall(t, s, "root-token", `{"kind":"app","id":"shop--production--web"}`)
	if code != 200 {
		t.Fatal(code, raw)
	}
	noSecret(t, raw, "s3cret-token", "s3cret-pw", "s3cret-svc")
	if n := strings.Count(res.YAML, "token: null"); n != 2 || !strings.Contains(res.YAML, "password: null") {
		t.Errorf("env variables missing:\n%s", res.YAML)
	}
}
