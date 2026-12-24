package compose

import (
	"encoding/json"
	"strings"
	"testing"
)

const filesCompose = `
services:
  web:
    image: nginx:1.27
    ports: ["8080:80"]
    env_file:
      - .env
      - path: ./local.env
        required: false
      - /etc/outside.env
    environment:
      MODE: from-environment
    configs:
      - source: nginx
        target: /etc/nginx/conf.d/default.conf
        mode: 0440
      - inline
      - source: fromenv
        target: app.conf
    secrets:
      - api_key
      - source: cert
        target: tls.pem
        uid: "101"
  db:
    image: postgres:17
    env_file: db.env
configs:
  nginx:
    file: ./nginx/default.conf
  inline:
    content: |
      listen 80;
  fromenv:
    environment: APP_CONF
  outside:
    file: ../shared/x.conf
secrets:
  api_key:
    file: ./secrets/api_key.txt
  cert:
    environment: TLS_PEM
  ext:
    external: true
`

func convertFiles(t *testing.T, files map[string][]byte) (map[string]any, []string, []FileRef) {
	t.Helper()
	doc, warnings, refs, err := ConvertFiles([]byte(filesCompose), "shop", "production", files)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(doc.Environments["production"])
	var m map[string]any
	json.Unmarshal(b, &m)
	return m, warnings, refs
}

func hasWarning(ws []string, sub string) bool {
	for _, w := range ws {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

func TestComposeFilesWithout(t *testing.T) {
	m, ws, refs := convertFiles(t, nil)
	files, _ := get(t, m, "apps", "web", "services", 0, "files").([]any)
	// inline, fromenv, cert (environment) are known; nginx and api_key need files.
	paths := map[string]map[string]any{}
	for _, f := range files {
		f := f.(map[string]any)
		paths[f["path"].(string)] = f
	}
	if len(paths) != 3 || paths["/inline"]["content"] != "listen 80;\n" || paths["/app.conf"]["content"] != "${APP_CONF}" ||
		paths["/run/secrets/tls.pem"]["content"] != "${TLS_PEM}" || paths["/run/secrets/tls.pem"]["secret"] != true {
		t.Fatalf("files: %v", paths)
	}
	for _, w := range []string{"config nginx: file nginx/default.conf not read", "secret api_key: file secrets/api_key.txt not read",
		"env_file .env not read", "env_file /etc/outside.env is outside", "secret ext is external", "cert: uid/gid dropped",
		"${APP_CONF}, ${TLS_PEM}"} {
		if !hasWarning(ws, w) {
			t.Errorf("no warning %q in %q", w, ws)
		}
	}
	if hasWarning(ws, "local.env") {
		t.Errorf("an optional env file warns: %q", ws)
	}
	want := map[string]FileRef{
		".env":                {Path: ".env", Kind: "env_file", Services: []string{"web"}, Required: true},
		"local.env":           {Path: "local.env", Kind: "env_file", Services: []string{"web"}},
		"db.env":              {Path: "db.env", Kind: "env_file", Services: []string{"db"}, Required: true},
		"nginx/default.conf":  {Path: "nginx/default.conf", Kind: "config", Services: []string{"web"}, Required: true},
		"secrets/api_key.txt": {Path: "secrets/api_key.txt", Kind: "secret", Services: []string{"web"}, Required: true},
	}
	if len(refs) != len(want) {
		t.Fatalf("refs: %+v", refs)
	}
	for _, r := range refs {
		w := want[r.Path]
		if r.Kind != w.Kind || r.Required != w.Required || r.Provided || strings.Join(r.Services, ",") != strings.Join(w.Services, ",") {
			t.Errorf("ref %+v, want %+v", r, w)
		}
	}
}

func TestComposeFilesGiven(t *testing.T) {
	m, ws, refs := convertFiles(t, map[string][]byte{
		".env":                []byte("MODE=from-file\nSECRET_KEY=a${b}c\nexport ONLY=file\n"),
		"local.env":           []byte("ONLY=local\n"),
		"db.env":              []byte("POSTGRES_PASSWORD=pw\n"),
		"nginx/default.conf":  []byte("server { set $x ${y}; }\n"),
		"secrets/api_key.txt": []byte("k3y"),
	})
	env := get(t, m, "apps", "web", "env").(map[string]any)
	if env["MODE"] != "from-environment" || env["SECRET_KEY"] != "a$${b}c" || env["ONLY"] != "local" {
		t.Errorf("env: %v", env)
	}
	files := get(t, m, "apps", "web", "services", 0, "files").([]any)
	byPath := map[string]map[string]any{}
	for _, f := range files {
		f := f.(map[string]any)
		byPath[f["path"].(string)] = f
	}
	ng := byPath["/etc/nginx/conf.d/default.conf"]
	if ng["content"] != "server { set $x $${y}; }\n" || ng["mode"] != "0440" || ng["secret"] != nil {
		t.Errorf("nginx: %v", ng)
	}
	if k := byPath["/run/secrets/api_key"]; k["content"] != "k3y" || k["secret"] != true {
		t.Errorf("api_key: %v", k)
	}
	for _, w := range []string{"secret api_key: its content is in this flotila.yaml", "values from env files"} {
		if !hasWarning(ws, w) {
			t.Errorf("no warning %q in %q", w, ws)
		}
	}
	if hasWarning(ws, "not read:") || hasWarning(ws, "secret cert: its content") {
		t.Errorf("warnings: %q", ws)
	}
	for _, r := range refs {
		if !r.Provided {
			t.Errorf("%s not provided", r.Path)
		}
	}
	// The database's env file: its password is a credential the links use, not copied.
	if get(t, m, "databases", "db", "kind") != "postgres" {
		t.Errorf("db: %v", m["databases"])
	}
}

func TestComposeFilesLimits(t *testing.T) {
	_, ws, _ := convertFiles(t, map[string][]byte{
		"nginx/default.conf":  []byte(strings.Repeat("x", 33<<10)),
		"secrets/api_key.txt": {0xff, 0x00},
		".env":                []byte("1BAD=x\nOK=1\n"),
	})
	for _, w := range []string{"nginx/default.conf is over 32 KiB", "secrets/api_key.txt is not text", "env_file .env: the .env file has errors: line 1"} {
		if !hasWarning(ws, w) {
			t.Errorf("no warning %q in %q", w, ws)
		}
	}
}

func TestFileMode(t *testing.T) {
	for in, want := range map[any]string{json.Number("440"): "0440", json.Number("288"): "0440", "0644": "0644", "0o600": "0600", json.Number("400"): "0400"} {
		if got, ok := fileMode(in); !ok || got != want {
			t.Errorf("fileMode(%v) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []any{"rw", json.Number("1000"), "9999"} {
		if _, ok := fileMode(in); ok {
			t.Errorf("fileMode(%v) ok", in)
		}
	}
}

func TestCleanRef(t *testing.T) {
	for in, want := range map[string]string{"./a/../b.env": "b.env", ".env": ".env", "x/y": "x/y"} {
		if got, ok := cleanRef(in); !ok || got != want {
			t.Errorf("cleanRef(%q) = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"/etc/x", "../x", "a/../../x", "~/x", "${HOME}/x", "", ".", `a\b`} {
		if _, ok := cleanRef(in); ok {
			t.Errorf("cleanRef(%q) ok", in)
		}
	}
}
