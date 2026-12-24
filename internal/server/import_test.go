package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/k8simport"
	"github.com/pipozzz/flotila/internal/paasimport"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// Converted compose files must pass what plan checks (once placeholders
// are filled, as the CLI does), except an app whose image is unknown.
func TestComposeImportPlans(t *testing.T) {
	files, _ := filepath.Glob("../compose/testdata/*.yml")
	if len(files) == 0 {
		t.Fatal("no compose test files")
	}
	placeholder := regexp.MustCompile(`([^$]|^)\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, _ := os.ReadFile(f)
			doc, _, err := compose.Convert(raw, "imp", "production")
			if err != nil {
				t.Fatal(err)
			}
			y, err := compose.YAML(doc)
			if err != nil {
				t.Fatal(err)
			}
			filled := placeholder.ReplaceAll(y, []byte("${1}filled.example.com"))
			js, err := yamlx.ToJSON(filled)
			if err != nil {
				t.Fatal(err)
			}
			var d iacDoc
			dec := json.NewDecoder(bytes.NewReader(js))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&d); err != nil {
				t.Fatal(err)
			}
			env := d.Environments["production"]
			dbIDs, kinds := map[string]string{}, map[string]string{}
			for n, e := range env.Databases {
				var db app.Database
				if err := remarshal(e, &db); err != nil {
					t.Fatal(err)
				}
				db.ID, db.Name, db.Project, db.Environment = app.MakeID("imp", "production", n), n, "imp", "production"
				db.Defaults()
				if err := db.Validate(); err != nil {
					t.Errorf("database %s: %v", n, err)
				}
				dbIDs["production/"+n], kinds[db.ID] = db.ID, db.Kind
			}
			for n, e := range env.Apps {
				_, _, err := desiredApp(e, nil, app.MakeID("imp", "production", n), "imp", "production", n, dbIDs, kinds)
				if filepath.Base(f) == "build.yml" && n == "app" {
					if err == nil || !strings.Contains(err.Error(), "image or source is required") {
						t.Errorf("app built from a local directory: %v, want image or source is required", err)
					}
					continue
				}
				if err != nil {
					t.Errorf("app %s: %v", n, err)
				}
			}
		})
	}
}

func TestImportComposeHandler(t *testing.T) {
	s := &Server{}
	raw, _ := os.ReadFile("../compose/testdata/wordpress.yml")
	rec := httptest.NewRecorder()
	s.importCompose(rec, httptest.NewRequest("POST", "/api/import/compose?project=blog&environment=staging", bytes.NewReader(raw)))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		YAML     string   `json:"yaml"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.Contains(out.YAML, "project: blog") || !strings.Contains(out.YAML, "  staging:") || len(out.Warnings) == 0 {
		t.Fatalf("unexpected: %+v", out)
	}
	rec = httptest.NewRecorder()
	s.importCompose(rec, httptest.NewRequest("POST", "/api/import/compose?project=Bad_Name", bytes.NewReader(raw)))
	if rec.Code != 400 {
		t.Fatalf("invalid project: %d", rec.Code)
	}
}

// The JSON body carries the files a compose file references.
func TestImportComposeHandlerFiles(t *testing.T) {
	s := &Server{}
	compose := "services:\n  web:\n    image: nginx:1.27\n    env_file: .env\n    configs: [site]\nconfigs:\n  site:\n    file: ./site.conf\n"
	post := func(body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/import/compose?project=blog", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.importCompose(rec, req)
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := post(map[string]any{"compose": compose, "files": map[string]string{".env": "A=1\n", "site.conf": "listen 80;\n"}})
	if code != 200 || !strings.Contains(out["yaml"].(string), "A: \"1\"") || !strings.Contains(out["yaml"].(string), "path: /site") {
		t.Fatalf("%d %v", code, out)
	}
	if fs, _ := json.Marshal(out["files"]); !strings.Contains(string(fs), `"kind":"config","path":"site.conf","provided":true,"required":true,"services":["web"]`) {
		t.Fatalf("files %s", fs)
	}
	if code, out := post(map[string]any{"compose": compose, "files": map[string]string{".env": strings.Repeat("x", 65<<10)}}); code != 400 {
		t.Fatalf("too large: %d %v", code, out)
	}
	// A compose file sent as JSON with application/json stays a compose file.
	if code, out := post(map[string]any{"services": map[string]any{"web": map[string]any{"image": "nginx:1.27"}}}); code != 200 {
		t.Fatalf("JSON compose: %d %v", code, out)
	}
}

// Heroku, Render and Kubernetes conversions must pass what plan checks too.
func TestPaasImportPlans(t *testing.T) {
	read := func(f string) []byte {
		b, err := os.ReadFile("../paasimport/testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	placeholder := regexp.MustCompile(`([^$]|^)\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	convs := map[string]func() (*app.ProjectFile, []string, error){
		"heroku": func() (*app.ProjectFile, []string, error) {
			return paasimport.Heroku(read("rails.Procfile"), read("rails.app.json"), paasimport.Options{Project: "imp"})
		},
		"heroku-procfile": func() (*app.ProjectFile, []string, error) {
			return paasimport.Heroku(read("node.Procfile"), nil, paasimport.Options{Project: "imp"})
		},
		"render": func() (*app.ProjectFile, []string, error) {
			return paasimport.Render(read("render.yaml"), paasimport.Options{Project: "imp"})
		},
		"render-projects": func() (*app.ProjectFile, []string, error) {
			return paasimport.Render(read("render-projects.yaml"), paasimport.Options{Project: "imp", Environment: "production"})
		},
	}
	for _, f := range []string{"web", "postgres", "cronjob", "migrate"} {
		convs["k8s-"+f] = func() (*app.ProjectFile, []string, error) {
			return k8simport.Convert(read("../../k8simport/testdata/"+f+".yaml"), k8simport.Options{Project: "imp"})
		}
	}
	for name, conv := range convs {
		t.Run(name, func(t *testing.T) {
			doc, _, err := conv()
			if err != nil {
				t.Fatal(err)
			}
			y, err := paasimport.YAML(doc, name)
			if err != nil {
				t.Fatal(err)
			}
			filled := placeholder.ReplaceAllFunc(y, func(m []byte) []byte {
				if bytes.HasSuffix(m, []byte("${GIT_REPO}")) {
					return append(m[:len(m)-len("${GIT_REPO}")], "https://github.com/acme/x"...)
				}
				return append(m[:bytes.Index(m, []byte("${"))], "filled"...)
			})
			js, err := yamlx.ToJSON(filled)
			if err != nil {
				t.Fatal(err)
			}
			var d iacDoc
			dec := json.NewDecoder(bytes.NewReader(js))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&d); err != nil {
				t.Fatal(err)
			}
			env := d.Environments["production"]
			dbIDs, kinds := map[string]string{}, map[string]string{}
			for n, e := range env.Databases {
				var db app.Database
				if err := remarshal(e, &db); err != nil {
					t.Fatal(err)
				}
				db.ID, db.Name, db.Project, db.Environment = app.MakeID("imp", "production", n), n, "imp", "production"
				db.Defaults()
				if err := db.Validate(); err != nil {
					t.Errorf("database %s: %v", n, err)
				}
				dbIDs["production/"+n], kinds[db.ID] = db.ID, db.Kind
			}
			if len(env.Apps) == 0 {
				t.Fatal("no apps")
			}
			for n, e := range env.Apps {
				if _, _, err := desiredApp(e, nil, app.MakeID("imp", "production", n), "imp", "production", n, dbIDs, kinds); err != nil {
					t.Errorf("app %s: %v", n, err)
				}
			}
		})
	}
}

func TestImportPaasHandlers(t *testing.T) {
	s := &Server{}
	body, _ := json.Marshal(map[string]string{"procfile": "web: npm start\nrelease: npm run migrate\n",
		"app_json": `{"name": "api", "addons": ["heroku-postgresql"]}`})
	rec := httptest.NewRecorder()
	s.importHeroku(rec, httptest.NewRequest("POST", "/api/import/heroku?environment=staging&repo=https://github.com/acme/api", bytes.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Project  string   `json:"project"`
		YAML     string   `json:"yaml"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Project != "api" || !strings.Contains(out.YAML, "converted from Heroku") || !strings.Contains(out.YAML, "  staging:") ||
		!strings.Contains(out.YAML, "repo: https://github.com/acme/api") || !strings.Contains(out.YAML, "env: DATABASE_URL") {
		t.Fatalf("unexpected: %+v", out)
	}
	rec = httptest.NewRecorder()
	s.importHeroku(rec, httptest.NewRequest("POST", "/api/import/heroku", strings.NewReader(`{}`)))
	if rec.Code != 400 {
		t.Fatalf("empty: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.importRender(rec, httptest.NewRequest("POST", "/api/import/render?project=shop", strings.NewReader("services:\n  - type: worker\n    name: jobs\n    runtime: image\n    image: {url: busybox:1.36}\n")))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Project != "shop" || !strings.Contains(out.YAML, "image: busybox:1.36") || out.Warnings == nil {
		t.Fatalf("unexpected: %+v", out)
	}
	rec = httptest.NewRecorder()
	s.importRender(rec, httptest.NewRequest("POST", "/api/import/render", strings.NewReader("services: []\n")))
	if rec.Code != 400 {
		t.Fatalf("no project: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.importKubernetes(rec, httptest.NewRequest("POST", "/api/import/kubernetes?environment=staging", strings.NewReader(
		"kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec: {template: {spec: {containers: [{name: web, image: nginx:1.27}]}}}\n")))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Project != "shop" || !strings.Contains(out.YAML, "converted from Kubernetes manifests") || !strings.Contains(out.YAML, "  staging:") ||
		!strings.Contains(out.YAML, "image: nginx:1.27") || out.Warnings == nil {
		t.Fatalf("unexpected: %+v", out)
	}
	rec = httptest.NewRecorder()
	s.importKubernetes(rec, httptest.NewRequest("POST", "/api/import/kubernetes", strings.NewReader("kind: Deployment\nmetadata: {name: web}\n")))
	if rec.Code != 400 {
		t.Fatalf("no project: %d", rec.Code)
	}
}
