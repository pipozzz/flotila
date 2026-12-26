package server

// What's new and the update check (#795).
//
// The binary embeds CHANGELOG.md (the root package); GET
// /api/system/whats-new answers the releases between a version and the
// one this replica runs. Each user's seen_version (GET/PUT /api/me/prefs)
// opens the UI's What's new dialog once after an upgrade past it.
//
// The update check asks the GitHub releases API once a day (plain GET, no
// identifying data, through netguard) under a lease, keeps the newest
// releases with their Breaking / action needed text in
// flotila/update-check-state and announces each newer version once
// (flotila_update_available). Admins turn it off in flotila/update-check;
// it is off in dev mode and when FLOTILA_UPDATE_CHECK_URL is "off"
// (cmd/flotila sets the URL; a Server from New never checks).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/pipozzz/flotila"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/changelog"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	// UpdateCheckURL: the releases of this repository on GitHub.
	UpdateCheckURL = "https://api.github.com/repos/" + updateRepo + "/releases?per_page=30"
	updateRepo     = "pipozzz/flotila"
	updateEvery    = 24 * time.Hour
	// updateRetry: after a failed check, try again sooner.
	updateRetry      = time.Hour
	updateKeep       = 10 // releases kept in the state
	updateMaxBody    = 4 << 20
	updateTimeout    = 20 * time.Second
	whatsNewMax      = 20
	updateEventKind  = "flotila_update_available"
	updateReleaseURL = "https://github.com/" + updateRepo + "/releases"
)

var (
	changelogOnce sync.Once
	changelogRels []changelog.Release
)

// releaseNotes: the embedded changelog's releases, parsed once.
func releaseNotes() []changelog.Release {
	changelogOnce.Do(func() { changelogRels = changelog.Parse(flotila.Changelog) })
	return changelogRels
}

// SetUpdateCheckURL sets where the update check reads the releases ("":
// no check). cmd/flotila passes UpdateCheckURL unless in dev mode.
func (s *Server) SetUpdateCheckURL(u string) { s.updateURL.Store(&u) }

// updateCheckURL: where the update check reads ("": no check).
func (s *Server) updateCheckURL() string {
	if u := s.updateURL.Load(); u != nil {
		return *u
	}
	return ""
}

// running: the release this replica runs (tests may pretend another).
func (s *Server) running() string {
	if s.runningVersion != "" {
		return s.runningVersion
	}
	return Version
}

type whatsNewView struct {
	Version  string              `json:"version"`        // this replica's release
	Seen     string              `json:"seen,omitempty"` // the user's seen_version
	Since    string              `json:"since,omitempty"`
	Show     bool                `json:"show"` // open the dialog: a release newer than seen
	Releases []changelog.Release `json:"releases"`
	// Older: releases in the range left out (only the newest 20 are
	// answered); their Breaking / action needed sections are in Breaking.
	Older    int                 `json:"older,omitempty"`
	Breaking []changelog.Release `json:"older_breaking,omitempty"`
}

// between fills the releases after since up to cur: the newest 20 in full,
// of the rest only the Breaking / action needed sections.
func (v *whatsNewView) between(rels []changelog.Release, since, cur string) {
	all := changelog.Between(rels, since, cur, 0)
	if len(all) <= whatsNewMax {
		v.Releases = all
		return
	}
	v.Releases, v.Older = all[:whatsNewMax], len(all)-whatsNewMax
	for _, r := range all[whatsNewMax:] {
		if b := r.Section(changelog.Breaking); b != "" {
			v.Breaking = append(v.Breaking, changelog.Release{Version: r.Version, Date: r.Date, Sections: []changelog.Section{{Title: changelog.Breaking, Body: b}}})
		}
	}
}

// GET /api/system/whats-new?since=X.Y.Z: the changelog's releases newer
// than since up to this replica's (the newest 20; of older ones only the
// Breaking / action needed sections, older_breaking). Without since: those
// newer than the user's seen_version (show: true when there are any);
// a user who never saw one gets this release's notes and show false.
func (s *Server) getWhatsNew(w http.ResponseWriter, r *http.Request) {
	cur := changelog.Canon(s.running())
	rels := releaseNotes()
	v := whatsNewView{Version: s.running(), Releases: []changelog.Release{}}
	since := r.URL.Query().Get("since")
	if since != "" {
		if changelog.Canon(since) == "" {
			httpErr(w, 400, fmt.Errorf("since %q: a release such as 0.50.0", since))
			return
		}
		v.Since = changelog.Canon(since)
		v.between(rels, v.Since, cur)
		writeJSON(w, v)
		return
	}
	id := who(r)
	if id.Via == "session" || id.Via == "token" {
		if p, _, err := s.store.UserPrefsOf(id.Name); err == nil {
			v.Seen = p.SeenVersion
		}
	}
	if v.Seen != "" && cur != "" && changelog.Compare(v.Seen, cur) < 0 {
		v.Since = v.Seen
		v.between(rels, v.Seen, cur)
		v.Show = len(v.Releases) > 0
	} else {
		v.Releases = changelog.Between(rels, "", cur, 1)
	}
	writeJSON(w, v)
}

type flotilaUpdateView struct {
	Enabled bool `json:"enabled"`
	// Configured: this control plane may check (off in dev mode or with
	// FLOTILA_UPDATE_CHECK_URL=off).
	Configured bool                  `json:"configured"`
	Version    string                `json:"version"`
	Checked    time.Time             `json:"checked,omitzero"`
	OK         time.Time             `json:"ok,omitzero"`
	Error      string                `json:"error,omitempty"` // admins only
	Available  bool                  `json:"available"`
	Latest     *changelog.Published  `json:"latest,omitempty"`
	Releases   []changelog.Published `json:"releases"` // newer than this replica's, newest first
	By         string                `json:"by,omitempty"`
	ReleasesAt string                `json:"releases_url"`
}

func (s *Server) releaseUpdateView(admin bool) (flotilaUpdateView, error) {
	set, err := s.store.GetUpdateSettings()
	if err != nil {
		return flotilaUpdateView{}, err
	}
	st, err := s.store.GetUpdateState()
	if err != nil {
		return flotilaUpdateView{}, err
	}
	v := flotilaUpdateView{Enabled: !set.Disabled, Configured: s.updateCheckURL() != "", Version: s.running(), Checked: st.Checked, OK: st.OK,
		Releases: []changelog.Published{}, ReleasesAt: updateReleaseURL}
	if admin {
		v.Error, v.By = st.Error, set.By
	}
	if changelog.Valid(v.Version) {
		v.Releases = changelog.Newer(st.Releases, v.Version)
	}
	if len(v.Releases) > 0 {
		v.Available, v.Latest = true, &v.Releases[0]
	}
	return v, nil
}

// GET /api/system/update: whether a newer release is published (as of
// the last daily check) and what its upgrade needs.
func (s *Server) getUpdate(w http.ResponseWriter, r *http.Request) {
	v, err := s.releaseUpdateView(who(r).Role.Allows(auth.Admin))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// PUT /api/system/update {"enabled"} (admin): turn the check off or on.
func (s *Server) putUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.Enabled == nil {
		httpErr(w, 400, errors.New(`body: {"enabled": true|false}`))
		return
	}
	if err := s.store.PutUpdateSettings(&store.UpdateSettings{Disabled: !*body.Enabled, By: who(r).Name, At: time.Now().UTC()}); err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.releaseUpdateView(true)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// POST /api/system/update/check (admin): check now.
func (s *Server) checkUpdateNow(w http.ResponseWriter, r *http.Request) {
	if s.updateCheckURL() == "" {
		httpErr(w, 409, errors.New("the update check is off on this control plane (dev mode or FLOTILA_UPDATE_CHECK_URL=off)"))
		return
	}
	set, err := s.store.GetUpdateSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if set.Disabled {
		httpErr(w, 409, errors.New("the update check is turned off; turn it on first"))
		return
	}
	ran, err := s.updateCheckOnce(r.Context(), time.Now().UTC(), true)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !ran {
		httpErr(w, 409, errors.New("another replica is checking; try again in a minute"))
		return
	}
	v, err := s.releaseUpdateView(true)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// UpdateCheck runs the daily update check (a short tick; the state says
// when the last check ran).
func (s *Server) UpdateCheck(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("update-check", func() {
				if _, err := s.updateCheckOnce(ctx, time.Now().UTC(), false); err != nil {
					slog.Warn("update check", "err", err)
				}
			})
		}
	}
}

// updateCheckOnce checks when due (force: now) under the lease; ran
// reports whether this replica held it. A failed fetch is recorded in
// the state, not returned.
func (s *Server) updateCheckOnce(ctx context.Context, now time.Time, force bool) (ran bool, err error) {
	if s.updateCheckURL() == "" || s.writable() != nil {
		return false, nil
	}
	set, err := s.store.GetUpdateSettings()
	if err != nil || set.Disabled {
		return false, err
	}
	st, err := s.store.GetUpdateState()
	if err != nil {
		return false, err
	}
	if !force {
		gap := updateEvery
		if st.Error != "" {
			gap = updateRetry
		}
		if now.Sub(st.Checked) < gap {
			return false, nil
		}
	}
	if ok, err := s.store.TakeUpdateCheckLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !ok {
		return false, err
	}
	defer s.store.ReleaseUpdateCheckLease(replicaID, time.Now().UTC())
	if st, err = s.store.GetUpdateState(true); err != nil { // fresh after the lease
		return true, err
	}
	rels, ferr := s.fetchReleases(ctx)
	st.Checked = now
	if ferr != nil {
		st.Error = ferr.Error()
		slog.Info("update check failed", "err", ferr)
	} else {
		st.Error, st.OK, st.Releases = "", now, rels
		recordUpdateNotice(st, s.running(), now)
	}
	return true, s.store.PutUpdateState(st)
}

// recordUpdateNotice adds a notice for the newest release when it is
// newer than running and was never announced.
func recordUpdateNotice(st *store.UpdateState, running string, now time.Time) {
	if !changelog.Valid(running) || len(st.Releases) == 0 {
		return
	}
	latest := st.Releases[0].Version
	if changelog.Compare(latest, running) <= 0 {
		return
	}
	for _, n := range st.Notices {
		if n.Version == latest {
			return
		}
	}
	st.Notices = append([]store.UpdateNotice{{Version: latest, Running: changelog.Canon(running), Time: now}}, st.Notices...)
}

// fetchReleases: one plain GET of the releases list (no cookies, no
// identifying headers), public addresses only.
func (s *Server) fetchReleases(ctx context.Context) ([]changelog.Published, error) {
	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.updateCheckURL(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "flotila")
	resp, err := netguard.Policy{}.Client(updateTimeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("releases: %s", resp.Status)
	}
	b, err := netguard.ReadAll(resp.Body, updateMaxBody)
	if err != nil {
		return nil, err
	}
	return changelog.ParseGitHub(b, updateKeep)
}

// updateEvents: the versions announced since from (notifications).
func (s *Server) updateCheckEvents(from time.Time) []event {
	st, err := s.store.GetUpdateState()
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range st.Notices {
		if n.Time.Before(from) {
			continue
		}
		detail := fmt.Sprintf("flotila %s is available (this cluster runs %s); see %s/tag/v%s", n.Version, n.Running, updateReleaseURL, n.Version)
		for _, r := range st.Releases {
			if r.Version == n.Version && r.Breaking != "" {
				detail += "\nBreaking / action needed: " + flatLine(r.Breaking, 500)
			}
		}
		out = append(out, event{Key: "flotila-update/" + n.Version, Event: updateEventKind, Name: "v" + n.Version, Detail: detail, Time: n.Time})
	}
	return out
}

func flatLine(s string, max int) string {
	r := []rune(s)
	out := make([]rune, 0, len(r))
	for _, c := range r {
		if c == '\n' || c == '\r' || c == '\t' {
			c = ' '
		}
		out = append(out, c)
	}
	if len(out) > max {
		return string(out[:max]) + "…"
	}
	return string(out)
}

// checkVersion: the platform health check "version" (information only).
func (s *Server) checkVersion() healthCheck {
	c := healthCheck{ID: "version", Category: "platform", Title: "flotila release", Status: "ok", Docs: "/guide/upgrading#what-s-new-and-the-update-check"}
	v, err := s.releaseUpdateView(true)
	switch {
	case err != nil:
		return unknownCheck(c.ID, c.Category, c.Title, err)
	case v.Available:
		c.Finding = fmt.Sprintf("flotila %s runs; %s is available (%d newer release(s))", v.Version, v.Latest.Version, len(v.Releases))
		c.Hint = "read the releases' Breaking / action needed on the System page, then upgrade"
	case !v.Enabled || !v.Configured:
		c.Finding = fmt.Sprintf("flotila %s runs; the update check is off", v.Version)
	case v.Error != "" && v.OK.IsZero():
		c.Finding = fmt.Sprintf("flotila %s runs; the update check could not reach GitHub: %s", v.Version, v.Error)
	case v.OK.IsZero():
		c.Finding = fmt.Sprintf("flotila %s runs; not checked for updates yet", v.Version)
	default:
		c.Finding = fmt.Sprintf("flotila %s runs, the newest release (checked %s)", v.Version, v.OK.Format("2006-01-02 15:04 UTC"))
	}
	return c
}
