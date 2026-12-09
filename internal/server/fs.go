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
		return legacy
	}
	files := http.FileServerFS(dist)
	mux := http.NewServeMux()
	mux.Handle("GET /legacy/", http.StripPrefix("/legacy", legacy))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			// File names carry a content hash: cache forever.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	return mux
}
