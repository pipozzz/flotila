package server

// Inbound alerts: Alertmanager, Grafana or anything that can post JSON
// sends its alerts to a project's endpoint (POST /hooks/alerts/<token>,
// no sign-in: the token is the secret, kept by its hash like a deploy
// hook's). A firing alert opens an on-call incident that pages the
// endpoint's escalation policy (or updates the incident it opened
// before); a resolved one resolves it. Alerts are told apart by the
// endpoint plus the sender's fingerprint or dedup key; the open incident
// of each is claimed with check-and-set (store/inboundalerts.go), so the
// same alert arriving at two replicas opens one incident.
//
// The call is parsed and answered 202 at once; the incidents are opened
// and paged in the background, one call at a time per endpoint on a
// replica, so a slow chat webhook does not make the sender time out.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	alertTokenPrefix  = "fal_"
	inboundBodyMax    = 1 << 20 // bytes per call
	inboundAlertsMax  = 100     // alerts per call; the rest are dropped
	inboundDetailMax  = 2000
	inboundLabelsMax  = 30
	inboundLabelLen   = 200
	inboundSourceName = "inbound alert"
)

var inboundFormats = []string{"alertmanager", "grafana", "generic"}

// inboundLocks serializes the calls of one endpoint on this replica.
var inboundLocks sync.Map // endpoint hash -> *sync.Mutex

// inboundAlert is one alert of any format.
type inboundAlert struct {
	Key         string // fingerprint or dedup key
	Firing      bool
	Title       string
	Severity    string
	Description string
	URL         string
	Runbook     string // the runbook_url annotation (or generic "runbook"), http(s) only
	Labels      map[string]string
}

// amPayload is Alertmanager's webhook (version 4); Grafana's unified
// alerting webhook is the same with a few more fields.
type amPayload struct {
	Status            string            `json:"status"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Alerts            []struct {
		Status       string            `json:"status"`
		Labels       map[string]string `json:"labels"`
		Annotations  map[string]string `json:"annotations"`
		StartsAt     time.Time         `json:"startsAt"`
		GeneratorURL string            `json:"generatorURL"`
		Fingerprint  string            `json:"fingerprint"`
		// Grafana
		DashboardURL string `json:"dashboardURL"`
		PanelURL     string `json:"panelURL"`
		ValueString  string `json:"valueString"`
	} `json:"alerts"`
}

// genericAlert is the generic JSON format.
type genericAlert struct {
	Title       string            `json:"title"`
	Severity    string            `json:"severity"`
	Status      string            `json:"status"` // firing | resolved
	DedupKey    string            `json:"dedup_key"`
	Labels      map[string]string `json:"labels"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	Runbook     string            `json:"runbook"`
}

// labelsKey is a stable key from labels (alerts without a fingerprint).
func labelsKey(l map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(l)) {
		b.WriteString(k + "=" + l[k] + "\x00")
	}
	return store.HookHash(b.String())[:16]
}

func clipInbound(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// parseInbound reads a payload in format; it returns the alerts and how
// many were dropped over the limit.
func parseInbound(format string, body []byte) ([]inboundAlert, int, error) {
	var out []inboundAlert
	switch format {
	case "alertmanager", "grafana":
		var p amPayload
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, 0, fmt.Errorf("not an %s webhook: %w", format, err)
		}
		if p.Alerts == nil {
			return nil, 0, fmt.Errorf("not an %s webhook: no alerts", format)
		}
		for _, a := range p.Alerts {
			ann := a.Annotations
			if ann == nil {
				ann = map[string]string{}
			}
			ia := inboundAlert{
				Key:         a.Fingerprint,
				Firing:      cmp.Or(a.Status, p.Status) != "resolved",
				Title:       cmp.Or(a.Labels["alertname"], p.CommonLabels["alertname"], "alert"),
				Severity:    a.Labels["severity"],
				Description: cmp.Or(ann["summary"], ann["description"], ann["message"], p.CommonAnnotations["summary"]),
				URL:         cmp.Or(a.PanelURL, a.DashboardURL, a.GeneratorURL, p.ExternalURL),
				Runbook:     cmp.Or(ann["runbook_url"], ann["runbook"], p.CommonAnnotations["runbook_url"]),
				Labels:      a.Labels,
			}
			if d := ann["description"]; d != "" && d != ia.Description {
				ia.Description = strings.TrimSpace(ia.Description + "\n" + d)
			}
			if a.ValueString != "" {
				ia.Description = strings.TrimSpace(ia.Description + "\nvalues: " + a.ValueString)
			}
			if ia.Key == "" {
				ia.Key = labelsKey(a.Labels)
			}
			out = append(out, ia)
		}
	case "generic":
		var list []genericAlert
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			if err := json.Unmarshal(body, &list); err != nil {
				return nil, 0, fmt.Errorf("not generic alerts: %w", err)
			}
		} else {
			var g genericAlert
			if err := json.Unmarshal(body, &g); err != nil {
				return nil, 0, fmt.Errorf("not a generic alert: %w", err)
			}
			list = []genericAlert{g}
		}
		for i, g := range list {
			if g.Status != "" && g.Status != "firing" && g.Status != "resolved" {
				return nil, 0, fmt.Errorf("alert %d: status: firing or resolved", i+1)
			}
			if g.Title == "" && g.DedupKey == "" {
				return nil, 0, fmt.Errorf("alert %d: title or dedup_key is required", i+1)
			}
			out = append(out, inboundAlert{Key: cmp.Or(g.DedupKey, "title:"+g.Title), Firing: g.Status != "resolved",
				Title: cmp.Or(g.Title, g.DedupKey), Severity: g.Severity, Description: g.Description, URL: g.URL, Runbook: g.Runbook, Labels: g.Labels})
		}
	default:
		return nil, 0, fmt.Errorf("format %q", format)
	}
	dropped := 0
	if len(out) > inboundAlertsMax {
		dropped, out = len(out)-inboundAlertsMax, out[:inboundAlertsMax]
	}
	for i := range out {
		a := &out[i]
		a.Key, a.Title, a.Severity, a.URL = clipInbound(a.Key, 200), clipInbound(a.Title, 200), clipInbound(a.Severity, 40), clipInbound(a.URL, 1000)
		a.Description = clipInbound(a.Description, inboundDetailMax)
		a.Runbook = safeRunbookURL(a.Runbook) // shown as a link: http(s) only
		if u := strings.ToLower(a.URL); !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			a.URL = "" // shown as a link: no javascript: or data:
		}
		if len(a.Labels) > 0 {
			l := map[string]string{}
			for _, k := range slices.Sorted(maps.Keys(a.Labels)) {
				if len(l) == inboundLabelsMax {
					break
				}
				l[clipInbound(k, 100)] = clipInbound(a.Labels[k], inboundLabelLen)
			}
			a.Labels = l
		}
	}
	return out, dropped, nil
}

// detail is the incident's text for an alert.
func (a inboundAlert) detail(endpoint string) string {
	var b strings.Builder
	if a.Description != "" {
		b.WriteString(a.Description + "\n")
	}
	if a.Severity != "" {
		b.WriteString("severity: " + a.Severity + "\n")
	}
	var ls []string
	for _, k := range slices.Sorted(maps.Keys(a.Labels)) {
		if k != "alertname" && k != "severity" {
			ls = append(ls, k+"="+a.Labels[k])
		}
	}
	if len(ls) > 0 {
		b.WriteString("labels: " + strings.Join(ls, ", ") + "\n")
	}
	if a.URL != "" {
		b.WriteString(a.URL + "\n")
	}
	b.WriteString("from " + endpoint)
	return clipInbound(b.String(), inboundDetailMax+1000)
}

// callAlertEndpoint: POST /hooks/alerts/{token}, no sign-in.
func (s *Server) callAlertEndpoint(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !strings.HasPrefix(token, alertTokenPrefix) || len(token) > 80 {
		httpErr(w, 404, errors.New("no such alert endpoint"))
		return
	}
	if err := s.writable(); err != nil { // the sender retries
		w.Header().Set("Retry-After", "30")
		httpErr(w, 503, err)
		return
	}
	e, err := s.store.AlertEndpointByToken(token)
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	if e == nil {
		httpErr(w, 404, errors.New("no such alert endpoint"))
		return
	}
	now := time.Now().UTC()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, inboundBodyMax))
	if err != nil {
		s.recordInbound(e, token, store.InboundPayload{Time: now, Error: "body over 1 MiB"}, 413)
		httpErr(w, 413, fmt.Errorf("body: at most %d bytes", inboundBodyMax))
		return
	}
	alerts, dropped, err := parseInbound(e.Format, body)
	p := store.InboundPayload{Time: now, Alerts: len(alerts), Dropped: dropped, Body: string(body)}
	if err != nil {
		p.Error = err.Error()
		s.recordInbound(e, token, p, 400)
		httpErr(w, 400, err)
		return
	}
	for _, a := range alerts {
		if a.Firing {
			p.Firing++
		} else {
			p.Resolved++
		}
	}
	if dropped > 0 {
		p.Error = fmt.Sprintf("%d alerts over the limit of %d per call were dropped", dropped, inboundAlertsMax)
	}
	answer := map[string]any{"alerts": len(alerts), "firing": p.Firing, "resolved": p.Resolved, "dropped": dropped}
	go func() {
		mu := inboundLock(e)
		mu.Lock()
		defer mu.Unlock()
		s.processInbound(e, alerts, &p, time.Now().UTC())
		s.store.AddInboundPayload(token, p, http.StatusAccepted)
	}()
	writeJSONCode(w, http.StatusAccepted, answer)
}

func writeJSONCode(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// inboundLock serializes the calls of an endpoint on this replica.
func inboundLock(e *store.AlertEndpoint) *sync.Mutex {
	mu, _ := inboundLocks.LoadOrStore(e.Hash, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// recordInbound keeps a call in the endpoint's last payloads.
func (s *Server) recordInbound(e *store.AlertEndpoint, token string, p store.InboundPayload, status int) {
	mu := inboundLock(e)
	mu.Lock()
	defer mu.Unlock()
	s.store.AddInboundPayload(token, p, status)
}

// processInbound opens, updates and resolves the incidents of a call's
// alerts and counts what it did in p.
func (s *Server) processInbound(e *store.AlertEndpoint, alerts []inboundAlert, p *store.InboundPayload, now time.Time) {
	var errs []string
	for _, a := range alerts {
		var what string
		var err error
		if a.Firing {
			what, err = s.inboundFiring(e, a, now)
		} else {
			what, err = s.inboundResolved(e, a, now)
		}
		switch what {
		case "opened":
			p.Opened++
		case "updated":
			p.Updated++
		case "closed":
			p.Closed++
		}
		if err != nil {
			slog.Warn("inbound alert", "endpoint", e.ID, "alert", a.Key, "err", err)
			errs = append(errs, a.Title+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		p.Error = strings.TrimPrefix(p.Error+"; "+strings.Join(errs, "; "), "; ")
	}
}

// inboundFiring opens the alert's incident, or updates the one it has
// open: "opened" | "updated" | "".
func (s *Server) inboundFiring(e *store.AlertEndpoint, a inboundAlert, now time.Time) (string, error) {
	detail := a.detail(e.ID)
	for range 3 {
		cur, idx, err := s.store.InboundOpen(e, a.Key)
		if err != nil {
			return "", err
		}
		if cur != "" {
			in, err := s.store.GetOncallIncident(cur)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return "", err
			}
			if err == nil && in.Open() {
				if in.Detail == detail && in.Severity == a.Severity {
					return "", nil // repeated notification
				}
				in.Detail, in.Severity, in.URL, in.Labels = detail, a.Severity, a.URL, a.Labels
				text := "updated by " + e.ID
				if a.Severity != "" {
					text += " (severity " + a.Severity + ")"
				}
				in.Add(store.OncallNote{Time: now, Kind: "update", By: e.ID, Text: text + ": " + firstLine(detail)})
				if err := s.store.PutOncallIncident(in); err != nil {
					continue // changed meanwhile: read again
				}
				return "updated", nil
			}
			// Resolved by hand (or gone): this firing is a new incident.
			if err := s.store.ReleaseInbound(e, a.Key, idx); err != nil {
				continue
			}
			continue
		}
		in := &store.OncallIncident{ID: e.Project + app.Sep + "inc-" + randomHex(4), Project: e.Project, Policy: e.Policy,
			AlertKey: "inbound:" + e.ID + ":" + a.Key, Event: "inbound_alert", Name: a.Title, Detail: detail,
			Source: e.ID, Severity: a.Severity, URL: a.URL, Runbook: a.Runbook, Labels: a.Labels, Started: now, Token: randomHex(16)}
		ok, err := s.store.ClaimInbound(e, a.Key, in.ID)
		if err != nil {
			return "", err
		}
		if !ok {
			continue // another replica opened it: update that one
		}
		in.Add(store.OncallNote{Time: now, Kind: "opened", By: e.ID, Text: "opened by " + e.ID})
		if pol, err := s.store.GetPolicy(e.Policy); err != nil {
			in.Note(now, fmt.Sprintf("policy %s: %v; nobody paged", e.Policy, err))
		} else {
			s.pageLevel(in, pol, now)
		}
		if err := s.store.PutOncallIncident(in); err != nil {
			s.store.ReleaseInbound(e, a.Key, 0)
			return "", err
		}
		s.emit(store.Event{Time: now, Type: "incident_opened", Project: in.Project, Name: in.ID,
			Detail: fmt.Sprintf("%s %s: %s", inboundSourceName, e.ID, a.Title)})
		return "opened", nil
	}
	return "", errors.New("the incident kept changing; try again")
}

// inboundResolved resolves the alert's open incident: "closed" | "".
func (s *Server) inboundResolved(e *store.AlertEndpoint, a inboundAlert, now time.Time) (string, error) {
	cur, idx, err := s.store.InboundOpen(e, a.Key)
	if err != nil || cur == "" {
		return "", err
	}
	what := ""
	in, err := s.store.GetOncallIncident(cur)
	if err == nil && in.Open() {
		if err := s.closeIncident(in, "resolved at "+e.ID, "", a.detail(e.ID), now); err != nil {
			return "", err
		}
		what = "closed"
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	s.store.ReleaseInbound(e, a.Key, idx)
	return what, nil
}

// alertURL is where an endpoint is called: flotila's public URL if
// set, else the path alone.
func (s *Server) alertURL(token string) string {
	return s.ackBase() + "/hooks/alerts/" + token
}

// listAlertEndpoints: GET /api/oncall/inbound (the projects the caller
// sees).
func (s *Server) listAlertEndpoints(w http.ResponseWriter, r *http.Request) {
	es, err := s.store.AlertEndpoints("")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.AlertEndpoint{}
	for _, e := range es {
		if who(r).sees(e.Project) {
			out = append(out, e)
		}
	}
	writeJSON(w, out)
}

// putAlertEndpoint: PUT /api/oncall/inbound/{id} {"format", "policy"}
// creates an endpoint (the answer has its token and URL, shown once) or
// changes its format and policy (the token stays).
func (s *Server) putAlertEndpoint(w http.ResponseWriter, r *http.Request) {
	id, project, name, ok := s.oncallID(w, r, "endpoint", auth.Admin)
	if !ok {
		return
	}
	var b struct {
		Format string `json:"format"`
		Policy string `json:"policy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 422, fmt.Errorf("project %q: %w", project, err))
		return
	}
	if b.Format == "" {
		b.Format = "alertmanager"
	}
	if !slices.Contains(inboundFormats, b.Format) {
		httpErr(w, 422, errors.New("format: alertmanager, grafana or generic"))
		return
	}
	if !strings.Contains(b.Policy, app.Sep) {
		b.Policy = project + app.Sep + b.Policy // a policy's name in the project
	}
	if p, err := s.store.GetPolicy(b.Policy); err != nil || p.Project != project {
		httpErr(w, 422, fmt.Errorf("policy %q: an escalation policy of project %s", b.Policy, project))
		return
	}
	es, err := s.store.AlertEndpoints(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, e := range es {
		if e.ID == id {
			e.Format, e.Policy = b.Format, b.Policy
			if err := s.store.PutAlertEndpoint(e); err != nil {
				httpErr(w, 500, err)
				return
			}
			writeJSON(w, map[string]any{"endpoint": e})
			return
		}
	}
	if len(es) >= store.InboundEndpointsMax {
		httpErr(w, 422, fmt.Errorf("a project takes at most %d alert endpoints", store.InboundEndpointsMax))
		return
	}
	token := alertTokenPrefix + randomHex(20)
	e := &store.AlertEndpoint{Hash: store.HookHash(token), ID: id, Project: project, Name: name, Format: b.Format, Policy: b.Policy,
		Created: time.Now().UTC(), By: who(r).Name}
	if err := s.store.PutAlertEndpoint(e); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, "alert endpoint "+id)
	writeJSONCode(w, http.StatusCreated, map[string]any{"endpoint": e, "token": token, "url": s.alertURL(token)})
}

// deleteAlertEndpoint: DELETE /api/oncall/inbound/{id}. Its open
// incidents stay (resolve them by hand).
func (s *Server) deleteAlertEndpoint(w http.ResponseWriter, r *http.Request) {
	id, _, _, ok := s.oncallID(w, r, "endpoint", auth.Admin)
	if !ok {
		return
	}
	e, err := s.store.AlertEndpoint(id)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteAlertEndpoint(e); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
