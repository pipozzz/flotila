package server

import (
	"io/fs"
	"net/http"
	"strings"
)

// subFS is the hand-written UI in ui/ (index.html + vendor/).
func subFS() fs.FS {
	f, err := fs.Sub(uiFS, "ui")
	if err != nil {
		panic(err)
	}
	return f
}

// distFS is the built UI from web/ (npm run build → ui/dist), if this binary
// was built with it. A plain `go build` without Node has none and serves
// the hand-written UI only.
func distFS() (fs.FS, bool) {
	f, err := fs.Sub(uiFS, "ui/dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(f, "index.html"); err != nil {
		return nil, false
	}
	return f, true
}

// uiHandler serves the UI: the built one at / with the hand-written one at
// /legacy/ (kept for one release as a fallback), or only the hand-written
// one at / when there is no build.
func uiHandler() http.Handler {
	legacy := http.FileServerFS(subFS())
	dist, ok := distFS()
	if !ok {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /sw.js", serveRetireWorker)
		mux.Handle("GET /", legacy)
		return mux
	}
	return distHandler(dist, legacy)
}

// distHandler serves the built UI from dist, the legacy one under /legacy/.
// The installable UI (#833, docs/guide/ui.md#install-as-an-app): the
// service worker /sw.js is never cached by HTTP (a release must reach
// it) and may control /, the manifest has its own media type.
func distHandler(dist fs.FS, legacy http.Handler) http.Handler {
	files := http.FileServerFS(dist)
	mux := http.NewServeMux()
	mux.Handle("GET /legacy/", http.StripPrefix("/legacy", legacy))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		switch {
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			// File names carry a content hash: cache forever.
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		case r.URL.Path == "/sw.js":
			h.Set("Cache-Control", "no-cache, no-store")
			h.Set("Service-Worker-Allowed", "/")
			h.Set("Content-Type", "text/javascript; charset=utf-8")
		case r.URL.Path == "/manifest.webmanifest":
			h.Set("Cache-Control", "no-cache")
			h.Set("Content-Type", "application/manifest+json")
		default:
			h.Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	return mux
}

// retireWorker: /sw.js of a control plane without the built UI. A browser
// that installed the worker from an earlier binary with it replaces it with
// this one, which removes itself and its caches.
const retireWorker = `self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(caches.keys()
  .then((ks) => Promise.all(ks.filter((k) => k.startsWith('flotila-shell-')).map((k) => caches.delete(k))))
  .then(() => self.registration.unregister())))
`

func serveRetireWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = w.Write([]byte(retireWorker))
}
