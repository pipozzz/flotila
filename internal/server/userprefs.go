package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/changelog"
	"github.com/pipozzz/flotila/internal/store"
)

// Per-user UI preferences (GET/PUT /api/me/prefs, own only): pinned apps,
// databases, projects, environments, dashboards and saved log searches,
// shown at the top of the sidebar and in the command palette, following
// the user across browsers (flotila/user-prefs/<user>, store/userprefs.go).
// Recently opened items stay in the browser. Saved views of the app lists
// (#752) are in the same record: columns, sort, grouping, scope and filter,
// checked here against the lists' columns (listViewColumns). The
// appearance (#758: theme, high contrast, reduced motion) too, so the
// Account page's choice follows the user; the browser keeps a copy in
// localStorage for the first paint. And the desktop notifications opt-in
// (#800, "desktop": enabled + kinds turned off), read by the UI's notifier
// (web/src/lib/desktopnotify*.js).
//
// What a user sees can change after they pinned something: a pin of a
// project they no longer see is left out of GET (not deleted, it comes
// back with the access) and a PUT keeps it. A pinned object that was
// removed stays until the user unpins it; the UI marks it.

// pinTypes are the kinds of items that can be pinned.
var pinTypes = []string{"app", "addon", "project", "environment", "dashboard", "log_search"}

var pinIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.~/-]{0,199}$`)

const pinTitleMax = 100

type userPrefsView struct {
	*store.UserPrefs
	Version   uint64         `json:"version"`   // the record's modify index; PUT's version
	Available bool           `json:"available"` // false: no user account (the install token)
	Limits    map[string]int `json:"limits"`
}

// visiblePins: the pins the identity may see now.
func visiblePins(id identity, pins []store.Pin) []store.Pin {
	out := []store.Pin{}
	for _, p := range pins {
		if pinVisible(id, p) {
			out = append(out, p)
		}
	}
	return out
}

func pinVisible(id identity, p store.Pin) bool {
	if p.Project == "" {
		return p.Type == "log_search" // the user's own saved search
	}
	return id.sees(p.Project)
}

func (s *Server) prefsView(id identity, p *store.UserPrefs, idx uint64) userPrefsView {
	return userPrefsView{UserPrefs: &store.UserPrefs{Pins: visiblePins(id, p.Pins), Views: p.Views, Appearance: p.Appearance, Dismissed: p.Dismissed, SeenVersion: p.SeenVersion, Desktop: p.Desktop}, Version: idx, Available: true,
		Limits: prefsLimits()}
}

func prefsLimits() map[string]int {
	return map[string]int{"pins": store.UserPinsMax, "views": store.UserViewsMax}
}

// getUserPrefs: GET /api/me/prefs.
func (s *Server) getUserPrefs(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		writeJSON(w, userPrefsView{UserPrefs: &store.UserPrefs{Pins: []store.Pin{}, Views: []store.ListView{}}, Limits: prefsLimits()})
		return
	}
	p, idx, err := s.store.UserPrefsOf(id.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.prefsView(id, p, idx))
}

// putUserPrefs: PUT /api/me/prefs {"pins","views","appearance","seen_version","desktop","version"}. Omitted fields keep
// their stored values; version (from GET) makes the write fail with 409
// when the record moved since.
func (s *Server) putUserPrefs(w http.ResponseWriter, r *http.Request) {
	user, ok := prefsOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		Pins        *[]store.Pin         `json:"pins"`
		Views       *[]store.ListView    `json:"views"`
		Appearance  *store.Appearance    `json:"appearance"`
		SeenVersion *string              `json:"seen_version"`
		Desktop     *store.DesktopNotify `json:"desktop"`
		Version     uint64               `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.Appearance != nil {
		if err := checkAppearance(body.Appearance); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if body.SeenVersion != nil {
		v := strings.TrimSpace(*body.SeenVersion)
		if v != "" && changelog.Canon(v) == "" {
			httpErr(w, 422, fmt.Errorf("seen_version %q: a release such as 0.52.0", v))
			return
		}
		v = changelog.Canon(v)
		body.SeenVersion = &v
	}
	if body.Desktop != nil {
		if err := checkDesktop(body.Desktop); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	id := who(r)
	p, idx, err := s.store.UpdateUserPrefs(user, body.Version, func(cur *store.UserPrefs) error {
		if body.SeenVersion != nil {
			cur.SeenVersion = *body.SeenVersion
		}
		if body.Appearance != nil {
			cur.Appearance = body.Appearance
		}
		if body.Desktop != nil {
			cur.Desktop = body.Desktop
		}
		if body.Views != nil {
			views, err := checkViews(*body.Views, cur.Views)
			if err != nil {
				return err
			}
			cur.Views = views
		}
		if body.Pins == nil {
			return nil
		}
		pins, err := s.checkPins(id, *body.Pins, cur.Pins)
		if err != nil {
			return err
		}
		cur.Pins = pins
		return nil
	})
	switch {
	case errors.Is(err, store.ErrPrefsConflict):
		writeJSONCode(w, http.StatusConflict, map[string]string{"error": err.Error() + "; read them again", "code": "version_mismatch"})
		return
	case errors.Is(err, store.ErrPrefsInvalid):
		httpErr(w, 422, errors.New(strings.TrimPrefix(err.Error(), store.ErrPrefsInvalid.Error()+": ")))
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.prefsView(id, p, idx))
}

// checkPins checks the pins a user sends against what is stored: stored
// ones keep their project and time, new ones must exist and be seen, and
// stored pins the user does not see now are kept after them.
func (s *Server) checkPins(id identity, in, stored []store.Pin) ([]store.Pin, error) {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{store.ErrPrefsInvalid}, a...)...)
	}
	key := func(p store.Pin) string { return p.Type + "\x00" + p.ID }
	old := map[string]store.Pin{}
	for _, p := range stored {
		old[key(p)] = p
	}
	seen := map[string]bool{}
	out := []store.Pin{}
	now := time.Now().UTC().Truncate(time.Second)
	for i, p := range in {
		at := fmt.Sprintf("pin %d", i+1)
		if !slices.Contains(pinTypes, p.Type) {
			return nil, bad("%s: type %q: one of %s", at, p.Type, strings.Join(pinTypes, ", "))
		}
		if !pinIDRe.MatchString(p.ID) || strings.Contains(p.ID, "..") {
			return nil, bad("%s: id %q: letters, digits and _ . ~ / -, at most 200", at, p.ID)
		}
		k := key(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		title := strings.TrimSpace(p.Title)
		if len([]rune(title)) > pinTitleMax {
			title = string([]rune(title)[:pinTitleMax])
		}
		if strings.ContainsAny(title, "\x00\r\n") {
			return nil, bad("%s: title: one line", at)
		}
		if o, ok := old[k]; ok && pinVisible(id, o) {
			o.Title = title
			out = append(out, o)
			continue
		}
		project, err := s.pinProject(id, p.Type, p.ID)
		var missing pinMissing
		if errors.As(err, &missing) {
			return nil, bad("%s: %s", at, missing.msg)
		} else if err != nil {
			return nil, err
		}
		out = append(out, store.Pin{Type: p.Type, ID: p.ID, Project: project, Title: title, At: now})
	}
	for _, o := range stored {
		if !pinVisible(id, o) && !seen[key(o)] {
			out = append(out, o)
		}
	}
	if len(out) > store.UserPinsMax {
		return nil, bad("at most %d pins", store.UserPinsMax)
	}
	return out, nil
}

// pinProject finds the project of an item to pin, which must exist and be
// seen by the identity.
func (s *Server) pinProject(id identity, typ, pid string) (string, error) {
	errNo := pinMissing{fmt.Sprintf("no %s %q", strings.ReplaceAll(kindNoun(typ), "_", " "), pid)}
	project := ""
	switch typ {
	case "project":
		if _, err := s.store.GetProject(pid); err != nil {
			return "", notFoundOr(err, errNo)
		}
		project = pid
	case "environment", "dashboard":
		p, rest, ok := strings.Cut(pid, "/")
		if !ok || rest == "" || strings.Contains(rest, "/") {
			return "", pinMissing{fmt.Sprintf("id %q: <project>/<%s>", pid, typ)}
		}
		if typ == "environment" {
			pr, err := s.store.GetProject(p)
			if err != nil {
				return "", notFoundOr(err, errNo)
			}
			if !slices.Contains(pr.Environments, rest) {
				return "", errNo
			}
		} else if _, err := s.store.GetDashboard(p, rest); err != nil {
			return "", notFoundOr(err, errNo)
		}
		project = p
	case "app":
		a, err := s.store.GetSpec(pid)
		if err != nil {
			return "", notFoundOr(err, errNo)
		}
		project = a.Project
	case "addon":
		d, err := s.store.GetDB(pid)
		if err != nil {
			return "", notFoundOr(err, errNo)
		}
		project = d.Project
	case "log_search":
		ls, _, err := s.findLogSearch(id, pid)
		if err != nil {
			return "", notFoundOr(err, errNo)
		}
		if !ls.Shared {
			return "", nil
		}
		project = ls.Project
	}
	if project == "" || !id.sees(project) {
		return "", errNo
	}
	return project, nil
}

// pinMissing: the item to pin does not exist or is not seen (422).
type pinMissing struct{ msg string }

func (e pinMissing) Error() string { return e.msg }

// notFoundOr: a missing record reads as errNo, other errors as they are.
func notFoundOr(err error, errNo pinMissing) error {
	if errors.Is(err, store.ErrNotFound) {
		return errNo
	}
	return err
}

// listViewColumns: the columns of the app lists a saved view may show and
// sort by (web/src/lib/listviews.js has the same list).
var listViewColumns = []string{"type", "status", "instances", "domains", "labels", "image", "cpu", "memory", "cost", "deployed", "environment"}

var (
	viewIDRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	viewLabelKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,62}$`)
)

const (
	viewNameMax   = 60
	viewFilterMax = 100
)

// checkViews checks the saved views a user sends; a view whose settings
// did not change keeps its time.
func checkViews(in, stored []store.ListView) ([]store.ListView, error) {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{store.ErrPrefsInvalid}, a...)...)
	}
	if len(in) > store.UserViewsMax {
		return nil, bad("at most %d saved views", store.UserViewsMax)
	}
	old := map[string]store.ListView{}
	for _, v := range stored {
		old[v.ID] = v
	}
	now := time.Now().UTC().Truncate(time.Second)
	ids, names := map[string]bool{}, map[string]bool{}
	out := []store.ListView{}
	for i, v := range in {
		at := fmt.Sprintf("view %d", i+1)
		if !viewIDRe.MatchString(v.ID) {
			return nil, bad("%s: id %q: lowercase letters, digits and -, at most 40", at, v.ID)
		}
		if ids[v.ID] {
			return nil, bad("%s: id %q twice", at, v.ID)
		}
		ids[v.ID] = true
		v.Name = strings.TrimSpace(v.Name)
		if v.Name == "" || len([]rune(v.Name)) > viewNameMax || strings.ContainsAny(v.Name, "\x00\r\n\t") {
			return nil, bad("%s: name: one line of 1-%d characters", at, viewNameMax)
		}
		if names[strings.ToLower(v.Name)] {
			return nil, bad("%s: name %q twice", at, v.Name)
		}
		names[strings.ToLower(v.Name)] = true
		cols := []string{}
		for _, c := range v.Columns {
			if !slices.Contains(listViewColumns, c) {
				return nil, bad("%s: column %q: one of %s", at, c, strings.Join(listViewColumns, ", "))
			}
			if !slices.Contains(cols, c) {
				cols = append(cols, c)
			}
		}
		v.Columns = cols
		if v.Sort != "" && v.Sort != "name" && !slices.Contains(listViewColumns, v.Sort) {
			return nil, bad("%s: sort %q: name or a column", at, v.Sort)
		}
		if v.Sort == "name" {
			v.Sort = ""
		}
		switch {
		case v.Group == "", v.Group == "status", v.Group == "environment":
		case strings.HasPrefix(v.Group, "label:") && viewLabelKeyRe.MatchString(strings.TrimPrefix(v.Group, "label:")):
		default:
			return nil, bad("%s: group %q: status, environment or label:<key>", at, v.Group)
		}
		if v.Scope != "" && v.Scope != "project" {
			return nil, bad("%s: scope %q: empty (the environment) or project", at, v.Scope)
		}
		v.Filter = strings.TrimSpace(v.Filter)
		if len([]rune(v.Filter)) > viewFilterMax || strings.ContainsAny(v.Filter, "\x00\r\n") {
			return nil, bad("%s: filter: one line of at most %d characters", at, viewFilterMax)
		}
		v.At = now
		if o, ok := old[v.ID]; ok {
			o2 := v
			o2.At = o.At
			if viewsEqual(o, o2) {
				v.At = o.At
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func viewsEqual(a, b store.ListView) bool {
	return a.ID == b.ID && a.Name == b.Name && slices.Equal(a.Columns, b.Columns) && a.Sort == b.Sort && a.Desc == b.Desc &&
		a.Group == b.Group && a.Scope == b.Scope && a.Filter == b.Filter && a.At.Equal(b.At)
}

// checkAppearance checks a user's appearance choice; "system" (or empty)
// follows the browser and is stored as empty.
func checkAppearance(a *store.Appearance) error {
	one := func(field string, v *string, allowed ...string) error {
		if *v == "system" {
			*v = ""
		}
		if *v != "" && !slices.Contains(allowed, *v) {
			return fmt.Errorf("appearance: %s %q: system or one of %s", field, *v, strings.Join(allowed, ", "))
		}
		return nil
	}
	if err := one("theme", &a.Theme, "light", "dark"); err != nil {
		return err
	}
	if err := one("contrast", &a.Contrast, "high", "normal"); err != nil {
		return err
	}
	return one("motion", &a.Motion, "reduce")
}

// checkDesktop checks the desktop notifications opt-in: Off holds known
// kinds (store.DesktopKinds), each once, sorted.
func checkDesktop(d *store.DesktopNotify) error {
	off := []string{}
	for _, k := range d.Off {
		if !slices.Contains(store.DesktopKinds, k) {
			return fmt.Errorf("desktop: off %q: one of %s", k, strings.Join(store.DesktopKinds, ", "))
		}
		if !slices.Contains(off, k) {
			off = append(off, k)
		}
	}
	slices.Sort(off)
	d.Off = off
	if len(d.Off) == 0 {
		d.Off = nil
	}
	return nil
}
