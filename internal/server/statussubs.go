package server

// Status page subscribers and scheduled maintenance.
//
// Visitors subscribe by email on the page (double opt-in: nothing but the
// confirmation is sent until they follow its link); deployers add webhooks
// (signed like outgoing webhooks) or emails in the UI. Incidents, component
// status changes and maintenance windows queue a message in the page's
// outbox; one loop under a lease sends each message to every confirmed
// subscriber and announces maintenance windows when they are scheduled,
// start and end. Checks of components in maintenance do not run.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

const (
	statusSubsEvery     = 20 * time.Second
	statusSubsLeaseFor  = 2 * time.Minute
	maintenanceMax      = 20
	maintenanceLongest  = 30 * 24 * time.Hour
	subscribePerHour    = 30 // new email subscriptions per page and hour (per replica)
	confirmResendAfter  = 10 * time.Minute
	statusWebhookTimout = 10 * time.Second
)

// subscribeLimit counts recent email subscriptions per page.
var subscribeLimit = struct {
	sync.Mutex
	at map[string][]time.Time
}{at: map[string][]time.Time{}}

func allowSubscribe(page string, now time.Time) bool {
	subscribeLimit.Lock()
	defer subscribeLimit.Unlock()
	ts := slices.DeleteFunc(subscribeLimit.at[page], func(t time.Time) bool { return now.Sub(t) > time.Hour })
	if len(ts) >= subscribePerHour {
		subscribeLimit.at[page] = ts
		return false
	}
	subscribeLimit.at[page] = append(ts, now)
	return true
}

// ---- the page's settings ----

// validSubscriptions checks a page's subscription settings (PUT).
func (s *Server) validSubscriptions(p *store.StatusPage) error {
	sub := p.Subscriptions
	if sub == nil || !sub.Email {
		return nil
	}
	c, err := s.store.GetChannel(sub.Via)
	if err != nil || c.Kind != "email" {
		return fmt.Errorf("subscriptions.via: %q is not an email notification channel (its SMTP settings send the messages)", sub.Via)
	}
	return nil
}

// ---- subscribers (deployers) ----

type subscriberView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Email     string    `json:"email,omitempty"`
	URL       string    `json:"url,omitempty"`
	Confirmed bool      `json:"confirmed"`
	Created   time.Time `json:"created"`
	By        string    `json:"by,omitempty"`
}

func viewSubscriber(sub *store.StatusSubscriber) subscriberView {
	return subscriberView{ID: sub.ID, Kind: sub.Kind, Email: sub.Email, URL: sub.URL, Confirmed: sub.Confirmed, Created: sub.Created, By: sub.By}
}

// listStatusSubscribers: GET /api/status-pages/{name}/subscribers.
func (s *Server) listStatusSubscribers(w http.ResponseWriter, r *http.Request) {
	p := s.loadStatusPage(w, r)
	if p == nil {
		return
	}
	subs, err := s.store.StatusSubscribers(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []subscriberView{}
	for _, sub := range subs {
		out = append(out, viewSubscriber(sub))
	}
	writeJSON(w, out)
}

// addStatusSubscriber: POST /api/status-pages/{name}/subscribers
// {"email"} (sent a confirmation) or {"webhook": url} (active at once;
// its signing secret is in the answer, once).
func (s *Server) addStatusSubscriber(w http.ResponseWriter, r *http.Request) {
	p := s.loadStatusPage(w, r)
	if p == nil {
		return
	}
	var b struct {
		Email   string `json:"email"`
		Webhook string `json:"webhook"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	switch {
	case (b.Email == "") == (b.Webhook == ""):
		httpErr(w, 422, errors.New("give email or webhook"))
	case b.Webhook != "":
		u, err := url.Parse(b.Webhook)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			httpErr(w, 422, errors.New("webhook: an http(s) URL"))
			return
		}
		if err := optIn(outWebhooks).CheckURL(b.Webhook); err != nil {
			httpErr(w, 422, fmt.Errorf("webhook: %w", err))
			return
		}
		sub := &store.StatusSubscriber{ID: randomHexID(), Kind: "webhook", URL: u.String(), Secret: randomHex(24), Confirmed: true, Created: now, By: who(r).Name}
		if err := s.saveSubscriber(p, sub); err != nil {
			httpErr(w, 422, err)
			return
		}
		addAuditNote(r, "webhook subscriber "+u.Host)
		writeJSON(w, map[string]any{"subscriber": viewSubscriber(sub), "secret": sub.Secret})
	default:
		sub, code, err := s.subscribeEmail(p, b.Email, s.pageBase(p), who(r).Name, now)
		if err != nil {
			httpErr(w, code, err)
			return
		}
		writeJSON(w, map[string]any{"subscriber": viewSubscriber(sub)})
	}
}

// deleteStatusSubscriber: DELETE /api/status-pages/{name}/subscribers/{id}.
func (s *Server) deleteStatusSubscriber(w http.ResponseWriter, r *http.Request) {
	p := s.loadStatusPage(w, r)
	if p == nil {
		return
	}
	if err := s.store.DeleteStatusSubscriber(p.Name, r.PathValue("id")); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func randomHexID() string { return randomHex(6) }

// saveSubscriber checks the page's limit and an address or URL given
// twice before writing.
func (s *Server) saveSubscriber(p *store.StatusPage, sub *store.StatusSubscriber) error {
	subs, err := s.store.StatusSubscribers(p.Name)
	if err != nil {
		return err
	}
	if len(subs) >= store.StatusSubsMax {
		return fmt.Errorf("the page has %d subscribers, the most it takes", store.StatusSubsMax)
	}
	for _, o := range subs {
		if sub.Kind == "webhook" && o.URL == sub.URL {
			return errors.New("that webhook is subscribed already")
		}
	}
	return s.store.PutStatusSubscriber(p.Name, sub)
}

// subscribeEmail adds (or, for a pending address, re-sends) an email
// subscription and sends its confirmation link.
func (s *Server) subscribeEmail(p *store.StatusPage, addr, base, by string, now time.Time) (*store.StatusSubscriber, int, error) {
	if p.Subscriptions == nil || !p.Subscriptions.Email {
		return nil, 404, errors.New("this page takes no subscriptions")
	}
	a, err := mail.ParseAddress(strings.TrimSpace(addr))
	if err != nil || a.Address != strings.TrimSpace(addr) || len(a.Address) > 254 {
		return nil, 422, errors.New("email: an email address")
	}
	if base == "" {
		return nil, 422, errors.New("the page has no address for the links in the email: give it a domain, or set FLOTILA_PUBLIC_URL (or On-call → Acknowledge links)")
	}
	email := strings.ToLower(a.Address)
	subs, err := s.store.StatusSubscribers(p.Name)
	if err != nil {
		return nil, 500, err
	}
	for _, o := range subs {
		if o.Kind != "email" || o.Email != email {
			continue
		}
		if o.Confirmed {
			return o, 200, nil // nothing to do (and nothing to tell a stranger)
		}
		if now.Sub(o.Created) < confirmResendAfter {
			return o, 200, nil
		}
		s.store.DeleteStatusSubscriber(p.Name, o.ID)
	}
	if by == "" && !allowSubscribe(p.Name, now) {
		return nil, 429, errors.New("too many subscriptions to this page just now; try again later")
	}
	sub := &store.StatusSubscriber{ID: randomHexID(), Kind: "email", Email: email, Token: randomHex(24), Base: base, Created: now, By: by}
	if err := s.saveSubscriber(p, sub); err != nil {
		return nil, 422, err
	}
	text := fmt.Sprintf("Someone (hopefully you) asked to get updates of the status page %q at this address.\n\nConfirm: %s/confirm/%s\n\nIf it was not you, ignore this message: nothing else is sent until the link is followed.\n",
		p.Title, base, sub.Token)
	if err := s.statusMail(p, sub, "Confirm your subscription", text, false); err != nil {
		slog.Warn("status page: confirmation", "page", p.Name, "err", err)
		s.store.DeleteStatusSubscriber(p.Name, sub.ID)
		return nil, 502, errors.New("the confirmation could not be sent; try again later")
	}
	return sub, 200, nil
}

// pageBase: the page's public URL (its domain, else flotila's public URL),
// for the links in emails; never the request's Host, which a visitor
// chooses.
func (s *Server) pageBase(p *store.StatusPage) string {
	if p.Domain != "" {
		return "https://" + p.Domain
	}
	if b := s.ackBase(); b != "" {
		return b + "/status/" + p.Name
	}
	return ""
}

// ---- messages ----

// statusMail sends one message to one email subscriber through the
// page's email channel, with an unsubscribe link (not on confirmations).
func (s *Server) statusMail(p *store.StatusPage, sub *store.StatusSubscriber, subject, text string, unsub bool) error {
	if p.Subscriptions == nil || p.Subscriptions.Via == "" {
		return errors.New("the page has no email channel")
	}
	c, err := s.store.GetChannel(p.Subscriptions.Via)
	if err != nil || c.Kind != "email" {
		return fmt.Errorf("email channel %q: not found", p.Subscriptions.Via)
	}
	ch := *c
	ch.To = []string{sub.Email}
	var b strings.Builder
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", c.From)
	hdr("To", sub.Email)
	hdr("Subject", mime.QEncoding.Encode("utf-8", "["+p.Title+"] "+subject))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", fmt.Sprintf("<%d.%s@flotila>", time.Now().UnixNano(), sub.ID))
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", "text/plain; charset=utf-8")
	hdr("Content-Transfer-Encoding", "8bit")
	hdr("Auto-Submitted", "auto-generated")
	body := text
	if unsub {
		link := sub.Base + "/unsubscribe/" + sub.Token
		hdr("List-Unsubscribe", "<"+link+">")
		hdr("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
		body += "\n--\nStatus page: " + sub.Base + "\nUnsubscribe: " + link + "\n"
	}
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	return sendMailBytes(&ch, []byte(b.String()))
}

// statusHook posts a message to a webhook subscriber (signed with its
// secret, X-Flotila-Signature as for outgoing webhooks).
func statusHook(ctx context.Context, p *store.StatusPage, sub *store.StatusSubscriber, m *store.StatusMessage) error {
	body, _ := json.Marshal(map[string]any{"page": p.Name, "title": p.Title, "type": m.Type, "subject": m.Subject, "text": m.Text,
		"time": m.Time, "incident": m.Incident, "component": m.Component, "status": m.Status})
	ctx, cancel := context.WithTimeout(ctx, statusWebhookTimout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webhookSignatureHdr, signWebhook(sub.Secret, time.Now().Unix(), body))
	resp, err := webhookHTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// queueStatus puts a message in the page's outbox (sent by the loop).
func (s *Server) queueStatus(page string, m store.StatusMessage) {
	m.ID, m.Time = fmt.Sprintf("%d-%s", time.Now().UnixNano(), randomHex(3)), time.Now().UTC()
	if err := s.store.QueueStatusMessage(page, &m); err != nil {
		slog.Warn("status page: queue", "page", page, "err", err)
	}
}

func incidentMessage(in *store.Incident, created bool) store.StatusMessage {
	m := store.StatusMessage{Incident: in.ID, Status: in.Status}
	msg := ""
	if len(in.Updates) > 0 {
		msg = in.Updates[0].Message
	}
	affected := ""
	if len(in.Components) > 0 {
		affected = "\nAffected: " + strings.Join(in.Components, ", ")
	}
	switch {
	case created:
		m.Type, m.Subject = "incident_created", fmt.Sprintf("%s (%s)", in.Title, in.Impact)
	case in.Status == "resolved":
		m.Type, m.Subject = "incident_resolved", "Resolved: "+in.Title
	default:
		m.Type, m.Subject = "incident_updated", fmt.Sprintf("%s: %s", strings.ToUpper(in.Status[:1])+in.Status[1:], in.Title)
	}
	m.Text = fmt.Sprintf("%s — %s%s\n\n%s\n", in.Title, in.Status, affected, msg)
	return m
}

func maintenanceText(mt *store.Maintenance, what string) string {
	comps := "all components"
	if len(mt.Components) > 0 {
		comps = strings.Join(mt.Components, ", ")
	}
	t := fmt.Sprintf("%s\n\n%s – %s (UTC)\nAffected: %s\n", what, mt.From.UTC().Format("Mon Jan 2 2006 15:04"), mt.Until.UTC().Format("Mon Jan 2 2006 15:04"), comps)
	if mt.Message != "" {
		t += "\n" + mt.Message + "\n"
	}
	return t
}

// ---- maintenance windows (deployers) ----

// createMaintenance: POST /api/status-pages/{name}/maintenance {"title",
// "message","components","from","until"}.
func (s *Server) createMaintenance(w http.ResponseWriter, r *http.Request) {
	var b store.Maintenance
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	b.Title, b.Message = strings.TrimSpace(b.Title), strings.TrimSpace(b.Message)
	b.From, b.Until = b.From.UTC(), b.Until.UTC()
	switch {
	case b.Title == "" || len(b.Title) > titleMax:
		httpErr(w, 422, fmt.Errorf("title: 1 to %d characters", titleMax))
		return
	case len(b.Message) > messageMax:
		httpErr(w, 422, fmt.Errorf("message: at most %d characters", messageMax))
		return
	case b.From.IsZero() || b.Until.IsZero() || !b.Until.After(b.From):
		httpErr(w, 422, errors.New("from and until: a window, until after from"))
		return
	case !b.Until.After(now):
		httpErr(w, 422, errors.New("until: in the future"))
		return
	case b.Until.Sub(b.From) > maintenanceLongest:
		httpErr(w, 422, errors.New("a window lasts at most 30 days"))
		return
	}
	b.ID, b.By, b.Created, b.Told = newIncidentID(), who(r).Name, now, ""
	s.changeIncidents(w, r, func(p *store.StatusPage) (int, error) {
		for _, c := range b.Components {
			if !slices.ContainsFunc(p.Components, func(x store.Component) bool { return x.Name == c }) {
				return 422, fmt.Errorf("components: no component %q on this page", c)
			}
		}
		// Ended windows older than incidentShowDays make room.
		p.Maintenance = slices.DeleteFunc(p.Maintenance, func(m store.Maintenance) bool {
			return now.Sub(m.Until) > incidentShowDays*24*time.Hour
		})
		if len(p.Maintenance) >= maintenanceMax {
			return 422, fmt.Errorf("at most %d maintenance windows per page", maintenanceMax)
		}
		p.Maintenance = append(p.Maintenance, b)
		sort.Slice(p.Maintenance, func(i, j int) bool { return p.Maintenance[i].From.Before(p.Maintenance[j].From) })
		return 0, nil
	})
}

// deleteMaintenance: DELETE /api/status-pages/{name}/maintenance/{id}
// cancels a window (subscribers told when it had been announced).
func (s *Server) deleteMaintenance(w http.ResponseWriter, r *http.Request) {
	var gone store.Maintenance
	ok := s.changeIncidents(w, r, func(p *store.StatusPage) (int, error) {
		i := slices.IndexFunc(p.Maintenance, func(m store.Maintenance) bool { return m.ID == r.PathValue("id") })
		if i < 0 {
			return 404, store.ErrNotFound
		}
		gone = p.Maintenance[i]
		p.Maintenance = slices.Delete(p.Maintenance, i, i+1)
		return 0, nil
	})
	if !ok {
		return
	}
	switch gone.Told {
	case "announced":
		s.queueStatus(r.PathValue("name"), store.StatusMessage{Type: "maintenance_cancelled", Subject: "Maintenance cancelled: " + gone.Title,
			Text: maintenanceText(&gone, "This maintenance window is cancelled.")})
	case "started":
		s.queueStatus(r.PathValue("name"), store.StatusMessage{Type: "maintenance_completed", Subject: "Maintenance completed: " + gone.Title,
			Text: maintenanceText(&gone, "The maintenance is over.")})
	}
}

// activeMaintenance: the components (names) of p in maintenance at now;
// all: every component.
func activeMaintenance(p *store.StatusPage, now time.Time) (names map[string]bool, all bool) {
	names = map[string]bool{}
	for _, m := range p.Maintenance {
		if now.Before(m.From) || !now.Before(m.Until) {
			continue
		}
		if len(m.Components) == 0 {
			all = true
		}
		for _, c := range m.Components {
			names[c] = true
		}
	}
	return names, all
}

// maintenanceChecks: the checks of components in maintenance now (they
// do not run, count or alert).
func (s *Server) maintenanceChecks(now time.Time) map[string]bool {
	out := map[string]bool{}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return out
	}
	for _, p := range pages {
		names, all := activeMaintenance(p, now)
		for _, c := range p.Components {
			if all || names[c.Name] {
				out[c.Check] = true
			}
		}
	}
	return out
}

// ---- the loop ----

// StatusSubscriptions runs the sender loop.
func (s *Server) StatusSubscriptions(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("status-subscriptions", func() { s.statusSubsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) statusSubsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeStatusSubsLease(replicaID, now, now.Add(statusSubsLeaseFor)); err != nil || !held {
		return
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		slog.Warn("status pages: list", "err", err)
		return
	}
	byName := map[string]*store.StatusPage{}
	for _, p := range pages {
		byName[p.Name] = p
		s.maintenanceTransitions(p, now)
		s.componentChanges(p, now)
	}
	out, err := s.store.StatusOutbox()
	if err != nil {
		slog.Warn("status pages: outbox", "err", err)
		return
	}
	for page, msgs := range out {
		p := byName[page]
		if p == nil { // the page is gone
			for _, m := range msgs {
				s.store.DeleteStatusMessage(page, m.ID)
			}
			continue
		}
		subs, err := s.store.StatusSubscribers(page)
		if err != nil {
			continue
		}
		for _, m := range msgs {
			for _, sub := range subs {
				if !sub.Confirmed {
					continue
				}
				var err error
				if sub.Kind == "webhook" {
					err = statusHook(ctx, p, sub, m)
				} else {
					err = s.statusMail(p, sub, m.Subject, m.Text, true)
				}
				if err != nil {
					slog.Warn("status page: send", "page", page, "subscriber", sub.ID, "type", m.Type, "err", err)
				}
			}
			s.store.DeleteStatusMessage(page, m.ID)
		}
	}
}

// maintenanceTransitions announces windows when scheduled, started and
// completed (the page's Told, written before the message is queued).
func (s *Server) maintenanceTransitions(p *store.StatusPage, now time.Time) {
	var queue []store.StatusMessage
	changed := false
	for i := range p.Maintenance {
		m := &p.Maintenance[i]
		switch {
		case !now.Before(m.Until):
			if m.Told != "completed" {
				if m.Told != "" { // never announced (created after it ended): nothing to say
					queue = append(queue, store.StatusMessage{Type: "maintenance_completed", Subject: "Maintenance completed: " + m.Title, Text: maintenanceText(m, "The maintenance is over.")})
				}
				m.Told, changed = "completed", true
			}
		case !now.Before(m.From):
			if m.Told != "started" {
				queue = append(queue, store.StatusMessage{Type: "maintenance_started", Subject: "Maintenance started: " + m.Title, Text: maintenanceText(m, "The maintenance has started.")})
				m.Told, changed = "started", true
			}
		default:
			if m.Told == "" {
				queue = append(queue, store.StatusMessage{Type: "maintenance_scheduled", Subject: "Scheduled maintenance: " + m.Title, Text: maintenanceText(m, "Maintenance is scheduled.")})
				m.Told, changed = "announced", true
			}
		}
	}
	if !changed {
		return
	}
	if err := s.store.PutStatusPage(p); err != nil {
		return // someone else changed the page: next round
	}
	s.statusPages.forget()
	for _, m := range queue {
		s.queueStatus(p.Name, m)
	}
}

// componentChanges tells subscribers when a component goes down or comes
// back (not while it is in maintenance: that has messages of its own).
func (s *Server) componentChanges(p *store.StatusPage, now time.Time) {
	seen, err := s.store.StatusSeen(p.Name)
	if err != nil {
		return
	}
	v := s.publicView(p, now)
	next := map[string]string{}
	changed := false
	for _, c := range v.Components {
		st := c.Status
		if st != "up" && st != "down" && st != "maintenance" {
			if old, ok := seen[c.Name]; ok {
				next[c.Name] = old
			}
			continue
		}
		next[c.Name] = st
		old, known := seen[c.Name]
		if old != st {
			changed = true
		}
		switch {
		case !known || old == st:
		case st == "down" && old == "up":
			s.queueStatus(p.Name, store.StatusMessage{Type: "component_status", Component: c.Name, Status: "down",
				Subject: c.Name + " is down", Text: fmt.Sprintf("%s is not working at the moment (checked %s UTC).\n", c.Name, now.Format("Jan 2 15:04"))})
		case st == "up" && old == "down":
			s.queueStatus(p.Name, store.StatusMessage{Type: "component_status", Component: c.Name, Status: "up",
				Subject: c.Name + " is back up", Text: fmt.Sprintf("%s is working again (checked %s UTC).\n", c.Name, now.Format("Jan 2 15:04"))})
		}
	}
	if changed || len(next) != len(seen) {
		if err := s.store.PutStatusSeen(p.Name, next); err != nil {
			slog.Warn("status page: seen", "page", p.Name, "err", err)
		}
	}
}

// ---- public pages: subscribe, confirm, unsubscribe ----

var statusNoteTmpl = template.Must(template.New("note").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;color:#1f2328}h1{font-size:1.25rem}a{color:#0969da}button{font:inherit;padding:.4rem .9rem;border-radius:.4rem;border:1px solid #d0d7de;background:#f6f8fa;cursor:pointer}@media(prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}button{background:#21262d;color:#e6edf3;border-color:#30363d}a{color:#4493f8}}</style>
</head><body><h1>{{.Heading}}</h1><p>{{.Text}}</p>
{{if .Button}}<form method="post"><button type="submit">{{.Button}}</button></form>{{end}}
<p><a href="{{.Back}}">Back to the status page</a></p></body></html>`))

type statusNote struct {
	Title, Heading, Text, Button, Back string // Button: a form posting to this URL
}

func writeNote(w http.ResponseWriter, code int, n statusNote) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	statusNoteTmpl.Execute(w, n)
}

// publicSubscription serves POST <page>/subscribe and GET (confirm),
// GET/POST (unsubscribe) <page>/confirm|unsubscribe/<token>.
func (s *Server) publicSubscription(w http.ResponseWriter, r *http.Request, name, rest string, byDomain bool) {
	p, err := s.store.GetStatusPage(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	back := "/status/" + name
	if byDomain {
		back = "/"
	}
	note := statusNote{Title: p.Title, Back: back}
	now := time.Now().UTC()
	switch {
	case rest == "subscribe" && r.Method == http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		email := r.PostFormValue("email")
		if r.PostFormValue("website") != "" { // the form's honeypot: a bot
			note.Heading, note.Text = "Check your inbox", "If the address is right, a confirmation link is on its way."
			writeNote(w, 200, note)
			return
		}
		_, code, err := s.subscribeEmail(p, email, s.pageBase(p), "", now)
		if err != nil {
			note.Heading, note.Text = "Not subscribed", err.Error()
			writeNote(w, code, note)
			return
		}
		note.Heading, note.Text = "Check your inbox", "If the address is right, a confirmation link is on its way. Nothing else is sent until you follow it."
		writeNote(w, 200, note)
	case strings.HasPrefix(rest, "confirm/") && r.Method == http.MethodGet:
		sub := s.subscriberByToken(name, strings.TrimPrefix(rest, "confirm/"))
		if sub == nil {
			note.Heading, note.Text = "Link not valid", "This link is not (or no longer) valid. Subscribe again on the status page."
			writeNote(w, 404, note)
			return
		}
		if !sub.Confirmed {
			sub.Confirmed = true
			s.store.DeleteStatusSubscriber(name, sub.ID)
			if err := s.store.PutStatusSubscriber(name, sub); err != nil {
				httpErr(w, 503, err)
				return
			}
		}
		note.Heading, note.Text = "Subscribed", fmt.Sprintf("You get updates of %s at %s. Every message has a link to unsubscribe.", p.Title, sub.Email)
		writeNote(w, 200, note)
	case strings.HasPrefix(rest, "unsubscribe/"):
		sub := s.subscriberByToken(name, strings.TrimPrefix(rest, "unsubscribe/"))
		if sub == nil {
			note.Heading, note.Text = "Unsubscribed", "This address gets no more updates from this page."
			writeNote(w, 200, note)
			return
		}
		if r.Method == http.MethodGet { // mail scanners follow links: a button does it
			note.Heading, note.Text = "Unsubscribe?", fmt.Sprintf("Stop updates of %s to %s.", p.Title, sub.Email)
			note.Button = "Unsubscribe"
			writeNote(w, 200, note)
			return
		}
		if err := s.store.DeleteStatusSubscriber(name, sub.ID); err != nil {
			httpErr(w, 503, err)
			return
		}
		note.Heading, note.Text = "Unsubscribed", "This address gets no more updates from this page."
		writeNote(w, 200, note)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) subscriberByToken(page, token string) *store.StatusSubscriber {
	if len(token) != 48 {
		return nil
	}
	subs, err := s.store.StatusSubscribers(page)
	if err != nil {
		return nil
	}
	for _, sub := range subs {
		if sub.Token != "" && hmac.Equal([]byte(sub.Token), []byte(token)) {
			return sub
		}
	}
	return nil
}
