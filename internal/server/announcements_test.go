package server

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func annCall(t *testing.T, s *Server, token, method, target, body string) (int, []byte) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

func annList(t *testing.T, s *Server, token, target string) []announcementView {
	t.Helper()
	code, b := annCall(t, s, token, "GET", target, "")
	if code != 200 {
		t.Fatalf("%s: %d %s", target, code, b)
	}
	var out []announcementView
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func annTitles(l []announcementView) string {
	var t []string
	for _, a := range l {
		t = append(t, a.Title)
	}
	return strings.Join(t, ",")
}

func TestAnnouncementsAPI(t *testing.T) {
	s := writableNomad(t)
	s.Handler()
	toks := map[string]string{}
	for name, u := range map[string]auth.User{
		"ann":  {Role: auth.Admin},
		"carl": {Role: auth.Viewer},
		"dora": {Role: auth.Viewer, Projects: []string{"shop"}},
	} {
		u.Name, u.Created = name, time.Now()
		if err := s.store.PutUser(&u); err != nil {
			t.Fatal(err)
		}
		secret, rec := auth.NewToken(name, "t")
		if err := s.store.PutToken(name, rec); err != nil {
			t.Fatal(err)
		}
		toks[name] = secret
	}
	for _, p := range []string{"shop", "blog"} {
		if err := s.store.PutProject(&app.Project{Name: p, Environments: []string{"production"}}); err != nil {
			t.Fatal(err)
		}
	}

	if code, _ := annCall(t, s, toks["carl"], "POST", "/api/announcements", `{"title":"x"}`); code != 403 {
		t.Fatalf("viewer created one: %d", code)
	}
	for _, bad := range []string{
		`{"title":""}`, `{"title":"a\nb"}`, `{"title":"ok","level":"loud"}`, `{"title":"ok","projects":["nope"]}`,
		`{"title":"ok","ends":"2020-01-01T00:00:00Z"}`, `{"title":"ok","public":true,"projects":["shop"]}`,
		`{"title":"ok","starts":"tomorrow"}`, `{"title":"ok","notify":true,"channels":["nope"]}`,
	} {
		if code, b := annCall(t, s, toks["ann"], "POST", "/api/announcements", bad); code != 422 {
			t.Fatalf("%s: %d %s", bad, code, b)
		}
	}
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	mk := func(body string) announcementView {
		t.Helper()
		code, b := annCall(t, s, toks["ann"], "POST", "/api/announcements", body)
		if code != 201 {
			t.Fatalf("%s: %d %s", body, code, b)
		}
		var v announcementView
		json.Unmarshal(b, &v)
		return v
	}
	all := mk(`{"title":"Maintenance Saturday 22:00","body":"**Edge** restarts","level":"warning","public":true}`)
	shop := mk(`{"title":"Shop DB move","level":"critical","projects":["shop"],"dismissible":false}`)
	blog := mk(`{"title":"Blog notice","projects":["blog"]}`)
	later := mk(`{"title":"Later","starts":"` + future + `"}`)
	if !all.Active || later.Active || !all.Dismissible || shop.Dismissible || all.By != "ann" {
		t.Fatalf("records: %+v %+v %+v", all, later, shop)
	}

	// Audiences: carl sees everything he may see (every project), dora
	// only shop's and everyone's; the most severe first; no author.
	if got := annTitles(annList(t, s, toks["carl"], "/api/announcements")); got != "Shop DB move,Maintenance Saturday 22:00,Blog notice" {
		t.Fatalf("carl: %s", got)
	}
	dl := annList(t, s, toks["dora"], "/api/announcements")
	if got := annTitles(dl); got != "Shop DB move,Maintenance Saturday 22:00" {
		t.Fatalf("dora: %s", got)
	}
	if dl[0].By != "" {
		t.Fatalf("author shown to a viewer: %+v", dl[0])
	}
	// Admins with all=true: every record, scheduled ones too.
	if got := annList(t, s, toks["ann"], "/api/announcements?all=true"); len(got) != 4 {
		t.Fatalf("admin all: %s", annTitles(got))
	}

	// Dismissal: per user, only dismissible ones, not another project's.
	if code, _ := annCall(t, s, toks["dora"], "POST", "/api/announcements/"+blog.ID+"/dismiss", ""); code != 404 {
		t.Fatalf("dismissed an unseen one: %d", code)
	}
	if code, _ := annCall(t, s, toks["dora"], "POST", "/api/announcements/"+shop.ID+"/dismiss", ""); code != 422 {
		t.Fatalf("dismissed a non-dismissible one: %d", code)
	}
	if code, b := annCall(t, s, toks["dora"], "POST", "/api/announcements/"+all.ID+"/dismiss", ""); code != 200 {
		t.Fatalf("dismiss: %d %s", code, b)
	}
	if got := annTitles(annList(t, s, toks["dora"], "/api/announcements")); got != "Shop DB move" {
		t.Fatalf("dora after dismiss: %s", got)
	}
	if l := annList(t, s, toks["dora"], "/api/announcements?all=true"); len(l) != 2 || !l[1].Dismissed {
		t.Fatalf("dora all: %+v", l)
	}
	if got := annTitles(annList(t, s, toks["carl"], "/api/announcements")); !strings.Contains(got, "Maintenance") {
		t.Fatalf("dismissal leaked to carl: %s", got)
	}
	if p, _, _ := s.store.UserPrefsOf("dora"); len(p.Dismissed) != 1 || p.Dismissed[0] != all.ID {
		t.Fatalf("prefs: %+v", p)
	}

	// Public: without sign-in, only the public one, no author or audience.
	code, b := annCall(t, s, "", "GET", "/api/announcements/public", "")
	if code != 200 || !strings.Contains(string(b), "Maintenance Saturday") || strings.Contains(string(b), "Shop") || strings.Contains(string(b), `"by"`) {
		t.Fatalf("public: %d %s", code, b)
	}
	if code, _ := annCall(t, s, "", "GET", "/api/announcements", ""); code != 401 {
		t.Fatalf("anonymous list: %d", code)
	}

	// Delete.
	if code, _ := annCall(t, s, toks["carl"], "DELETE", "/api/announcements/"+all.ID, ""); code != 403 {
		t.Fatalf("viewer deleted: %d", code)
	}
	if code, _ := annCall(t, s, toks["ann"], "DELETE", "/api/announcements/"+all.ID, ""); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := annCall(t, s, toks["ann"], "DELETE", "/api/announcements/"+all.ID, ""); code != 404 {
		t.Fatalf("delete again: %d", code)
	}
}

func TestAnnouncementsFromSource(t *testing.T) {
	s := writableNomad(t)
	ends := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	s.announceFrom("node-maintenance:nm-1", "Maintenance of node n1", "", "ann", ends)
	s.announceFrom("upgrade:u1", "Rolling upgrade", "", "ann", time.Time{})
	l, err := s.store.ListAnnouncements()
	if err != nil || len(l) != 2 || l[0].Level != "warning" || !l[0].Ends.Equal(ends) || !l[0].ActiveAt(time.Now()) {
		t.Fatalf("made: %v %+v", err, l)
	}
	s.endAnnouncementsFrom("node-maintenance:nm-1")
	l, _ = s.store.ListAnnouncements()
	now := time.Now()
	if l[0].ActiveAt(now) || !l[1].ActiveAt(now) {
		t.Fatalf("ended: %+v", l)
	}
	// Ended long ago: pruned on the next write.
	s.store.UpdateAnnouncements(func(l []store.Announcement) ([]store.Announcement, error) {
		l[0].Ends = time.Now().Add(-store.AnnouncementKeep - time.Hour)
		return l, nil
	})
	if l, _ = s.store.ListAnnouncements(); len(l) != 1 || l[0].Source != "upgrade:u1" {
		t.Fatalf("pruned: %+v", l)
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{2 * time.Hour: "2h", 90 * time.Minute: "1h30m", 45 * time.Minute: "45m", 168 * time.Hour: "168h"} {
		if got := shortDuration(d); got != want {
			t.Errorf("%s: %s, want %s", d, got, want)
		}
	}
}

func TestAnnouncementLimits(t *testing.T) {
	s := writableNomad(t)
	now := time.Now().UTC()
	// The title counts characters, not bytes.
	if _, err := s.checkAnnouncement(announcementBody{Title: strings.Repeat("č", 120)}, now); err != nil {
		t.Fatalf("120 characters refused: %v", err)
	}
	if _, err := s.checkAnnouncement(announcementBody{Title: strings.Repeat("č", 121)}, now); err == nil {
		t.Fatal("121 characters accepted")
	}
	// Over the cap: the oldest ended one goes; only active ones: refused.
	mk := func(i int, ends time.Time) store.Announcement {
		return store.Announcement{ID: "an-" + strings.Repeat("x", i%3) + time.Duration(i).String(), Title: "t", Level: "info", Starts: now.Add(-time.Hour), Ends: ends}
	}
	_, err := s.store.UpdateAnnouncements(func(l []store.Announcement) ([]store.Announcement, error) {
		for i := range store.AnnouncementsMax {
			l = append(l, mk(i, now.Add(-time.Duration(i+1)*time.Minute)))
		}
		return append(l, mk(99, time.Time{})), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.store.ListAnnouncements()
	if len(l) != store.AnnouncementsMax || slices.ContainsFunc(l, func(a store.Announcement) bool { return a.ID == mk(store.AnnouncementsMax-1, time.Time{}).ID }) {
		t.Fatalf("pruned: %d", len(l))
	}
	_, err = s.store.UpdateAnnouncements(func([]store.Announcement) ([]store.Announcement, error) {
		var l []store.Announcement
		for i := range store.AnnouncementsMax + 1 {
			l = append(l, mk(i, time.Time{}))
		}
		return l, nil
	})
	if !errors.Is(err, store.ErrAnnouncementsFull) {
		t.Fatalf("51 active: %v", err)
	}
	// The size: bodies full of characters JSON would escape stay under 56 KiB.
	_, err = s.store.UpdateAnnouncements(func([]store.Announcement) ([]store.Announcement, error) {
		var l []store.Announcement
		for i := range 20 {
			a := mk(i, time.Time{})
			a.Body = strings.Repeat("<&>", 1300)
			l = append(l, a)
		}
		return l, nil
	})
	if !errors.Is(err, store.ErrAnnouncementsFull) {
		t.Fatalf("too large: %v", err)
	}
}
