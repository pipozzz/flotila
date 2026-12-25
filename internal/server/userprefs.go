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

	"github.com/pipozzz/flotila/internal/store"
)

// Per-user UI preferences (GET/PUT /api/me/prefs, own only): pinned apps,
// databases, projects, environments, dashboards and saved log searches,
// shown at the top of the sidebar and in the command palette, following
// the user across browsers (flotila/user-prefs/<user>, store/userprefs.go).
// Recently opened items stay in the browser.
//
// What a user sees can change after they pinned something: a pin of a
// project they no longer see is left out of GET (not deleted, it comes
// back with the access) and a PUT keeps it. A pinned object that was
// removed stays until the user unpins it; the UI marks it.

// pinTypes are the kinds of items that can be pinned.
var pinTypes = []string{"app", "database", "project", "environment", "dashboard", "log_search"}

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
	return userPrefsView{UserPrefs: &store.UserPrefs{Pins: visiblePins(id, p.Pins)}, Version: idx, Available: true,
		Limits: map[string]int{"pins": store.UserPinsMax}}
}

// getUserPrefs: GET /api/me/prefs.
func (s *Server) getUserPrefs(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		writeJSON(w, userPrefsView{UserPrefs: &store.UserPrefs{Pins: []store.Pin{}}, Limits: map[string]int{"pins": store.UserPinsMax}})
		return
	}
	p, idx, err := s.store.UserPrefsOf(id.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.prefsView(id, p, idx))
}

// putUserPrefs: PUT /api/me/prefs {"pins","version"}. Omitted fields keep
// their stored values; version (from GET) makes the write fail with 409
// when the record moved since.
func (s *Server) putUserPrefs(w http.ResponseWriter, r *http.Request) {
	user, ok := prefsOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		Pins    *[]store.Pin `json:"pins"`
		Version uint64       `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	p, idx, err := s.store.UpdateUserPrefs(user, body.Version, func(cur *store.UserPrefs) error {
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
	errNo := pinMissing{fmt.Sprintf("no %s %q", strings.ReplaceAll(typ, "_", " "), pid)}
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
	case "database":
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
