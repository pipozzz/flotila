package server

// Postmortems: one per on-call incident (flotila/postmortems/<incident
// id>), written by the project's admins and read by its viewers. The
// text is Markdown, shown by the UI without HTML. Publishing writes a
// plain-text summary to a status page incident of the same project: a
// new (resolved) incident, or an update of a chosen one; publishing
// again rewrites the update it wrote before. The incident record keeps
// the postmortem's state, which also keeps the incident from being
// cleaned up.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	postmortemTextMax    = 8000
	postmortemActionsMax = 30
	actionTextMax        = 300
	actionOwnerMax       = 64
)

// validPostmortem checks the editable fields and fills in defaults.
func validPostmortem(pm *store.Postmortem) error {
	if pm.Status == "" {
		pm.Status = "draft"
	}
	if pm.Status != "draft" && pm.Status != "published" {
		return errors.New("status: draft or published")
	}
	for _, f := range []struct {
		name string
		v    *string
	}{{"summary", &pm.Summary}, {"impact", &pm.Impact}, {"root_cause", &pm.RootCause}} {
		*f.v = strings.TrimSpace(*f.v)
		if len(*f.v) > postmortemTextMax {
			return fmt.Errorf("%s: at most %d characters", f.name, postmortemTextMax)
		}
	}
	if pm.Status == "published" && pm.Summary == "" {
		return errors.New("summary: required to publish")
	}
	if len(pm.Actions) > postmortemActionsMax {
		return fmt.Errorf("action_items: at most %d", postmortemActionsMax)
	}
	if pm.Actions == nil {
		pm.Actions = []store.ActionItem{}
	}
	for i := range pm.Actions {
		a := &pm.Actions[i]
		a.Text, a.Owner = strings.TrimSpace(a.Text), strings.TrimSpace(a.Owner)
		if a.Text == "" || len(a.Text) > actionTextMax {
			return fmt.Errorf("action item %d: text: 1 to %d characters", i+1, actionTextMax)
		}
		if len(a.Owner) > actionOwnerMax {
			return fmt.Errorf("action item %d: owner: at most %d characters", i+1, actionOwnerMax)
		}
	}
	return nil
}

// markIncident keeps the postmortem's state on the incident and adds a
// line to its timeline when it changed ("" status: deleted).
func (s *Server) markIncident(id, status, text, by string) error {
	_, err := s.changeIncident(id, func(in *store.OncallIncident) error {
		in.Postmortem = status
		if text != "" {
			in.Add(store.OncallNote{Time: time.Now().UTC(), Kind: "postmortem", By: by, Text: text})
		}
		return nil
	})
	return err
}

func (s *Server) getPostmortem(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Viewer)
	if !ok {
		return
	}
	pm, err := s.store.GetPostmortem(in.ID)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no postmortem yet"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, pm)
}

// putPostmortem: PUT /api/oncall/incidents/{id}/postmortem {"summary",
// "impact", "root_cause", "action_items", "status"} (the project's
// admins).
func (s *Server) putPostmortem(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Admin)
	if !ok {
		return
	}
	var b store.Postmortem
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := validPostmortem(&b); err != nil {
		httpErr(w, 422, err)
		return
	}
	by := who(r).Name
	var pm *store.Postmortem
	var was string
	for range 5 {
		old, err := s.store.GetPostmortem(in.ID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			old, was = &store.Postmortem{}, ""
		case err != nil:
			httpErr(w, 500, err)
			return
		default:
			was = old.Status
		}
		pm = &store.Postmortem{Incident: in.ID, Project: in.Project, Summary: b.Summary, Impact: b.Impact, RootCause: b.RootCause,
			Actions: b.Actions, Status: b.Status, Author: by, Updated: time.Now().UTC(), Published: old.Published, Index: old.Index}
		if err = s.store.PutPostmortem(pm); err == nil {
			break
		}
		pm = nil
	}
	if pm == nil {
		httpErr(w, 409, errors.New("the postmortem keeps changing; try again"))
		return
	}
	text := ""
	switch {
	case was == "":
		text = "postmortem started (" + pm.Status + ")"
	case was != pm.Status:
		text = "postmortem " + pm.Status
	}
	if was != pm.Status || in.Postmortem != pm.Status {
		if err := s.markIncident(in.ID, pm.Status, text, by); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	writeJSON(w, pm)
}

func (s *Server) deletePostmortem(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Admin)
	if !ok {
		return
	}
	if err := s.store.DeletePostmortem(in.ID); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.markIncident(in.ID, "", "postmortem deleted", who(r).Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var (
	mdLink     = regexp.MustCompile(`\[([^\]]*)\]\((https?://[^)\s]+)\)`)
	mdHeading  = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	mdEmphasis = regexp.MustCompile("\\*\\*|__|`")
)

// plainMarkdown is Markdown as plain text for a status page (which
// shows text only): no heading marks, emphasis or code ticks; links as
// "text (url)".
func plainMarkdown(s string) string {
	s = mdLink.ReplaceAllString(s, "$1 ($2)")
	s = mdHeading.ReplaceAllString(s, "")
	return strings.TrimSpace(mdEmphasis.ReplaceAllString(s, ""))
}

// postmortemMessage is the status page text of a postmortem.
func postmortemMessage(pm *store.Postmortem) string {
	parts := []string{"Postmortem: " + plainMarkdown(pm.Summary)}
	if pm.Impact != "" {
		parts = append(parts, "Impact: "+plainMarkdown(pm.Impact))
	}
	if pm.RootCause != "" {
		parts = append(parts, "Root cause: "+plainMarkdown(pm.RootCause))
	}
	var done []string
	for _, a := range pm.Actions {
		done = append(done, "- "+a.Text)
	}
	if len(done) > 0 {
		parts = append(parts, "Follow-ups:\n"+strings.Join(done, "\n"))
	}
	m := strings.Join(parts, "\n\n")
	if len(m) > messageMax {
		m = strings.ToValidUTF8(m[:messageMax-1], "") + "…"
	}
	return m
}

// publishBody: the status page, its incident ("" = a new one, resolved,
// with title and impact), and the text (default: from the postmortem).
type publishBody struct {
	Page     string `json:"page"`
	Incident string `json:"incident"`
	Title    string `json:"title"`
	Impact   string `json:"impact"`
	Message  string `json:"message"`
}

// writeStatusPostmortem writes the text to the page (check-and-set,
// retried). prev is the update written by the last publish to the same
// incident (zero: none), rewritten in place if it is still there. It
// returns the status page incident, the time of the update written and
// whether subscribers should hear (not for a rewrite).
func (s *Server) writeStatusPostmortem(project string, b publishBody, prev time.Time, by string, now time.Time) (*store.Incident, time.Time, bool, int, error) {
	var zero time.Time
	for range 5 {
		p, err := s.store.GetStatusPage(b.Page)
		if errors.Is(err, store.ErrNotFound) || err == nil && p.Project != project {
			return nil, zero, false, 422, fmt.Errorf("page: no status page %q in project %s", b.Page, project)
		} else if err != nil {
			return nil, zero, false, 500, err
		}
		var in *store.Incident
		at, tell := now, true
		if b.Incident == "" {
			p.Incidents = append([]store.Incident{{ID: newIncidentID(), Title: b.Title, Impact: b.Impact, Status: "resolved", Created: now, Resolved: now,
				Updates: []store.IncidentUpdate{{Time: now, Status: "resolved", Message: b.Message, By: by}}}}, p.Incidents...)
			in = &p.Incidents[0]
		} else {
			i := slices.IndexFunc(p.Incidents, func(x store.Incident) bool { return x.ID == b.Incident })
			if i < 0 {
				return nil, zero, false, 422, fmt.Errorf("incident: no incident %q on status page %s", b.Incident, b.Page)
			}
			in = &p.Incidents[i]
			if j := slices.IndexFunc(in.Updates, func(u store.IncidentUpdate) bool { return !prev.IsZero() && u.Time.Equal(prev) }); j >= 0 {
				in.Updates[j].Message, in.Updates[j].By = b.Message, by
				at, tell = in.Updates[j].Time, false
			} else {
				in.Updates = append([]store.IncidentUpdate{{Time: now, Status: in.Status, Message: b.Message, By: by}}, in.Updates...)
			}
		}
		out := *in
		out.Updates = slices.Clone(in.Updates)
		if err := fitIncidents(p); err != nil {
			return nil, zero, false, 422, err
		}
		if err := s.store.PutStatusPage(p); err == nil {
			s.statusPages.forget()
			return &out, at, tell, 0, nil
		}
	}
	return nil, zero, false, 409, errors.New("status page keeps changing; try again")
}

// publishPostmortem: POST /api/oncall/incidents/{id}/postmortem/publish
// (the project's admins): marks the postmortem published and writes its
// summary to a status page incident of the project.
func (s *Server) publishPostmortem(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Admin)
	if !ok {
		return
	}
	var b publishBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	pm, err := s.store.GetPostmortem(in.ID)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no postmortem yet: write one first"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if pm.Summary == "" {
		httpErr(w, 422, errors.New("summary: required to publish"))
		return
	}
	if b.Page == "" {
		httpErr(w, 422, errors.New("page: the status page to publish to"))
		return
	}
	if b.Message = strings.TrimSpace(b.Message); b.Message == "" {
		b.Message = postmortemMessage(pm)
	}
	if len(b.Message) > messageMax {
		httpErr(w, 422, fmt.Errorf("message: at most %d characters", messageMax))
		return
	}
	if b.Incident == "" {
		b.Title = strings.TrimSpace(b.Title)
		if b.Title == "" {
			b.Title = strings.ReplaceAll(in.Event, "_", " ")
			if in.Name != "" {
				b.Title = in.Name
			}
		}
		if len(b.Title) > titleMax {
			b.Title = b.Title[:titleMax]
		}
		if b.Impact == "" {
			b.Impact = "minor"
		}
		if !slices.Contains(incidentImpacts, b.Impact) {
			httpErr(w, 422, fmt.Errorf("impact: one of %s", strings.Join(incidentImpacts, ", ")))
			return
		}
	}
	var prev time.Time
	if pub := pm.Published; pub != nil && pub.Page == b.Page && pub.Incident == b.Incident {
		prev = pub.Update
	}
	by, now := who(r).Name, time.Now().UTC()
	si, at, tell, code, err := s.writeStatusPostmortem(in.Project, b, prev, by, now)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	if tell {
		s.queueStatus(b.Page, incidentMessage(si, b.Incident == ""))
	}
	pub := &store.PostmortemPublication{Page: b.Page, Incident: si.ID, Update: at, By: by}
	for range 5 {
		pm.Status, pm.Published, pm.Updated = "published", pub, now
		if err = s.store.PutPostmortem(pm); err == nil {
			break
		}
		if pm, err = s.store.GetPostmortem(in.ID); err != nil {
			break
		}
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.markIncident(in.ID, "published", "postmortem published to status page "+b.Page, by); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, "status page "+b.Page+" incident "+si.ID)
	writeJSON(w, map[string]any{"postmortem": pm, "status_incident": si})
}
