package app

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestCORS(t *testing.T) {
	web := func(c *CORS) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: c}
	}
	ok := web(&CORS{Origins: []string{" HTTPS://App.Example.com/ ", "https://*.example.org", "http://localhost:3000", "https://app.example.com"},
		Methods: []string{"get", " post"}, Headers: []string{"content-type", "x-api-key"}, Expose: []string{"x-request-id"}, Credentials: true})
	ok.normalizeEdge()
	if errs := ok.validateCORS(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	c := ok.CORS
	if strings.Join(c.Origins, " ") != "https://app.example.com https://*.example.org http://localhost:3000" ||
		strings.Join(c.Methods, ",") != "GET,POST" || strings.Join(c.Headers, ",") != "Content-Type,X-Api-Key" || c.Expose[0] != "X-Request-Id" || c.Age() != 600 {
		t.Fatalf("normalized %+v", c)
	}
	if got := strings.Join(c.OriginPatterns(), "|"); got != `https://app\.example\.com|https://[a-z0-9-]+\.example\.org|http://localhost:3000` {
		t.Fatalf("patterns %s", got)
	}
	for o, want := range map[string]bool{
		"https://app.example.com": true, "https://x.example.org": true, "https://a-b.example.org": true, "http://localhost:3000": true,
		"https://example.org": false, "https://a.b.example.org": false, "http://x.example.org": false, "https://appxexample.com": false,
		"https://app.example.com.evil.com": false, "https://evil.com/https://app.example.com": false, "http://localhost:30001": false,
		"https://x.example.org\n": false, "": false, "null": false,
	} {
		if c.Allows(o) != want {
			t.Errorf("Allows(%q) = %v", o, !want)
		}
	}
	any := web(&CORS{Origins: []string{"*"}})
	if any.normalizeEdge(); len(any.validateCORS("")) > 0 || !any.CORS.AnyOrigin() || any.CORS.OriginChunks() != nil ||
		strings.Join(any.CORS.AllowedMethods(), ",") != "GET,HEAD,POST,PUT,PATCH,DELETE" {
		t.Fatalf("any %+v", any.CORS)
	}

	var many []string
	for i := range MaxCORSOrigins + 1 {
		many = append(many, fmt.Sprintf("https://a%d.example.com", i))
	}
	var long []string
	for i := range 15 {
		long = append(long, fmt.Sprintf("https://%s%d.example.com", strings.Repeat("a", 60), i))
	}
	for name, sv := range map[string]Service{
		"no domain":     {Name: "w", Port: 80, CORS: &CORS{Origins: []string{"*"}}},
		"tcp":           {Name: "w", Port: 22, TCPPort: 10022, Domains: []string{"a.example.com"}, CORS: &CORS{Origins: []string{"*"}}},
		"no origins":    web(&CORS{}),
		"any and one":   web(&CORS{Origins: []string{"*", "https://a.example.com"}}),
		"credentials":   web(&CORS{Origins: []string{"*"}, Credentials: true}),
		"path":          web(&CORS{Origins: []string{"https://a.example.com/x"}}),
		"no scheme":     web(&CORS{Origins: []string{"a.example.com"}}),
		"ftp":           web(&CORS{Origins: []string{"ftp://a.example.com"}}),
		"mid wildcard":  web(&CORS{Origins: []string{"https://a.*.example.com"}}),
		"two wildcards": web(&CORS{Origins: []string{"https://*.*.example.com"}}),
		"tld wildcard":  web(&CORS{Origins: []string{"https://*.com"}}),
		"bare wildcard": web(&CORS{Origins: []string{"https://*"}}),
		"regexp":        web(&CORS{Origins: []string{"https://(a|b).example.com"}}),
		"backtick":      web(&CORS{Origins: []string{"https://a`.example.com"}}),
		"brace":         web(&CORS{Origins: []string{"https://{env.X}.example.com"}}),
		"space":         web(&CORS{Origins: []string{"https://a.example.com https://b.example.com"}}),
		"newline":       web(&CORS{Origins: []string{"https://a.example.com\nrespond 200"}}),
		"userinfo":      web(&CORS{Origins: []string{"https://u@a.example.com"}}),
		"too many":      web(&CORS{Origins: many}),
		"too long":      web(&CORS{Origins: long}),
		"method":        web(&CORS{Origins: []string{"*"}, Methods: []string{"GET POST"}}),
		"method brace":  web(&CORS{Origins: []string{"*"}, Methods: []string{"{X}"}}),
		"header":        web(&CORS{Origins: []string{"*"}, Headers: []string{`X-A"`}}),
		"expose":        web(&CORS{Origins: []string{"*"}, Expose: []string{"X A"}}),
		"max age":       web(&CORS{Origins: []string{"*"}, MaxAge: 86401}),
		"negative age":  web(&CORS{Origins: []string{"*"}, MaxAge: -1}),
		"headers clash": {Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: &CORS{Origins: []string{"*"}},
			Headers: &Headers{Set: map[string]string{"Access-Control-Allow-Origin": "*"}}},
	} {
		sv.normalizeEdge()
		if errs := sv.validateCORS(""); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	// Whatever is accepted, the patterns are only escaped hosts and the
	// wildcard label: nothing a Caddyfile token or the regexp could misread.
	safe := regexp.MustCompile(`^(https?://(\[a-z0-9-\]\+\\\.)?[a-z0-9\\.-]+(:[0-9]+)?\|?)+$`)
	for _, ch := range ok.CORS.OriginChunks() {
		if !safe.MatchString(ch) {
			t.Fatalf("chunk %q", ch)
		}
	}
}

func TestCORSChunks(t *testing.T) {
	var os []string
	for i := range MaxCORSOrigins {
		os = append(os, fmt.Sprintf("https://%s%d.example.com", strings.Repeat("a", 20), i))
	}
	sv := Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: &CORS{Origins: os}}
	if errs := sv.validateCORS(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	chunks := sv.CORS.OriginChunks()
	if len(chunks) != 2 || strings.Join(chunks, "|") != strings.Join(sv.CORS.OriginPatterns(), "|") {
		t.Fatalf("chunks %q", chunks)
	}
	for _, ch := range chunks {
		if len(ch) > 500 {
			t.Fatalf("chunk of %d bytes", len(ch))
		}
	}
}
