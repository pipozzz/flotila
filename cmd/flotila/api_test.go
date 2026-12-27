package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckAPIPath(t *testing.T) {
	for _, p := range []string{"/api/apps", "/api/apps/shop--prod--web?x=1", "/api/search?q=https://a.b/../c", "/api/x/a%2Fb"} {
		if err := checkAPIPath(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"", "/", "/api", "/api/", "api/apps", "https://evil.example/api/apps", "//evil.example/api/apps",
		"@evil.example/api/apps", ".evil.example/api/", `/\evil.example/api/`, "/metrics", "/apix/y", "/api/../metrics", "/api/%2e%2e/metrics",
		"/api/x%2F..%2F..%2Fmetrics", "/x/../api/apps", "/api/apps#x", "/api/%zz", "/api/a\nb"} {
		if err := checkAPIPath(p); err == nil {
			t.Errorf("%q: accepted", p)
		}
	}
}

// apiServer records the last request and answers with h.
func apiServer(t *testing.T, h http.HandlerFunc) (got *http.Request, body *string) {
	t.Helper()
	got, body = &http.Request{}, new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got, *body = *r, string(b)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	t.Setenv("FLOTILA_OVERRIDE_FREEZE", "")
	return got, body
}

func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stderr
	defer func() { os.Stderr = old }()
	tmp, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	os.Stderr = tmp
	f()
	b, _ := os.ReadFile(tmp.Name())
	return string(b)
}

func TestAPIRequests(t *testing.T) {
	const answer = `{"a":1}`
	got, body := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"e1"`)
		io.WriteString(w, answer)
	})
	file := filepath.Join(t.TempDir(), "b.json")
	os.WriteFile(file, []byte(`{"f":1}`), 0o600)
	for _, tc := range []struct {
		args         []string
		method, body string
	}{
		{[]string{"/api/apps?x=1"}, "GET", ""},
		{[]string{"/api/apps?x=1", "-d", `{"b":2}`}, "POST", `{"b":2}`},
		{[]string{"patch", "/api/apps?x=1", "-d", "@" + file, "-H", "If-Match: \"e0\"", "-H", "X-B: c:d"}, "PATCH", `{"f":1}`},
		{[]string{"DELETE", "/api/apps?x=1"}, "DELETE", ""},
	} {
		out := captureStdout(t, func() {
			if err := cmdAPI(tc.args); err != nil {
				t.Errorf("%v: %v", tc.args, err)
			}
		})
		if out != answer {
			t.Errorf("%v: output %q", tc.args, out)
		}
		if got.Method != tc.method || got.URL.String() != "/api/apps?x=1" || *body != tc.body || got.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%v: sent %s %s %q", tc.args, got.Method, got.URL, *body)
		}
		if tc.method == "PATCH" && (got.Header.Get("If-Match") != `"e0"` || got.Header.Get("X-B") != "c:d" || got.Header.Get("Content-Type") != "application/json") {
			t.Errorf("headers: %v", got.Header)
		}
	}

	in, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	out := captureStdout(t, func() { err = cmdAPI([]string{"-i", "PUT", "/api/x", "-d", "-"}) })
	if err != nil || got.Method != "PUT" || *body != `{"f":1}` {
		t.Fatalf("stdin: %v, %s %q", err, got.Method, *body)
	}
	if !strings.HasPrefix(out, "HTTP/1.1 200 OK\n") || !strings.Contains(out, `Etag: "e1"`) || !strings.HasSuffix(out, "\n\n"+answer) || strings.Contains(out, "tok") {
		t.Fatalf("-i: %q", out)
	}

	got.Method = ""
	for _, args := range [][]string{{}, {"GET", "/api/x", "y"}, {"https://evil.example/api/x"}, {"GET", "//evil.example/api/x"}} {
		if err := cmdAPI(args); err == nil || got.Method != "" {
			t.Errorf("%v: err %v, sent %q", args, err, got.Method)
		}
	}
	captureStderr(t, func() { // the flag package prints the error
		for _, h := range []string{"Authorization: Bearer x", "nocolon"} {
			if err := cmdAPI([]string{"/api/x", "-H", h}); err == nil || got.Method != "" {
				t.Errorf("-H %q: err %v", h, err)
			}
		}
	})
}

func TestAPIError(t *testing.T) {
	apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(422)
		io.WriteString(w, `{"error":"no"}`)
	})
	var code int
	var out string
	errOut := captureStderr(t, func() {
		out = captureStdout(t, func() { code = runCLI([]string{"flotila", "api", "/api/x"}) })
	})
	if code != 1 || out != "" || !strings.HasPrefix(errOut, `{"error":"no"}`) || !strings.Contains(errOut, "HTTP 422") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestAPIRedirectNotFollowed(t *testing.T) {
	hits := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer other.Close()
	apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", other.URL+"/api/x")
		w.WriteHeader(307)
	})
	for _, args := range [][]string{{"/api/x"}, {"/api/x", "-d", "{}"}, {"-list"}} {
		if err := cmdAPI(args); err == nil || strings.Contains(err.Error(), "tok") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if hits != 0 {
		t.Fatalf("the redirect was followed %d times", hits)
	}
}

func TestAPIList(t *testing.T) {
	apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"paths":{
			"/api/apps/{name}":{"put":{"summary":"Put app"},"get":{"summary":"Get app"}},
			"/api/nodes":{"get":{"description":"the nodes"}},
			"/badge/{token}":{"get":{"summary":"Badge"}}}}`)
	})
	list := func(args ...string) string {
		return captureStdout(t, func() {
			if err := cmdAPI(append([]string{"-list"}, args...)); err != nil {
				t.Error(err)
			}
		})
	}
	if out := list(); out != "GET  /api/apps/{name}  Get app\nPUT  /api/apps/{name}  Put app\nGET  /api/nodes        the nodes\n" {
		t.Fatalf("all: %q", out)
	}
	if out := list("PUT", "/api/APPS"); out != "PUT  /api/apps/{name}  Put app\n" {
		t.Fatalf("filtered: %q", out)
	}
	if err := cmdAPI([]string{"-list", "nothing"}); err == nil {
		t.Fatal("no match: want an error")
	}
}

func TestIndentJSON(t *testing.T) {
	if got := string(indentJSON([]byte("{\"a\":1}\n"))); got != "{\n  \"a\": 1\n}\n" {
		t.Fatalf("%q", got)
	}
	if got := string(indentJSON([]byte("plain"))); got != "plain" {
		t.Fatalf("%q", got)
	}
}
