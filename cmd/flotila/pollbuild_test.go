package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A server away for a moment does not end the wait for a build; a refusal
// does.
func TestPollBuildOutage(t *testing.T) {
	answers := []int{502, 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		w.WriteHeader(code)
		if code == 200 {
			w.Write([]byte(`[{"id":"b1","status":"succeeded"}]`))
		}
	}))
	defer srv.Close()
	ticks := 0
	poll := func() error {
		return newClientFrom(srv.URL, "t").pollBuild("a--b--c", "b1", func() { ticks++ }, func(string) {})
	}
	if err := poll(); err != nil || ticks != 1 {
		t.Fatalf("through a 502: %v after %d looks", err, ticks)
	}
	answers = []int{403}
	if err := poll(); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refusal: %v", err)
	}
}
