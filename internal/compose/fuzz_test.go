package compose

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// FuzzConvert: any compose file converts or fails cleanly, and a
// converted one renders as a flotila.yaml that reads back.
func FuzzConvert(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.yml")
	corpus, _ := filepath.Glob("testdata/corpus/*.yml") // real-world files (TestCorpus)
	files = append(files, corpus...)
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	for _, s := range []string{
		"services:\n  web:\n    image: nginx\n    ports: [\"${PORT:-8080}:80\"]\n    environment:\n      - A=${A}\n      - B\n",
		"name: x\nservices:\n  db:\n    image: postgres:16\n  app:\n    build: .\n    depends_on: [db]\n    environment:\n      DATABASE_URL: postgres://u:p@db:5432/x\n",
		"services:\n  a:\n    image: x\n    deploy: {resources: {limits: {memory: 1e400, cpus: -1}}}\n    healthcheck: {test: [\"CMD\", \"true\"], interval: 1x}\n",
		"services: []",
		"services:\n  \"\":\n    image: \"\"\n",
		"services:\n  a: 1\n",
		"services:\n  a:\n    image: x\n    command: 5\n    ports: [{target: 80, published: \"99999\"}]\n    volumes: [\"/a:/b:ro\", {type: volume, source: v, target: /d}]\n",
		"[1, 2]",
		"x: ${",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		Convert(data, "", "") // the project from the file's name
		pf, _, err := Convert(data, "shop", "production")
		if err != nil {
			return
		}
		out, err := YAML(pf)
		if err != nil {
			t.Fatalf("YAML: %v", err)
		}
		if _, err := yamlx.ToJSON(out); err != nil {
			t.Fatalf("flotila.yaml does not read back: %v\n%s", err, out)
		}
	})
}
