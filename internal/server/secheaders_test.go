package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every response of the control plane carries the browser security
// headers; HSTS only over https; handlers with their own policy keep it.
func TestSecurityHeaders(t *testing.T) {
	s, _ := setupNomad(t)
	h := s.Handler()
	for _, tc := range []struct {
		path  string
		https bool
	}{{"/", false}, {"/api/system", false}, {"/api/system", true}, {"/no/such/file.js", false}, {"/healthz", true}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		if tc.https {
			r.Header.Set("X-Forwarded-Proto", "https")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := w.Header()
		for k, want := range map[string]string{
			"X-Content-Type-Options":     "nosniff",
			"Referrer-Policy":            "strict-origin-when-cross-origin",
			"X-Frame-Options":            "DENY",
			"Cross-Origin-Opener-Policy": "same-origin",
		} {
			if got.Get(k) != want {
				t.Errorf("%s (%d): %s = %q, want %q", tc.path, w.Code, k, got.Get(k), want)
			}
		}
		if p := got.Get("Permissions-Policy"); !strings.Contains(p, "camera=()") || !strings.Contains(p, "microphone=()") || !strings.Contains(p, "geolocation=()") {
			t.Errorf("%s: Permissions-Policy %q", tc.path, p)
		}
		csp := got.Get("Content-Security-Policy")
		for _, d := range []string{"default-src 'self'", "object-src 'none'", "base-uri 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, d) {
				t.Errorf("%s: CSP %q lacks %q", tc.path, csp, d)
			}
		}
		if hsts := got.Get("Strict-Transport-Security"); (hsts != "") != tc.https {
			t.Errorf("%s https=%v: HSTS %q", tc.path, tc.https, hsts)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/no/such/file.js", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("missing file: %d", w.Code)
	}
}

func TestUICSP(t *testing.T) {
	if _, ok := distFS(); ok && strings.Contains(uiCSP, "script-src 'self' 'unsafe-inline'") {
		t.Fatal("inline scripts allowed in the UI")
	}
	if !strings.Contains(controlPlaneCSP(), "form-action 'self' https://github.com") {
		t.Fatalf("GitHub App manifest form target missing: %s", controlPlaneCSP())
	}
	if !legacyUIPath("/legacy/") || !legacyUIPath("/legacy/index.html") || legacyUIPath("/api/system") {
		t.Fatal("legacy paths")
	}
	r := httptest.NewRequest("GET", "/legacy/", nil)
	w := httptest.NewRecorder()
	securityHeaders(http.NotFoundHandler()).ServeHTTP(w, r)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("legacy UI CSP: %s", w.Header().Get("Content-Security-Policy"))
	}
}

// Handlers that set their own headers win: the status page widget keeps its
// frame-ancestors and drops X-Frame-Options; no-referrer pages keep theirs;
// small HTML pages get the page policy.
func TestSecurityHeadersOwn(t *testing.T) {
	v := &publicStatus{Title: "Acme", Status: "operational", embedOrigins: []string{"https://example.com"}}
	s := &Server{}
	serve := func(path string, hf http.HandlerFunc) http.Header {
		w := httptest.NewRecorder()
		securityHeaders(hf).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Header()
	}
	hd := serve("/status/acme/embed", func(w http.ResponseWriter, r *http.Request) {
		s.serveStatusExtra(w, r, v, "acme", "/status/acme", "embed")
	})
	if hd.Get("X-Frame-Options") != "" || !strings.HasSuffix(hd.Get("Content-Security-Policy"), "frame-ancestors https://example.com") {
		t.Fatalf("embed: XFO %q CSP %q", hd.Get("X-Frame-Options"), hd.Get("Content-Security-Policy"))
	}
	if hd.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("embed lost nosniff")
	}
	hd = serve("/status/acme/badge.svg", func(w http.ResponseWriter, r *http.Request) {
		s.serveStatusExtra(w, r, v, "acme", "/status/acme", "badge.svg")
	})
	if hd.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" || hd.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("badge: %v", hd)
	}
	hd = serve("/ack/x", func(w http.ResponseWriter, r *http.Request) { s.ackPage(w, r) })
	if hd.Get("Referrer-Policy") != "no-referrer" || hd.Get("Content-Security-Policy") != pageCSP {
		t.Fatalf("ack page: %v", hd)
	}
	hd = serve("/_flotila/auth/logout", func(w http.ResponseWriter, r *http.Request) { s.edgeAuthLogout(w, r) })
	if hd.Get("Content-Security-Policy") != pageCSP {
		t.Fatalf("edge sign-out page: %v", hd)
	}
}
