package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func init() { announceOn = false }

func TestPrintAnnouncements(t *testing.T) {
	var b bytes.Buffer
	printAnnouncements(&b, []cliAnnouncement{
		{Title: "Maintenance\x1b[31m Saturday", Level: "warning", Body: "line 1\nline 2", Active: true, Ends: time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)},
		{Title: "Old", Level: "info", Dismissed: true},
	})
	out := b.String()
	for _, want := range []string{"[WARNING] Maintenance [31m Saturday\n", "    line 1\n    line 2\n", "(until ", "[INFO] Old (dismissed)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("control character printed: %q", out)
	}
}

func TestMaybeAnnounce(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`[{"id":"an-1","title":"Maintenance","level":"warning","active":true}]`))
	}))
	defer srv.Close()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "flt_x")
	announceOn = true
	defer func() { announceOn = false }()
	maybeAnnounce("apps")
	maybeAnnounce("apps") // within the hour: not asked again
	maybeAnnounce("login")
	if hits != 1 {
		t.Fatalf("asked %d times", hits)
	}
}
