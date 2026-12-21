package app

import (
	"strings"
	"testing"
)

func TestHeaders(t *testing.T) {
	web := func(h *Headers) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Headers: h}
	}
	ok := web(&Headers{Set: map[string]string{" cache-control ": " no-store ", "content-security-policy": "default-src 'self' https://cdn.example.com; img-src * data:"},
		Remove: []string{"server", "X-Powered-By", "Server"}, Security: &SecurityHeaders{FrameOptions: "deny", ReferrerPolicy: "No-Referrer"}})
	ok.normalizeEdge()
	if errs := ok.validateHeaders(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	h := ok.Headers
	if h.Set["Cache-Control"] != "no-store" || h.Set["Content-Security-Policy"] == "" || strings.Join(h.Remove, " ") != "Server X-Powered-By" ||
		h.Security.FrameOptions != "DENY" || h.Security.ReferrerPolicy != "no-referrer" {
		t.Fatalf("normalized %+v %+v", h, h.Security)
	}
	if p := h.Preset(); p["X-Frame-Options"] != "DENY" || p["Strict-Transport-Security"] != "max-age=31536000" || p["X-Content-Type-Options"] != "nosniff" {
		t.Fatalf("preset %v", p)
	}
	empty := web(&Headers{Set: map[string]string{}})
	if empty.normalizeEdge(); empty.Headers != nil {
		t.Fatalf("empty headers kept: %+v", empty.Headers)
	}

	many := map[string]string{}
	for i := range MaxHeaders + 1 {
		many["X-H"+strings.Repeat("a", i)] = "1"
	}
	for name, sv := range map[string]Service{
		"no domain":   {Name: "w", Port: 80, Headers: &Headers{Remove: []string{"Server"}}},
		"tcp":         {Name: "w", Port: 22, TCPPort: 10022, Domains: []string{"a.example.com"}, Headers: &Headers{Remove: []string{"Server"}}},
		"quote":       web(&Headers{Set: map[string]string{"X-A": `a" }`}}),
		"brace":       web(&Headers{Set: map[string]string{"X-A": "{env.CF_API_TOKEN}"}}),
		"backslash":   web(&Headers{Set: map[string]string{"X-A": `a\`}}),
		"newline":     web(&Headers{Set: map[string]string{"X-A": "a\nb"}}),
		"cr":          web(&Headers{Set: map[string]string{"X-A": "a\rb"}}),
		"non-ascii":   web(&Headers{Set: map[string]string{"X-A": "café"}}),
		"empty value": web(&Headers{Set: map[string]string{"X-A": ""}}),
		"long value":  web(&Headers{Set: map[string]string{"X-A": strings.Repeat("a", 401)}}),
		"bad name":    web(&Headers{Set: map[string]string{"X A": "1"}}),
		"brace name":  web(&Headers{Remove: []string{"{X}"}}),
		"hop":         web(&Headers{Set: map[string]string{"Connection": "close"}}),
		"hop remove":  web(&Headers{Remove: []string{"Transfer-Encoding"}}),
		"own":         web(&Headers{Set: map[string]string{"X-Flotila-User": "root"}}),
		"set-cookie":  web(&Headers{Set: map[string]string{"Set-Cookie": "a=b"}}),
		"both":        web(&Headers{Set: map[string]string{"Server": "x"}, Remove: []string{"Server"}}),
		"too many":    web(&Headers{Set: many}),
		"hsts":        web(&Headers{Security: &SecurityHeaders{HSTSMaxAge: -1}}),
		"frame":       web(&Headers{Security: &SecurityHeaders{FrameOptions: "ALLOW-FROM x"}}),
		"referrer":    web(&Headers{Security: &SecurityHeaders{ReferrerPolicy: "never"}}),
	} {
		sv.normalizeEdge()
		if errs := sv.validateHeaders(""); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	// Removing Set-Cookie is allowed.
	rm := web(&Headers{Remove: []string{"set-cookie"}})
	if rm.normalizeEdge(); len(rm.validateHeaders("")) > 0 || rm.Headers.Remove[0] != "Set-Cookie" {
		t.Fatalf("remove Set-Cookie: %+v", rm.Headers)
	}
}
