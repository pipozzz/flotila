package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConvertComposeReadsFiles(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "app")
	os.MkdirAll(filepath.Join(dir, "conf"), 0o755)
	os.WriteFile(filepath.Join(top, "outside.txt"), []byte("leak"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("FROM_FILE=1\nKEEP=file\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "conf", "site.conf"), []byte("listen 80;\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("x", 65<<10)), 0o644)
	if err := os.Symlink("../outside.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Skip(err)
	}
	raw := []byte(`services:
  web:
    image: nginx:1.27
    env_file: [.env, {path: missing.env, required: false}]
    environment: {KEEP: env}
    configs: [site, link, big]
configs:
  site: {file: ./conf/site.conf}
  link: {file: link.txt}
  big: {file: big.txt}
`)
	file := filepath.Join(dir, "compose.yaml")
	doc, warnings, err := convertCompose(file, raw, "shop", "production")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(doc)
	out := string(b)
	for _, want := range []string{`"FROM_FILE":"1"`, `"KEEP":"env"`, `{"content":"listen 80;\n","path":"/site"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in %s", want, out)
		}
	}
	if strings.Contains(out, "leak") {
		t.Fatalf("read a file outside the directory: %s", out)
	}
	all := strings.Join(warnings, "\n")
	for _, want := range []string{"config link.txt:", "config big.txt: over 64 KiB", "config link: file link.txt not read"} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning %q in %s", want, all)
		}
	}
	if strings.Contains(all, "missing.env") {
		t.Errorf("an optional env file warns: %s", all)
	}
}
