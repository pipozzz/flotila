package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIgnore(t *testing.T) {
	rules := parseIgnore("# comment\nnode_modules\n*.log\n!keep.log\n/tmp\ndocs/**/*.md\n**/secret?.txt\n")
	for p, want := range map[string]bool{
		"node_modules":          true,
		"node_modules/x/y.js":   true,
		"src/node_modules/a.js": false, // root-relative, as Docker
		"app.log":               true,
		"keep.log":              false,
		"tmp/a":                 true,
		"docs/a/b/c.md":         true,
		"docs/c.md":             true,
		"docs/c.txt":            false,
		"a/b/secret1.txt":       true,
		"secret2.txt":           true,
		"main.go":               false,
	} {
		if got := ignored(rules, p); got != want {
			t.Errorf("%s: ignored %v, want %v", p, got, want)
		}
	}
}

func TestPackDir(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"Dockerfile": "FROM busybox", "src/main.go": "package main", ".dockerignore": "*.log\n",
		"debug.log": "x", ".git/config": "[core]",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	data, n, err := packDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		names = append(names, hd.Name)
	}
	slices.Sort(names)
	if strings.Join(names, ",") != ".dockerignore,Dockerfile,src/main.go" || n != 3 {
		t.Fatalf("packed %v (%d)", names, n)
	}
	if _, _, err := packDir(filepath.Join(dir, "Dockerfile")); err == nil {
		t.Fatal("a file: no error")
	}
}

func TestDeployDir(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web":         `{"app":{"source":{"repo":"https://github.com/acme/web"}}}`,
		"GET /api/apps/shop--prod--web/job":     `{}`,
		"POST /api/apps/shop--prod--web/source": `{"app":"shop--prod--web","build_id":"b9","ref":"upload:0123"}`,
	})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM busybox"), 0o644)
	if err := cmdDeploy([]string{"-a", "shop/prod/web", "-dir", dir}); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(strings.NewReader(f.body["POST /api/apps/shop--prod--web/source"]))
	if err != nil {
		t.Fatalf("upload is not a tar.gz: %v", err)
	}
	if hd, err := tar.NewReader(zr).Next(); err != nil || hd.Name != "Dockerfile" {
		t.Fatalf("upload: %v %v", hd, err)
	}
	if err := cmdDeploy([]string{"-a", "shop/prod/web", "-dir", dir, "-ref", "main"}); err == nil {
		t.Fatal("-dir with -ref: no error")
	}
}

// A directory outside git is walked with its own .gitignore.
func TestPackGitignoreWithoutGit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	for _, f := range []string{".gitignore", ".env", "a.js", "web/node_modules/x.js", "node_modules/y.js", "build/out", "web/build/keep", "logs/a.log", "logs/keep.log"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "x"
		if f == ".gitignore" {
			body = "# deps\nnode_modules/\n.env\n/build\n*.log\n!keep.log\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := uploadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{".gitignore", "a.js", "logs/keep.log", "web/build/keep"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
