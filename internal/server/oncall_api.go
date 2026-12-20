package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// The on-call API: schedules and escalation policies per project
// (<project>--<name>; project admins write them, deployers add
// overrides), incidents (deployers acknowledge and resolve), contact
// methods per user, and the public acknowledge page /ack/{token}.

// oncallID splits and checks <project>--<name>, the project's role
// against want.
func (s *Server) oncallID(w http.ResponseWriter, r *http.Request, what string, want auth.Role) (id, project, name string, ok bool) {
	id = r.PathValue("id")
	project, name, found := strings.Cut(id, app.Sep)
	if !found {
		httpErr(w, 422, fmt.Errorf("%s ID: <project>--<name>", what))
		return "", "", "", false
	}
	for _, p := range [][2]string{{"project", project}, {what, name}} {
		if err := app.ValidSegment(p[0], p[1]); err != nil {
			httpErr(w, 422, err)
			return "", "", "", false
		}
	}
	u := who(r)
	if !u.sees(project) {
		httpErr(w, 403, errors.New("not in your projects"))
		return "", "", "", false
	}
	if !u.roleIn(project).Allows(want) {
		httpErr(w, 403, fmt.Errorf("needs the %s role in project %s", want, project))
		return "", "", "", false
	}
	return id, project, name, true
}

func (s *Server) userExists(name string) bool {
	_, err := s.store.GetUser(name)
	return err == nil
}

// scheduleView is a schedule with who is on call now and until when.
type scheduleView struct {
	*store.Schedule
	OnCall *shift   `json:"on_call,omitempty"`
	Shifts []shift  `json:"shifts,omitempty"`
	UsedBy []string `json:"used_by,omitempty"` // policies
}

func (s *Server) viewSchedule(sc *store.Schedule, now time.Time, days int) scheduleView {
	v := scheduleView{Schedule: sc}
	// The current shift, looked up to a week ahead for its end.
	if sh := shifts(sc, now, now.Add(7*24*time.Hour)); len(sh) > 0 && sh[0].User != "" {
		v.OnCall = &sh[0]
	}
	if days > 0 {
		v.Shifts = shifts(sc, now, now.Add(time.Duration(days)*24*time.Hour))
	}
	if ps, err := s.store.ListPolicies(); err == nil {
		for _, p := range ps {
			if policyUses(p, "schedule", sc.ID) {
				v.UsedBy = append(v.UsedBy, p.ID)
			}
		}
	}
	return v
}

func policyUses(p *store.EscalationPolicy, typ, name string) bool {
	for _, l := range p.Levels {
		if slices.Contains(l.Targets, store.PageTarget{Type: typ, Name: name}) {
			return true
		}
	}
	return false
}

func (s *Server) listSchedules(w http.ResponseWriter, r *http.Request) {
	scs, err := s.store.ListSchedules()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	out := []scheduleView{}
	for _, sc := range scs {
		if who(r).sees(sc.Project) {
			out = append(out, s.viewSchedule(sc, now, 0))
		}
	}
	writeJSON(w, out)
}

// getSchedule: ?days= (default 14, at most 31) of shifts from now.
func (s *Server) getSchedule(w http.ResponseWriter, r *http.Request) {
	id, _, _, ok := s.oncallID(w, r, "schedule", auth.Viewer)
	if !ok {
		return
	}
	sc, err := s.store.GetSchedule(id)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	days := 14
	if d, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && d >= 1 {
		days = min(d, shiftsMaxDays)
	}
	writeJSON(w, s.viewSchedule(sc, time.Now().UTC(), days))
}

func (s *Server) putSchedule(w http.ResponseWriter, r *http.Request) {
	id, project, name, ok := s.oncallID(w, r, "schedule", auth.Admin)
	if !ok {
		return
	}
	var sc store.Schedule
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&sc); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 422, fmt.Errorf("project %q: %w", project, err))
		return
	}
	sc.ID, sc.Project, sc.Name = id, project, name
	if err := validSchedule(&sc, s.userExists, time.Now().UTC()); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutSchedule(&sc); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewSchedule(&sc, time.Now().UTC(), 0))
}

// putOverrides: PUT /api/oncall/schedules/{id}/overrides {"overrides"}
// replaces the schedule's overrides (deployers: swapping shifts).
func (s *Server) putOverrides(w http.ResponseWriter, r *http.Request) {
	id, _, _, ok := s.oncallID(w, r, "schedule", auth.Deployer)
	if !ok {
		return
	}
	var body struct {
		Overrides []store.Override `json:"overrides"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	sc, err := s.store.GetSchedule(id)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	old := sc.Overrides
	sc.Overrides = body.Overrides
	for i := range sc.Overrides {
		o := &sc.Overrides[i]
		if i := slices.IndexFunc(old, func(p store.Override) bool { return p.User == o.User && p.From.Equal(o.From) && p.Until.Equal(o.Until) }); i >= 0 {
			o.By = old[i].By
		} else {
			o.By = who(r).Name
		}
	}
	if err := validSchedule(sc, s.userExists, time.Now().UTC()); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutSchedule(sc); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewSchedule(sc, time.Now().UTC(), 0))
}

func (s *Server) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, _, _, ok := s.oncallID(w, r, "schedule", auth.Admin)
	if !ok {
		return
	}
	ps, err := s.store.ListPolicies()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, p := range ps {
		if policyUses(p, "schedule", id) {
			httpErr(w, 409, fmt.Errorf("escalation policy %s pages this schedule", p.ID))
			return
		}
	}
	if err := s.store.DeleteSchedule(id); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// policyView is a policy with the alert rules that use it.
type policyView struct {
	*store.EscalationPolicy
	Rules     []string `json:"rules,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"` // inbound alert endpoints
}

func (s *Server) viewPolicy(p *store.EscalationPolicy) policyView {
	v := policyView{EscalationPolicy: p}
	if rs, err := s.alertRules(); err == nil {
		for _, r := range rs {
			if r.Escalation == p.ID {
				v.Rules = append(v.Rules, r.Name)
			}
		}
	}
	if es, err := s.store.AlertEndpoints(p.Project); err == nil {
		for _, e := range es {
			if e.Policy == p.ID {
				v.Endpoints = append(v.Endpoints, e.ID)
			}
		}
	}
	return v
}

func (s *Server) listPolicies(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListPolicies()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []policyView{}
	for _, p := range ps {
		if who(r).sees(p.Project) {
			out = append(out, s.viewPolicy(p))
		}
	}
	writeJSON(w, out)
}

func (s *Server) putPolicy(w http.ResponseWriter, r *http.Request) {
	id, project, name, ok := s.oncallID(w, r, "policy", auth.Admin)
	if !ok {
		return
	}
	var p store.EscalationPolicy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 422, fmt.Errorf("project %q: %w", project, err))
		return
	}
	p.ID, p.Project, p.Name = id, project, name
	if err := s.validPolicy(&p); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutPolicy(&p); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewPolicy(&p))
}

func (s *Server) deletePolicy(w http.ResponseWriter, r *http.Request) {
	id, project, _, ok := s.oncallID(w, r, "policy", auth.Admin)
	if !ok {
		return
	}
	v := s.viewPolicy(&store.EscalationPolicy{ID: id, Project: project})
	if len(v.Rules) > 0 {
		httpErr(w, 409, fmt.Errorf("alert rule %s escalates with this policy", v.Rules[0]))
		return
	}
	if len(v.Endpoints) > 0 {
		httpErr(w, 409, fmt.Errorf("alert endpoint %s pages this policy", v.Endpoints[0]))
		return
	}
	if err := s.store.DeletePolicy(id); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listIncidents: open ones, and with ?all=true the resolved ones too.
func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	all := r.URL.Query().Get("all") == "true"
	out := []*store.OncallIncident{}
	for _, in := range ins {
		if who(r).sees(in.Project) && (all || in.Open()) {
			out = append(out, in)
		}
	}
	writeJSON(w, out)
}

func (s *Server) loadIncident(w http.ResponseWriter, r *http.Request, want auth.Role) (*store.OncallIncident, bool) {
	id, _, _, ok := s.oncallID(w, r, "incident", want)
	if !ok {
		return nil, false
	}
	in, err := s.store.GetOncallIncident(id)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return in, true
}

func (s *Server) getIncident(w http.ResponseWriter, r *http.Request) {
	if in, ok := s.loadIncident(w, r, auth.Viewer); ok {
		writeJSON(w, in)
	}
}

// incidentAction: POST /api/oncall/incidents/{id}/ack|resolve.
func (s *Server) incidentAction(w http.ResponseWriter, r *http.Request) {
	in, ok := s.loadIncident(w, r, auth.Deployer)
	if !ok {
		return
	}
	now := time.Now().UTC()
	var err error
	if strings.HasSuffix(r.URL.Path, "/ack") {
		err = s.ackIncident(in, who(r).Name, now)
	} else if !in.Open() {
		err = errors.New("the incident is resolved")
	} else {
		err = s.closeIncident(in, "by "+who(r).Name, in.Detail, now)
	}
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	writeJSON(w, in)
}

// incidentByToken finds the incident an acknowledge link names.
func (s *Server) incidentByToken(token string) *store.OncallIncident {
	if len(token) != 32 {
		return nil
	}
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		return nil
	}
	for _, in := range ins {
		if in.Token != "" && in.Token == token {
			return in
		}
	}
	return nil
}

// ackPage: GET shows the incident with a button (link previews in chat
// apps fetch GETs, so only the POST acknowledges); POST acknowledges.
func (s *Server) ackPage(w http.ResponseWriter, r *http.Request) {
	in := s.incidentByToken(r.PathValue("token"))
	page := func(code int, msg string, button bool) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(code)
		form := ""
		if button {
			form = `<form method="post"><button type="submit">Acknowledge</button></form>`
		}
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>flotila incident</title>
<style>body{font:15px system-ui,sans-serif;max-width:34rem;margin:3rem auto;padding:0 1rem;color:#111}pre{white-space:pre-wrap;background:#f4f4f5;padding:.75rem;border-radius:8px}button{font:inherit;padding:.6rem 1.2rem;border-radius:8px;border:0;background:#111;color:#fff;cursor:pointer}</style>
<h1>flotila incident</h1>%s%s`, msg, form)
	}
	if in == nil {
		page(404, "<p>This link is not valid (any more).</p>", false)
		return
	}
	summary := fmt.Sprintf("<p><b>%s</b>%s</p><pre>%s</pre>", html.EscapeString(strings.ReplaceAll(in.Event, "_", " ")),
		html.EscapeString(strings.TrimPrefix(" "+strings.ReplaceAll(in.Name, app.Sep, "/"), " ")), html.EscapeString(in.Detail))
	switch {
	case !in.Open():
		page(200, summary+"<p>Resolved.</p>", false)
	case !in.Acked.IsZero():
		page(200, summary+"<p>Acknowledged by "+html.EscapeString(in.AckedBy)+".</p>", false)
	case r.Method == http.MethodPost && s.writable() != nil:
		page(503, summary+"<p>flotila is read-only right now (an upgrade): try again in a minute.</p>", true)
	case r.Method == http.MethodPost:
		if err := s.ackIncident(in, "ack link", time.Now().UTC()); err != nil {
			page(409, summary+"<p>"+html.EscapeString(err.Error())+"</p>", false)
			return
		}
		page(200, summary+"<p>Acknowledged. Escalation stopped.</p>", false)
	default:
		page(200, summary, true)
	}
}

// Contacts: the caller's own (GET/PUT /api/me/contacts) or a user's
// (admins, /api/users/{name}/contacts).
func (s *Server) contactsUser(r *http.Request) string {
	if n := r.PathValue("name"); n != "" {
		return n
	}
	return who(r).Name
}

func (s *Server) getContacts(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.Contacts(s.contactsUser(r))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []map[string]any{}
	for _, c := range cs {
		v := map[string]any{"kind": c.Kind}
		switch c.Kind {
		case "email":
			v["to"], v["via"] = c.To, c.Via
		case "telegram":
			v["chat"] = c.Chat
		case "ntfy":
			v["url"], v["topic"] = c.URL, c.Topic
		default: // slack, discord, teams, webhook: the URL is the secret
			v["url_set"] = c.URL != ""
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

var telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func (s *Server) putContacts(w http.ResponseWriter, r *http.Request) {
	user := s.contactsUser(r)
	if !s.userExists(user) {
		httpErr(w, 404, fmt.Errorf("no user %q", user))
		return
	}
	var cs []store.Contact
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&cs); err != nil {
		httpErr(w, 400, err)
		return
	}
	if len(cs) > 5 {
		httpErr(w, 422, errors.New("at most 5 contact methods"))
		return
	}
	old, _ := s.store.Contacts(user)
	for i := range cs {
		c := &cs[i]
		at := fmt.Sprintf("contact %d", i+1)
		// An omitted URL or token keeps the stored one of the same kind.
		if i < len(old) && old[i].Kind == c.Kind {
			if c.URL == "" {
				c.URL = old[i].URL
			}
			if c.Token == "" {
				c.Token = old[i].Token
			}
		}
		switch c.Kind {
		case "slack", "discord", "teams", "webhook", "ntfy":
			u, err := url.Parse(c.URL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				httpErr(w, 422, fmt.Errorf("%s: url: an http(s) URL", at))
				return
			}
			if c.Kind == "ntfy" && c.Topic == "" {
				httpErr(w, 422, fmt.Errorf("%s: ntfy needs a topic", at))
				return
			}
		case "telegram":
			if !telegramToken.MatchString(c.Token) || c.Chat == "" {
				httpErr(w, 422, fmt.Errorf("%s: telegram needs token and chat", at))
				return
			}
		case "email":
			if len(c.To) != 1 {
				httpErr(w, 422, fmt.Errorf("%s: to: one email address", at))
				return
			}
			if a, err := mail.ParseAddress(c.To[0]); err != nil || a.Name != "" {
				httpErr(w, 422, fmt.Errorf("%s: to: an email address", at))
				return
			}
			if via, err := s.store.GetChannel(c.Via); err != nil || via.Kind != "email" {
				httpErr(w, 422, fmt.Errorf("%s: via: an email channel whose SMTP server sends it", at))
				return
			}
		default:
			httpErr(w, 422, fmt.Errorf("%s: kind: email, slack, discord, teams, telegram, ntfy or webhook", at))
			return
		}
	}
	if err := s.store.PutContacts(user, cs); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.getContacts(w, r)
}

// testContacts sends a test message to the caller's (or a user's)
// contact methods.
func (s *Server) testContacts(w http.ResponseWriter, r *http.Request) {
	user := s.contactsUser(r)
	in := &store.OncallIncident{ID: "test"}
	s.send(in, store.PageTarget{Type: "user", Name: user}, event{Event: "test", Detail: "A test page for " + user + " from flotila on-call.", Time: time.Now().UTC()}, time.Now().UTC())
	errs := []string{}
	for _, n := range in.Log {
		errs = append(errs, n.Text)
	}
	writeJSON(w, map[string]any{"errors": errs})
}

func (s *Server) getOncallSettings(w http.ResponseWriter, _ *http.Request) {
	st, err := s.store.OncallSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"public_url": st.PublicURL, "ack_base": s.ackBase()})
}

func (s *Server) putOncallSettings(w http.ResponseWriter, r *http.Request) {
	var st store.OncallSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&st); err != nil {
		httpErr(w, 400, err)
		return
	}
	st.PublicURL = strings.TrimRight(st.PublicURL, "/")
	if st.PublicURL != "" {
		u, err := url.Parse(st.PublicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
			httpErr(w, 422, errors.New("public_url: the http(s) URL flotila is reached at"))
			return
		}
	}
	if err := s.store.PutOncallSettings(&st); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.getOncallSettings(w, r)
}
