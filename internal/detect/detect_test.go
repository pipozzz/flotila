package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bytesOf(files map[string]string) map[string][]byte {
	out := map[string][]byte{}
	for n, c := range files {
		out[n] = []byte(c)
	}
	return out
}

func dirWith(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestDetectStack(t *testing.T) {
	for _, c := range []struct {
		files   map[string]string
		kind    string
		port    int
		builder string
	}{
		{map[string]string{"Dockerfile": "FROM nginx\nEXPOSE 80\n", "package.json": "{}"}, "dockerfile", 80, "auto"},
		{map[string]string{"Dockerfile": "FROM scratch\n"}, "dockerfile", 8080, "auto"},
		{map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`}, "node", 3000, "auto"},
		{map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^6"}}`}, "static", 8080, "static"},
		{map[string]string{"go.mod": "module x\n"}, "go", 8080, "auto"},
		{map[string]string{"requirements.txt": "flask\n"}, "python", 8000, "auto"},
		{map[string]string{"pyproject.toml": ""}, "python", 8000, "auto"},
		{map[string]string{"Gemfile": ""}, "ruby", 3000, "auto"},
		{map[string]string{"index.html": "<h1>hi</h1>"}, "static", 8080, "static"},
		{map[string]string{"README.md": ""}, "unknown", 8080, "auto"},
	} {
		st := Detect(Dir(dirWith(t, c.files)))
		if st.Kind != c.kind || st.Port != c.port || st.Builder != c.builder {
			t.Errorf("%v: %+v, want %s %d %s", c.files, st, c.kind, c.port, c.builder)
		}
	}
}

func TestDetectDB(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		kind  string
	}{
		{map[string]string{".env.example": "PORT=3000\nDATABASE_URL=postgres://u:p@localhost/app\n"}, "postgres"},
		{map[string]string{".env.example": "DATABASE_URL=\"mysql://root@db/app\"\n"}, "mysql"},
		{map[string]string{".env.sample": "export REDIS_URL=redis://localhost\n"}, "redis"},
		{map[string]string{".env.example": "MONGODB_URL=mongodb://x\n"}, "mongodb"},
		{map[string]string{".env.example": "DATABASE_URL=\n"}, "postgres"},
		{map[string]string{"compose.yaml": "services:\n  web: {build: .}\n  db: {image: 'postgres:17'}\n"}, "postgres"},
		{map[string]string{"docker-compose.yml": "services:\n  cache:\n    image: docker.io/library/redis:7\n"}, "redis"},
		{map[string]string{"docker-compose.yml": "services:\n  m:\n    image: mongo:8\n"}, "mongodb"},
		{map[string]string{".env.example": "SECRET=x\n"}, ""},
	} {
		if kind, why := DB(Map(bytesOf(c.files))); kind != c.kind || (kind != "" && why == "") {
			t.Errorf("%v: %q (%s), want %q", c.files, kind, why, c.kind)
		}
	}
}

func TestHTTPSRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:acme/shop.git\n":         "https://github.com/acme/shop",
		"ssh://git@gitlab.example.com/a/b/c.git": "https://gitlab.example.com/a/b/c",
		"https://github.com/acme/shop.git":       "https://github.com/acme/shop",
		"https://github.com/acme/shop/":          "https://github.com/acme/shop",
		"https://user:tok@github.com/acme/shop":  "",
		"/srv/git/shop.git":                      "",
		"http://github.com/acme/shop":            "",
	} {
		if got := HTTPSRemote(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSegment(t *testing.T) {
	for in, want := range map[string]string{"My_Shop": "my-shop", "shop": "shop", "2048": "app-2048", "a--b": "a-b", strings.Repeat("x", 40): strings.Repeat("x", 30)} {
		if got := Segment(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestDirSkipsDirectoriesAndLargeFiles(t *testing.T) {
	d := dirWith(t, map[string]string{"go.mod": strings.Repeat("x", MaxFile+1)})
	os.Mkdir(filepath.Join(d, "Dockerfile"), 0o755)
	if st := Detect(Dir(d)); st.Kind != "unknown" {
		t.Errorf("%+v, want unknown", st)
	}
}

func TestConfigKind(t *testing.T) {
	for in, want := range map[string]string{
		"project: shop\nenvironments: {production: {}}\n": ConfigProject,
		"environments: {}\n":                              ConfigProject,
		"services:\n  - name: web\n    port: 8080\n":      ConfigApp,
		"env: {A: b}\nrelease: {command: x}\n":            ConfigApp,
		"hello: world\n":                                  "",
		"- a\n":                                           "",
		"{":                                               "",
	} {
		if got := ConfigKind([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
