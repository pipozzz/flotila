package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Deploy markers: what changed an app or a database inside a metric
// chart's window (GET /api/{apps,dbs}/{id}/markers?from=&to=), so a chart
// can draw a line where a deploy, rollback, restart, pause or scaling
// change happened. Nothing new is stored: an app's deploy records
// (deploys.go, who, job version, image, commit) are classified by what
// changed against the deploy before, and the event log fills in what the
// records do not hold (failed deploys, in-place restarts, database
// changes) and what is older than the records kept.

// Marker is one change in a chart's window.
type Marker struct {
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // see markerKinds
	By      string    `json:"by,omitempty"`
	Version *uint64   `json:"version,omitempty"` // the job version it made
	Image   string    `json:"image,omitempty"`
	Commit  string    `json:"commit,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}

// markerKinds are the kinds a marker can have.
var markerKinds = []string{"deploy", "rollback", "restart", "scale", "pause", "resume", "sleep", "wake", "failed",
	"change", "update", "failover", "restore", "refresh", "move"}

const (
	markersMaxSpan = 31 * 24 * time.Hour
	markersMax     = 200 // newest kept
)

// markerCache holds the events markers are made of for half a minute per
// replica: every chart of a page asks at once.
type markerCache struct {
	mkMu   sync.Mutex
	mkEvs  []store.Event // oldest first
	mkAt   time.Time
	mkFrom time.Time
}

// markerEvent reports whether an event can become a marker.
func markerEvent(e *store.Event) bool {
	switch e.Type {
	case "deploy_succeeded", "deploy_failed", "deploy_rolled_back", "app_paused", "app_resumed", "app_sleep", "app_wake",
		"db_updated", "db_failover", "db_refreshed", "db_moved":
		return true
	case "audit":
		if e.Status >= 300 || e.Name == "" {
			return false
		}
		switch {
		case e.Method == http.MethodPost && strings.HasPrefix(e.Path, "/api/apps/") && strings.HasSuffix(e.Path, "/restart"):
			return true
		case strings.HasPrefix(e.Path, "/api/addons/"):
			rest := strings.TrimPrefix(e.Path, "/api/addons/")
			return ((e.Method == http.MethodPut || e.Method == http.MethodPatch) && !strings.Contains(rest, "/")) ||
				(e.Method == http.MethodPost && strings.HasSuffix(rest, "/restore"))
		}
	}
	return false
}

// markerEvents reads the events since from that can become markers.
func (s *Server) markerEvents(from time.Time) ([]store.Event, error) {
	s.mkMu.Lock()
	defer s.mkMu.Unlock()
	if s.mkEvs != nil && time.Since(s.mkAt) < 30*time.Second && !from.Before(s.mkFrom) {
		return s.mkEvs, nil
	}
	out := []store.Event{}
	var before uint64
	for range 1000 {
		evs, next, err := s.store.EventsBefore(before, 2000, func(*store.Event) bool { return true })
		if err != nil {
			return nil, err
		}
		done := next == 0
		for _, e := range evs {
			if e.Time.Before(from) {
				done = true
				break
			}
			if markerEvent(&e) {
				out = append(out, e)
			}
		}
		if done || len(evs) == 0 {
			break
		}
		before = next
	}
	slices.Reverse(out)
	s.mkEvs, s.mkAt, s.mkFrom = out, time.Now(), from
	return out, nil
}

// markerTime parses a unix time in seconds or an RFC 3339 time.
func markerTime(v string) (time.Time, error) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(n, 0).UTC(), nil
	}
	return time.Parse(time.RFC3339, v)
}

// markerWindow reads from and to (default: the last 24 hours).
func markerWindow(r *http.Request, now time.Time) (from, to time.Time, err error) {
	to = now
	if v := r.URL.Query().Get("to"); v != "" {
		if to, err = markerTime(v); err != nil {
			return from, to, errors.New("to: a unix time in seconds or an RFC 3339 time")
		}
	}
	from = to.Add(-24 * time.Hour)
	if v := r.URL.Query().Get("from"); v != "" {
		if from, err = markerTime(v); err != nil {
			return from, to, errors.New("from: a unix time in seconds or an RFC 3339 time")
		}
	}
	if !from.Before(to) {
		return from, to, errors.New("from must be before to")
	}
	if to.Sub(from) > markersMaxSpan {
		return from, to, errors.New("the window is at most 31 days")
	}
	return from, to, nil
}

// classifyDeploy names what a deploy record changed against the one
// before (prev nil: the first one). earlier are the images deployed
// before prev.
func classifyDeploy(prev, cur *store.Deploy, earlier []string) (kind, detail string) {
	if prev == nil {
		return "deploy", ""
	}
	changes := specChanges(prev.Spec, cur.Spec)
	all := func(ok func(string) bool) bool {
		if len(changes) == 0 {
			return false
		}
		for _, c := range changes {
			if !ok(c.Path) {
				return false
			}
		}
		return true
	}
	for _, c := range changes {
		if strings.HasPrefix(c.Path, "paused.") {
			if c.Kind == "added" {
				return "pause", ""
			}
			if c.Kind == "removed" {
				return "resume", ""
			}
		}
	}
	sleepPath := func(p string) bool {
		return strings.HasPrefix(p, "sleeping.") || strings.HasPrefix(p, "woken.") || strings.HasPrefix(p, "slept.")
	}
	if all(sleepPath) {
		for _, c := range changes {
			if strings.HasPrefix(c.Path, "sleeping.") && c.Kind == "added" {
				return "sleep", strings.TrimPrefix(c.Path, "sleeping.")
			}
		}
		return "wake", ""
	}
	if all(func(p string) bool { return p == "restarted" }) {
		return "restart", ""
	}
	scalePath := func(p string) bool {
		if strings.HasPrefix(p, "scheduled.") {
			return true
		}
		_, rest, ok := strings.Cut(p, "]")
		return strings.HasPrefix(p, "services[") && ok && (rest == ".count" || strings.HasPrefix(rest, ".autoscale."))
	}
	if all(scalePath) {
		var parts []string
		for _, c := range changes {
			if svc, rest, ok := strings.Cut(strings.TrimPrefix(c.Path, "services["), "]"); ok && rest == ".count" && strings.HasPrefix(c.Path, "services[") {
				parts = append(parts, fmt.Sprintf("%s %s → %s", svc, orZero(c.From), orZero(c.To)))
			}
		}
		return "scale", strings.Join(parts, ", ")
	}
	if cur.Image != prev.Image && slices.Contains(earlier, cur.Image) {
		return "rollback", ""
	}
	return "deploy", ""
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

// deployMarkers turns an app's deploy records (oldest first) into
// markers inside [from, to].
func deployMarkers(rs []*store.Deploy, from, to time.Time) []Marker {
	out := []Marker{}
	var images []string // deployed before rs[i-1]
	for i, d := range rs {
		var prev *store.Deploy
		if i > 0 {
			prev = rs[i-1]
		}
		if d.Time.Before(from) || d.Time.After(to) {
			if prev != nil {
				images = append(images, prev.Image)
			}
			continue
		}
		kind, detail := classifyDeploy(prev, d, images)
		if prev != nil {
			images = append(images, prev.Image)
		}
		v := d.JobVersion
		out = append(out, Marker{Time: d.Time, Kind: kind, By: d.By, Version: &v, Image: d.Image, Commit: d.Commit, Detail: detail})
	}
	return out
}

// eventMarkers turns events (oldest first) about id into markers inside
// [from, to]. Events of what the deploy records hold are taken only
// before covered (the oldest record kept; zero: no records).
func eventMarkers(evs []store.Event, id string, from, to, covered time.Time) []Marker {
	out := []Marker{}
	old := func(t time.Time) bool { return covered.IsZero() || t.Before(covered) }
	for _, e := range evs {
		if e.Name != id || e.Time.Before(from) || e.Time.After(to) {
			continue
		}
		m := Marker{Time: e.Time, By: e.User}
		switch e.Type {
		case "deploy_failed", "deploy_rolled_back":
			m.Kind, m.Detail = "failed", e.Detail
		case "deploy_succeeded":
			if !old(e.Time) {
				continue
			}
			m.Kind = "deploy"
		case "app_paused", "app_resumed", "app_sleep", "app_wake":
			if !old(e.Time) {
				continue
			}
			m.Kind = map[string]string{"app_paused": "pause", "app_resumed": "resume", "app_sleep": "sleep", "app_wake": "wake"}[e.Type]
			m.Detail = e.Detail
		case "db_updated":
			m.Kind, m.Detail = "update", e.Detail
		case "db_moved":
			m.Kind, m.Detail = "move", e.Detail
		case "db_failover":
			m.Kind, m.Detail = "failover", e.Detail
		case "db_refreshed":
			m.Kind, m.Detail = "refresh", e.Detail
		case "audit":
			switch {
			case strings.HasSuffix(e.Path, "/restart"):
				m.Kind = "restart"
			case strings.HasSuffix(e.Path, "/restore"):
				m.Kind = "restore"
			default:
				m.Kind = "change"
			}
		default:
			continue
		}
		out = append(out, m)
	}
	return out
}

// markersView is the answer of the markers routes.
type markersView struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Markers   []Marker  `json:"markers"` // oldest first
	Truncated bool      `json:"truncated,omitempty"`
}

func finishMarkers(from, to time.Time, ms []Marker) markersView {
	slices.SortStableFunc(ms, func(a, b Marker) int { return a.Time.Compare(b.Time) })
	v := markersView{From: from, To: to, Markers: ms}
	if len(ms) > markersMax {
		v.Markers, v.Truncated = ms[len(ms)-markersMax:], true
	}
	return v
}

// appMarkers: GET /api/apps/{name}/markers?from=&to=.
func (s *Server) appMarkers(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	from, to, err := markerWindow(r, time.Now().UTC())
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	evs, err := s.markerEvents(from)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var covered time.Time
	if len(rs) > 0 {
		covered = rs[0].Time
	}
	ms := append(deployMarkers(rs, from, to), eventMarkers(evs, a.ID, from, to, covered)...)
	writeJSON(w, finishMarkers(from, to, ms))
}

// dbMarkers: GET /api/addons/{name}/markers?from=&to=.
func (s *Server) dbMarkers(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	from, to, err := markerWindow(r, time.Now().UTC())
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	evs, err := s.markerEvents(from)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, finishMarkers(from, to, eventMarkers(evs, d.ID, from, to, time.Time{})))
}
