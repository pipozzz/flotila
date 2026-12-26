package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/changelog"
	"github.com/pipozzz/flotila/internal/store"
)

func TestReleaseNotesEmbedded(t *testing.T) {
	rels := releaseNotes()
	if len(rels) < 50 || rels[0].Version == "" {
		t.Fatalf("%d releases", len(rels))
	}
}

func TestWhatsNewAndUpdateCheck(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc), runningVersion: "0.40.0"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	ana := identity{Name: "ana", Via: "session", Role: auth.Viewer, base: auth.Viewer, baseAll: true, need: auth.Viewer}
	admin := identity{Name: "root", Via: "session", Role: auth.Admin, base: auth.Admin, baseAll: true, need: auth.Admin}
	call := func(id identity, h http.HandlerFunc, method, target, body string, out any) int {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
		w := httptest.NewRecorder()
		h(w, r)
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
			}
		}
		return w.Code
	}

	// A user who never saw one: this release's notes, no dialog.
	var wn whatsNewView
	if code := call(ana, s.getWhatsNew, "GET", "/api/system/whats-new", "", &wn); code != 200 || wn.Show || len(wn.Releases) != 1 || wn.Releases[0].Version != "0.40.0" {
		t.Fatalf("first: %d %+v", code, wn)
	}
	// Seen 0.38.0: 0.39.0 and 0.40.0, newest first, and the dialog.
	if code := call(ana, s.putUserPrefs, "PUT", "/api/me/prefs", `{"seen_version":"v0.38.0"}`, nil); code != 200 {
		t.Fatalf("put seen: %d", code)
	}
	if code := call(ana, s.putUserPrefs, "PUT", "/api/me/prefs", `{"seen_version":"latest"}`, nil); code != 422 {
		t.Fatalf("bad seen: %d", code)
	}
	wn = whatsNewView{}
	call(ana, s.getWhatsNew, "GET", "/api/system/whats-new", "", &wn)
	if !wn.Show || wn.Seen != "0.38.0" || len(wn.Releases) != 2 || wn.Releases[0].Version != "0.40.0" || wn.Releases[1].Version != "0.39.0" {
		t.Fatalf("since seen: %+v", wn)
	}
	if wn.Releases[0].Section(changelog.Breaking) == "" {
		t.Errorf("0.40.0 without Breaking / action needed: %+v", wn.Releases[0])
	}
	// Seen this one: nothing to show.
	call(ana, s.putUserPrefs, "PUT", "/api/me/prefs", `{"seen_version":"0.40.0"}`, nil)
	wn = whatsNewView{}
	call(ana, s.getWhatsNew, "GET", "/api/system/whats-new", "", &wn)
	if wn.Show {
		t.Fatalf("seen: %+v", wn)
	}
	// ?since= for the Help menu; a bad one is refused.
	wn = whatsNewView{}
	if code := call(ana, s.getWhatsNew, "GET", "/api/system/whats-new?since=0.30.0", "", &wn); code != 200 || len(wn.Releases) != 10 || wn.Show {
		t.Fatalf("since: %d %d", code, len(wn.Releases))
	}
	// Far behind: the newest 20 in full, the older ones' Breaking only.
	wn = whatsNewView{}
	call(ana, s.getWhatsNew, "GET", "/api/system/whats-new?since=0.1.0", "", &wn)
	if len(wn.Releases) != 20 || wn.Older != len(changelog.Between(releaseNotes(), "0.1.0", "0.40.0", 0))-20 || len(wn.Breaking) == 0 ||
		changelog.Compare(wn.Breaking[0].Version, wn.Releases[19].Version) >= 0 {
		t.Fatalf("far behind: %d %d %+v", len(wn.Releases), wn.Older, wn.Breaking)
	}
	if code := call(ana, s.getWhatsNew, "GET", "/api/system/whats-new?since=x", "", nil); code != 400 {
		t.Fatalf("bad since: %d", code)
	}

	// The update check against a fake GitHub.
	var hits atomic.Int32
	var fail atomic.Bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") != "flotila" {
			t.Errorf("identifying headers: %v", r.Header)
		}
		if fail.Load() {
			http.Error(w, "rate limited", http.StatusForbidden)
			return
		}
		w.Write([]byte(`[{"tag_name":"v0.42.0","html_url":"https://github.com/pipozzz/flotila/releases/tag/v0.42.0","published_at":"2026-12-20T10:00:00Z","body":"### Breaking / action needed\n\n- Re-run bootstrap.sh\n  on every node.\n\n### Added\n\n- x"},
			{"tag_name":"v0.41.0","published_at":"2026-12-19T10:00:00Z","body":"### Breaking / action needed\n\n- None."},
			{"tag_name":"v0.40.0","published_at":"2026-12-18T10:00:00Z"},
			{"tag_name":"terraform-provider/v0.50.0"}]`))
	}))
	defer gh.Close()

	// No URL (a Server from New, dev mode): never checks.
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	if ran, err := s.updateCheckOnce(context.Background(), now, true); ran || err != nil || hits.Load() != 0 {
		t.Fatalf("no url: %v %v %d", ran, err, hits.Load())
	}
	var uv flotilaUpdateView
	call(ana, s.getUpdate, "GET", "/api/system/update", "", &uv)
	if uv.Configured || !uv.Enabled || uv.Available {
		t.Fatalf("before: %+v", uv)
	}
	if code := call(admin, s.checkUpdateNow, "POST", "/api/system/update/check", "", nil); code != 409 {
		t.Fatalf("check without url: %d", code)
	}

	s.SetUpdateCheckURL(gh.URL)
	if ran, err := s.updateCheckOnce(context.Background(), now, false); !ran || err != nil || hits.Load() != 1 {
		t.Fatalf("first check: %v %v %d", ran, err, hits.Load())
	}
	// Once a day.
	if ran, _ := s.updateCheckOnce(context.Background(), now.Add(time.Hour), false); ran || hits.Load() != 1 {
		t.Fatalf("again within a day: %v %d", ran, hits.Load())
	}
	uv = flotilaUpdateView{}
	call(ana, s.getUpdate, "GET", "/api/system/update", "", &uv)
	if !uv.Available || uv.Latest.Version != "0.42.0" || len(uv.Releases) != 2 || uv.Releases[0].Breaking != "- Re-run bootstrap.sh on every node." || uv.Error != "" {
		t.Fatalf("available: %+v", uv)
	}
	// One event per version, however often it is checked.
	evs := s.updateCheckEvents(now.Add(-time.Minute))
	if len(evs) != 1 || evs[0].Event != "flotila_update_available" || evs[0].Name != "v0.42.0" || !strings.Contains(evs[0].Detail, "Re-run bootstrap.sh") {
		t.Fatalf("events: %+v", evs)
	}
	if !strings.HasPrefix(evs[0].text(), "🆕 flotila: a new release: v0.42.0") {
		t.Errorf("text: %q", evs[0].text())
	}
	if ran, _ := s.updateCheckOnce(context.Background(), now.Add(25*time.Hour), false); !ran {
		t.Fatal("next day: not checked")
	}
	if evs := s.updateCheckEvents(now.Add(-time.Minute)); len(evs) != 1 {
		t.Fatalf("announced twice: %+v", evs)
	}
	// A failure keeps the last releases and retries within the hour; the
	// error only for admins.
	fail.Store(true)
	s.updateCheckOnce(context.Background(), now.Add(50*time.Hour), false)
	uv = flotilaUpdateView{}
	call(ana, s.getUpdate, "GET", "/api/system/update", "", &uv)
	if !uv.Available || uv.Error != "" {
		t.Fatalf("after failure, viewer: %+v", uv)
	}
	call(admin, s.getUpdate, "GET", "/api/system/update", "", &uv)
	if !strings.Contains(uv.Error, "403") {
		t.Fatalf("after failure, admin: %+v", uv)
	}
	h := hits.Load()
	if ran, _ := s.updateCheckOnce(context.Background(), now.Add(51*time.Hour), false); !ran || hits.Load() != h+1 {
		t.Fatalf("retry after an hour: %v", ran)
	}
	if c := s.checkVersion(); c.Status != "ok" || !strings.Contains(c.Finding, "0.42.0 is available") {
		t.Errorf("health: %+v", c)
	}
	// Running the newest: nothing available.
	fail.Store(false)
	s.runningVersion = "0.42.0"
	uv = flotilaUpdateView{}
	call(admin, s.checkUpdateNow, "POST", "/api/system/update/check", "", &uv)
	if uv.Available || uv.Error != "" || uv.OK.IsZero() {
		t.Fatalf("newest: %+v", uv)
	}
	// Turned off by an admin: no checks.
	if code := call(admin, s.putUpdate, "PUT", "/api/system/update", `{"enabled":false}`, &uv); code != 200 || uv.Enabled || uv.By != "root" {
		t.Fatalf("off: %d %+v", code, uv)
	}
	if code := call(admin, s.putUpdate, "PUT", "/api/system/update", `{}`, nil); code != 400 {
		t.Fatalf("no enabled: %d", code)
	}
	h = hits.Load()
	if ran, _ := s.updateCheckOnce(context.Background(), now.Add(100*time.Hour), true); ran || hits.Load() != h {
		t.Fatal("checked while off")
	}
	if c := s.checkVersion(); !strings.Contains(c.Finding, "off") {
		t.Errorf("health off: %+v", c)
	}
}
