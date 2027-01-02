package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

// eventTypes are the types in the event log: API writes and sign-ins
// ("audit") and everything notifications know about.
var eventTypes = append([]string{"audit", "incident_opened", "incident_acknowledged", "incident_resolved", "db_credential", "terminal_session", "file_copy", "build_skipped", "jobs_rerendered", "db_user", "trashed", "trash_restored", "trash_purged", "node_meta_changed", "dns_records_changed", "sso_groups_synced", "backup_key_rotation_started", "backup_key_rotated", "backup_key_rotation_failed", "backup_repository_changed", "hardening_changed", "network_isolation_changed", "registry_credentials_rotated", "registry_moved", "apps_domain_changed", "database_pool_changed", "build_settings_changed", "scheduler_changed", "cluster_rebalanced", "cli_login", "secret_in_logs", "token_new_address", "job_drift_restored", "job_drift_accepted", "secret_rotated", "app_resized", "slack_linked", "slack_unlinked", "share_created", "share_revoked", "comment_added", "comment_mention"}, notifyEvents...)

// eventQueue batches events of one replica: emit returns at once and one
// goroutine appends what has queued up.
type eventQueue struct {
	evMu      sync.Mutex
	evBuf     []store.Event
	evRunning bool
	evIdle    *sync.Cond // signalled when the queue is empty (flushEvents)
}

// emit queues an event for the log. The log is best effort: a replica
// that dies with queued events loses them.
func (s *Server) emit(evs ...store.Event) {
	s.evMu.Lock()
	defer s.evMu.Unlock()
	s.evBuf = append(s.evBuf, evs...)
	for _, e := range evs {
		cp.events.Inc(e.Type)
	}
	if s.evRunning {
		return
	}
	s.evRunning = true
	go func() {
		for {
			s.evMu.Lock()
			batch := s.evBuf
			s.evBuf = nil
			if len(batch) == 0 {
				s.evRunning = false
				if s.evIdle != nil {
					s.evIdle.Broadcast()
				}
				s.evMu.Unlock()
				return
			}
			s.evMu.Unlock()
			if s.writable() != nil {
				continue // read-only: nothing changes, nothing to record
			}
			if _, err := s.store.AppendEvents(batch); err != nil {
				slog.Warn("events: append", "n", len(batch), "err", err)
			}
		}
	}()
}

// flushEvents waits until the queued events are written (tests).
func (s *Server) flushEvents() {
	s.evMu.Lock()
	defer s.evMu.Unlock()
	if s.evIdle == nil {
		s.evIdle = sync.NewCond(&s.evMu)
	}
	for s.evRunning {
		s.evIdle.Wait()
	}
}

// statusWriter remembers the response code for the audit event.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// auditTarget is the project and the name of what a request changes.
func (s *Server) auditTarget(r *http.Request) (project, name string) {
	if p := r.PathValue("project"); p != "" {
		for _, k := range []string{"hook", "group", "env"} {
			if v := r.PathValue(k); v != "" {
				return p, v
			}
		}
		return p, ""
	}
	name = r.PathValue("name")
	if name == "" {
		name = r.PathValue("id")
	}
	if name == "" {
		return "", ""
	}
	if p, _, ok := strings.Cut(name, app.Sep); ok {
		return p, name
	}
	switch { // records from before environments: look up the project
	case strings.HasPrefix(r.URL.Path, "/api/apps/"):
		if a, err := s.store.Get(name); err == nil {
			project = a.Project
		}
	case strings.HasPrefix(r.URL.Path, "/api/addons/"):
		if d, err := s.store.GetDB(name); err == nil {
			project = d.Project
		}
	}
	return project, name
}

// audit records an API write or a sign-in in the event log.
func (s *Server) audit(user, method string, r *http.Request, status int, detail string) {
	s.auditChanges(user, method, r, status, detail, nil)
}

// auditChanges is audit with the write's change set (auditdiff.go).
func (s *Server) auditChanges(user, method string, r *http.Request, status int, detail string, changes []store.Change) {
	project, name := s.auditTarget(r)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "audit", Project: project, Name: name, User: user,
		Method: method, Path: r.URL.Path, Status: status, Detail: detail, Changes: changes})
}

// logNotified records the events the notify loop found (deploys, builds,
// rollouts, alerts...), once: only the replica that claimed them gets here.
// The user is whom the event concerns: a token's owner, who asked for an
// approval, who started a deploy (the in-app inbox reads it).
func (s *Server) logNotified(fresh []event) {
	evs := make([]store.Event, 0, len(fresh))
	pr := &prefRun{s: s, deployBy: map[string]string{}}
	for _, e := range fresh {
		user := cmp.Or(e.owner, e.subject)
		if user == "" && slices.Contains(mineEvents, e.Event) {
			user = pr.deployer(e)
		}
		evs = append(evs, store.Event{Time: e.Time.UTC(), Type: e.Event, Project: e.Project, Name: e.Name,
			Detail: e.Detail, Rule: e.Rule, Resolved: e.Resolved, Runbook: e.Runbook, Alert: e.alertKey, Silenced: e.silenced, Lead: e.Lead, User: user})
	}
	s.emit(evs...)
}

// ---------- API: the event log ----------

// listEvents: GET /api/events?after=&before=&limit=&type=&project=&field=
// (field: audit events whose change set has a path containing it; name:
// events about that app, database or other named record).
// With after: oldest first from there (for consumers that keep a cursor);
// otherwise newest first (before= pages back) with latest, the newest
// event number, to follow from.
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			httpErr(w, 400, errors.New("limit: 1-500"))
			return
		}
		limit = n
	}
	cursor := func(k string) (uint64, bool) {
		if v := q.Get(k); v != "" {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				httpErr(w, 400, fmt.Errorf("%s: an event number", k))
				return 0, false
			}
			return n, true
		}
		return 0, true
	}
	after, ok := cursor("after")
	if !ok {
		return
	}
	before, ok := cursor("before")
	if !ok {
		return
	}
	var types []string
	if v := q.Get("type"); v != "" {
		for _, t := range strings.Split(v, ",") {
			if t == "alerts" { // every alert kind
				types = append(types, alertEvents...)
			} else {
				types = append(types, t)
			}
		}
		for _, t := range types {
			if !slices.Contains(eventTypes, t) {
				httpErr(w, 400, fmt.Errorf("unknown event type %q", t))
				return
			}
		}
	}
	project, id, field, name := q.Get("project"), who(r), q.Get("field"), q.Get("name")
	// Change sets of writes outside any project (users, teams, settings)
	// are for cluster admins: their own GETs are admin-only.
	clusterAdmin := id.baseAll && id.global().Allows(auth.Admin)
	changesFor := func(e *store.Event) bool { return e.Project != "" || clusterAdmin }
	keep := func(e *store.Event) bool {
		if len(id.Projects) > 0 && (e.Project == "" || !id.sees(e.Project)) {
			return false // limited users see their projects only
		}
		return (project == "" || e.Project == project) && (len(types) == 0 || slices.Contains(types, e.Type)) &&
			(field == "" || (changesFor(e) && changeMatches(e, field))) && (name == "" || e.Name == name)
	}
	var evs []store.Event
	var next uint64
	var err error
	if q.Has("after") {
		evs, next, err = s.store.EventsAfter(after, limit, keep)
	} else {
		evs, next, err = s.store.EventsBefore(before, limit, keep)
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for i := range evs {
		if !changesFor(&evs[i]) {
			evs[i].Changes, evs[i].ChangesMore = nil, 0
		}
	}
	out := map[string]any{"events": evs, "next": next}
	if !q.Has("after") && before == 0 { // where to follow from (after=latest)
		latest, err := s.store.LatestEventSeq()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		out["latest"] = latest
	}
	writeJSON(w, out)
}

// eventRange reads ?from= and ?to= (event numbers; 0 or none: the
// oldest kept, the newest).
func eventRange(w http.ResponseWriter, r *http.Request) (from, to uint64, ok bool) {
	for k, p := range map[string]*uint64{"from": &from, "to": &to} {
		if v := r.URL.Query().Get(k); v != "" {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				httpErr(w, 400, fmt.Errorf("%s: an event number", k))
				return 0, 0, false
			}
			*p = n
		}
	}
	if to > 0 && from > to {
		httpErr(w, 400, errors.New("from is after to"))
		return 0, 0, false
	}
	return from, to, true
}

// verifyEventChain: GET /api/events/verify?from=&to= (admin). Checks the hash
// chain over the events still kept.
func (s *Server) verifyEventChain(w http.ResponseWriter, r *http.Request) {
	from, to, ok := eventRange(w, r)
	if !ok {
		return
	}
	rep, err := s.store.VerifyEvents(from, to)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, rep)
}

// exportEvents: GET /api/events/export?from=&to= (admin). JSON lines,
// oldest first, with prev and hash: a SIEM keeps the chain and can check
// the copy flotila keeps against it.
func (s *Server) exportEvents(w http.ResponseWriter, r *http.Request) {
	from, to, ok := eventRange(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="flotila-events.jsonl"`)
	enc := json.NewEncoder(w)
	err := s.store.EventsRange(from, to, func(e store.Event) bool {
		return enc.Encode(e) == nil
	})
	if err != nil {
		slog.Warn("events export", "err", err) // the header is out: the cut-off answer shows it
	}
}

// ---------- API: webhooks ----------

var hookNameRe = chanNameRe

type webhookView struct {
	ID       string                  `json:"id"`
	Project  string                  `json:"project"`
	Name     string                  `json:"name"`
	URL      string                  `json:"url"`
	Events   []string                `json:"events"`
	Paused   bool                    `json:"paused"`
	By       string                  `json:"created_by,omitempty"`
	Created  time.Time               `json:"created,omitzero"`
	Secret   string                  `json:"secret,omitempty"` // only when created or rotated
	Cursor   uint64                  `json:"cursor"`
	Failing  bool                    `json:"failing"`
	Attempts int                     `json:"attempts"`
	Next     time.Time               `json:"next_attempt,omitzero"`
	Recent   []store.WebhookDelivery `json:"recent"`
}

func newWebhookView(h *store.Webhook, st *store.WebhookState) webhookView {
	v := webhookView{ID: h.ID, Project: h.Project, Name: h.Name, URL: h.URL, Events: h.Events, Paused: h.Paused,
		By: h.By, Created: h.Created, Recent: []store.WebhookDelivery{}}
	if v.Events == nil {
		v.Events = []string{}
	}
	if st != nil {
		v.Cursor, v.Attempts, v.Next, v.Recent = st.Cursor, st.Attempts, st.Next, st.Recent
		v.Failing = st.Attempts > 0
		if len(st.Recent) > 0 && st.Recent[0].GaveUp {
			v.Failing = true
		}
	}
	return v
}

// hookProject checks the project of a webhook request.
func (s *Server) hookProject(w http.ResponseWriter, r *http.Request) (string, bool) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(project)) {
		httpErr(w, 404, fmt.Errorf("project %q not found", project))
		return "", false
	} else if err != nil {
		httpErr(w, 500, err)
		return "", false
	}
	return project, true
}

func (s *Server) loadWebhook(w http.ResponseWriter, r *http.Request) *store.Webhook {
	project, ok := s.hookProject(w, r)
	if !ok {
		return nil
	}
	h, err := s.store.GetWebhook(project + app.Sep + r.PathValue("hook"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("webhook %q not found", r.PathValue("hook")))
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return h
}

// listWebhooks: GET /api/projects/{project}/webhooks.
func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	project, ok := s.hookProject(w, r)
	if !ok {
		return
	}
	hs, err := s.store.ListWebhooks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []webhookView{}
	for _, h := range hs {
		if h.Project != project {
			continue
		}
		st, _ := s.store.WebhookState(h.ID)
		out = append(out, newWebhookView(h, st))
	}
	writeJSON(w, out)
}

// getWebhook: GET /api/projects/{project}/webhooks/{hook}.
func (s *Server) getWebhook(w http.ResponseWriter, r *http.Request) {
	h := s.loadWebhook(w, r)
	if h == nil {
		return
	}
	st, err := s.store.WebhookState(h.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, newWebhookView(h, st))
}

func newWebhookSecret() string {
	b := make([]byte, 24)
	rand.Read(b)
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b)
}

func validWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("url: an http(s) URL")
	}
	if err := optIn(outWebhooks).CheckURL(raw); err != nil {
		return fmt.Errorf("url: %w", err)
	}
	return nil
}

// putWebhook: PUT /api/projects/{project}/webhooks/{hook}. The secret is
// returned when the webhook is created or rotate_secret is set, never again.
func (s *Server) putWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL    *string   `json:"url"`
		Events *[]string `json:"events"`
		Paused *bool     `json:"paused"`
		Secret string    `json:"secret"`
		Rotate bool      `json:"rotate_secret"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	project, ok := s.hookProject(w, r)
	if !ok {
		return
	}
	name := r.PathValue("hook")
	if !hookNameRe.MatchString(name) || strings.Contains(name, "--") {
		httpErr(w, 422, errors.New("webhook name: lowercase letters, digits and single dashes, up to 31"))
		return
	}
	hid := project + app.Sep + name
	h, err := s.store.GetWebhook(hid)
	created := errors.Is(err, store.ErrNotFound)
	if created {
		h = &store.Webhook{ID: hid, Project: project, Name: name, By: who(r).Name, Created: time.Now().UTC()}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if body.URL != nil {
		h.URL = strings.TrimSpace(*body.URL)
	}
	if err := validWebhookURL(h.URL); err != nil {
		httpErr(w, 422, err)
		return
	}
	if body.Events != nil {
		h.Events = nil
		for _, e := range *body.Events {
			if !slices.Contains(eventTypes, e) {
				httpErr(w, 422, fmt.Errorf("unknown event type %q", e))
				return
			}
			if !slices.Contains(h.Events, e) {
				h.Events = append(h.Events, e)
			}
		}
	}
	if body.Paused != nil {
		h.Paused = *body.Paused
	}
	show := ""
	switch {
	case body.Secret != "":
		if len(body.Secret) < 16 || len(body.Secret) > 200 {
			httpErr(w, 422, errors.New("secret: 16-200 characters"))
			return
		}
		h.Secret, show = body.Secret, body.Secret
	case created || body.Rotate:
		h.Secret = newWebhookSecret()
		show = h.Secret
	}
	var st *store.WebhookState
	if created { // starts with the events from now on
		seq, err := s.store.LatestEventSeq()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		st = &store.WebhookState{Cursor: seq, Recent: []store.WebhookDelivery{}}
		if err := s.store.PutWebhookState(hid, st); err != nil {
			httpErr(w, 500, err)
			return
		}
	} else if st, err = s.store.WebhookState(hid); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.PutWebhook(h); err != nil {
		httpErr(w, 500, err)
		return
	}
	v := newWebhookView(h, st)
	v.Secret = show
	if created {
		w.WriteHeader(http.StatusCreated)
	}
	writeJSON(w, v)
}

// deleteWebhook: DELETE /api/projects/{project}/webhooks/{hook}.
func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	h := s.loadWebhook(w, r)
	if h == nil {
		return
	}
	if err := s.store.DeleteWebhook(h.ID); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testWebhook: POST /api/projects/{project}/webhooks/{hook}/test sends a
// "test" event now and answers with the result.
func (s *Server) testWebhook(w http.ResponseWriter, r *http.Request) {
	h := s.loadWebhook(w, r)
	if h == nil {
		return
	}
	d := sendWebhook(r.Context(), h, store.Event{Time: time.Now().UTC(), Type: "test", Project: h.Project, Name: h.Name,
		User: who(r).Name, Detail: "a test delivery from flotila"})
	d.Test, d.Attempt = true, 1
	if st, err := s.store.WebhookState(h.ID); err == nil {
		st.Add(d)
		s.store.PutWebhookState(h.ID, st)
	}
	writeJSON(w, d)
}

// ---------- delivery ----------

const (
	webhooksLease       = 30 * time.Second
	webhooksParallel    = 8
	webhookMaxAttempts  = 8
	webhookBatch        = 20
	webhookRoundBudget  = 20 * time.Second
	webhookTimeout      = 10 * time.Second
	webhookSignatureHdr = "X-Flotila-Signature"
)

// webhookBackoff is the wait after the n-th failed attempt of an event.
func webhookBackoff(n int) time.Duration {
	steps := []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute,
		15 * time.Minute, 30 * time.Minute, time.Hour}
	return steps[min(max(n, 1), len(steps))-1]
}

// webhookHTTP sends a project's webhooks and status page subscribers'
// webhooks: private networks only when an admin allows "webhooks"
// (outbound.go). A redirect is an answer, not a place to send the event to.
var webhookHTTP = func() *http.Client {
	t := optIn(outWebhooks).Transport()
	t.DisableKeepAlives = true
	return &http.Client{Timeout: webhookTimeout, Transport: netguard.Traced(t),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}()

// signWebhook is the X-Flotila-Signature value: t=<unix time>,v1=<hex
// HMAC-SHA256 of "<t>.<body>" with the webhook's secret>.
func signWebhook(secret string, t int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.", t)
	m.Write(body)
	return fmt.Sprintf("t=%d,v1=%s", t, hex.EncodeToString(m.Sum(nil)))
}

// sendWebhook makes one delivery attempt.
func sendWebhook(ctx context.Context, h *store.Webhook, e store.Event) store.WebhookDelivery {
	d := store.WebhookDelivery{Seq: e.Seq, Type: e.Type, Time: time.Now().UTC()}
	body, _ := json.Marshal(e)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(body))
	if err != nil {
		d.Error = "bad URL"
		return d
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "flotila-webhooks")
	req.Header.Set("X-Flotila-Event", e.Type)
	req.Header.Set("X-Flotila-Delivery", strconv.FormatUint(e.Seq, 10))
	req.Header.Set("X-Flotila-Webhook", h.ID)
	req.Header.Set(webhookSignatureHdr, signWebhook(h.Secret, time.Now().Unix(), body))
	start := time.Now()
	resp, err := webhookHTTP.Do(req)
	d.Ms = time.Since(start).Milliseconds()
	if err != nil {
		var ue *url.Error // keep the URL (it may carry a token) out of the record
		if errors.As(err, &ue) {
			err = ue.Err
		}
		d.Error = err.Error()
		return d
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	resp.Body.Close()
	d.Status = resp.StatusCode
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		d.Error = strings.TrimSpace(fmt.Sprintf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg))))
	}
	return d
}

// Webhooks delivers events to the webhooks; one replica at a time (lease).
func (s *Server) Webhooks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("webhooks", func() { s.webhooksOnce(ctx) })
		}
	}
}

func (s *Server) webhooksOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	now := time.Now().UTC()
	if held, err := s.store.TakeWebhooksLease(replicaID, now, now.Add(webhooksLease)); err != nil || !held {
		return
	}
	hs, err := s.store.ListWebhooks()
	if err != nil {
		slog.Warn("webhooks: list", "err", err)
		return
	}
	sem := make(chan struct{}, webhooksParallel)
	var wg sync.WaitGroup
	for _, h := range hs {
		if h.Paused {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			s.deliverWebhook(ctx, h, now)
		}()
	}
	wg.Wait()
}

// deliverWebhook sends a webhook's pending events in order. An event that
// fails is tried again with backoff (later events wait); after
// webhookMaxAttempts it is given up and the webhook moves on.
func (s *Server) deliverWebhook(ctx context.Context, h *store.Webhook, now time.Time) {
	st, err := s.store.WebhookState(h.ID)
	if err != nil {
		slog.Warn("webhooks: state", "webhook", h.ID, "err", err)
		return
	}
	if now.Before(st.Next) {
		return
	}
	keep := func(e *store.Event) bool {
		return e.Project == h.Project && (len(h.Events) == 0 || slices.Contains(h.Events, e.Type))
	}
	changed := false
	deadline := now.Add(webhookRoundBudget)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		evs, next, err := s.store.EventsAfter(st.Cursor, webhookBatch, keep)
		if err != nil {
			slog.Warn("webhooks: events", "webhook", h.ID, "err", err)
			break
		}
		if len(evs) == 0 {
			if next != st.Cursor {
				st.Cursor, changed = next, true
				continue // filtered out: look further
			}
			break
		}
		stopped := false
		for _, e := range evs {
			d := sendWebhook(ctx, h, e)
			d.Attempt = st.Attempts + 1
			changed = true
			if d.Error == "" {
				cp.webhooks.Inc("ok")
				st.Add(d)
				st.Cursor, st.Attempts, st.Next = e.Seq, 0, time.Time{}
				continue
			}
			st.Attempts++
			if st.Attempts >= webhookMaxAttempts {
				cp.webhooks.Inc("gave_up")
				d.GaveUp = true
				st.Add(d)
				slog.Warn("webhooks: gave up on an event", "webhook", h.ID, "seq", e.Seq, "err", d.Error)
				st.Cursor, st.Attempts, st.Next = e.Seq, 0, time.Time{}
				continue
			}
			cp.webhooks.Inc("failed")
			st.Add(d)
			st.Next = time.Now().UTC().Add(webhookBackoff(st.Attempts))
			stopped = true
			break
		}
		if stopped {
			break
		}
		st.Cursor = max(st.Cursor, next)
	}
	if changed {
		if err := s.store.PutWebhookState(h.ID, st); err != nil {
			slog.Warn("webhooks: save state", "webhook", h.ID, "err", err)
		}
	}
}
