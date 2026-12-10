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
