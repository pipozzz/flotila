package server

// Incidents: the list with filters and pages, MTTA/MTTR per project, and
// notes on an incident's timeline. Timelines are written where incidents
// change (oncall.go, inboundalerts.go); postmortems are postmortems.go.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	incidentNoteMax  = 2000
	incidentsPageMax = 500
	statsDaysMax     = 90
)

var incidentStates = []string{"open", "unacknowledged", "acknowledged", "resolved", "all"}

// incidentState: open (unacknowledged), acknowledged or resolved.
func incidentState(in *store.OncallIncident) string {
	switch {
	case !in.Open():
		return "resolved"
	case !in.Acked.IsZero():
		return "acknowledged"
	}
	return "unacknowledged"
}

// incidentFilter is what GET /api/oncall/incidents asks for.
type incidentFilter struct {
	Project     string
	State       string // one of incidentStates
	From, Until time.Time
}

func (f incidentFilter) match(in *store.OncallIncident) bool {
	if f.Project != "" && in.Project != f.Project {
		return false
	}
	if !f.From.IsZero() && in.Started.Before(f.From) || !f.Until.IsZero() && !in.Started.Before(f.Until) {
		return false
	}
	switch f.State {
	case "all":
		return true
	case "open":
		return in.Open()
	}
	return incidentState(in) == f.State
}

// parseIncidentFilter reads ?project= &state= (open by default; all=true
// is state=all) &days= or &since= &until= (RFC 3339).
func parseIncidentFilter(q map[string][]string, now time.Time) (incidentFilter, error) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	f := incidentFilter{Project: get("project"), State: get("state")}
	if f.State == "" {
		f.State = "open"
		if get("all") == "true" {
			f.State = "all"
		}
	}
	if !slices.Contains(incidentStates, f.State) {
		return f, fmt.Errorf("state: one of %s", strings.Join(incidentStates, ", "))
	}
	if d := get("days"); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 || n > 3650 {
			return f, errors.New("days: a number of days")
		}
		f.From = now.Add(-time.Duration(n) * 24 * time.Hour)
	}
	for _, p := range []struct {
		k string
		t *time.Time
	}{{"since", &f.From}, {"until", &f.Until}} {
		if v := get(p.k); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, fmt.Errorf("%s: an RFC 3339 time", p.k)
			}
			*p.t = t
		}
	}
	return f, nil
}

// listIncidents: GET /api/oncall/incidents, newest first, the projects
// the caller sees; ?limit= &offset= page it (X-Total-Count: all that
// match).
func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	f, err := parseIncidentFilter(r.URL.Query(), time.Now().UTC())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	limit, offset := 0, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > incidentsPageMax {
			httpErr(w, 422, fmt.Errorf("limit: 1-%d", incidentsPageMax))
			return
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if offset, err = strconv.Atoi(v); err != nil || offset < 0 {
			httpErr(w, 422, errors.New("offset: 0 or more"))
			return
		}
	}
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.OncallIncident{}
	for _, in := range ins {
		if who(r).sees(in.Project) && f.match(in) {
			out = append(out, in)
		}
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(len(out)))
	out = out[min(offset, len(out)):]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, out)
}

// incidentStat is a project's incidents over a period: MTTA is the mean
// time from opened to the first acknowledgement (of those acknowledged),
// MTTR from opened to resolved (of those resolved).
type incidentStat struct {
	Project      string `json:"project"`
	Incidents    int    `json:"incidents"`
	Acknowledged int    `json:"acknowledged"`
	Resolved     int    `json:"resolved"`
	Open         int    `json:"open"`
	MTTA         int64  `json:"mtta_s"`
	MTTR         int64  `json:"mttr_s"`
}

// incidentStats sums the incidents started in [from, to) per project.
func incidentStats(ins []*store.OncallIncident, from, to time.Time, keep func(project string) bool) []incidentStat {
	by := map[string]*incidentStat{}
	sums := map[string][2]int64{}
	for _, in := range ins {
		if in.Started.Before(from) || !in.Started.Before(to) || !keep(in.Project) {
			continue
		}
		st := by[in.Project]
		if st == nil {
			st = &incidentStat{Project: in.Project}
			by[in.Project] = st
		}
		sum := sums[in.Project]
		st.Incidents++
		if !in.Acked.IsZero() {
			st.Acknowledged++
			sum[0] += int64(in.Acked.Sub(in.Started).Seconds())
		}
		if in.Open() {
			st.Open++
		} else {
			st.Resolved++
			sum[1] += int64(in.Resolved.Sub(in.Started).Seconds())
		}
		sums[in.Project] = sum
	}
	out := []incidentStat{}
	for p, st := range by {
		if st.Acknowledged > 0 {
			st.MTTA = sums[p][0] / int64(st.Acknowledged)
		}
		if st.Resolved > 0 {
			st.MTTR = sums[p][1] / int64(st.Resolved)
		}
		out = append(out, *st)
	}
	slices.SortFunc(out, func(a, b incidentStat) int { return strings.Compare(a.Project, b.Project) })
	return out
}

// incidentStatsAPI: GET /api/oncall/incidents/stats?days=30 (1-90)
// &project=.
func (s *Server) incidentStatsAPI(w http.ResponseWriter, r *http.Request) {
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil || d < 1 || d > statsDaysMax {
			httpErr(w, 422, fmt.Errorf("days: 1-%d", statsDaysMax))
			return
		}
		days = d
	}
	project := r.URL.Query().Get("project")
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	stats := incidentStats(ins, now.Add(-time.Duration(days)*24*time.Hour), now.Add(time.Second), func(p string) bool {
		return who(r).sees(p) && (project == "" || p == project)
	})
	writeJSON(w, map[string]any{"days": days, "projects": stats})
}

// changeIncident reads the incident again and applies f until the write
// is not in conflict (another replica escalating it, say).
func (s *Server) changeIncident(id string, f func(in *store.OncallIncident) error) (*store.OncallIncident, error) {
	for range 5 {
		in, err := s.store.GetOncallIncident(id)
		if err != nil {
			return nil, err
		}
		if err := f(in); err != nil {
			return nil, err
		}
		err = s.store.PutOncallIncident(in)
		if err == nil {
			return in, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("the incident keeps changing; try again")
}

// addIncidentNote: POST /api/oncall/incidents/{id}/notes {"text"}
// (deployers of the project; resolved incidents too).
func (s *Server) addIncidentNote(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Deployer)
	if !ok {
		return
	}
	var b struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	b.Text = strings.TrimSpace(b.Text)
	if b.Text == "" || len(b.Text) > incidentNoteMax {
		httpErr(w, 422, fmt.Errorf("text: 1 to %d characters", incidentNoteMax))
		return
	}
	by := who(r).Name
	out, err := s.changeIncident(in.ID, func(in *store.OncallIncident) error {
		in.Add(store.OncallNote{Time: time.Now().UTC(), Kind: "note", By: by, Text: b.Text})
		return nil
	})
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	writeJSON(w, out)
}
