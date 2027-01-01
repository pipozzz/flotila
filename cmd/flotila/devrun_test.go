package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/pipozzz/flotila/internal/app"
)

func TestDevLinkEnv(t *testing.T) {
	c := devConn{Kind: "postgres", User: "tmp_ann_abc123",
		Password: "p@ss/word", Database: "shop", Local: "127.0.0.1:54321"}
	got, err := devLinkEnv(app.DBLink{DB: "shop--prod--pg", Kind: "postgres", Env: "DATABASE_URL",
		EnvParts: map[string]string{"host": "DB_HOST", "port": "DB_PORT", "password": "DB_PASSWORD", "user": "DB_USER", "database": "DB_NAME", "hostport": "DB_ADDR"}}, c)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DATABASE_URL": "postgres://tmp_ann_abc123:p%40ss%2Fword@127.0.0.1:54321/shop",
		"DB_HOST":      "127.0.0.1", "DB_PORT": "54321", "DB_PASSWORD": "p@ss/word", "DB_USER": "tmp_ann_abc123",
		"DB_NAME": "shop", "DB_ADDR": "127.0.0.1:54321",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
	// No env name: the kind's default.
	got, _ = devLinkEnv(app.DBLink{DB: "x", Kind: "mysql"}, devConn{Kind: "mariadb", User: "u", Password: "p", Database: "x", Local: "127.0.0.1:3307"})
	if got["DATABASE_URL"] != "mysql://u:p@127.0.0.1:3307/x" {
		t.Errorf("default: %v", got)
	}
	// Only parts: no URL variable.
	got, _ = devLinkEnv(app.DBLink{DB: "x", Kind: "mysql", EnvParts: map[string]string{"host": "H"}}, devConn{Kind: "mysql", Local: "127.0.0.1:1"})
	if len(got) != 1 || got["H"] != "127.0.0.1" {
		t.Errorf("parts only: %v", got)
	}
	if _, err := devLinkEnv(app.DBLink{DB: "x", Kind: "mysql"}, devConn{Kind: "nope", Local: "127.0.0.1:1"}); err == nil {
		t.Error("unknown kind accepted")
	}
}

func TestDevEnv(t *testing.T) {
	env, clashes := devEnv([]string{"PATH=/bin", "DATABASE_URL=old", "HOME=/h"},
		map[string]string{"SECRET": "s", "DATABASE_URL": "file"}, map[string]string{"DATABASE_URL": "link"})
	want := []string{"PATH=/bin", "DATABASE_URL=link", "HOME=/h", "SECRET=s"}
	if !slices.Equal(env, want) {
		t.Errorf("env %v, want %v", env, want)
	}
	if !slices.Equal(clashes, []string{"DATABASE_URL"}) {
		t.Errorf("clashes %v", clashes)
	}
}

// The whole command against a fake API: credentials made for the
// postgres link only, the command sees the tunnel, credentials revoked.
func TestDevRun(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	up := websocket.Upgrader{Subprotocols: []string{"flotila"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/apps/shop--prod--web":
			io.WriteString(w, `{"app":{"id":"shop--prod--web","addons":[
				{"addon":"shop--prod--pg","kind":"postgres","env":"DATABASE_URL"},
				{"addon":"shop--prod--pg","kind":"postgres","env":"BLOG_URL","database":"blog"},
				{"addon":"shop--prod--cache","kind":"redis","env":"REDIS_URL"}]}}`)
		case "POST /api/addons/shop--prod--pg/temp-credentials":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"role":"readonly"`) || !strings.Contains(string(b), `"ttl_minutes":30`) {
				w.WriteHeader(422)
				io.WriteString(w, `{"error":"bad body `+string(b)+`"}`)
				return
			}
			user, database := "tmp_ann_abc123", "shop"
			if strings.Contains(string(b), `"database":"blog"`) {
				user, database = "tmp_ann_def456", "blog"
			}
			io.WriteString(w, `{"credential":{"user":"`+user+`","expires":"2030-01-01T00:00:00Z"},"password":"pw",
				"connection":{"database":"`+database+`"}}`)
		case "GET /api/addons/shop--prod--pg":
			io.WriteString(w, `{"addon":{"kind":"postgres"}}`)
		case "GET /api/addons/shop--prod--pg/proxy":
			c, err := up.Upgrade(w, r, nil)
			if err == nil {
				c.Close()
			}
		case "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_abc123", "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_def456":
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env.local")
	os.WriteFile(envFile, []byte("LOCAL=yes\n"), 0o600)
	out := filepath.Join(dir, "out")
	err := cmdDevRun([]string{"-a", "shop/prod/web", "-ttl", "30m", "-env-file", envFile, "--",
		"sh", "-c", `printf '%s|%s|%s|%s' "$DATABASE_URL" "$LOCAL" "$REDIS_URL" "$BLOG_URL" > "$0"; exit 3`, out})
	if ec, ok := err.(exitCode); !ok || ec != 3 {
		t.Fatalf("err %v, want exit status 3", err)
	}
	b, _ := os.ReadFile(out)
	parts := strings.Split(string(b), "|")
	if len(parts) != 4 || !strings.HasPrefix(parts[0], "postgres://tmp_ann_abc123:pw@127.0.0.1:") || !strings.HasSuffix(parts[0], "/shop") ||
		parts[1] != "yes" || parts[2] != "" ||
		!strings.HasPrefix(parts[3], "postgres://tmp_ann_def456:pw@127.0.0.1:") || !strings.HasSuffix(parts[3], "/blog") {
		t.Errorf("command saw %q", b)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(calls, "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_abc123") ||
		!slices.Contains(calls, "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_def456") {
		t.Errorf("not revoked: %v", calls)
	}
	for _, c := range calls {
		if strings.Contains(c, "cache") {
			t.Errorf("redis touched: %s", c)
		}
	}
}

// A failure after a credential was made still revokes it.
func TestDevRunRevokesOnFailure(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/apps/shop--prod--web":
			io.WriteString(w, `{"app":{"id":"shop--prod--web","addons":[{"addon":"shop--prod--pg","kind":"postgres","env":"DATABASE_URL"}]}}`)
		case "POST /api/addons/shop--prod--pg/temp-credentials":
			io.WriteString(w, `{"credential":{"user":"tmp_ann_abc123"},"password":"pw","connection":{"database":"shop"}}`)
		case "GET /api/addons/shop--prod--pg":
			io.WriteString(w, `{"addon":{"kind":"postgres"}}`)
		case "GET /api/addons/shop--prod--pg/proxy":
			w.WriteHeader(403)
			io.WriteString(w, `{"error":"no"}`)
		case "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_abc123":
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	if err := cmdDevRun([]string{"-a", "shop/prod/web", "--", "true"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(calls, "DELETE /api/addons/shop--prod--pg/temp-credentials/tmp_ann_abc123") {
		t.Errorf("not revoked: %v", calls)
	}
}
