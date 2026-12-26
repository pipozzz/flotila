package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// On-call: an alert rule with an escalation policy opens an incident when
// it fires. The policy's first level is paged at once (the on-call user of
// a schedule, a user, or a channel; users through their contact methods),
// the next ones after their delay until someone acknowledges, through the
// API or the link in the message. The alert clearing resolves the
// incident and tells everyone paged. Incidents are escalated by one
// replica at a time (a lease in flotila/oncall/lease).

const (
	oncallLease     = time.Minute
	oncallKeep      = 30 * 24 * time.Hour // past overrides
	incidentKeep    = 90 * 24 * time.Hour // resolved incidents without a postmortem
	oncallRepeatMin = 5 * time.Minute
	shiftsMaxDays   = 31
)

var weekdayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func hhmm(s string) (int, bool) {
	h, m, ok := strings.Cut(s, ":")
	hi, err1 := strconv.Atoi(h)
	mi, err2 := strconv.Atoi(m)
	if !ok || len(h) != 2 || len(m) != 2 || err1 != nil || err2 != nil || hi > 23 || mi > 59 {
		return 0, false
	}
	return hi*60 + mi, true
}

func scheduleLoc(sc *store.Schedule) *time.Location {
	if loc, err := time.LoadLocation(sc.TimeZone); err == nil && sc.TimeZone != "" {
		return loc
	}
	return time.UTC
}

// validSchedule checks and fills in defaults. user tells whether a user
// exists.
func validSchedule(sc *store.Schedule, user func(string) bool, now time.Time) error {
	if sc.TimeZone != "" {
		if _, err := time.LoadLocation(sc.TimeZone); err != nil || strings.HasPrefix(sc.TimeZone, "Local") {
			return fmt.Errorf("time_zone %q: an IANA time zone (Europe/Bratislava)", sc.TimeZone)
		}
	}
	if len(sc.Layers) == 0 || len(sc.Layers) > 10 {
		return errors.New("layers: 1-10")
	}
	for i := range sc.Layers {
		l := &sc.Layers[i]
		at := fmt.Sprintf("layer %d", i+1)
		if len(l.Users) == 0 || len(l.Users) > 50 {
			return fmt.Errorf("%s: 1-50 users", at)
		}
		for _, u := range l.Users {
			if !user(u) {
				return fmt.Errorf("%s: no user %q", at, u)
			}
		}
		if l.RotationDays == 0 {
			l.RotationDays = 7
		}
		if l.RotationDays < 1 || l.RotationDays > 365 {
			return fmt.Errorf("%s: rotation_days 1-365", at)
		}
		if l.Start.IsZero() {
			return fmt.Errorf("%s: start (the first handoff) is required", at)
		}
		for j, d := range l.Days {
			d = strings.ToLower(d)
			if !slices.Contains(weekdayNames, d) {
				return fmt.Errorf("%s: days are mon, tue, wed, thu, fri, sat, sun", at)
			}
			l.Days[j] = d
		}
		if (l.From == "") != (l.To == "") {
			return fmt.Errorf("%s: from and to go together", at)
		}
		if l.From != "" {
			if _, ok := hhmm(l.From); !ok {
				return fmt.Errorf("%s: from: HH:MM", at)
			}
			if _, ok := hhmm(l.To); !ok {
				return fmt.Errorf("%s: to: HH:MM", at)
			}
		}
	}
	keep := sc.Overrides[:0]
	for _, o := range sc.Overrides {
		if now.Sub(o.Until) > oncallKeep { // long over
			continue
		}
		if !user(o.User) {
			return fmt.Errorf("override: no user %q", o.User)
		}
		if o.From.IsZero() || !o.Until.After(o.From) {
			return errors.New("override: until must be after from")
		}
		keep = append(keep, o)
	}
	sc.Overrides = keep
	if len(sc.Overrides) > 100 {
		return errors.New("overrides: at most 100")
	}
	return nil
}

// inWindow: the layer applies at local time lt (its days and hours).
func inWindow(l store.Layer, lt time.Time) bool {
	day := lt.Weekday()
	dayOK := func(d time.Weekday) bool {
		return len(l.Days) == 0 || slices.Contains(l.Days, weekdayNames[d])
	}
	if l.From == "" {
		return dayOK(day)
	}
	from, _ := hhmm(l.From)
	to, _ := hhmm(l.To)
	tod := lt.Hour()*60 + lt.Minute()
	if from < to {
		return tod >= from && tod < to && dayOK(day)
	}
	// Past midnight (or a whole day from "from"): the window belongs to
	// the day it starts.
	if tod >= from {
		return dayOK(day)
	}
	return tod < to && dayOK((day+6)%7)
}

// onCallAt is who is on call at t and why ("override", "layer N"); ""
// when nobody is.
func onCallAt(sc *store.Schedule, t time.Time) (string, string) {
	return onCallIn(sc, scheduleLoc(sc), t)
}

// onCallIn is onCallAt with the schedule's location loaded (shifts asks
// minute by minute).
func onCallIn(sc *store.Schedule, loc *time.Location, t time.Time) (string, string) {
	for i := len(sc.Overrides) - 1; i >= 0; i-- {
		o := sc.Overrides[i]
		if !t.Before(o.From) && t.Before(o.Until) {
			return o.User, "override"
		}
	}
	lt := t.In(loc)
	for i := len(sc.Layers) - 1; i >= 0; i-- {
		l := sc.Layers[i]
		if t.Before(l.Start) || len(l.Users) == 0 || !inWindow(l, lt) {
			continue
		}
		days := max(l.RotationDays, 1)
		n := int(t.Sub(l.Start) / (time.Duration(days) * 24 * time.Hour))
		name := l.Name
		if name == "" {
			name = "layer " + strconv.Itoa(i+1)
		}
		return l.Users[n%len(l.Users)], name
	}
	return "", ""
}

// shift is one stretch of the same person on call.
type shift struct {
	User   string    `json:"user"` // "" = nobody
	Source string    `json:"source,omitempty"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
}

// shifts lists who is on call from from to to, to the minute.
func shifts(sc *store.Schedule, from, to time.Time) []shift {
	out := []shift{}
	loc := scheduleLoc(sc)
	t := from.Truncate(time.Minute)
	for ; t.Before(to); t = t.Add(time.Minute) {
		u, src := onCallIn(sc, loc, t)
		if n := len(out); n > 0 && out[n-1].User == u && out[n-1].Source == src {
			out[n-1].End = t.Add(time.Minute)
			continue
		}
		out = append(out, shift{User: u, Source: src, Start: t, End: t.Add(time.Minute)})
	}
	if n := len(out); n > 0 && out[n-1].End.After(to) {
		out[n-1].End = to
	}
	return out
}

// validPolicy checks a policy's levels and targets (schedules in its own
// project).
func (s *Server) validPolicy(p *store.EscalationPolicy) error {
	if len(p.Levels) == 0 || len(p.Levels) > 10 {
		return errors.New("levels: 1-10")
	}
	if p.Repeat < 0 || p.Repeat > 5 {
		return errors.New("repeat: 0-5")
	}
	for i := range p.Levels {
		l := &p.Levels[i]
		at := fmt.Sprintf("level %d", i+1)
		if i == 0 {
			l.DelayMinutes = 0
		} else if l.DelayMinutes < 1 || l.DelayMinutes > 1440 {
			return fmt.Errorf("%s: delay_minutes 1-1440", at)
		}
		if len(l.Targets) == 0 || len(l.Targets) > 10 {
			return fmt.Errorf("%s: 1-10 targets", at)
		}
		for _, t := range l.Targets {
			var err error
			switch t.Type {
			case "schedule":
				var sc *store.Schedule
				if sc, err = s.store.GetSchedule(t.Name); err == nil && sc.Project != p.Project {
					err = fmt.Errorf("in project %s", sc.Project)
				}
			case "user":
				_, err = s.store.GetUser(t.Name)
			case "channel":
				_, err = s.store.GetChannel(t.Name)
			default:
				return fmt.Errorf("%s: target type schedule, user or channel", at)
			}
			if err != nil {
				return fmt.Errorf("%s: %s %q: %w", at, t.Type, t.Name, err)
			}
		}
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ackBase is where acknowledge links point: FLOTILA_PUBLIC_URL, or the
// on-call settings' public URL ("" = no links).
func (s *Server) ackBase() string {
	if u := strings.TrimRight(os.Getenv("FLOTILA_PUBLIC_URL"), "/"); u != "" {
		return u
	}
	if st, err := s.store.OncallSettings(); err == nil {
		return strings.TrimRight(st.PublicURL, "/")
	}
	return ""
}

// incidentEvent is the message about an incident.
func (s *Server) incidentEvent(in *store.OncallIncident, now time.Time, detail string, resolved bool) event {
	e := event{Event: in.Event, Name: in.Name, Project: in.Project, Detail: detail, Time: now, Resolved: resolved,
		Rule: in.Rule, Runbook: in.Runbook, Incident: in.ID}
	if !resolved && in.Acked.IsZero() {
		e.ackable = true // Slack's Acknowledge button (slack.go)
		if b := s.ackBase(); b != "" {
			e.AckURL = b + "/ack/" + in.Token
		}
	}
	return e
}

// contactChannel turns a user's contact into a channel to deliver to
// (email: the SMTP settings of the channel it goes via).
func (s *Server) contactChannel(user string, i int, c store.Contact) (*store.Channel, error) {
	ch := &store.Channel{Name: fmt.Sprintf("%s-contact-%d", user, i+1), Kind: c.Kind, URL: c.URL, Token: c.Token, Chat: c.Chat, Topic: c.Topic}
	if c.Kind == "email" {
		via, err := s.store.GetChannel(c.Via)
		if err != nil || via.Kind != "email" {
			return nil, fmt.Errorf("email via %q: no such email channel", c.Via)
		}
		*ch = *via
		ch.Name, ch.To = fmt.Sprintf("%s-contact-%d", user, i+1), c.To
	}
	ch.Contact = true
	return ch, nil
}

// delivery is the outcome of sending to one channel of a target
// (Method "": the target could not be reached at all).
type delivery struct {
	Method string
	Err    error
}

// send delivers e to a paged target (a user's contacts or a channel).
func (s *Server) send(in *store.OncallIncident, t store.PageTarget, e event) []delivery {
	var chans []*store.Channel
	var out []delivery
	switch t.Type {
	case "user":
		cs, err := s.store.Contacts(t.Name)
		if err != nil || len(cs) == 0 {
			return []delivery{{Err: errors.New("no contact methods")}}
		}
		for i, c := range cs {
			ch, err := s.contactChannel(t.Name, i, c)
			if err != nil {
				out = append(out, delivery{Method: c.Kind, Err: err})
				continue
			}
			chans = append(chans, ch)
		}
	case "channel":
		ch, err := s.store.GetChannel(t.Name)
		if err != nil {
			return []delivery{{Err: err}}
		}
		chans = append(chans, ch)
	}
	for _, ch := range chans {
		err := deliver(ch, e)
		if err != nil {
			slog.Warn("oncall: delivery failed", "incident", in.ID, "to", t.Name, "kind", ch.Kind, "err", err)
		}
		out = append(out, delivery{Method: ch.Kind, Err: err})
	}
	return out
}

// deliveryText is a failed delivery as a line of the timeline.
func deliveryText(t store.PageTarget, d delivery) string {
	if d.Method == "" {
		return fmt.Sprintf("%s %s: %v", t.Type, t.Name, d.Err)
	}
	return fmt.Sprintf("%s %s (%s): %v", t.Type, t.Name, d.Method, d.Err)
}

// tell sends e to everyone paged so far, noting failures.
func (s *Server) tell(in *store.OncallIncident, e event, now time.Time) {
	for _, t := range in.Paged {
		for _, d := range s.send(in, t, e) {
			if d.Err != nil {
				in.Note(now, deliveryText(t, d))
			}
		}
	}
}

// pageLevel pages the incident's current level and sets when the next
// one is due.
func (s *Server) pageLevel(in *store.OncallIncident, p *store.EscalationPolicy, now time.Time) {
	lvl := p.Levels[in.Level]
	e := s.incidentEvent(in, now, in.Detail, false)
	var who []string
	for _, t := range lvl.Targets {
		target := t
		if t.Type == "schedule" {
			sc, err := s.store.GetSchedule(t.Name)
			if err != nil {
				in.Note(now, fmt.Sprintf("schedule %s: %v", t.Name, err))
				continue
			}
			u, _ := onCallAt(sc, now)
			if u == "" {
				in.Note(now, fmt.Sprintf("nobody is on call in %s", sc.Name))
				continue
			}
			target = store.PageTarget{Type: "user", Name: u}
		}
		for _, d := range s.send(in, target, e) {
			res := "sent"
			if d.Err != nil {
				res = d.Err.Error()
			}
			in.Add(store.OncallNote{Time: now, Kind: "page", Level: in.Level + 1, Target: target.Name, Method: d.Method, Result: res,
				Text: fmt.Sprintf("paged %s %s", target.Type, target.Name)})
		}
		who = append(who, target.Name)
		if !slices.Contains(in.Paged, target) {
			in.Paged = append(in.Paged, target)
		}
	}
	in.Add(store.OncallNote{Time: now, Kind: "page", Level: in.Level + 1, Text: fmt.Sprintf("level %d paged: %s", in.Level+1, strings.Join(who, ", "))})
	switch {
	case in.Level+1 < len(p.Levels):
		in.NextAt = now.Add(time.Duration(p.Levels[in.Level+1].DelayMinutes) * time.Minute)
	case in.Round < p.Repeat:
		in.NextAt = now.Add(max(time.Duration(p.Levels[len(p.Levels)-1].DelayMinutes)*time.Minute, oncallRepeatMin))
	default:
		in.NextAt = time.Time{}
	}
}

// openIncident starts escalating a fired alert (once per alert key while
// an incident for it is open).
func (s *Server) openIncident(rule *store.AlertRule, e event, now time.Time) {
	p, err := s.store.GetPolicy(rule.Escalation)
	if err != nil {
		slog.Warn("oncall: policy", "rule", rule.Name, "policy", rule.Escalation, "err", err)
		return
	}
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		slog.Warn("oncall: incidents", "err", err)
		return
	}
	for _, in := range ins {
		if in.Open() && in.AlertKey == e.alertKey {
			if e.Detail != "" && e.Detail != in.Detail { // fired again with news: on the timeline
				in.Detail = e.Detail
				in.Add(store.OncallNote{Time: now, Kind: "update", By: "rule " + rule.Name, Text: "updated by rule " + rule.Name + ": " + firstLine(e.Detail)})
				if err := s.store.PutOncallIncident(in); err != nil {
					slog.Info("oncall: update incident", "incident", in.ID, "err", err)
				}
			}
			return
		}
	}
	in := &store.OncallIncident{ID: p.Project + app.Sep + "inc-" + randomHex(4), Project: p.Project, Policy: p.ID, AlertKey: e.alertKey,
		Rule: rule.Name, Event: e.Event, Name: e.Name, Detail: e.Detail, Runbook: e.Runbook, Started: now, Token: randomHex(16)}
	in.Add(store.OncallNote{Time: now, Kind: "opened", By: "rule " + rule.Name, Text: "opened by rule " + rule.Name})
	s.pageLevel(in, p, now)
	if err := s.store.PutOncallIncident(in); err != nil {
		slog.Warn("oncall: open incident", "err", err)
		return
	}
	s.emit(store.Event{Time: now, Type: "incident_opened", Project: in.Project, Name: in.ID, Rule: in.Rule, Detail: fmt.Sprintf("%s: %s", in.Event, in.Detail)})
}

// resolveIncidents closes the open incidents of a cleared alert and tells
// everyone paged.
func (s *Server) resolveIncidents(alertKey string, detail string, now time.Time) {
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		return
	}
	for _, in := range ins {
		if !in.Open() || in.AlertKey != alertKey {
			continue
		}
		s.closeIncident(in, "the alert cleared", "", detail, now)
	}
}

// closeIncident resolves in and sends the resolution to everyone paged;
// by is the user who resolved it ("" when the alert did).
func (s *Server) closeIncident(in *store.OncallIncident, why, by, detail string, now time.Time) error {
	in.Resolved, in.NextAt = now, time.Time{}
	in.Add(store.OncallNote{Time: now, Kind: "resolved", By: by, Text: "resolved: " + why})
	s.tell(in, s.incidentEvent(in, now, detail, true), now)
	if err := s.store.PutOncallIncident(in); err != nil {
		return err
	}
	s.emit(store.Event{Time: now, Type: "incident_resolved", Project: in.Project, Name: in.ID, Rule: in.Rule, Detail: why})
	return nil
}

// ackIncident stops the escalation; everyone paged hears who took it.
func (s *Server) ackIncident(in *store.OncallIncident, by string, now time.Time) error {
	if !in.Open() {
		return errors.New("the incident is resolved")
	}
	if !in.Acked.IsZero() {
		return fmt.Errorf("already acknowledged by %s", in.AckedBy)
	}
	in.Acked, in.AckedBy, in.NextAt = now, by, time.Time{}
	in.Add(store.OncallNote{Time: now, Kind: "ack", By: by, Text: "acknowledged by " + by})
	s.tell(in, s.incidentEvent(in, now, fmt.Sprintf("%s\nAcknowledged by %s.", in.Detail, by), false), now)
	if err := s.store.PutOncallIncident(in); err != nil {
		return err
	}
	s.emit(store.Event{Time: now, Type: "incident_acknowledged", Project: in.Project, Name: in.ID, Rule: in.Rule, User: by})
	return nil
}

// pageOncall opens incidents for fired alerts whose rule has an
// escalation policy and resolves them when the alert clears.
func (s *Server) pageOncall(fresh []event, now time.Time) {
	var rules map[string]*store.AlertRule
	for _, e := range fresh {
		if e.alertKey == "" || e.silenced {
			continue
		}
		if e.Resolved {
			s.resolveIncidents(e.alertKey, e.Detail, now)
			continue
		}
		if rules == nil {
			rs, err := s.alertRules()
			if err != nil {
				slog.Warn("oncall: rules", "err", err)
				return
			}
			rules = map[string]*store.AlertRule{}
			for _, r := range rs {
				rules[r.Name] = r
			}
		}
		if r := rules[e.Rule]; r != nil && r.Escalation != "" {
			s.openIncident(r, e, now)
		}
	}
}

// Oncall escalates incidents on the replica holding the lease.
func (s *Server) Oncall(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("oncall", func() { s.escalateOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) escalateOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeOncallLease(replicaID, now, now.Add(oncallLease)); err != nil || !held {
		return
	}
	ins, err := s.store.ListOncallIncidents()
	if err != nil {
		slog.Warn("oncall: incidents", "err", err)
		return
	}
	for _, in := range ins {
		if !in.Open() {
			if now.Sub(in.Resolved) > incidentKeep && in.Postmortem == "" {
				s.store.DeleteOncallIncident(in.ID)
			}
			continue
		}
		if !in.Acked.IsZero() || in.NextAt.IsZero() || now.Before(in.NextAt) {
			continue
		}
		p, err := s.store.GetPolicy(in.Policy)
		if err != nil {
			in.NextAt = time.Time{}
			in.Note(now, fmt.Sprintf("policy %s: %v; escalation stopped", in.Policy, err))
		} else {
			if in.Level+1 < len(p.Levels) {
				in.Level++
			} else {
				in.Round, in.Level = in.Round+1, 0
			}
			text := fmt.Sprintf("escalated to level %d", in.Level+1)
			if in.Round > 0 {
				text += fmt.Sprintf(" (round %d)", in.Round+1)
			}
			in.Add(store.OncallNote{Time: now, Kind: "escalated", Level: in.Level + 1, Text: text})
			s.pageLevel(in, p, now)
		}
		if err := s.store.PutOncallIncident(in); err != nil { // acknowledged meanwhile: the ack wins
			slog.Info("oncall: escalate", "incident", in.ID, "err", err)
		}
	}
}
