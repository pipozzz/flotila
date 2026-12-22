package server

// Calendar export of on-call schedules (iCalendar, RFC 5545):
// GET /api/oncall/schedules/{id}/calendar.ics is a schedule's shifts for
// a signed-in viewer; GET /oncall/ical/<token>.ics is one user's own
// shifts across the schedules of the projects they see, for calendar apps
// that subscribe without signing in. The token is the secret, kept by its
// hash; a user has one feed URL and replaces (rotates) or removes it on
// the Account page. Both cover the past week and the next 90 days from
// the start of the current UTC day, so a refresh during the day gives the
// same events; layers and overrides are resolved like pages are.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	calendarPastDays  = 7
	calendarDays      = 90
	calendarTokenPfx  = "fcal_"
	calendarTokenHex  = 40
	calendarFeedRoute = "/oncall/ical/"
)

// calendarWindow is the span a calendar covers at now: whole UTC days.
func calendarWindow(now time.Time) (time.Time, time.Time) {
	day := now.UTC().Truncate(24 * time.Hour)
	return day.AddDate(0, 0, -calendarPastDays), day.AddDate(0, 0, calendarDays+1)
}

// calEvent is one VEVENT.
type calEvent struct {
	UID         string
	Summary     string
	Description string
	Start, End  time.Time
}

// icalText escapes a TEXT value (RFC 5545 3.3.11): backslash, semicolon,
// comma and newlines; other control characters are dropped.
func icalText(s string) string {
	var b strings.Builder
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		switch {
		case r == '\\' || r == ';' || r == ',':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// icalLine writes a content line folded at 75 octets (RFC 5545 3.1): the
// continuation lines start with a space, and a UTF-8 sequence is never
// split.
func icalLine(b *strings.Builder, line string) {
	limit := 75
	for len(line) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		b.WriteString(line[:cut])
		b.WriteString("\r\n ")
		line = line[cut:]
		limit = 74 // the leading space counts
	}
	b.WriteString(line)
	b.WriteString("\r\n")
}

func icalTime(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// writeCalendar renders a VCALENDAR with its events.
func writeCalendar(name string, evs []calEvent, now time.Time) string {
	var b strings.Builder
	for _, l := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//flotila//on-call//EN", "CALSCALE:GREGORIAN",
		"METHOD:PUBLISH", "X-WR-CALNAME:" + icalText(name), "REFRESH-INTERVAL;VALUE=DURATION:PT1H", "X-PUBLISHED-TTL:PT1H"} {
		icalLine(&b, l)
	}
	stamp := icalTime(now)
	for _, e := range evs {
		icalLine(&b, "BEGIN:VEVENT")
		icalLine(&b, "UID:"+e.UID)
		icalLine(&b, "DTSTAMP:"+stamp)
		icalLine(&b, "DTSTART:"+icalTime(e.Start))
		icalLine(&b, "DTEND:"+icalTime(e.End))
		icalLine(&b, "SUMMARY:"+icalText(e.Summary))
		if e.Description != "" {
			icalLine(&b, "DESCRIPTION:"+icalText(e.Description))
		}
		icalLine(&b, "TRANSP:TRANSPARENT") // on call is not busy
		icalLine(&b, "END:VEVENT")
	}
	icalLine(&b, "END:VCALENDAR")
	return b.String()
}

// scheduleEvents are the shifts of sc with somebody on call (only user's
// when user is not ""), as events.
func scheduleEvents(sc *store.Schedule, user string, from, to time.Time) []calEvent {
	label := sc.Project + "/" + sc.Name
	var out []calEvent
	for _, sh := range shifts(sc, from, to) {
		if sh.User == "" || (user != "" && sh.User != user) {
			continue
		}
		h := sha256.Sum256([]byte(sc.ID + "\x00" + sh.User + "\x00" + strconv.FormatInt(sh.Start.Unix(), 10)))
		e := calEvent{UID: hex.EncodeToString(h[:12]) + "@flotila", Start: sh.Start, End: sh.End,
			Description: fmt.Sprintf("Schedule %s, %s.", label, sh.Source)}
		if user == "" {
			e.Summary = "On call: " + sh.User
		} else {
			e.Summary = "On call: " + label
		}
		out = append(out, e)
	}
	return out
}

// scheduleHas: user is in one of sc's layers or overrides (the others
// need no minute-by-minute pass).
func scheduleHas(sc *store.Schedule, user string) bool {
	for _, l := range sc.Layers {
		if slices.Contains(l.Users, user) {
			return true
		}
	}
	return slices.ContainsFunc(sc.Overrides, func(o store.Override) bool { return o.User == user })
}

func serveCalendar(w http.ResponseWriter, filename, body string) {
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Write([]byte(body))
}

// scheduleCalendar: GET /api/oncall/schedules/{id}/calendar.ics.
func (s *Server) scheduleCalendar(w http.ResponseWriter, r *http.Request) {
	id, _, name, ok := s.oncallID(w, r, "schedule", auth.Viewer)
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
	now := time.Now().UTC()
	from, to := calendarWindow(now)
	cal := writeCalendar("On call: "+sc.Project+"/"+name, scheduleEvents(sc, "", from, to), now)
	serveCalendar(w, "oncall-"+id+".ics", cal)
}

// oncallFeed: GET /oncall/ical/<token>.ics without sign-in. Unknown,
// rotated and removed tokens, deleted and disabled users all get the same
// 404.
func (s *Server) oncallFeed(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutSuffix(r.PathValue("file"), ".ics")
	notFound := func() { http.Error(w, "no such calendar", http.StatusNotFound) }
	if !ok || len(token) != len(calendarTokenPfx)+calendarTokenHex || !strings.HasPrefix(token, calendarTokenPfx) {
		notFound()
		return
	}
	f, err := s.store.CalendarFeedByToken(token)
	if err != nil {
		http.Error(w, "calendar not read", http.StatusInternalServerError)
		return
	}
	if f == nil {
		notFound()
		return
	}
	u, err := s.store.GetUser(f.User)
	if err != nil || u.Disabled {
		notFound()
		return
	}
	scs, err := s.store.ListSchedules()
	if err != nil {
		http.Error(w, "schedules not read", http.StatusInternalServerError)
		return
	}
	id := s.identityFor(u, "calendar", nil) // access as of now, not as of the feed's creation
	now := time.Now().UTC()
	from, to := calendarWindow(now)
	var evs []calEvent
	for _, sc := range scs {
		if id.sees(sc.Project) && scheduleHas(sc, u.Name) {
			evs = append(evs, scheduleEvents(sc, u.Name, from, to)...)
		}
	}
	serveCalendar(w, "oncall.ics", writeCalendar("On call: "+u.Name, evs, now))
}

// feedOwner is the account whose feed a /api/me request manages.
func (s *Server) feedOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := who(r)
	if id.Via == "root" || id.Via == "open" || !s.userExists(id.Name) {
		httpErr(w, 422, errors.New("the install token has no account, so no calendar feed: sign in as a user"))
		return "", false
	}
	return id.Name, true
}

// getMyCalendarFeed: GET /api/me/oncall/calendar → {"enabled", "created"}
// (the URL is shown only when made).
func (s *Server) getMyCalendarFeed(w http.ResponseWriter, r *http.Request) {
	user, ok := s.feedOwner(w, r)
	if !ok {
		return
	}
	fs, err := s.store.CalendarFeedsOf(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := map[string]any{"enabled": len(fs) > 0}
	for _, f := range fs {
		out["created"] = f.Created
	}
	writeJSON(w, out)
}

// createMyCalendarFeed: POST /api/me/oncall/calendar makes the caller's
// feed URL, replacing an earlier one → {"url", "created"} (shown once).
func (s *Server) createMyCalendarFeed(w http.ResponseWriter, r *http.Request) {
	user, ok := s.feedOwner(w, r)
	if !ok {
		return
	}
	n, err := s.store.DeleteCalendarFeedsOf(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	token := calendarTokenPfx + randomHex(calendarTokenHex/2)
	f := &store.CalendarFeed{Hash: store.HookHash(token), User: user, Created: time.Now().UTC()}
	if err := s.store.PutCalendarFeed(f); err != nil {
		httpErr(w, 500, err)
		return
	}
	if n > 0 {
		addAuditNote(r, "calendar feed rotated")
	} else {
		addAuditNote(r, "calendar feed created")
	}
	writeJSON(w, map[string]any{"enabled": true, "created": f.Created, "url": s.ackBase() + calendarFeedRoute + token + ".ics"})
}

// deleteMyCalendarFeed: DELETE /api/me/oncall/calendar; the URL stops
// working.
func (s *Server) deleteMyCalendarFeed(w http.ResponseWriter, r *http.Request) {
	user, ok := s.feedOwner(w, r)
	if !ok {
		return
	}
	if _, err := s.store.DeleteCalendarFeedsOf(user); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
