package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/pipozzz/flotila/internal/github"
)

// Browser security headers for every response of the control plane
// (docs/guide/hardening.md#browser-security-headers).
//
// They are set before the handler runs, so a handler that sets its own
// (status pages, badges, feeds, the embed widget, no-referrer pages) simply
// replaces them, and streaming and websocket handlers keep the plain
// ResponseWriter (Flusher, Hijacker).

// uiCSP is the built UI's policy. test/ui/csp.mjs reads this constant so
// the headless Chrome tests run the UI under the same policy: keep it a
// single string literal.
//
//   - script-src 'self': the build has no inline script (web/public/theme.js
//     sets the theme before the first paint).
//   - style-src 'unsafe-inline': style attributes in the Svelte templates and
//     the <style> elements xterm.js adds for its theme.
//   - img-src https: status page logos and avatars by URL.
//   - connect-src 'self' covers the same origin's ws:/wss: (terminal, logs).
const uiCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// legacyCSP: the hand-written single-file UI (/legacy/, or / in a binary
// built without web/) has inline scripts and onclick handlers.
const legacyCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// pageCSP: the small server-rendered pages (edge sign-in, paused, waking,
// incident acknowledgement): an inline <style>, a form to the same page at
// most, nothing else.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// controlPlaneCSP is uiCSP with the GitHub App manifest flow's form target
// (GitHubApps.svelte posts the manifest to GitHub's web address).
func controlPlaneCSP() string {
	if u, err := url.Parse(github.Web); err == nil && u.Scheme != "" && u.Host != "" {
		return strings.Replace(uiCSP, "form-action 'self'", "form-action 'self' "+u.Scheme+"://"+u.Host, 1)
	}
	return uiCSP
}

// securityHeaders sets the defaults on every response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if isHTTPS(r) {
			// No includeSubDomains: other names under the control plane's
			// domain are not ours to pin.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if legacyUIPath(r.URL.Path) {
			h.Set("Content-Security-Policy", legacyCSP)
		} else {
			h.Set("Content-Security-Policy", controlPlaneCSP())
		}
		next.ServeHTTP(w, r)
	})
}

// legacyUIPath: the hand-written UI is served here.
func legacyUIPath(p string) bool {
	if strings.HasPrefix(p, "/legacy/") || p == "/legacy" {
		return true
	}
	if _, ok := distFS(); ok {
		return false
	}
	return p == "/" || p == "/index.html" || strings.HasPrefix(p, "/vendor/")
}

// framable lets a response be framed by its own CSP's frame-ancestors (the
// status page widget): X-Frame-Options DENY would contradict it in old
// browsers.
func framable(w http.ResponseWriter) { w.Header().Del("X-Frame-Options") }

// simplePageHeaders: the headers of a small server-rendered HTML page.
func simplePageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", pageCSP)
}
