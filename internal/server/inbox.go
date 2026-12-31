package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// The in-app inbox: what concerns the signed-in user, in the UI. It stores
// no items of its own: it is a view over the event log (filtered by the
// user's personal notification subscriptions or, without any, by a
// default of their own deploys, approvals and access requests, tokens and
// invites), plus what waits for the user right now (approvals they may
// give, access requests they may decide, open incidents that paged them).
// Only how far the user has read is stored (flotila/inbox/<user>).

const (
	inboxLimit    = 50
	inboxLimitMax = 100
	// inboxUnreadScan: the unread count looks at most this many of the
	// newest events, and counts at most inboxUnreadMax.
	inboxUnreadScan = 500
	inboxUnreadMax  = 100
	inboxIDsMax     = 100
)

// inboxPersonal are events about one user (the event's user, or its name
// for sign-in events), shown to that user whatever the subscriptions.
var inboxPersonal = []string{"token_expiring", "token_expired", "token_dormant", "account_dormant", "invite_accepted", "auth_new_device", "auth_failures", "comment_mention"}

// inboxLive: event types the inbox shows from the live records instead
// (what waits for the user), so they are not listed twice.
var inboxLive = []string{"admin_approval_requested", "approval_requested", "approval_partial", "access_requested", "incident_opened", "incident_acknowledged", "incident_resolved"}

// inboxDefault: without subscriptions, these events of the user's own
// doing (the event's user) are shown.
var inboxDefault = append([]string{"admin_approval_decided", "approval_decided", "access_decided", "scheduled_deploy_done", "scheduled_deploy_failed"}, mineEvents...)

var inboxIDRe = regexp.MustCompile(`^(e[0-9]{1,20}|(approval|access|incident|admin-approval)/[A-Za-z0-9_.-]{1,160})$`)

type inboxItem struct {
	ID      string    `json:"id"`            // e<seq> | approval/<id> | access/<id> | incident/<id> | admin-approval/<id>
	Seq     uint64    `json:"seq,omitempty"` // events: the event's number
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // the event type, or approval_waiting | access_waiting | incident_paged | admin_approval_waiting
	Project string    `json:"project,omitempty"`
	Name    string    `json:"name,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	Link    string    `json:"link,omitempty"` // the UI page of its object (#/...)
	Read    bool      `json:"read"`
	// Waiting: the user is asked to act (approve, decide, acknowledge).
	Waiting  bool `json:"waiting,omitempty"`
	Resolved bool `json:"resolved,omitempty"` // alerts: the condition cleared
	// Runbook: a firing alert's (or a paging incident's) runbook link.
	Runbook string `json:"runbook,omitempty"`
}

// inboxView decides what of the log one user's inbox shows.
type inboxView struct {
	s     *Server
	id    identity
	prefs *store.NotifyPrefs
}

func (v *inboxView) wants(e *store.Event) bool {
	name := v.id.Name
	if e.Type == "audit" || e.Type == "test" || e.Type == "digest" || slices.Contains(inboxLive, e.Type) {
		return false
	}
	if e.Type == "suspicious_activity" { // admins' whatever they subscribe to
		return v.id.everywhere() && v.id.base.Allows(auth.Admin)
	}
	if slices.Contains(inboxPersonal, e.Type) {
		if strings.HasPrefix(e.Type, "auth_") {
			return e.Project == "" && e.Name == name
		}
		if e.Type == "comment_mention" { // while the user still sees the project
			return e.User == name && v.id.sees(e.Project)
		}
		return e.User == name
	}
	if e.Project != "" && !v.id.sees(e.Project) {
		return false
	}
	ev := event{Event: e.Type, Project: e.Project}
	if len(v.prefs.Subscriptions) == 0 {
		return e.User == name && slices.Contains(inboxDefault, e.Type)
	}
	for _, sub := range v.prefs.Subscriptions {
		if !subMatches(sub, ev) {
			continue
		}
		if sub.OnlyMine && slices.Contains(mineEvents, e.Type) && e.User != name {
			continue
		}
		return v.s.mayHear(v.id, ev)
	}
	return false
}

// inboxLink is the UI page of an event's object.
func inboxLink(e *store.Event) string {
	switch {
	case strings.HasPrefix(e.Type, "token_") || strings.HasPrefix(e.Type, "auth_") || e.Type == "account_dormant":
		return "#/account"
	case e.Type == "suspicious_activity":
		return "#/security"
	case e.Type == "invite_accepted" || strings.HasPrefix(e.Type, "admin_approval_"):
		return "#/users"
	case strings.HasPrefix(e.Type, "approval_"):
		return "#/approvals"
	case strings.HasPrefix(e.Type, "access_"):
		return "#/access"
	case strings.HasPrefix(e.Type, "comment_"):
		return cmpOr(commentLink(e.Name), "#/events")
	case e.Name == "" || !strings.Contains(e.Name, app.Sep):
		if e.Project != "" {
			return "#/events?project=" + e.Project
		}
		return "#/events"
	case strings.HasPrefix(e.Type, "drill_") && strings.HasPrefix(e.Detail, volumeDrillMark):
		return "#/apps/" + e.Name + "/backups" // an app's volume drill (voldrills.go)
	case strings.HasPrefix(e.Type, "db_") || strings.HasPrefix(e.Type, "backup_") || strings.HasPrefix(e.Type, "drill_"):
		return "#/addons/" + e.Name
	}
	return "#/apps/" + e.Name
}

func eventItem(e store.Event, st *store.InboxState) inboxItem {
	id := "e" + strconv.FormatUint(e.Seq, 10)
	return inboxItem{ID: id, Seq: e.Seq, Time: e.Time, Kind: e.Type, Project: e.Project, Name: e.Name, Detail: e.Detail,
		Link: inboxLink(&e), Read: st.IsRead(e.Seq, id, e.Time), Resolved: e.Resolved, Runbook: e.Runbook}
}

// waiting lists what waits for the user now, newest first.
func (v *inboxView) waiting(st *store.InboxState, now time.Time) []inboxItem {
	var out []inboxItem
	add := func(it inboxItem) {
		it.Waiting, it.Read = true, st.IsRead(0, it.ID, it.Time)
		out = append(out, it)
	}
	if aps, err := v.s.store.ListApprovals(); err == nil {
		for _, a := range aps {
			if a.Status != store.ApprovalPending || !v.id.sees(a.Project) || a.ApprovedBy(v.id.Name) || v.s.mayApprove(v.id, a) != nil {
				continue
			}
			add(inboxItem{ID: "approval/" + a.ID, Time: a.Requested, Kind: "approval_waiting", Project: a.Project, Name: a.Target,
				Detail: fmt.Sprintf("%s in %s, asked by %s", cmpOr(a.Summary, a.Action+" "+a.Target), a.Environment, a.RequestedBy), Link: "#/approvals"})
		}
	}
	for _, a := range v.s.adminApprovalsWaiting(v.id, now) {
		add(inboxItem{ID: "admin-approval/" + a.ID, Time: a.Requested, Kind: "admin_approval_waiting", Name: a.RequestedBy,
			Detail: fmt.Sprintf("%s, asked by %s (two-person rule)", a.Summary, a.RequestedBy), Link: "#/users/security"})
	}
	if acs, err := v.s.store.ListAccess(); err == nil {
		for _, a := range acs {
			if !a.Open(now) || !v.id.sees(a.Project) || v.s.mayDecide(v.id, a) != nil {
				continue
			}
			add(inboxItem{ID: "access/" + a.ID, Time: a.Created, Kind: "access_waiting", Project: a.Project, Name: a.User,
				Detail: accessWaiting(a), Link: "#/access"})
		}
	}
	if ins, err := v.s.store.ListOncallIncidents(); err == nil {
		for _, in := range ins {
			if !in.Open() || !in.Acked.IsZero() || !v.id.sees(in.Project) ||
				!slices.Contains(in.Paged, store.PageTarget{Type: "user", Name: v.id.Name}) {
				continue
			}
			t := in.Started
			for _, n := range in.Log {
				if n.Kind == "page" && n.Target == v.id.Name {
					t = n.Time
					break
				}
			}
			add(inboxItem{ID: "incident/" + in.ID, Time: t, Kind: "incident_paged", Project: in.Project, Name: in.Name,
				Detail: in.Detail, Link: "#/incidents/" + in.ID, Runbook: in.Runbook})
		}
	}
	slices.SortFunc(out, func(a, b inboxItem) int { return b.Time.Compare(a.Time) })
	return out
}

// inboxUser: the caller's own user account, its view and read state.
// ok false and no error: an identity without an account (root, open).
func (s *Server) inboxUser(r *http.Request) (*inboxView, *store.InboxState, bool, error) {
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		return nil, nil, false, nil
	}
	p, err := s.store.NotifyPrefsOf(id.Name)
	if err != nil {
		return nil, nil, false, err
	}
	st, _, err := s.store.InboxStateOf(id.Name)
	if err != nil {
		return nil, nil, false, err
	}
	return &inboxView{s: s, id: id, prefs: p}, st, true, nil
}

// unread counts the unread items: what waits, and the newest events.
func (v *inboxView) unread(st *store.InboxState, waiting []inboxItem, latest uint64) (int, error) {
	n := 0
	for _, it := range waiting {
		if !it.Read {
			n++
		}
	}
	from := st.LastRead
	if latest > inboxUnreadScan && from < latest-inboxUnreadScan {
		from = latest - inboxUnreadScan
	}
	evs, _, err := v.s.store.EventsAfter(from, inboxUnreadMax, func(e *store.Event) bool {
		return !slices.Contains(st.Read, "e"+strconv.FormatUint(e.Seq, 10)) && v.wants(e)
	})
	if err != nil {
		return 0, err
	}
	return min(n+len(evs), inboxUnreadMax), nil
}

// getInbox: GET /api/me/inbox?cursor=&limit= (own only). Newest first;
// what waits for the user comes on the first page (no cursor) only.
func (s *Server) getInbox(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := inboxLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > inboxLimitMax {
			httpErr(w, 400, fmt.Errorf("limit: 1-%d", inboxLimitMax))
			return
		}
		limit = n
	}
	var cursor uint64
	if v := q.Get("cursor"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil || n == 0 {
			httpErr(w, 400, errors.New("cursor: an event number"))
			return
		}
		cursor = n
	}
	v, st, ok, err := s.inboxUser(r)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !ok {
		writeJSON(w, map[string]any{"items": []inboxItem{}, "next": 0, "unread": 0, "available": false})
		return
	}
	now := time.Now().UTC()
	latest, err := s.store.LatestEventSeq()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	waiting := v.waiting(st, now)
	items := []inboxItem{}
	if cursor == 0 {
		items = append(items, waiting...)
	}
	evs, next, err := s.store.EventsBefore(cursor, limit, v.wants)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, e := range evs {
		items = append(items, eventItem(e, st))
	}
	unread, err := v.unread(st, waiting, latest)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"items": items, "next": next, "unread": unread, "latest": latest, "available": true})
}

// markInboxRead: POST /api/me/inbox/read {"ids":[...]} or {"all":true}.
func (s *Server) markInboxRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !req.All && len(req.IDs) == 0 {
		httpErr(w, 422, errors.New("ids or all"))
		return
	}
	if len(req.IDs) > inboxIDsMax {
		httpErr(w, 422, fmt.Errorf("ids: at most %d", inboxIDsMax))
		return
	}
	for _, id := range req.IDs {
		if !inboxIDRe.MatchString(id) {
			httpErr(w, 422, fmt.Errorf("ids: %q is no inbox item", truncate(id, 40)))
			return
		}
	}
	v, _, ok, err := s.inboxUser(r)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !ok {
		httpErr(w, 422, errors.New("this identity is not a user account"))
		return
	}
	now := time.Now().UTC()
	latest, err := s.store.LatestEventSeq()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	st, err := s.store.UpdateInbox(v.id.Name, func(st *store.InboxState) {
		if req.All {
			st.LastRead, st.ReadAt, st.Read = max(st.LastRead, latest), now, nil
			return
		}
		for _, id := range req.IDs {
			if seq, err := strconv.ParseUint(strings.TrimPrefix(id, "e"), 10, 64); err == nil && id[0] == 'e' && seq <= st.LastRead {
				continue
			}
			if !slices.Contains(st.Read, id) {
				st.Read = append(st.Read, id)
			}
		}
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	unread, err := v.unread(st, v.waiting(st, now), latest)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"unread": unread})
}

func accessWaiting(a *store.AccessRequest) string {
	if a.Session() {
		return fmt.Sprintf("%s asks for sessions in %s for %dm: %s", a.User, a.Target, a.Minutes, a.Reason)
	}
	return fmt.Sprintf("%s asks for %s in %s for %dh: %s", a.User, a.Role, a.Project, a.Hours, a.Reason)
}
