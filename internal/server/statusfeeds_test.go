package server

import (
	"encoding/xml"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func feedPage(now time.Time) *store.StatusPage {
	return &store.StatusPage{Name: "acme", Title: "Acme <Co>",
		Incidents: []store.Incident{
			{ID: "aaa", Title: "API <errors>", Impact: "major", Status: "resolved", Components: []string{"API"}, Created: now.Add(-3 * time.Hour), Resolved: now.Add(-time.Hour),
				Updates: []store.IncidentUpdate{{Time: now.Add(-time.Hour), Status: "resolved", Message: "Fixed\nfor good", By: "alice"},
					{Time: now.Add(-3 * time.Hour), Status: "investigating", Message: "Looking", By: "alice"}}},
			{ID: "bbb", Title: "Old one", Impact: "minor", Status: "resolved", Created: now.Add(-48 * time.Hour),
				Updates: []store.IncidentUpdate{{Time: now.Add(-48 * time.Hour), Status: "resolved", Message: "Done"}}},
		},
		Maintenance: []store.Maintenance{
			{ID: "m1", Title: "DB upgrade", From: now.Add(-30 * time.Minute), Until: now.Add(time.Hour), Created: now.Add(-24 * time.Hour)},
			{ID: "m2", Title: "Later", From: now.Add(24 * time.Hour), Until: now.Add(25 * time.Hour), Created: now.Add(-10 * time.Hour)},
		}}
}

func TestFeedEntries(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	es := feedEntries(feedPage(now), now)
	var ids []string
	for _, e := range es {
		ids = append(ids, e.ID)
	}
	want := "tag:flotila.dev,2026:status/acme/maintenance/m1 tag:flotila.dev,2026:status/acme/incident/aaa tag:flotila.dev,2026:status/acme/maintenance/m2 tag:flotila.dev,2026:status/acme/incident/bbb"
	if strings.Join(ids, " ") != want {
		t.Fatalf("order: %v", ids)
	}
	inc := es[1]
	if inc.Title != "API <errors> (Resolved)" || !inc.Updated.Equal(now.Add(-time.Hour)) || inc.Category != "major" {
		t.Fatalf("incident: %+v", inc)
	}
	if !strings.Contains(inc.HTML, "Fixed<br>for good") || strings.Contains(inc.HTML, "alice") ||
		strings.Index(inc.HTML, "Resolved") > strings.Index(inc.HTML, "Investigating") {
		t.Fatalf("content: %s", inc.HTML)
	}
	if es[0].Title != "Maintenance: DB upgrade (in progress)" || es[2].Title != "Maintenance: Later (scheduled)" {
		t.Fatalf("maintenance: %q %q", es[0].Title, es[2].Title)
	}
	p := feedPage(now)
	for range 60 {
		p.Incidents = append(p.Incidents, p.Incidents[1])
	}
	if n := len(feedEntries(p, now)); n != feedEntriesMax {
		t.Fatalf("%d entries", n)
	}
}

func TestStatusFeedsXML(t *testing.T) {
	now := time.Now().UTC()
	v := &publicStatus{Version: 1, Page: "acme", Title: "Acme <Co>", Status: "operational", Updated: now, feed: feedEntries(feedPage(now), now)}
	s := &Server{}
	for _, tc := range []struct{ rest, ctype, base, link string }{
		{"feed.atom", "application/atom+xml", "/status/acme", "http://cp.example/status/acme#incident-aaa"},
		{"feed.rss", "application/rss+xml", "", "https://status.acme.example/#incident-aaa"},
	} {
		host := "cp.example"
		if tc.base == "" {
			host = "status.acme.example"
		}
		r := httptest.NewRequest("GET", "http://"+host+tc.base+"/"+tc.rest, nil)
		w := httptest.NewRecorder()
		s.serveStatusExtra(w, r, v, "acme", tc.base, tc.rest)
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, tc.ctype) {
			t.Fatalf("%s: content type %s", tc.rest, ct)
		}
		body := w.Body.String()
		// Well-formed XML.
		d := xml.NewDecoder(strings.NewReader(body))
		for {
			if _, err := d.Token(); err != nil {
				if err.Error() != "EOF" {
					t.Fatalf("%s: %v\n%s", tc.rest, err, body)
				}
				break
			}
		}
		for _, want := range []string{"Acme &lt;Co&gt; status", tc.link, "tag:flotila.dev,2026:status/acme/incident/aaa", "&lt;br&gt;for good"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q:\n%s", tc.rest, want, body)
			}
		}
		if tc.rest == "feed.rss" && !strings.Contains(body, `<atom:link rel="self" type="application/rss+xml" href="https://status.acme.example/feed.rss">`) {
			t.Errorf("rss self link:\n%s", body)
		}
		if tc.rest == "feed.atom" && !strings.Contains(body, `<feed xmlns="http://www.w3.org/2005/Atom">`) {
			t.Errorf("atom root:\n%s", body)
		}
	}
}

func TestStatusEmbed(t *testing.T) {
	if _, err := validEmbedOrigins(make([]string, 11)); err == nil {
		t.Fatal("11 origins accepted")
	}
	got, err := validEmbedOrigins([]string{" https://Example.com/ ", "https://*.acme.example", "https://a.example:8443", "https://example.com"})
	if err != nil || strings.Join(got, " ") != "https://*.acme.example https://a.example:8443 https://example.com" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"http://example.com", "https://example.com/path", "example.com", "https://u@example.com", "https://example.com?x", "https://*", "https://a b", "https://example.com:x", "'none'"} {
		if _, err := validEmbedOrigins([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if c := embedCSP(nil); !strings.HasSuffix(c, "frame-ancestors 'none'") {
		t.Fatal(c)
	}
	v := &publicStatus{Title: "Acme <Co>", Status: "outage", Branding: &store.StatusBranding{Accent: "#ff0066", Theme: "dark"},
		embedOrigins: []string{"https://example.com"}}
	s := &Server{}
	w := httptest.NewRecorder()
	s.serveStatusExtra(w, httptest.NewRequest("GET", "/status/acme/embed", nil), v, "acme", "/status/acme", "embed")
	body := w.Body.String()
	if csp := w.Header().Get("Content-Security-Policy"); !strings.HasSuffix(csp, "frame-ancestors https://example.com") || strings.Contains(csp, "script") {
		t.Fatalf("csp %s", csp)
	}
	for _, want := range []string{`data-theme="dark"`, "--accent:#ff0066", `class="outage" href="/status/acme"`, "Major outage", "Acme &lt;Co&gt; status"} {
		if !strings.Contains(body, want) {
			t.Errorf("embed lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script") {
		t.Fatal("script in the embed")
	}
	w = httptest.NewRecorder()
	s.serveStatusExtra(w, httptest.NewRequest("GET", "/status/acme/badge.svg", nil), v, "acme", "/status/acme", "badge.svg")
	if w.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(w.Body.String(), "<svg") {
		t.Fatalf("badge: %s", w.Body.String())
	}
}
