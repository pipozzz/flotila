package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrintReview(t *testing.T) {
	var b bytes.Buffer
	err := printReview(&b, []byte(`{"dry_run":true,"changes":[{"path":"image","kind":"changed","from":"a:1","to":"a:2"},{"path":"services[web].cpu","kind":"added","to":"500"}],
		"env":{"added":["NEW"],"changed":["OLD"],"removed":["GONE"]},"impact":{"kind":"restart","summary":"instances restart: web (2)"},
		"warnings":["policy: no latest"],"approval":{"message":"environment production is protected"},"freeze":{"message":"frozen","blocks":true}}`))
	out := b.String()
	for _, want := range []string{"nothing was changed", "~ image: a:1 -> a:2", "+ services[web].cpu = 500", "env: +NEW ~OLD -GONE", "Deploy: instances restart", "Warning: policy", "Approval:", "refused"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%q not in\n%s (%v)", want, out, err)
		}
	}
}

func TestEnvSetDryRun(t *testing.T) {
	var query, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `{"app":{},"etag":"\"e1\""}`)
			return
		}
		method, query = r.Method, r.URL.RawQuery
		io.WriteString(w, `{"dry_run":true,"changes":[],"env":{"added":["A"]},"impact":{"kind":"restart","summary":"instances restart: web (1)"}}`)
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	t.Setenv("FLOTILA_APP", "")
	if err := cmdEnv([]string{"set", "-dry-run", "-a", "shop/prod/web", "A=1"}); err != nil {
		t.Fatal(err)
	}
	if method != "PATCH" || query != "dry_run=true" {
		t.Fatalf("%s ?%s", method, query)
	}
	if err := cmdEnv([]string{"set", "-dry-run", "-g", "shop/mail", "A=1"}); err == nil {
		t.Fatal("dry run of an env group accepted")
	}
}
