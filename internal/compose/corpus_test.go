package compose

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

var update = flag.Bool("update", false, "rewrite the corpus golden files")

// TestCorpus converts real-world compose files of popular self-hosted
// projects (testdata/corpus, sources in its README): each converts, the
// result validates like a PUT of every app and database, and the warnings
// and flotila.yaml match testdata/corpus/golden (go test -run Corpus
// -update rewrites them, so converter changes show up in review).
func TestCorpus(t *testing.T) {
	files, _ := filepath.Glob("testdata/corpus/*.yml")
	if len(files) < 25 {
		t.Fatalf("corpus has %d files", len(files))
	}
	for _, p := range files {
		name := strings.TrimSuffix(filepath.Base(p), ".yml")
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			pf, warnings, err := Convert(data, Name(name), "production")
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			out, err := YAML(pf)
			if err != nil {
				t.Fatalf("YAML: %v", err)
			}
			corpusValid(t, out)

			var got bytes.Buffer
			got.WriteString("# warnings:\n")
			for _, w := range warnings {
				got.WriteString("# - " + strings.ReplaceAll(w, "\n", " ") + "\n")
			}
			got.Write(out)
			golden := filepath.Join("testdata", "corpus", "golden", name+".yaml")
			if *update {
				if err := os.WriteFile(golden, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (go test ./internal/compose -run Corpus -update writes it)", err)
			}
			if !bytes.Equal(want, got.Bytes()) {
				t.Errorf("output differs from %s (go test ./internal/compose -run Corpus -update rewrites it):\n%s", golden, lineDiff(string(want), got.String()))
			}
		})
	}
}

// corpusVarRe is a flotila.yaml placeholder, as flotila plan fills it.
var corpusVarRe = regexp.MustCompile(`\$\$\{|\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// corpusValid reads the flotila.yaml back, fills its placeholders like
// flotila plan does from the environment (with a value that is a valid
// domain, tag and env value alike) and validates every database and app
// as their PUT would (the checks of TestBuiltinValid).
func corpusValid(t *testing.T, out []byte) {
	t.Helper()
	js, err := yamlx.ToJSON(out)
	if err != nil {
		t.Fatalf("flotila.yaml does not read back: %v", err)
	}
	js = corpusVarRe.ReplaceAllFunc(js, func(m []byte) []byte {
		if string(m) == "$${" {
			return []byte("${")
		}
		return []byte("x1.example.com")
	})
	var f app.ProjectFile
	if err := json.Unmarshal(js, &f); err != nil {
		t.Fatalf("flotila.yaml: %v", err)
	}
	const proj = "p"
	for en, e := range f.Environments {
		for n, raw := range e.Databases {
			b, _ := json.Marshal(raw)
			var d app.Database
			if err := json.Unmarshal(b, &d); err != nil {
				t.Errorf("database %s: %v", n, err)
				continue
			}
			d.ID, d.Project, d.Environment, d.Name = app.MakeID(proj, en, n), proj, en, n
			d.Normalize()
			d.Defaults()
			if err := d.Validate(); err != nil {
				t.Errorf("database %s: %v", n, err)
			}
		}
		for n, raw := range e.Apps {
			b, _ := json.Marshal(raw)
			var a app.App
			if err := json.Unmarshal(b, &a); err != nil {
				t.Errorf("app %s: %v", n, err)
				continue
			}
			for i, s := range asList(raw["services"]) {
				if m, _ := s.(map[string]any); m["count"] == nil {
					a.Services[i].Count = -1 // omitted: the default
				}
			}
			a.ID, a.Project, a.Environment, a.Name = app.MakeID(proj, en, n), proj, en, n
			if a.Image == "" && a.Source == nil {
				// A local build context: the warning asks for a pushed image.
				a.Image = "registry.example.com/built:1"
			}
			for i, l := range a.Databases {
				d, ok := e.Databases[l.DB]
				if !ok {
					t.Errorf("app %s links %s, not in the file", n, l.DB)
					continue
				}
				a.Databases[i].Kind = str(d["kind"])
				if l.Env == "" { // as resolveLinks does
					a.Databases[i].Env = app.Kinds[a.Databases[i].Kind].EnvVar
				}
				a.Databases[i].Name, a.Databases[i].DB = l.DB, app.MakeID(proj, en, l.DB)
			}
			a.Normalize()
			a.Defaults()
			if err := a.Validate(); err != nil {
				t.Errorf("app %s: %v", n, err)
			}
		}
	}
}

// lineDiff shows the first differing lines of two texts.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var b strings.Builder
	shown := 0
	for i := 0; i < max(len(w), len(g)) && shown < 20; i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			b.WriteString("line " + strconv.Itoa(i+1) + ":\n  want: " + wl + "\n  got:  " + gl + "\n")
			shown++
		}
	}
	return b.String()
}
