package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestUIHandler(t *testing.T) {
	h := uiHandler()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	if w := get("/"); w.Code != 200 || !strings.Contains(w.Body.String(), "<html") {
		t.Fatalf("/: %d", w.Code)
	}
	if _, ok := distFS(); !ok {
		t.Skip("no ui/dist in this build (run npm run build in web/)")
	}
	if w := get("/legacy/"); w.Code != 200 || !strings.Contains(w.Body.String(), "vendor/xterm") {
		t.Fatalf("/legacy/: %d", w.Code)
	}
	if w := get("/legacy/vendor/xterm.js"); w.Code != 200 {
		t.Fatalf("/legacy/vendor/xterm.js: %d", w.Code)
	}
	if w := get("/"); w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("index cache: %q", w.Header().Get("Cache-Control"))
	}
}

// The installable UI (#833): the worker and the manifest with their
// headers, the shell's assets cached, the legacy UI under /legacy/.
func TestDistHandlerPWA(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":           {Data: []byte("<html>ui</html>")},
		"sw.js":                {Data: []byte("self.FLOTILA_BUILD = {}")},
		"manifest.webmanifest": {Data: []byte(`{"name":"flotila"}`)},
		"offline.html":         {Data: []byte("<html>offline</html>")},
		"assets/index-abc.js":  {Data: []byte("x")},
	}
	legacy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("legacy " + r.URL.Path)) })
	h := distHandler(dist, legacy)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	w := get("/sw.js")
	if w.Code != 200 || w.Header().Get("Service-Worker-Allowed") != "/" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(w.Header().Get("Cache-Control"), "no-cache") {
		t.Fatalf("/sw.js: %d %v", w.Code, w.Header())
	}
	if w := get("/manifest.webmanifest"); w.Code != 200 || w.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest: %d %v", w.Code, w.Header())
	}
	if w := get("/assets/index-abc.js"); !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || w.Header().Get("Service-Worker-Allowed") != "" {
		t.Fatalf("asset: %v", w.Header())
	}
	if w := get("/offline.html"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("offline: %d %v", w.Code, w.Header())
	}
	if w := get("/legacy/x"); w.Body.String() != "legacy /x" {
		t.Fatalf("legacy: %q", w.Body.String())
	}

	// Without the build: a worker that removes itself.
	rw := httptest.NewRecorder()
	serveRetireWorker(rw, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if !strings.Contains(rw.Body.String(), "unregister()") || rw.Header().Get("Service-Worker-Allowed") != "/" {
		t.Fatalf("retire worker: %q", rw.Body.String())
	}
}
