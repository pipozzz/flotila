package server

import (
	"regexp"
	"testing"
)

func TestTrafficHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"/":                         "/",
		"":                          "/",
		"/orders/123?x=1":           "/orders/:id",
		"/u/7f3a9c1e-2b4d-4e1f/x":   "/u/:id/x",
		"/static/app.js":            "/static/app.js",
		"/v2/items":                 "/v2/items",
		"/t/AbCdEfGhIjKlMnOpQrSt12": "/t/:id",
	} {
		if got := normalizePath(in); got != want {
			t.Errorf("normalizePath(%q) = %q, want %q", in, got, want)
		}
	}
	re := regexp.MustCompile(trafficHostRe([]string{"shop.example.com", "*.apps.example.com"}))
	for host, want := range map[string]bool{"shop.example.com": true, "shop.example.com:8443": true, "a.apps.example.com": true,
		"a.b.apps.example.com": false, "shopXexample.com": false, "evil.com": false} {
		if re.MatchString(host) != want {
			t.Errorf("host %q: want %v", host, want)
		}
	}
	if headerValue(`["it-browser/1.0"]`) != "it-browser/1.0" || headerValue("plain") != "plain" {
		t.Error("headerValue")
	}
	refs := topReferrers([]map[string]string{
		{"request.headers.Referer": `["https://www.google.com/search?q=x"]`, "n": "5"},
		{"request.headers.Referer": `["https://google.com/"]`, "n": "2"},
		{"request.headers.Referer": `["https://shop.example.com/cart"]`, "n": "50"},
		{"request.headers.Referer": "", "n": "9"},
	}, []string{"shop.example.com"}, 10)
	if len(refs) != 1 || refs[0].Key != "google.com" || refs[0].Count != 7 {
		t.Errorf("referrers %+v", refs)
	}
	if !isBot("Mozilla/5.0 (compatible; Googlebot/2.1)") || !isBot("curl/8.1") || isBot("Mozilla/5.0 (X11; Linux) Firefox/133.0") {
		t.Error("isBot")
	}
}
