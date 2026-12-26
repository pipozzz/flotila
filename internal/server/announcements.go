package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

// Announcements (#794): banners cluster admins show to users ("cluster
// maintenance Saturday 22:00"). Records in flotila/announcements
// (store/announcements.go):
//
//   - GET /api/announcements (viewer): the ones shown to the caller now:
//     started, not ended, for everyone or for a project the caller sees,
//     not dismissed by them (a dismissible one); ?all=true also the
//     dismissed ones, and for cluster admins every record (scheduled and
//     ended ones too) with "active";
//   - POST /api/announcements (cluster admin) creates one, emits
//     announcement_created and, with "notify", sends it to channels;
//   - DELETE /api/announcements/{id} (cluster admin);
//   - POST /api/announcements/{id}/dismiss (the caller's own): remembered
//     in the user's preferences (flotila/user-prefs/<user> "dismissed");
//   - GET /api/announcements/public (no sign-in): the public ones, title,
//     body and level only, for the sign-in page.
//
// Node maintenance windows and rolling upgrades can make one ("announce":
// true); it carries their ID as Source and ends with them.

const (
	announcementTitleMax = 120
	announcementBodyMax  = 4 << 10
	announcementMaxAhead = 366 * 24 * time.Hour
	announcementChansMax = 20
)

var announcementLevels = []string{"info", "warning", "critical"}

type announcementView struct {
	store.Announcement
	Active    bool `json:"active"`
	Dismissed bool `json:"dismissed,omitempty"`
}

// announcementFor: the identity is in the announcement's audience.
func announcementFor(a *store.Announcement, id identity) bool {
	if len(a.Projects) == 0 || id.clusterAdmin() {
		return true
	}
	return slices.ContainsFunc(a.Projects, id.sees)
}

// announcementsFor: what GET /api/announcements answers the identity.
func announcementsFor(list []store.Announcement, dismissed []string, id identity, all bool, now time.Time) []announcementView {
	out := []announcementView{}
	admin := id.clusterAdmin()
	for _, a := range list {
		v := announcementView{Announcement: a, Active: a.ActiveAt(now)}
		v.Dismissed = a.Dismissible && slices.Contains(dismissed, a.ID)
		if all && admin {
			out = append(out, v)
			continue
		}
		if !v.Active || !announcementFor(&a, id) || (v.Dismissed && !all) {
			continue
		}
		if !admin {
			v.By, v.Source = "", "" // who wrote it and what made it: admins only
		}
		out = append(out, v)
	}
	// The most severe first, then the newest.
	rank := func(l string) int { return slices.Index(announcementLevels, l) }
	slices.SortStableFunc(out, func(a, b announcementView) int {
		if all && admin {
			return b.Starts.Compare(a.Starts)
		}
		return cmp.Or(rank(b.Level)-rank(a.Level), b.Starts.Compare(a.Starts))
	})
	return out
}

// GET /api/announcements[?all=true]
func (s *Server) listAnnouncements(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListAnnouncements()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	id := who(r)
	var dismissed []string
	if (id.Via == "session" || id.Via == "token") && id.Name != "" {
		if p, _, err := s.store.UserPrefsOf(id.Name); err == nil {
			dismissed = p.Dismissed
		} else {
			slog.Warn("announcements: preferences", "user", id.Name, "err", err)
		}
	}
	writeJSON(w, announcementsFor(list, dismissed, id, r.URL.Query().Get("all") == "true", time.Now()))
}

type publicAnnouncement struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Body   string    `json:"body,omitempty"`
	Level  string    `json:"level"`
	Starts time.Time `json:"starts"`
	Ends   time.Time `json:"ends,omitzero"`
}

// GET /api/announcements/public (no sign-in): for the sign-in page.
func (s *Server) publicAnnouncements(w http.ResponseWriter, r *http.Request) {
	out := []publicAnnouncement{}
	list, err := s.store.ListAnnouncements()
	if err != nil {
		// The sign-in page works without them.
		slog.Warn("announcements: public", "err", err)
		writeJSON(w, out)
		return
	}
	now := time.Now()
	for _, a := range list {
		if a.Public && len(a.Projects) == 0 && a.ActiveAt(now) {
			out = append(out, publicAnnouncement{ID: a.ID, Title: a.Title, Body: a.Body, Level: a.Level, Starts: a.Starts, Ends: a.Ends})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

type announcementBody struct {
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	Level       string   `json:"level"`
	Starts      string   `json:"starts"`
	Ends        string   `json:"ends"`
	Projects    []string `json:"projects"`
	Dismissible *bool    `json:"dismissible"`
	Public      bool     `json:"public"`
	// Notify: also send it to notification channels (Channels, or every
	// channel when empty).
	Notify   bool     `json:"notify"`
	Channels []string `json:"channels"`
}

func announcementText(field, v string, minLen, maxLen int, oneLine bool) error {
	switch {
	case !utf8.ValidString(v):
		return fmt.Errorf("%s: not UTF-8", field)
	case strings.ContainsFunc(v, func(c rune) bool {
		return (unicode.IsControl(c) && (oneLine || (c != '\n' && c != '\t'))) || unicode.Is(unicode.Cf, c)
	}):
		if oneLine {
			return fmt.Errorf("%s: one line without control characters", field)
		}
		return fmt.Errorf("%s: control or invisible formatting characters are not allowed", field)
	case utf8.RuneCountInString(v) < minLen || (oneLine && utf8.RuneCountInString(v) > maxLen) || (!oneLine && len(v) > maxLen):
		if minLen > 0 {
			return fmt.Errorf("%s: %d-%d characters", field, minLen, maxLen)
		}
		return fmt.Errorf("%s: at most %d bytes", field, maxLen)
	}
	return nil
}

// checkAnnouncement turns a request into a record (without ID, By,
// Created); projects must exist.
func (s *Server) checkAnnouncement(b announcementBody, now time.Time) (*store.Announcement, error) {
	a := &store.Announcement{Title: strings.TrimSpace(b.Title), Body: strings.TrimSpace(strings.ReplaceAll(b.Body, "\r\n", "\n")),
		Level: cmp.Or(strings.TrimSpace(b.Level), "info"), Public: b.Public, Dismissible: b.Dismissible == nil || *b.Dismissible}
	if err := announcementText("title", a.Title, 1, announcementTitleMax, true); err != nil {
		return nil, err
	}
	if err := announcementText("body", a.Body, 0, announcementBodyMax, false); err != nil {
		return nil, err
	}
	if !slices.Contains(announcementLevels, a.Level) {
		return nil, fmt.Errorf("level %q: one of %s", a.Level, strings.Join(announcementLevels, ", "))
	}
	a.Starts = now.Truncate(time.Second)
	if b.Starts != "" {
		t, err := time.Parse(time.RFC3339, b.Starts)
		if err != nil {
			return nil, errors.New("starts: an RFC 3339 time such as 2026-12-24T22:00:00Z")
		}
		if t.After(now) {
			a.Starts = t.UTC().Truncate(time.Second)
		}
	}
	if b.Ends != "" {
		t, err := time.Parse(time.RFC3339, b.Ends)
		if err != nil {
			return nil, errors.New("ends: an RFC 3339 time such as 2026-12-25T02:00:00Z")
		}
		a.Ends = t.UTC().Truncate(time.Second)
		if !a.Ends.After(a.Starts) || !a.Ends.After(now) {
			return nil, errors.New("ends: after starts and in the future")
		}
	}
	if a.Starts.Sub(now) > announcementMaxAhead || (!a.Ends.IsZero() && a.Ends.Sub(now) > announcementMaxAhead) {
		return nil, errors.New("starts and ends: at most a year ahead")
	}
	for _, p := range b.Projects {
		p = strings.TrimSpace(p)
		if p == "" || slices.Contains(a.Projects, p) {
			continue
		}
		if _, err := s.store.GetProject(p); errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("projects: no project %q", p)
		} else if err != nil {
			return nil, err
		}
		a.Projects = append(a.Projects, p)
	}
	if len(a.Projects) > 50 {
		return nil, errors.New("projects: at most 50")
	}
	if a.Public && len(a.Projects) > 0 {
		return nil, errors.New("public: only an announcement for everyone (no projects) is shown on the sign-in page")
	}
	return a, nil
}

// POST /api/announcements (cluster admin).
func (s *Server) createAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if !id.clusterAdmin() {
		httpErr(w, 403, errors.New("announcements: an admin of the whole cluster (not a token capped or limited to projects)"))
		return
	}
	var b announcementBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	a, err := s.checkAnnouncement(b, now)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if len(b.Channels) > announcementChansMax {
		httpErr(w, 422, fmt.Errorf("channels: at most %d", announcementChansMax))
		return
	}
	// Channels subscribed to announcement_created get every one; with
	// notify, the named channels (or every channel) get it whatever they
	// subscribe to.
	chans, err := s.store.ListChannels()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if b.Notify {
		for _, c := range b.Channels {
			if !slices.ContainsFunc(chans, func(x *store.Channel) bool { return x.Name == c }) {
				httpErr(w, 422, fmt.Errorf("channels: no channel %q", c))
				return
			}
		}
	}
	a.ID, a.By, a.Created = "an-"+randomHex(6), id.Name, now
	if err := s.addAnnouncement(a); err != nil {
		code := 502
		if errors.Is(err, store.ErrAnnouncementsFull) {
			code = 409
		}
		httpErr(w, code, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("announcement %s (%s): %s", a.ID, a.Level, a.Title))
	e := event{Key: "announcement/" + a.ID, Event: "announcement_created", Name: a.Title, Time: now, Detail: announcementDetail(a)}
	if len(a.Projects) == 1 {
		e.Project = a.Projects[0]
	}
	if b.Notify {
		e.channels = b.Channels
		if len(e.channels) == 0 {
			// Every channel, but one kept for other projects only does not
			// get a project's announcement.
			for _, c := range chans {
				if len(a.Projects) == 0 || len(c.Projects) == 0 || slices.ContainsFunc(a.Projects, func(p string) bool { return slices.Contains(c.Projects, p) }) {
					e.channels = append(e.channels, c.Name)
				}
			}
		}
	}
	if len(chans) > 0 && (!b.Notify || len(e.channels) > 0) {
		go s.dispatch(chans, e)
	}
	writeJSONCode(w, http.StatusCreated, announcementView{Announcement: *a, Active: a.ActiveAt(now)})
}

// announcementDetail: the text of its event and notification.
func announcementDetail(a *store.Announcement) string {
	d := a.Title
	if a.Body != "" {
		d += "\n\n" + a.Body
	}
	when := ""
	if a.Starts.After(a.Created.Add(time.Minute)) {
		when = "from " + a.Starts.Format("2006-01-02 15:04 UTC")
	}
	if !a.Ends.IsZero() {
		when = strings.TrimSpace(when + " until " + a.Ends.Format("2006-01-02 15:04 UTC"))
	}
	if when != "" {
		d += "\n\n(" + when + ")"
	}
	return d
}

// addAnnouncement stores a new announcement and records the event.
func (s *Server) addAnnouncement(a *store.Announcement) error {
	if _, err := s.store.UpdateAnnouncements(func(l []store.Announcement) ([]store.Announcement, error) {
		return append(l, *a), nil
	}); err != nil {
		return err
	}
	project := ""
	if len(a.Projects) == 1 {
		project = a.Projects[0]
	}
	s.emit(store.Event{Time: a.Created, Type: "announcement_created", Name: a.ID, Project: project, User: a.By,
		Detail: fmt.Sprintf("%s announcement: %s", a.Level, a.Title)})
	return nil
}

// DELETE /api/announcements/{id} (cluster admin).
func (s *Server) deleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	if !who(r).clusterAdmin() {
		httpErr(w, 403, errors.New("announcements: an admin of the whole cluster (not a token capped or limited to projects)"))
		return
	}
	aid := r.PathValue("id")
	found := false
	_, err := s.store.UpdateAnnouncements(func(l []store.Announcement) ([]store.Announcement, error) {
		n := len(l)
		l = slices.DeleteFunc(l, func(a store.Announcement) bool { return a.ID == aid })
		found = len(l) < n
		return l, nil
	})
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !found {
		httpErr(w, 404, fmt.Errorf("no announcement %q", aid))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/announcements/{id}/dismiss (own): hides a dismissible one
// for the caller (on every browser and the CLI).
func (s *Server) dismissAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if (id.Via != "session" && id.Via != "token") || id.Name == "" {
		httpErr(w, 422, errors.New("dismiss: only a user account remembers dismissals"))
		return
	}
	aid := r.PathValue("id")
	list, err := s.store.ListAnnouncements()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	i := slices.IndexFunc(list, func(a store.Announcement) bool { return a.ID == aid })
	if i < 0 || !announcementFor(&list[i], id) {
		httpErr(w, 404, fmt.Errorf("no announcement %q", aid))
		return
	}
	if !list[i].Dismissible {
		httpErr(w, 422, errors.New("this announcement cannot be dismissed"))
		return
	}
	if _, _, err := s.store.UpdateUserPrefs(id.Name, 0, func(p *store.UserPrefs) error {
		if !slices.Contains(p.Dismissed, aid) {
			p.Dismissed = append(p.Dismissed, aid)
		}
		return nil
	}); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"id": aid, "dismissed": true})
}

// announceFrom makes the announcement of a node maintenance window or an
// upgrade (source "node-maintenance:<id>", "upgrade:<id>"); a failure is
// logged, the window or upgrade goes on.
func (s *Server) announceFrom(source, title, body, by string, ends time.Time) {
	now := time.Now().UTC()
	a := &store.Announcement{ID: "an-" + randomHex(6), Title: title, Body: body, Level: "warning", Starts: now.Truncate(time.Second),
		Ends: ends, Dismissible: true, Source: source, By: by, Created: now}
	if err := s.addAnnouncement(a); err != nil {
		slog.Warn("announcement not made", "source", source, "err", err)
	}
}

// endAnnouncementsFrom ends the announcements of a window or upgrade that
// ended (or was removed) before their own end.
func (s *Server) endAnnouncementsFrom(source string) {
	if s.store == nil {
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	// Read from the leader inside the update (a write only when one
	// matched): a stale read could miss an announcement made a moment ago.
	if _, err := s.store.UpdateAnnouncements(func(l []store.Announcement) ([]store.Announcement, error) {
		for i := range l {
			if l[i].Source == source && (l[i].Ends.IsZero() || l[i].Ends.After(now)) {
				l[i].Ends = now
				if l[i].Starts.After(now) {
					l[i].Starts = now.Add(-time.Second)
				}
			}
		}
		return l, nil
	}); err != nil {
		slog.Warn("announcements: not ended", "source", source, "err", err)
	}
}

// shortDuration prints 2h, 90m, 1h30m (no zero units).
func shortDuration(d time.Duration) string {
	out := d.Round(time.Minute).String()
	out = strings.TrimSuffix(out, "0s")
	if strings.HasSuffix(out, "h0m") {
		out = strings.TrimSuffix(out, "0m")
	}
	return out
}
