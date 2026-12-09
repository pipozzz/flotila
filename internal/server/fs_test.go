package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
