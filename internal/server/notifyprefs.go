package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Personal notification preferences: a user subscribes to events of
// projects they see and has them delivered to their own email or contact
// methods, not to a team's channel. The notify loop delivers them right
// after the channels, from the same claimed list of fresh events, so the
// claim that keeps two replicas (or a restart) from sending an event twice
// covers each user too. Who may see what is checked at delivery: losing
// access to a project stops its notices at once.
//
// Quiet hours hold notices (flotila/notify-held/<user>) until they end,
// then send one summary; alerts in a project where the user is on call
// right now go through anyway.

// mineEvents: the events only_mine narrows to the user's own deploys.
var mineEvents = []string{"deploy_failed", "deploy_succeeded", "deploy_verified", "deploy_rolled_back"}

// prefEvent: "alerts" stands for every alert kind (alertEvents).
const prefAlerts = "alerts"

// prefEvents are the events a user may subscribe to: the channels' events
// (the sign-in ones always go to the user) plus "alerts".
var prefEvents = func() []string {
	out := []string{prefAlerts}
	for _, e := range notifyEvents {
		if e != "auth_new_device" && e != "auth_failures" {
			out = append(out, e)
		}
	}
	// Mentions in comments (comments.go) reach the mentioned user only.
	return append(out, "comment_mention")
}()

const (
	prefSubsMax = 20
	prefDetail  = 300 // characters of each held notice's detail
)

// validPrefs checks preferences against what the user may see and the
// contact methods they have.
func (s *Server) validPrefs(id identity, p *store.NotifyPrefs, contacts int) error {
	if len(p.Subscriptions) > prefSubsMax {
		return fmt.Errorf("at most %d subscriptions", prefSubsMax)
	}
	for i := range p.Subscriptions {
		sub := &p.Subscriptions[i]
		at := fmt.Sprintf("subscription %d", i+1)
		sub.Project = strings.TrimSpace(sub.Project)
		switch {
		case sub.Project == "":
			return fmt.Errorf("%s: project: a project or * for all", at)
		case sub.Project != "*":
			if _, err := s.store.GetProject(sub.Project); err != nil || !id.sees(sub.Project) {
				return fmt.Errorf("%s: no project %q", at, sub.Project)
			}
		}
		if len(sub.Events) == 0 {
			return fmt.Errorf("%s: events: at least one", at)
		}
		for _, e := range sub.Events {
			if !slices.Contains(prefEvents, e) {
				return fmt.Errorf("%s: event %q: one of %s", at, e, strings.Join(prefEvents, ", "))
			}
		}
		slices.Sort(sub.Events)
		sub.Events = slices.Compact(sub.Events)
		if len(sub.Via) == 0 {
			sub.Via = []string{"email"}
		}
		for _, v := range sub.Via {
			switch {
			case v == "email" || v == "contacts":
			case strings.HasPrefix(v, "contact-"):
				n, err := strconv.Atoi(strings.TrimPrefix(v, "contact-"))
				if err != nil || n < 1 || n > contacts {
					return fmt.Errorf("%s: via %q: you have %d contact methods", at, v, contacts)
				}
			default:
				return fmt.Errorf("%s: via %q: email, contacts or contact-<n>", at, v)
			}
		}
		slices.Sort(sub.Via)
		sub.Via = slices.Compact(sub.Via)
	}
	if q := p.Quiet; q != nil {
		f, ok1 := hhmm(q.From)
		t, ok2 := hhmm(q.To)
		if !ok1 || !ok2 || f == t {
			return errors.New("quiet: from and to as HH:MM, not equal")
		}
		if q.TimeZone != "" {
			if _, err := time.LoadLocation(q.TimeZone); err != nil {
				return fmt.Errorf("quiet: time_zone %q: an IANA time zone", q.TimeZone)
			}
		}
	}
	return nil
}

// inQuiet: t falls within the quiet hours.
func inQuiet(q *store.QuietHours, t time.Time) bool {
	if q == nil {
		return false
	}
	f, ok1 := hhmm(q.From)
	to, ok2 := hhmm(q.To)
	if !ok1 || !ok2 || f == to {
		return false
	}
	loc := time.UTC
	if l, err := time.LoadLocation(q.TimeZone); err == nil && q.TimeZone != "" {
		loc = l
	}
	lt := t.In(loc)
	m := lt.Hour()*60 + lt.Minute()
	if f < to {
		return m >= f && m < to
	}
	return m >= f || m < to
}

// subMatches: the subscription asks for e (who deployed aside).
func subMatches(sub store.NotifySub, e event) bool {
	if sub.Project != "*" && sub.Project != e.Project {
		return false
	}
	return slices.Contains(sub.Events, e.Event) || (slices.Contains(sub.Events, prefAlerts) && slices.Contains(alertEvents, e.Event))
}

// prefRun caches what one round of deliveries looks up more than once.
type prefRun struct {
	s        *Server
	now      time.Time
	chans    []*store.Channel
	deployBy map[string]string // app/version -> who
}

// deployer is who started the deploy of e's job version ("" = unknown).
func (pr *prefRun) deployer(e event) string {
	if !e.versioned {
		return ""
	}
	k := fmt.Sprintf("%s/%d", e.Name, e.version)
	if by, ok := pr.deployBy[k]; ok {
		return by
	}
	by := ""
	if rs, err := pr.s.store.Deploys(e.Name); err == nil {
		for _, r := range rs {
			if r.JobVersion == e.version {
				by = r.By
			}
		}
	}
	pr.deployBy[k] = by
	return by
}

// mayHear: the user may be told about e. Events of no project are the
// cluster's: admins only. Approvals and access requests: those who may
// decide them.
func (s *Server) mayHear(id identity, e event) bool {
	if e.Project == "" {
		return id.everywhere() && id.base.Allows(auth.Admin)
	}
	if !id.sees(e.Project) {
		return false
	}
	switch e.Event {
	case "approval_requested", "approval_partial":
		// Those who may still approve it.
		apID, _, _ := strings.Cut(strings.TrimPrefix(e.Key, "approval/"), "/")
		ap, _, err := s.store.GetApproval(apID)
		return err == nil && s.mayApprove(id, ap) == nil && !ap.ApprovedBy(id.Name)
	case "access_requested":
		all, _ := s.store.ListAccess()
		i := slices.IndexFunc(all, func(a *store.AccessRequest) bool { return "access/"+a.ID == e.Key })
		return i >= 0 && s.mayDecide(id, all[i]) == nil
	}
	return true
}

// onCallIn: the user is on call now in a schedule of the project.
func (s *Server) onCallIn(user, project string, now time.Time) bool {
	scs, err := s.store.ListSchedules()
	if err != nil {
		return false
	}
	for _, sc := range scs {
		if sc.Project == project {
			if u, _ := onCallAt(sc, now); u == user {
				return true
			}
		}
	}
	return false
}

// prefChannels turns via entries into channels to deliver to.
func (s *Server) prefChannels(user string, via []string, chans []*store.Channel) []*store.Channel {
	var out []*store.Channel
	add := func(c *store.Channel) {
		if !slices.ContainsFunc(out, func(x *store.Channel) bool { return x.Name == c.Name }) {
			out = append(out, c)
		}
	}
	cs, _ := s.store.Contacts(user)
	for _, v := range via {
		switch {
		case v == "email":
			for _, c := range s.userMail(user, chans) {
				add(c)
			}
		case v == "contacts" || strings.HasPrefix(v, "contact-"):
			n, _ := strconv.Atoi(strings.TrimPrefix(v, "contact-"))
			for i, c := range cs {
				if v != "contacts" && i+1 != n {
					continue
				}
				if ch, err := s.contactChannel(user, i, c); err == nil {
					add(ch)
				}
			}
		}
	}
	return out
}

// notifyUsers delivers fresh events to the users who subscribe to them.
// It runs after the notify state was claimed, on that replica only.
func (s *Server) notifyUsers(fresh []event, chans []*store.Channel, now time.Time) {
	users, err := s.store.NotifyPrefsUsers()
	if err != nil {
		users = nil
	}
	// Token events go to their owners, preferences or not.
	for _, e := range fresh {
		if e.owner != "" && !slices.Contains(users, e.owner) {
			users = append(users, e.owner)
		}
	}
	if len(users) == 0 {
		return
	}
	pr := &prefRun{s: s, now: now, chans: chans, deployBy: map[string]string{}}
	for _, name := range users {
		s.notifyUser(pr, name, fresh)
	}
}

func (s *Server) notifyUser(pr *prefRun, name string, fresh []event) {
	u, err := s.store.GetUser(name)
	if err != nil || u.Disabled {
		return
	}
	p, err := s.store.NotifyPrefsOf(name)
	owns := slices.ContainsFunc(fresh, func(e event) bool { return e.owner == name })
	if err != nil || (len(p.Subscriptions) == 0 && !owns) {
		return
	}
	id := s.identityFor(u, "notify", nil)
	var held []store.HeldNotice
	for _, e := range fresh {
		if e.silenced || e.Event == "test" || e.Event == "digest" || (e.owner != "" && e.owner != name) {
			continue // a token's events are its owner's only (channels aside)
		}
		var via []string
		for _, sub := range p.Subscriptions {
			if !subMatches(sub, e) {
				continue
			}
			if sub.OnlyMine && slices.Contains(mineEvents, e.Event) && pr.deployer(e) != name {
				continue
			}
			via = append(via, sub.Via...)
		}
		if e.owner == name && len(via) == 0 {
			via = []string{"email"} // the owner's own token: by email unless subscribed otherwise
		}
		if len(via) == 0 || (e.owner != name && !s.mayHear(id, e)) {
			continue
		}
		slices.Sort(via)
		via = slices.Compact(via)
		if inQuiet(p.Quiet, pr.now) && !(slices.Contains(alertEvents, e.Event) && s.onCallIn(name, e.Project, pr.now)) {
			held = append(held, store.HeldNotice{Time: e.Time, Event: e.Event, Name: e.Name, Project: e.Project,
				Detail: truncate(e.Detail, prefDetail), Via: via})
			continue
		}
		for _, c := range s.prefChannels(name, via, pr.chans) {
			if err := deliver(c, e); err != nil {
				slog.Warn("notify: delivery to a user failed", "user", name, "to", c.Name, "event", e.Event, "err", err)
			} else {
				slog.Info("notified a user", "user", name, "to", c.Name, "event", e.Event, "name", e.Name)
			}
		}
	}
	if len(held) > 0 {
		if err := s.store.HoldNotices(name, held); err != nil {
			slog.Warn("notify: hold for quiet hours", "user", name, "err", err)
		}
	}
}

// flushHeld sends what was held for users whose quiet hours are over, one
// summary each. Every replica may try: the check-and-set delete of the
// held notices decides which one sends.
func (s *Server) flushHeld(now time.Time) {
	users, err := s.store.HeldUsers()
	if err != nil || len(users) == 0 {
		return
	}
	var chans []*store.Channel
	for _, name := range users {
		p, err := s.store.NotifyPrefsOf(name)
		if err != nil || inQuiet(p.Quiet, now) {
			continue
		}
		hs, idx, err := s.store.HeldNotices(name)
		if err != nil || idx == 0 {
			continue
		}
		if err := s.store.TakeHeldNotices(name, idx); err != nil {
			continue // another replica took them
		}
		u, err := s.store.GetUser(name)
		if err != nil || u.Disabled || len(hs) == 0 {
			continue
		}
		if chans == nil {
			chans, _ = s.store.ListChannels()
		}
		e, via := heldSummary(hs, now)
		for _, c := range s.prefChannels(name, via, chans) {
			if err := deliver(c, e); err != nil {
				slog.Warn("notify: held notices to a user failed", "user", name, "to", c.Name, "err", err)
			}
		}
	}
}

// heldSummary is one message listing held notices, and where it goes.
func heldSummary(hs []store.HeldNotice, now time.Time) (event, []string) {
	var lines, via []string
	for _, h := range hs {
		x := event{Event: h.Event, Name: h.Name, Project: h.Project, Detail: h.Detail}
		lines = append(lines, h.Time.UTC().Format("2006-01-02 15:04")+" "+strings.ReplaceAll(x.text(), "\n", "\n    "))
		via = append(via, h.Via...)
	}
	slices.Sort(via)
	return event{Event: "digest", Name: fmt.Sprintf("%d notices from your quiet hours", len(hs)),
		Detail: strings.Join(lines, "\n"), Time: now}, slices.Compact(via)
}

// ---------- API: GET/PUT /api/me/notifications (own only) ----------

type notifyPrefsView struct {
	*store.NotifyPrefs
	Events   []string `json:"events"`   // what may be subscribed to
	Contacts []string `json:"contacts"` // the user's contact methods, by kind
	Email    bool     `json:"email"`    // "email" reaches the user
}

// prefsOwner: the caller's own user account (root and open identities
// have none).
func prefsOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		httpErr(w, 422, errors.New("this identity is not a user account"))
		return "", false
	}
	return id.Name, true
}

func (s *Server) viewPrefs(user string, p *store.NotifyPrefs) notifyPrefsView {
	v := notifyPrefsView{NotifyPrefs: p, Events: prefEvents, Contacts: []string{}}
	cs, _ := s.store.Contacts(user)
	for _, c := range cs {
		v.Contacts = append(v.Contacts, c.Kind)
	}
	chans, _ := s.store.ListChannels()
	v.Email = len(s.userMail(user, chans)) > 0
	return v
}

func (s *Server) getNotifyPrefs(w http.ResponseWriter, r *http.Request) {
	user, ok := prefsOwner(w, r)
	if !ok {
		return
	}
	p, err := s.store.NotifyPrefsOf(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewPrefs(user, p))
}

func (s *Server) putNotifyPrefs(w http.ResponseWriter, r *http.Request) {
	user, ok := prefsOwner(w, r)
	if !ok {
		return
	}
	var p store.NotifyPrefs
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	cs, err := s.store.Contacts(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.validPrefs(who(r), &p, len(cs)); err != nil {
		httpErr(w, 422, err)
		return
	}
	if p.Subscriptions == nil {
		p.Subscriptions = []store.NotifySub{}
	}
	if err := s.store.PutNotifyPrefs(user, &p); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewPrefs(user, &p))
}
