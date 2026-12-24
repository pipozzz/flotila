package dockerrun

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/yamlx"
)

var update = flag.Bool("update", false, "rewrite the corpus golden files")

// TestCorpus converts docker run commands as projects document them
// (testdata/corpus, sources in internal/compose/testdata/corpus/README.md)
// through the compose import; the warnings of both steps and the
// flotila.yaml match testdata/corpus/golden (-update rewrites them).
func TestCorpus(t *testing.T) {
	files, _ := filepath.Glob("testdata/corpus/*.sh")
	if len(files) == 0 {
		t.Fatal("no corpus")
	}
	for _, p := range files {
		name := strings.TrimSuffix(filepath.Base(p), ".sh")
		t.Run(name, func(t *testing.T) {
			cmd, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Convert(string(cmd))
			if err != nil {
				t.Fatalf("docker run: %v", err)
			}
			doc, warnings, err := compose.Convert(r.Compose, compose.Name(name), "production")
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			out, err := compose.YAML(doc)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := yamlx.ToJSON(out); err != nil {
				t.Fatalf("flotila.yaml does not read back: %v", err)
			}
			var got bytes.Buffer
			got.WriteString("# warnings:\n")
			for _, w := range append(r.Warnings, warnings...) {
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
				t.Fatalf("%v (go test ./internal/dockerrun -run Corpus -update writes it)", err)
			}
			if !bytes.Equal(want, got.Bytes()) {
				t.Errorf("output differs from %s (-update rewrites it); got:\n%s", golden, got.String())
			}
		})
	}
}
