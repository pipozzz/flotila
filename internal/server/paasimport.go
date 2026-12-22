package server

// Imports from other platforms (internal/paasimport): Heroku's Procfile
// and app.json, Render's render.yaml. Pure conversions like the compose
// import: nothing changes until the file is planned and applied.

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/paasimport"
)

// importOpts reads ?project=&environment=&repo=&branch=.
func importOpts(r *http.Request) paasimport.Options {
	q := r.URL.Query()
	return paasimport.Options{Project: q.Get("project"), Environment: q.Get("environment"), Repo: q.Get("repo"), Branch: q.Get("branch")}
}

func writeImport(w http.ResponseWriter, doc *app.ProjectFile, warnings []string, from string) {
	out, err := paasimport.YAML(doc, from)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, map[string]any{"project": doc.Project, "yaml": string(out), "warnings": warnings})
}

// importHeroku: POST /api/import/heroku?project=&environment=&repo=&branch=
// with {"procfile": "...", "app_json": "..."} → {project, yaml, warnings}.
func (s *Server) importHeroku(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Procfile string `json:"procfile"`
		AppJSON  string `json:"app_json"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	doc, warnings, err := paasimport.Heroku([]byte(body.Procfile), []byte(body.AppJSON), importOpts(r))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	writeImport(w, doc, warnings, "Heroku")
}

// importRender: POST /api/import/render?project=&environment=&repo=&branch=
// with a render.yaml Blueprint as the body → {project, yaml, warnings}.
func (s *Server) importRender(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	doc, warnings, err := paasimport.Render(raw, importOpts(r))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	writeImport(w, doc, warnings, "a Render Blueprint")
}
