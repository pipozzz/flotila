package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// flotila logs of an app that crashes: the newest instance's last output.
func TestLogsOfCrashedApp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			io.WriteString(w, `[{"id":"newer123","service":"web","status":"failed","version":3},{"id":"older123","service":"web","status":"failed","version":3}]`)
			return
		}
		if a := r.URL.Query().Get("alloc"); a != "newer123" {
			t.Errorf("logs of %q", a)
		}
		io.WriteString(w, "panic: no DATABASE_URL\n")
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "t")
	t.Setenv("HOME", t.TempDir())
	var err error
	out := captureStdout(t, func() { err = cmdLogs([]string{"-a", "shop/prod/web"}) })
	if err != nil || !strings.Contains(out, "panic: no DATABASE_URL") {
		t.Fatalf("%v: %q", err, out)
	}
}
