package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Sleeping idle services (app.Service.SleepAfter). A replica holding the
// lease checks every minute how many requests each service with
// sleep_after got at the edge in that window (the edge's metrics in the
// autoscaler's Prometheus); a service with none is put to sleep: its
// record says so (App.Sleeping), the job renders it with no instance, and
// its domains go into the edge variable's SLEEPING item, where the edge
// sends them to the control plane (/wake/_domain/...). A request there
// wakes the service and gets a "waking up" page that reloads itself;
// once an instance passes its check, the edge routes to it again.

const (
	sleepEdgeItem = "SLEEPING"
	// sleepGrace keeps a woken service's domains in the edge's list while
	// its instances register (before that, the edge has no site for it).
	sleepGrace = 10 * time.Minute
)

// Sleep runs on every replica; the one holding the lease does the work.
func (s *Server) Sleep(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("sleep", func() { s.sleepOnce(ctx, time.Now().UTC()) })
		}
	}
}

type sleepLoopState struct {
	sleepMu sync.Mutex // one pass at a time
	wakeMu  sync.Mutex // one sleep or wake at a time
}

func (s *Server) sleepOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	s.sleepMu.Lock()
	defer s.sleepMu.Unlock()
	if held, err := s.store.TakeSleepLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.List()
	if err != nil {
		slog.Warn("sleep: apps", "err", err)
		return
	}
	// Without the edge's metrics every service would look idle: only
	// while Prometheus has them.
	prom, err := s.prometheus()
	edge := false
	if err == nil {
		res, err := promQuery(ctx, prom, `count(caddy_http_requests_total)`)
		edge = err == nil && len(res) > 0 && res[0].Value > 0
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || !edge || a.IsPaused() {
			continue
		}
		for _, sv := range a.Services {
			if d := sv.SleepDuration(); d > 0 && !a.Asleep(sv.Name) && s.idle(ctx, prom, a, &sv, d, now) {
				if err := s.sleepService(a.ID, sv.Name, now, "no requests for "+sv.SleepAfter); err != nil {
					slog.Warn("sleep", "app", a.ID, "service", sv.Name, "err", err)
				}
			}
		}
	}
	if err := s.syncSleepEdge(now); err != nil {
		slog.Warn("sleep: edge", "err", err)
	}
}

// idle: the service runs, was last deployed (or woken) more than d ago,
// and the edge counted no request to its domains in the last d.
func (s *Server) idle(ctx context.Context, prom string, a *app.App, sv *app.Service, d time.Duration, now time.Time) bool {
	if t, ok := a.Woken[sv.Name]; ok && now.Sub(t) < d {
		return false
	}
	job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale)
	if err != nil || job.Stop != nil && *job.Stop || job.SubmitTime == nil || now.Sub(time.Unix(0, *job.SubmitTime)) < d {
		return false
	}
	running := false
	for _, tg := range job.TaskGroups {
		running = running || tg.Name != nil && *tg.Name == sv.Name && tg.Count != nil && *tg.Count > 0
	}
	if !running {
		return false
	}
	q := fmt.Sprintf(`sum(increase(caddy_http_requests_total{handler="subroute",host=~%s}[%s]))`, hostRegex(sv.Domains), promDur(d))
	res, err := promQuery(ctx, prom, q)
	if err != nil {
		return false
	}
	return len(res) == 0 || res[0].Value < 0.5
}

// sleepService puts a service to sleep: the edge first (so its domains
// keep a site), then the record and the job.
func (s *Server) sleepService(id, svc string, now time.Time, reason string) error {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return err
	}
	if sv := a.Service(svc); sv == nil || sv.SleepAfter == "" || a.Asleep(svc) || a.IsPaused() {
		return nil
	}
	if a.Sleeping == nil {
		a.Sleeping = map[string]time.Time{}
	}
	a.Sleeping[svc] = now
	if a.Slept == nil {
		a.Slept = map[string]time.Time{}
	}
	a.Slept[svc] = now
	if err := s.setSleepEdge(func(m map[string]string) {
		for _, d := range a.Service(svc).Domains {
			m[d] = a.ID + "/" + svc
		}
	}); err != nil {
		return err
	}
	if err := s.store.Put(a); err != nil {
		return err
	}
	if _, err := s.deployApp(a); err != nil {
		return err
	}
	slog.Info("service asleep", "app", a.ID, "service", svc, "reason", reason)
	return nil
}

// wakeService gives a sleeping service its instances back. The edge
// keeps its domains (sleepGrace) until they have registered.
func (s *Server) wakeService(id, svc string, now time.Time, reason string) error {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return err
	}
	if !a.Asleep(svc) || a.IsPaused() {
		return nil
	}
	delete(a.Sleeping, svc)
	if len(a.Sleeping) == 0 {
		a.Sleeping = nil
	}
	if a.Woken == nil {
		a.Woken = map[string]time.Time{}
	}
	a.Woken[svc] = now
	if err := s.store.Put(a); err != nil {
		return err
	}
	if _, err := s.deployApp(a); err != nil {
		return err
	}
	slog.Info("service woken", "app", a.ID, "service", svc, "reason", reason)
	return nil
}

// sleepEdge reads the edge's SLEEPING item: domain → app/service.
func (s *Server) sleepEdge() (map[string]string, error) {
	v, err := s.store.EdgeVarItem(sleepEdgeItem)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, f := range strings.Fields(v) {
		if d, t, ok := strings.Cut(f, "="); ok {
			m[d] = t
		}
	}
	return m, nil
}

// setSleepEdge changes the SLEEPING item (written only when it changed:
// every write re-renders the edge's configuration).
func (s *Server) setSleepEdge(change func(map[string]string)) error {
	m, err := s.sleepEdge()
	if err != nil {
		return err
	}
	before := formatSleepEdge(m)
	change(m)
	if after := formatSleepEdge(m); after != before {
		return s.store.SetEdgeVar(sleepEdgeItem, after)
	}
	return nil
}

func formatSleepEdge(m map[string]string) string {
	var out []string
	for d, t := range m {
		out = append(out, d+"="+t)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// syncSleepEdge sets the SLEEPING item from the records: the domains of
// sleeping services and of services woken in the last sleepGrace, and
// those of paused apps and apps resumed in the last sleepGrace.
func (s *Server) syncSleepEdge(now time.Time) error {
	names, err := s.store.List()
	if err != nil {
		return err
	}
	want := map[string]string{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			if a.IsPaused() || recentlyResumed(a, now) {
				// Paused (pause.go): the maintenance page; resumed: until
				// its instances register.
				for _, d := range pausedDomains(&sv) {
					want[d] = a.ID + "/" + sv.Name
				}
				continue
			}
			t, woken := a.Woken[sv.Name]
			if sv.SleepAfter != "" && (a.Asleep(sv.Name) || woken && now.Sub(t) < sleepGrace) {
				for _, d := range sv.Domains {
					want[d] = a.ID + "/" + sv.Name
				}
			}
		}
	}
	return s.setSleepEdge(func(m map[string]string) {
		clear(m)
		for d, t := range want {
			m[d] = t
		}
	})
}

// wakePage: /wake/_domain/{path...}, without authentication, for the
// edge (a sleeping service's domain, or a woken one whose instances do
// not pass yet). The Host picks the service; a sleeping one wakes.
func (s *Server) wakePage(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	page := wakingPage
	if m, err := s.sleepEdge(); err == nil {
		if target, ok := m[host]; ok {
			id, svc, _ := strings.Cut(target, "/")
			a, err := s.store.Get(id)
			switch {
			case err == nil && a.IsPaused():
				pausedPage(w, a, svc, host) // pause.go
				return
			case err == nil && !a.Asleep(svc) && recentlyResumed(a, time.Now().UTC()):
				page = startingPage
			}
			if err == nil && a.Asleep(svc) && s.writable() == nil {
				if err := s.wakeService(id, svc, time.Now().UTC(), "a request to "+host); err != nil {
					slog.Warn("wake", "app", id, "service", svc, "err", err)
				}
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, page, html.EscapeString(host))
}

const wakingPage = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="5"><title>Waking up</title>
<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2328}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{line-height:1.5;margin:0;color:#57606a}@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}p{color:#9198a1}}</style>
<main><h1>Waking up</h1><p>%s was asleep after a while without visitors. It is starting now; this page reloads by itself.</p></main></html>`

// startingPage: a resumed app (pause.go) whose instances do not pass yet.
const startingPage = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="5"><title>Starting</title>
<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2328}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{line-height:1.5;margin:0;color:#57606a}@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}p{color:#9198a1}}</style>
<main><h1>Starting</h1><p>%s is starting; this page reloads by itself.</p></main></html>`

// sleepReq reads {"service": "web"} (optional for wake: every sleeping one).
func sleepReq(r *http.Request) (string, error) {
	var req struct {
		Service string `json:"service"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return req.Service, nil
}

// sleepApp: POST /api/apps/{name}/sleep {"service": "web"}: put a service
// with sleep_after to sleep now.
func (s *Server) sleepApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	svc, err := sleepReq(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if svc == "" {
		svc = "web"
	}
	sv := a.Service(svc)
	switch {
	case a.IsPaused():
		httpErr(w, 409, errPaused)
		return
	case sv == nil:
		httpErr(w, 404, fmt.Errorf("no service %q", svc))
		return
	case sv.SleepAfter == "":
		httpErr(w, 422, fmt.Errorf("service %s has no sleep_after (a request to its domains wakes it)", svc))
		return
	case a.Asleep(svc):
		httpErr(w, 409, fmt.Errorf("service %s is asleep already", svc))
		return
	}
	if err := s.sleepService(a.ID, svc, time.Now().UTC(), "by "+who(r).Name); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"app": a.ID, "service": svc, "sleeping": true})
}

// wakeApp: POST /api/apps/{name}/wake {"service": "web"}: wake a service
// (without one: every sleeping service of the app).
func (s *Server) wakeApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	svc, err := sleepReq(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if a.IsPaused() {
		httpErr(w, 409, fmt.Errorf("%w; resume it", errPaused))
		return
	}
	var woke []string
	for name := range a.Sleeping {
		if svc == "" || svc == name {
			woke = append(woke, name)
		}
	}
	if len(woke) == 0 {
		httpErr(w, 409, errors.New("nothing is asleep"))
		return
	}
	slices.Sort(woke)
	for _, name := range woke {
		if err := s.wakeService(a.ID, name, time.Now().UTC(), "by "+who(r).Name); err != nil {
			httpErr(w, 502, err)
			return
		}
	}
	writeJSON(w, map[string]any{"app": a.ID, "woken": woke})
}

// sleepEvents are the sleeps and wakes since from (notifications and the
// event log).
func (s *Server) sleepEvents(from time.Time) []event {
	names, err := s.store.List()
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		for svc, t := range a.Slept {
			if !t.Before(from) {
				after := ""
				if sv := a.Service(svc); sv != nil {
					after = " (sleep_after " + sv.SleepAfter + ")"
				}
				out = append(out, event{Key: fmt.Sprintf("sleep/%s/%s/%d", a.ID, svc, t.UnixNano()), Event: "app_sleep", Name: a.ID, Project: a.Project,
					Detail: "service " + svc + " is asleep" + after, Time: t})
			}
		}
		for svc, t := range a.Woken {
			if !t.Before(from) {
				out = append(out, event{Key: fmt.Sprintf("wake/%s/%s/%d", a.ID, svc, t.UnixNano()), Event: "app_wake", Name: a.ID, Project: a.Project,
					Detail: "service " + svc + " woke up", Time: t})
			}
		}
	}
	return out
}
