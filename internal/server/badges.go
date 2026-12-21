package server

// Status badges: shields-style SVG images for READMEs and wikis. A badge
// shows an app's deploy state or version, an uptime check's uptime (or
// up/down) or a status page's overall state. GET /badge/<token>[.svg]
// needs no sign-in: the token is the secret, kept by its hash like a
// deploy hook's. A badge shows its label (chosen by its creator) and its
// value, nothing else: no app, check or page names. A revoked or unknown
// token gets the same grey "unknown" image (404) whatever the reason, so
// badges are no oracle.

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	badgeTokenPrefix = "fbg_"
	badgeLabelMax    = 40
	badgeValueMax    = 40
	badgeTTL         = 30 * time.Second // the replica's own cache
	badgeCacheMax    = 2000
)

// Badge colors (the shields.io palette).
const (
	badgeGreen      = "#4c1"
	badgeLightGreen = "#97ca00"
	badgeYellow     = "#dfb317"
	badgeOrange     = "#fe7d37"
	badgeRed        = "#e05d44"
	badgeBlue       = "#007ec6"
	badgeGrey       = "#9f9f9f"
	badgeLabelColor = "#555"
)

// badgeMetrics: what each kind can show, the first being the default.
var badgeMetrics = map[string][]string{
	store.BadgeApp:   {"status", "version"},
	store.BadgeCheck: {"30d", "7d", "90d", "24h", "status"},
	store.BadgePage:  {"status"},
}

// defaultBadgeLabel is the label when the creator gives none: generic,
// never a name.
func defaultBadgeLabel(kind, metric string) string {
	switch {
	case kind == store.BadgeApp && metric == "version":
		return "version"
	case kind == store.BadgeApp:
		return "deploy"
	case kind == store.BadgeCheck && metric == "status":
		return "check"
	case kind == store.BadgeCheck:
		return "uptime " + metric
	}
	return "status"
}

func validBadgeLabel(l string) error {
	if !utf8.ValidString(l) || l == "" || utf8.RuneCountInString(l) > badgeLabelMax {
		return fmt.Errorf("label: 1-%d characters", badgeLabelMax)
	}
	for _, r := range l {
		if unicode.IsControl(r) {
			return errors.New("label: no control characters")
		}
	}
	return nil
}

// badgeView is a badge with what it shows now (for the API).
type badgeView struct {
	*store.Badge
	Value string `json:"value"`
	Color string `json:"color"`
}

// listBadges: GET /api/projects/{project}/badges.
func (s *Server) listBadges(w http.ResponseWriter, r *http.Request) {
	bs, err := s.store.Badges(r.PathValue("project"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []badgeView{}
	for _, b := range bs {
		v, c := s.badgeValue(b)
		out = append(out, badgeView{b, v, c})
	}
	writeJSON(w, out)
}

// createBadge: POST /api/projects/{project}/badges {"kind", "target",
// "metric", "label"} → the badge and its URL (shown once).
func (s *Server) createBadge(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var b struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
		Metric string `json:"metric"`
		Label  string `json:"label"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	metrics, ok := badgeMetrics[b.Kind]
	if !ok {
		httpErr(w, 422, errors.New("kind: app, check or page"))
		return
	}
	if b.Metric == "" {
		b.Metric = metrics[0]
	}
	known := false
	for _, m := range metrics {
		known = known || m == b.Metric
	}
	if !known {
		httpErr(w, 422, fmt.Errorf("metric: one of %s for a %s badge", strings.Join(metrics, ", "), b.Kind))
		return
	}
	b.Label = strings.TrimSpace(b.Label)
	if b.Label == "" {
		b.Label = defaultBadgeLabel(b.Kind, b.Metric)
	}
	if err := validBadgeLabel(b.Label); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.badgeTargetIn(project, b.Kind, b.Target); err != nil {
		httpErr(w, 422, err)
		return
	}
	bs, err := s.store.Badges(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(bs) >= store.BadgesMax {
		httpErr(w, 422, fmt.Errorf("a project takes at most %d badges", store.BadgesMax))
		return
	}
	token := badgeTokenPrefix + randomHex(20)
	bd := &store.Badge{Hash: store.HookHash(token), ID: randomHex(6), Project: project, Kind: b.Kind, Target: b.Target,
		Metric: b.Metric, Label: b.Label, Created: time.Now().UTC(), By: who(r).Name}
	if err := s.store.PutBadge(bd); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("badge %s %s %s", bd.Kind, bd.Target, bd.Metric))
	v, c := s.badgeValue(bd)
	writeJSON(w, map[string]any{"badge": badgeView{bd, v, c}, "url": s.ackBase() + "/badge/" + token + ".svg"})
}

// badgeTargetIn checks that the badge's target exists in the project.
func (s *Server) badgeTargetIn(project, kind, target string) error {
	if target == "" {
		return errors.New("target: an app ID, check ID or status page name")
	}
	var in string
	var err error
	switch kind {
	case store.BadgeApp:
		var a *app.App
		if a, err = s.store.Get(target); err == nil {
			in = a.Project
		}
	case store.BadgeCheck:
		var c *store.Check
		if c, err = s.store.GetCheck(target); err == nil {
			in = c.Project
		}
	case store.BadgePage:
		var p *store.StatusPage
		if p, err = s.store.GetStatusPage(target); err == nil {
			in = p.Project
			if in == project && pageAccess(p) != accessPublic {
				return fmt.Errorf("target: status page %s is private; a badge would show its state to anyone", target)
			}
		}
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && in != project) {
		return fmt.Errorf("target: no %s %q in project %s", kind, target, project)
	}
	return err
}

// deleteBadge: DELETE /api/projects/{project}/badges/{id}.
func (s *Server) deleteBadge(w http.ResponseWriter, r *http.Request) {
	bs, err := s.store.Badges(r.PathValue("project"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, b := range bs {
		if b.ID == r.PathValue("id") {
			if err := s.store.DeleteBadge(b); err != nil {
				httpErr(w, 500, err)
				return
			}
			s.badges.forget(b.Hash)
			addAuditNote(r, "badge "+b.Label)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	httpErr(w, 404, store.ErrNotFound)
}

// deleteBadgesOf removes the badges of a deleted app, check, status page
// or project (kind ""), also from this replica's cache.
func (s *Server) deleteBadgesOf(project, kind, target string) {
	for _, h := range s.store.DeleteBadgesOf(project, kind, target) {
		s.badges.forget(h)
	}
}

// badgeValue is what a badge shows now: its value and the value's color.
func (s *Server) badgeValue(b *store.Badge) (string, string) {
	switch b.Kind {
	case store.BadgeApp:
		a, err := s.store.Get(b.Target)
		if err != nil {
			return "unknown", badgeGrey
		}
		if b.Metric == "version" { // colored by the deploy state
			_, c := s.appBadgeState(a)
			return imageVersion(a.Image), c
		}
		return s.appBadgeState(a)
	case store.BadgeCheck:
		c, err := s.store.GetCheck(b.Target)
		if err != nil {
			return "unknown", badgeGrey
		}
		return checkBadge(newCheckView(c, s.locStatesOr(c), time.Now().UTC(), false), b.Metric)
	case store.BadgePage:
		v, err := s.publicStatusFor(b.Target)
		if err != nil || v == nil {
			return "unknown", badgeGrey
		}
		if v.gate.private() { // follows the page's gate
			return "private", badgeGrey
		}
		return pageBadge(v.Status)
	}
	return "unknown", badgeGrey
}

// appBadgeState reads the app's job, its latest deployment and running
// allocations from any server.
func (s *Server) appBadgeState(a *app.App) (string, string) {
	job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale)
	if err != nil || job == nil {
		return appBadge(a, nil, nil, -1)
	}
	dep, _, err := s.nomad.Jobs().LatestDeployment(a.ID, store.Stale)
	if err != nil {
		dep = nil
	}
	running := -1
	if js, _, err := s.nomad.Jobs().Summary(a.ID, store.Stale); err == nil && js != nil {
		running = 0
		for _, tg := range js.Summary {
			running += tg.Running
		}
	}
	return appBadge(a, job, dep, running)
}

// appBadge is an app's deploy state: job nil = not deployed; running -1
// = unknown.
func appBadge(a *app.App, job *api.Job, dep *api.Deployment, running int) (string, string) {
	if job == nil {
		if a.Image == "" && a.Source != nil {
			return "awaiting build", badgeGrey
		}
		return "not deployed", badgeGrey
	}
	if (job.Stop != nil && *job.Stop) || (job.Status != nil && *job.Status == "dead") {
		return "stopped", badgeGrey
	}
	if a.IsPaused() {
		return "paused", badgeGrey
	}
	if dep != nil {
		switch dep.Status {
		case "failed":
			return "failed", badgeRed
		case "successful", "cancelled":
		default: // running, pending, initializing, paused, blocked, unblocking
			return "deploying", badgeBlue
		}
	}
	want := 0
	for _, tg := range job.TaskGroups {
		if tg.Count != nil {
			want += *tg.Count
		}
	}
	if running == 0 || want == 0 {
		asleep := len(a.Services) > 0
		for _, sv := range a.Services {
			asleep = asleep && a.Asleep(sv.Name)
		}
		if asleep {
			return "sleeping", badgeBlue
		}
		if want == 0 {
			return "scaled to 0", badgeGrey
		}
		return "down", badgeRed
	}
	return "running", badgeGreen
}

// imageVersion is an image's tag (or a short digest).
func imageVersion(image string) string {
	if image == "" {
		return "none"
	}
	if i := strings.Index(image, "@"); i >= 0 {
		d := image[i+1:]
		if len(d) > 19 { // sha256: + 12
			d = d[:19]
		}
		return d
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return "latest"
}

func checkBadge(v *checkView, metric string) (string, string) {
	if metric == "status" {
		switch v.Status {
		case "up":
			return "up", badgeGreen
		case "down":
			return "down", badgeRed
		}
		return v.Status, badgeGrey // paused | pending
	}
	if v.Status == "paused" {
		return "paused", badgeGrey
	}
	u, ok := v.Uptime[metric]
	if !ok {
		return "no data", badgeGrey
	}
	return uptimeBadge(u)
}

// uptimeBadge rounds down (99.996 is not 100%) to two decimals.
func uptimeBadge(u float64) (string, string) {
	f := math.Floor(u*100) / 100
	val := strconv.FormatFloat(f, 'f', -1, 64) + "%"
	switch {
	case u >= 99.9:
		return val, badgeGreen
	case u >= 99:
		return val, badgeLightGreen
	case u >= 95:
		return val, badgeYellow
	case u >= 90:
		return val, badgeOrange
	}
	return val, badgeRed
}

func pageBadge(status string) (string, string) {
	switch status {
	case "operational":
		return status, badgeGreen
	case "degraded":
		return status, badgeYellow
	case "outage":
		return status, badgeRed
	case "maintenance":
		return status, badgeBlue
	}
	return "unknown", badgeGrey
}

// badgeCache keeps what badges showed for badgeTTL: a README viewed by
// many must not cost Nomad reads per view.
type badgeCache struct {
	mu sync.Mutex
	m  map[string]cachedBadge
}

type cachedBadge struct {
	label, value, color string
	at                  time.Time
}

func (c *badgeCache) get(hash string, now time.Time) (cachedBadge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.m[hash]
	return b, ok && now.Sub(b.at) < badgeTTL
}

func (c *badgeCache) put(hash string, b cachedBadge) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= badgeCacheMax {
		c.m = map[string]cachedBadge{}
	}
	c.m[hash] = b
}

func (c *badgeCache) forget(hash string) {
	c.mu.Lock()
	delete(c.m, hash)
	c.mu.Unlock()
}

// serveBadge: GET /badge/{token} (the token, optionally with .svg), no
// sign-in.
func (s *Server) serveBadge(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSuffix(r.PathValue("token"), ".svg")
	label, value, color, code := "badge", "unknown", badgeGrey, http.StatusNotFound
	if strings.HasPrefix(token, badgeTokenPrefix) && len(token) <= 80 {
		hash, now := store.HookHash(token), time.Now()
		if cb, ok := s.badges.get(hash, now); ok {
			label, value, color, code = cb.label, cb.value, cb.color, http.StatusOK
		} else if b, err := s.store.BadgeByToken(token); err != nil {
			code = http.StatusServiceUnavailable
		} else if b != nil {
			value, color = s.badgeValue(b)
			label, code = b.Label, http.StatusOK
			s.badges.put(hash, cachedBadge{label, value, color, now})
		}
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "max-age=60")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		w.Write(badgeSVG(label, value, color))
	}
}

// textWidth approximates the width of s in Verdana 11px (shields' font),
// in tenths of a pixel, by character class: no font metrics needed.
func textWidth(s string) int {
	w := 0
	for _, r := range s {
		switch {
		case strings.ContainsRune("ijl.,:;'|!", r):
			w += 33
		case strings.ContainsRune(" fIrt()[]{}/\\-`\"", r):
			w += 46
		case strings.ContainsRune("mwMW@%", r):
			w += 108
		case r >= '0' && r <= '9', strings.ContainsRune("#$+<=>?^_~*&", r):
			w += 70
		case r >= 'A' && r <= 'Z':
			w += 76
		case r < 0x80:
			w += 64
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			w += 110
		default:
			w += 72
		}
	}
	return w
}

// clipRunes shortens s to n runes (an ellipsis replaces the rest).
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// badgeSVG renders a flat shields-style badge: label on grey, value on
// color. All text is escaped; colors are this file's constants.
func badgeSVG(label, value, color string) []byte {
	label, value = clipRunes(label, badgeLabelMax), clipRunes(value, badgeValueMax)
	lw, vw := textWidth(label), textWidth(value)
	lbox, vbox := (lw+100)/10, (vw+100)/10 // 5 px padding each side
	total := lbox + vbox
	l, v := html.EscapeString(label), html.EscapeString(value)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="20" role="img" aria-label="%s: %s">`, total, l, v)
	fmt.Fprintf(&b, `<title>%s: %s</title>`, l, v)
	b.WriteString(`<linearGradient id="s" x2="0" y2="100%"><stop offset="0" stop-color="#bbb" stop-opacity=".1"/><stop offset="1" stop-opacity=".1"/></linearGradient>`)
	fmt.Fprintf(&b, `<clipPath id="r"><rect width="%d" height="20" rx="3" fill="#fff"/></clipPath>`, total)
	fmt.Fprintf(&b, `<g clip-path="url(#r)"><rect width="%d" height="20" fill="%s"/><rect x="%d" width="%d" height="20" fill="%s"/><rect width="%d" height="20" fill="url(#s)"/></g>`,
		lbox, badgeLabelColor, lbox, vbox, color, total)
	b.WriteString(`<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" text-rendering="geometricPrecision" font-size="110">`)
	for _, t := range []struct {
		x, w int
		s    string
	}{{lbox * 5, lw, l}, {lbox*10 + vbox*5, vw, v}} {
		fmt.Fprintf(&b, `<text aria-hidden="true" x="%d" y="150" fill="#010101" fill-opacity=".3" transform="scale(.1)" textLength="%d">%s</text>`, t.x, t.w, t.s)
		fmt.Fprintf(&b, `<text x="%d" y="140" transform="scale(.1)" fill="#fff" textLength="%d">%s</text>`, t.x, t.w, t.s)
	}
	b.WriteString(`</g></svg>`)
	return []byte(b.String())
}
