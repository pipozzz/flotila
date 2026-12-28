package server

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// The activity timeline of an app (GET /api/apps/{name}/activity): one
// list, newest first, of what happened to it. Nothing new is stored: the
// items come from the app's deploy records (classified like the chart
// markers, markers.go, with a summary of what changed), its env history
// (key names only), its on-call incidents and the event log (builds,
// failed deploys, verification, approvals, alerts, cron failures,
// restarts, notes and other API writes naming the app). Event details
// are those GET /api/events shows; no log lines are read.
//
// Items are ordered by (time, key), both descending; the cursor names the
// last item returned, so a page never repeats or skips one, plus where in
// the event log to resume reading.

// ActivityItem is one entry of an app's timeline.
type ActivityItem struct {
	Key     string    `json:"key"` // unique within the app's timeline
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`  // what happened (deploy, rollback, build_failed, env, ...)
	Group   string    `json:"group"` // the filter it belongs to (activityGroups)
	Title   string    `json:"title"`
	Detail  string    `json:"detail,omitempty"`
	By      string    `json:"by,omitempty"`
	Version *uint64   `json:"version,omitempty"` // deploys: the job version
	Image   string    `json:"image,omitempty"`
	Commit  string    `json:"commit,omitempty"`
	// Deploys: the settings that changed against the deploy before
	// (paths like services[web].cpu, env.API_KEY), at most activityChanges,
	// and how many more there were.
	Changes     []string `json:"changes,omitempty"`
	ChangesMore int      `json:"changes_more,omitempty"`
	// Env changes: key names, never values.
	Added    []string `json:"added,omitempty"`
	Changed  []string `json:"changed,omitempty"`
	Removed  []string `json:"removed,omitempty"`
	Resolved bool     `json:"resolved,omitempty"` // alerts: the condition cleared
	Link     string   `json:"link,omitempty"`     // the UI page with its detail
	seq      uint64   // event log items: the event's number
}

// activityGroups are the filters (?kinds=).
var activityGroups = []string{"deploy", "build", "env", "scale", "restart", "alert", "incident", "approval", "cron", "notes", "other"}

const (
	activityLimit    = 50
	activityLimitMax = 200
	activityChanges  = 8
	activityScans    = 10 // EventsBefore calls per page (each reads at most 20 segments: the whole log)
)

// activityWrites: what a write about an app was, by its method and the
// route's first part under /api/apps/{id}.
var activityWrites = map[string]string{
	"POST clone":       "Cloned",
	"POST build":       "Build started",
	"POST source":      "Source uploaded",
	"POST release":     "Release command retried",
	"POST undo":        "Last change undone",
	"POST sleep":       "Put to sleep",
	"POST wake":        "Woken up",
	"POST cron":        "Cron run started",
	"POST runs":        "One-off run started",
	"DELETE runs":      "One-off run stopped",
	"POST hooks":       "Deploy hook created",
	"DELETE hooks":     "Deploy hook deleted",
	"POST scheduled":   "Deploy scheduled",
	"DELETE scheduled": "Scheduled deploy cancelled",
	"POST backups":     "Backup started",
	"POST restore":     "Restore started",
	"PUT files":        "Files copied in",
	"DELETE images":    "Build image deleted",
}

// activityCursor is where a page ends.
type activityCursor struct {
	Time time.Time
	Key  string
	Seq  uint64 // read the event log before this (0: from the newest)
}

func (c activityCursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s|%d", c.Time.UnixNano(), c.Key, c.Seq)))
}

func parseActivityCursor(v string) (activityCursor, error) {
	var c activityCursor
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return c, errors.New("before: not a cursor of this endpoint")
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 3 {
		return c, errors.New("before: not a cursor of this endpoint")
	}
	ns, err1 := strconv.ParseInt(parts[0], 10, 64)
	seq, err2 := strconv.ParseUint(parts[2], 10, 64)
	if err1 != nil || err2 != nil || parts[1] == "" {
		return c, errors.New("before: not a cursor of this endpoint")
	}
	return activityCursor{Time: time.Unix(0, ns).UTC(), Key: parts[1], Seq: seq}, nil
}

// older reports whether it comes after the cursor (zero: the start).
func (c activityCursor) older(t time.Time, key string) bool {
	if c.Key == "" {
		return true
	}
	if !t.Equal(c.Time) {
		return t.Before(c.Time)
	}
	return key < c.Key
}

// activityNewer orders items newest first.
func activityNewer(a, b ActivityItem) int {
	if c := b.Time.Compare(a.Time); c != 0 {
		return c
	}
	return strings.Compare(b.Key, a.Key)
}

func activityGroupOf(kind string) string {
	switch kind {
	case "deploy", "rollback", "failed", "verified", "scheduled", "release_failed":
		return "deploy"
	case "build", "build_failed", "build_skipped":
		return "build"
	case "scale", "pause", "resume", "sleep", "wake":
		return "scale"
	case "env", "restart", "alert", "incident", "approval", "cron", "notes":
		return kind
	}
	return "other"
}

var activityTitles = map[string]string{
	"deploy": "Deployed", "rollback": "Rolled back", "restart": "Redeployed", "scale": "Scaled",
	"pause": "Paused", "resume": "Resumed", "sleep": "Went to sleep", "wake": "Woke up",
}

// activityDeploys turns deploy records (oldest first) into items.
func activityDeploys(id string, rs []*store.Deploy) []ActivityItem {
	out := make([]ActivityItem, 0, len(rs))
	var images []string // deployed before rs[i-1]
	for i, d := range rs {
		var prev *store.Deploy
		if i > 0 {
			prev = rs[i-1]
		}
		kind, detail := classifyDeploy(prev, d, images)
		if prev != nil {
			images = append(images, prev.Image)
		}
		v := d.JobVersion
		it := ActivityItem{Key: fmt.Sprintf("d:%06d", d.Seq), Time: d.Time, Kind: kind, Group: activityGroupOf(kind),
			Title: activityTitles[kind] + fmt.Sprintf(" (version %d)", v), Detail: detail, By: d.By, Version: &v,
			Image: d.Image, Commit: d.Commit, Link: "#/apps/" + id + "/deploys"}
		if prev != nil && kind == "deploy" {
			for _, c := range specChanges(prev.Spec, d.Spec) {
				if len(it.Changes) < activityChanges {
					it.Changes = append(it.Changes, c.Path)
				} else {
					it.ChangesMore++
				}
			}
		}
		out = append(out, it)
	}
	return out
}

// activityEnv turns env history versions into items.
func activityEnv(id string, vs []store.EnvVersion) []ActivityItem {
	out := make([]ActivityItem, 0, len(vs))
	for _, v := range vs {
		it := ActivityItem{Key: fmt.Sprintf("v:%06d", v.Version), Time: v.Time, Kind: "env", Group: "env",
			Title: fmt.Sprintf("Env changed (version %d)", v.Version), By: v.By,
			Added: v.Added, Changed: v.Changed, Removed: v.Removed, Link: "#/apps/" + id + "/config"}
		if v.Restored > 0 {
			it.Detail = fmt.Sprintf("restored from version %d", v.Restored)
		}
		if len(v.Rotated) > 0 {
			it.Detail = "rotated " + strings.Join(v.Rotated, ", ")
		}
		out = append(out, it)
	}
	return out
}

// activityIncidents turns the app's on-call incidents into items: opened,
// acknowledged, resolved.
func activityIncidents(id string, ins []*store.OncallIncident) []ActivityItem {
	var out []ActivityItem
	for _, in := range ins {
		if in.Name != id {
			continue
		}
		link := "#/incidents/" + in.ID
		detail := strings.TrimSpace(in.Event + ": " + in.Detail)
		out = append(out, ActivityItem{Key: "i:" + in.ID + ":1", Time: in.Started, Kind: "incident", Group: "incident",
			Title: "Incident opened", Detail: detail, Link: link})
		if !in.Acked.IsZero() {
			out = append(out, ActivityItem{Key: "i:" + in.ID + ":2", Time: in.Acked, Kind: "incident", Group: "incident",
				Title: "Incident acknowledged", By: in.AckedBy, Detail: detail, Link: link})
		}
		if !in.Resolved.IsZero() {
			out = append(out, ActivityItem{Key: "i:" + in.ID + ":3", Time: in.Resolved, Kind: "incident", Group: "incident",
				Title: "Incident resolved", Detail: detail, Link: link, Resolved: true})
		}
	}
	return out
}

// activityEvent turns an event about the app into an item. Events of what
// the deploy records hold are taken only before covered (the oldest
// record kept; zero: no records), incidents come from their records.
func activityEvent(e *store.Event, a *app.App, covered time.Time) (ActivityItem, bool) {
	id := a.ID
	if e.Name != id {
		return ActivityItem{}, false
	}
	old := covered.IsZero() || e.Time.Before(covered)
	it := ActivityItem{Key: fmt.Sprintf("e:%020d", e.Seq), Time: e.Time, By: e.User, Detail: e.Detail, seq: e.Seq}
	set := func(kind, title, link string) {
		it.Kind, it.Group, it.Title, it.Link = kind, activityGroupOf(kind), title, link
	}
	deploys, builds := "#/apps/"+id+"/deploys", "#/apps/"+id+"/builds"
	switch e.Type {
	case "deploy_succeeded":
		if !old {
			return it, false
		}
		set("deploy", "Deployed", deploys)
	case "app_paused", "app_resumed", "app_sleep", "app_wake":
		if !old {
			return it, false
		}
		k := map[string]string{"app_paused": "pause", "app_resumed": "resume", "app_sleep": "sleep", "app_wake": "wake"}[e.Type]
		set(k, activityTitles[k], "")
	case "deploy_failed":
		set("failed", "Deploy failed", deploys)
	case "deploy_rolled_back":
		set("failed", "Deploy rolled back: its alerts fired", deploys)
	case "deploy_verified":
		set("verified", "Deploy verified", deploys)
	case "deploy_scheduled":
		set("scheduled", "Deploy scheduled", "")
	case "scheduled_deploy_done":
		set("scheduled", "Scheduled deploy sent", "")
	case "scheduled_deploy_failed":
		set("scheduled", "Scheduled deploy failed", "")
	case "release_failed":
		set("release_failed", "Release command failed", "#/apps/"+id+"/release")
	case "build_succeeded":
		set("build", "Build succeeded", builds)
	case "build_failed":
		set("build_failed", "Build failed", builds)
	case "build_skipped":
		set("build_skipped", "Build skipped", builds)
	case "base_image_updated":
		set("build", "Newer base image", builds)
	case "cron_failed":
		set("cron", "Cron run failed", "#/apps/"+id+"/cron")
	case "approval_requested":
		set("approval", "Approval requested", "#/approvals")
	case "approval_partial":
		set("approval", "Partly approved", "#/approvals")
	case "approval_decided":
		set("approval", "Approval decided", "#/approvals")
	case "incident_opened", "incident_acknowledged", "incident_resolved":
		return it, false // from the incident records
	case "audit":
		if e.Status >= 300 || e.Method == "" {
			return it, false
		}
		rest := strings.TrimPrefix(e.Path, "/api/apps/"+id)
		switch {
		case !strings.HasPrefix(e.Path, "/api/apps/"+id):
			set("change", e.Method+" "+e.Path, "")
		case e.Method == http.MethodPost && rest == "/restart":
			set("restart", "Restarted in place", "")
		case e.Method == http.MethodPut && rest == "/notes":
			set("notes", "Notes edited", "#/apps/"+id)
		case rest == "" && (e.Method == http.MethodPut || e.Method == http.MethodPatch):
			if !old {
				return it, false // a deploy record (and the env history) says what changed
			}
			set("change", "Settings changed", "")
		case e.Method == http.MethodPost && (rest == "/pause" || rest == "/resume"):
			return it, false // app_paused, app_resumed
		default:
			seg, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
			title := activityWrites[e.Method+" "+seg]
			set("change", cmp.Or(title, e.Method+" "+cmp.Or(rest, "/")), "")
		}
		it.Detail = ""
		// The audit's change set (#827): the paths that changed.
		it.ChangesMore = e.ChangesMore
		for _, c := range e.Changes {
			if len(it.Changes) < activityChanges {
				it.Changes = append(it.Changes, c.Path)
			} else {
				it.ChangesMore++
			}
		}
	default:
		if slices.Contains(alertEvents, e.Type) {
			set("alert", "Alert "+e.Type, "")
			if e.Resolved {
				it.Title += " resolved"
				it.Resolved = true
			}
			return it, true
		}
		set(e.Type, strings.ReplaceAll(e.Type, "_", " "), "#/events?type="+e.Type)
		it.Title = strings.ToUpper(it.Title[:1]) + it.Title[1:]
	}
	return it, true
}

// activityPage is the answer of the activity route.
type activityPage struct {
	Items  []ActivityItem `json:"items"` // newest first
	Next   string         `json:"next,omitempty"`
	Groups []string       `json:"groups"`
}

// activityOptions are what a page asks for.
type activityOptions struct {
	Before activityCursor
	Limit  int
	Groups []string // empty: all
}

func parseActivityOptions(r *http.Request) (activityOptions, error) {
	q := r.URL.Query()
	o := activityOptions{Limit: activityLimit}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > activityLimitMax {
			return o, fmt.Errorf("limit: 1-%d", activityLimitMax)
		}
		o.Limit = n
	}
	if v := q.Get("before"); v != "" {
		c, err := parseActivityCursor(v)
		if err != nil {
			return o, err
		}
		o.Before = c
	}
	if v := q.Get("kinds"); v != "" {
		for _, k := range strings.Split(v, ",") {
			if !slices.Contains(activityGroups, k) {
				return o, fmt.Errorf("kinds: unknown kind %q (one of %s)", k, strings.Join(activityGroups, ", "))
			}
			o.Groups = append(o.Groups, k)
		}
	}
	return o, nil
}

// activity builds one page of an app's timeline.
func (s *Server) activity(a *app.App, o activityOptions) (activityPage, error) {
	want := func(it ActivityItem) bool {
		return (len(o.Groups) == 0 || slices.Contains(o.Groups, it.Group)) && o.Before.older(it.Time, it.Key)
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		return activityPage{}, err
	}
	var covered time.Time
	if len(rs) > 0 {
		covered = rs[0].Time
	}
	var items []ActivityItem
	for _, it := range activityDeploys(a.ID, rs) {
		if want(it) {
			items = append(items, it)
		}
	}
	if vs, err := s.store.EnvHistory(a.ID); err == nil {
		for _, it := range activityEnv(a.ID, vs) {
			if want(it) {
				items = append(items, it)
			}
		}
	}
	if ins, err := s.store.ListOncallIncidents(); err == nil {
		for _, it := range activityIncidents(a.ID, ins) {
			if want(it) {
				items = append(items, it)
			}
		}
	}
	// The event log, newest first, until a page and one more are found:
	// anything older in the log is older than the page's last item.
	var evItems []ActivityItem
	keep := func(e *store.Event) bool {
		it, ok := activityEvent(e, a, covered)
		if ok && want(it) {
			evItems = append(evItems, it)
		}
		return false
	}
	before := o.Before.Seq
	for range activityScans {
		_, next, err := s.store.EventsBefore(before, 1<<30, keep)
		if err != nil {
			return activityPage{}, err
		}
		if next == 0 || len(evItems) > o.Limit {
			break
		}
		before = next
	}
	items = append(items, evItems...)
	slices.SortFunc(items, activityNewer)
	page := activityPage{Items: items, Groups: activityGroups}
	if len(items) > o.Limit {
		page.Items = items[:o.Limit]
		last := page.Items[o.Limit-1]
		c := activityCursor{Time: last.Time, Key: last.Key, Seq: o.Before.Seq}
		// Resume the log a segment above the page's oldest event: events
		// are appended in about time order, the cursor drops repeats.
		for i := len(page.Items) - 1; i >= 0; i-- {
			if sq := page.Items[i].seq; sq > 0 {
				c.Seq = sq + store.EventsPerSegment
				if o.Before.Seq != 0 {
					c.Seq = min(c.Seq, o.Before.Seq)
				}
				break
			}
		}
		page.Next = c.String()
	}
	if page.Items == nil {
		page.Items = []ActivityItem{}
	}
	return page, nil
}

// appActivity: GET /api/apps/{name}/activity?before=&limit=&kinds=.
func (s *Server) appActivity(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	o, err := parseActivityOptions(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	page, err := s.activity(a, o)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, page)
}
