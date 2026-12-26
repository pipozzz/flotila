package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Size presets (app.SizePresets, #834): named CPU/memory sizes the forms
// and `flotila apps scale -size` offer. The cluster's list and the
// projects' overrides are one record in flotila/size-presets (admin);
// records keep plain numbers, so a preset is only a way to choose them.

// sizePresetsFor are the presets project is offered (the defaults when
// none are stored or the record cannot be read).
func (s *Server) sizePresetsFor(project string) []app.SizePreset {
	if s.store == nil {
		return app.DefaultSizePresets()
	}
	rec, err := s.store.GetSizePresets()
	if err != nil {
		log.Printf("size presets: %v", err)
		return app.DefaultSizePresets()
	}
	return rec.ForProject(project)
}

// withSizeDefs gives policies with a sizes rule the project's presets.
func (s *Server) withSizeDefs(ps []app.Policy, project string) []app.Policy {
	var defs []app.SizePreset
	for i := range ps {
		if len(ps[i].Sizes) == 0 {
			continue
		}
		if defs == nil {
			defs = s.sizePresetsFor(project)
		}
		ps[i].SizeDefs = defs
	}
	return ps
}

// presetView is a preset with what it costs a month and how many
// instances of it the project's quota still has room for.
type presetView struct {
	app.SizePreset
	Monthly *float64 `json:"monthly,omitempty"`
	Fits    *int     `json:"fits,omitempty"` // -1: no limit
}

// GET /api/size-presets[?project=P]: the presets offered (a project's
// with its overrides), with costs and quota room; cluster admins also get
// the stored record.
func (s *Server) getSizePresets(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	id := who(r)
	if project != "" && !id.sees(project) {
		httpErr(w, 404, errors.New("no such project"))
		return
	}
	rec, err := s.store.GetSizePresets()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ps := rec.ForProject(project)
	out := map[string]any{"defaults": rec == nil}
	if ov := s.memoryOversubscription(); ov != nil {
		out["memory_oversubscription"] = *ov
	}
	var fits map[string]int
	if project != "" {
		if p, err := s.store.GetProject(project); err == nil && p.Quota != nil {
			if used, _, err := s.projectUsage(project, ""); err == nil {
				fits = app.PresetsFit(ps, p.Quota, used)
				out["quota"] = p.Quota
				out["used"] = used
			}
		}
	}
	pricing, err := s.store.GetPricing()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if pricing != nil {
		out["currency"] = pricing.Currency
	}
	views := make([]presetView, 0, len(ps))
	for _, p := range ps {
		v := presetView{SizePreset: p}
		if pricing != nil {
			c := pricing.Monthly(p.CPU, p.MemoryMB, 0).Total
			v.Monthly = &c
		}
		if n, ok := fits[p.Name]; ok {
			v.Fits = &n
		}
		views = append(views, v)
	}
	out["presets"] = views
	if id.clusterAdmin() { // the record names every project with overrides
		if rec == nil {
			rec = &app.SizePresets{Presets: app.DefaultSizePresets()}
		}
		out["record"] = rec
	}
	writeJSON(w, out)
}

// PUT /api/size-presets (cluster admin): the whole record, check-and-set
// on its "version" (409 when it changed since it was read).
func (s *Server) putSizePresets(w http.ResponseWriter, r *http.Request) {
	if !who(r).clusterAdmin() {
		httpErr(w, 403, errors.New("size presets: cluster admins only (they hold every project's overrides)"))
		return
	}
	var rec app.SizePresets
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&rec); err != nil {
		httpErr(w, 400, err)
		return
	}
	rec.Normalize()
	if err := rec.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	rec.UpdatedBy = who(r).Name
	if err := s.store.PutSizePresets(&rec); errors.Is(err, store.ErrChanged) {
		httpErr(w, 409, errors.New("size presets changed since they were read: reload and edit again"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	saved, err := s.store.GetSizePresets()
	if err != nil || saved == nil {
		saved = &rec
	}
	writeJSON(w, map[string]any{"record": saved, "presets": saved.ForProject("")})
}

// DELETE /api/size-presets (cluster admin): back to the defaults.
func (s *Server) deleteSizePresets(w http.ResponseWriter, r *http.Request) {
	if !who(r).clusterAdmin() {
		httpErr(w, 403, errors.New("size presets: cluster admins only"))
		return
	}
	if err := s.store.PutSizePresets(nil); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(204)
}
