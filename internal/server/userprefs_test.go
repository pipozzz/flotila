package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestUserPrefsAPI(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	for _, p := range []*app.Project{{Name: "shop", Environments: []string{"prod", "dev"}}, {Name: "blog", Environments: []string{"prod"}}} {
		if err := s.store.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.Put(&app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "nginx:1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Put(&app.App{ID: "blog--prod--web", Name: "web", Project: "blog", Environment: "prod", Image: "nginx:1"}); err != nil {
		t.Fatal(err)
	}
	everywhere := identity{Name: "ana", Via: "session", Role: auth.Viewer, base: auth.Viewer, baseAll: true, need: auth.Viewer}
	shopOnly := everywhere
	shopOnly.Projects, shopOnly.baseIn, shopOnly.baseAll = []string{"shop"}, []string{"shop"}, false

	call := func(id identity, method, body string) (int, userPrefsView, string) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/me/prefs", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			s.getUserPrefs(w, r)
		} else {
			s.putUserPrefs(w, r)
		}
		var v userPrefsView
		json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v, w.Body.String()
	}

	// Nothing stored yet.
	code, v, _ := call(everywhere, "GET", "")
	if code != 200 || !v.Available || len(v.Pins) != 0 || v.Version != 0 || v.Limits["pins"] != store.UserPinsMax {
		t.Fatalf("empty: %d %+v", code, v)
	}
	// Pins of both projects; duplicates folded, the server fills projects.
	code, v, body := call(everywhere, "PUT", `{"pins":[
		{"type":"app","id":"shop--prod--web","project":"blog"},
		{"type":"environment","id":"shop/dev"},
		{"type":"project","id":"blog","title":"  The blog  "},
		{"type":"app","id":"blog--prod--web"},
		{"type":"app","id":"shop--prod--web"}]}`)
	if code != 200 || len(v.Pins) != 4 || v.Version == 0 {
		t.Fatalf("put: %d %s", code, body)
	}
	if p := v.Pins[0]; p.Project != "shop" || p.At.IsZero() {
		t.Errorf("project not taken from the record: %+v", p)
	}
	if v.Pins[2].Title != "The blog" {
		t.Errorf("title: %q", v.Pins[2].Title)
	}
	ver := v.Version

	// A user limited to shop sees only its pins; a PUT keeps the others.
	_, v, _ = call(shopOnly, "GET", "")
	if len(v.Pins) != 2 || v.Pins[0].ID != "shop--prod--web" || v.Pins[1].ID != "shop/dev" {
		t.Fatalf("filtered: %+v", v.Pins)
	}
	code, v, body = call(shopOnly, "PUT", fmt.Sprintf(`{"version":%d,"pins":[{"type":"environment","id":"shop/dev"}]}`, ver))
	if code != 200 || len(v.Pins) != 1 {
		t.Fatalf("limited put: %d %s", code, body)
	}
	stored, idx, err := s.store.UserPrefsOf("ana")
	if err != nil || len(stored.Pins) != 3 || stored.Pins[0].ID != "shop/dev" || stored.Pins[1].ID != "blog" || idx != v.Version {
		t.Fatalf("hidden pins not kept: %+v %v", stored.Pins, err)
	}
	// The stale version is refused.
	if code, _, body = call(everywhere, "PUT", fmt.Sprintf(`{"version":%d,"pins":[]}`, ver)); code != 409 || !strings.Contains(body, "version_mismatch") {
		t.Errorf("stale version: %d %s", code, body)
	}
	// Pinning what the user does not see, or what does not exist.
	for _, c := range []struct {
		id         identity
		body, want string
	}{
		{shopOnly, `{"pins":[{"type":"app","id":"blog--prod--web"}]}`, "no app"},
		{everywhere, `{"pins":[{"type":"app","id":"shop--prod--gone"}]}`, "no app"},
		{everywhere, `{"pins":[{"type":"environment","id":"shop/qa"}]}`, "no environment"},
		{everywhere, `{"pins":[{"type":"environment","id":"shop"}]}`, "project"},
		{everywhere, `{"pins":[{"type":"dashboard","id":"shop/x"}]}`, "no dashboard"},
		{everywhere, `{"pins":[{"type":"log_search","id":"nope"}]}`, "no log search"},
		{everywhere, `{"pins":[{"type":"node","id":"n1"}]}`, "type"},
		{everywhere, `{"pins":[{"type":"app","id":"../x"}]}`, "id"},
		{everywhere, `{"pins":[{"type":"project","id":"shop","title":"a\nb"}]}`, "one line"},
	} {
		if code, _, body := call(c.id, "PUT", c.body); code != 422 || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s, want 422 %q", c.body, code, body, c.want)
		}
	}
	// Too many.
	var many []string
	for i := 0; i <= store.UserPinsMax; i++ {
		many = append(many, fmt.Sprintf(`{"type":"project","id":"shop","title":"%d"}`, i))
	}
	if code, v, _ := call(everywhere, "PUT", `{"pins":[`+strings.Join(many, ",")+`]}`); code != 200 || len(v.Pins) != 1 {
		t.Errorf("duplicates are folded: %d %d", code, len(v.Pins))
	}
	// Omitted pins keep them.
	before, _, _ := s.store.UserPrefsOf("ana")
	if code, v, _ := call(everywhere, "PUT", `{}`); code != 200 || len(v.Pins) != len(before.Pins) {
		t.Errorf("omitted pins: %d %+v", code, v.Pins)
	}

	// The install token has none.
	root := identity{Name: "root", Via: "root", Role: auth.Admin, base: auth.Admin, baseAll: true}
	if code, v, _ := call(root, "GET", ""); code != 200 || v.Available || v.Pins == nil {
		t.Errorf("root get: %d %+v", code, v)
	}
	if code, _, _ := call(root, "PUT", `{"pins":[]}`); code != 422 {
		t.Errorf("root put: %d", code)
	}

	// Removed with the user.
	if err := s.store.DeleteUserPrefs("ana"); err != nil {
		t.Fatal(err)
	}
	if p, idx, err := s.store.UserPrefsOf("ana"); err != nil || len(p.Pins) != 0 || idx != 0 {
		t.Errorf("after delete: %+v %d %v", p, idx, err)
	}
}

func TestPinVisible(t *testing.T) {
	ana := identity{Name: "ana", base: auth.Viewer, Projects: []string{"shop"}, baseIn: []string{"shop"}}
	for _, c := range []struct {
		p    store.Pin
		want bool
	}{
		{store.Pin{Type: "app", ID: "shop--prod--web", Project: "shop"}, true},
		{store.Pin{Type: "app", ID: "blog--prod--web", Project: "blog"}, false},
		{store.Pin{Type: "log_search", ID: "abc"}, true}, // her own
		{store.Pin{Type: "app", ID: "x"}, false},         // no project: never
	} {
		if got := pinVisible(ana, c.p); got != c.want {
			t.Errorf("%+v: %v, want %v", c.p, got, c.want)
		}
	}
}

func TestUserPrefsViews(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	ana := identity{Name: "ana", Via: "session", Role: auth.Viewer, base: auth.Viewer, baseAll: true, need: auth.Viewer}
	call := func(method, body string) (int, userPrefsView, string) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/me/prefs", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, ana))
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			s.getUserPrefs(w, r)
		} else {
			s.putUserPrefs(w, r)
		}
		var v userPrefsView
		json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v, w.Body.String()
	}

	code, v, _ := call("GET", "")
	if code != 200 || v.Views == nil || len(v.Views) != 0 || v.Limits["views"] != store.UserViewsMax {
		t.Fatalf("empty: %d %+v", code, v)
	}
	// Views alone make a record; columns are folded, sort "name" is the default.
	code, v, body := call("PUT", `{"views":[
		{"id":"by-cost","name":" By cost ","columns":["status","cost","cost","cpu"],"sort":"cost","desc":true,"group":"environment","scope":"project","filter":" api "},
		{"id":"tiers","name":"Tiers","columns":["labels"],"sort":"name","group":"label:tier"}]}`)
	if code != 200 || len(v.Views) != 2 || v.Version == 0 {
		t.Fatalf("put: %d %s", code, body)
	}
	w0 := v.Views[0]
	if w0.Name != "By cost" || len(w0.Columns) != 3 || w0.Filter != "api" || w0.At.IsZero() || v.Views[1].Sort != "" {
		t.Errorf("normalized: %+v %+v", w0, v.Views[1])
	}
	// Pins next to views: each kept when the other is written.
	code, v, body = call("PUT", fmt.Sprintf(`{"version":%d,"pins":[{"type":"project","id":"shop"}]}`, v.Version))
	if code != 200 || len(v.Views) != 2 || len(v.Pins) != 1 {
		t.Fatalf("pins next to views: %d %s", code, body)
	}
	// An unchanged view keeps its time.
	at := v.Views[0].At
	views, _ := json.Marshal(v.Views)
	if code, v, body = call("PUT", `{"views":`+string(views)+`}`); code != 200 || !v.Views[0].At.Equal(at) {
		t.Errorf("unchanged view: %d %s", code, body)
	}
	// A stale version is refused.
	if code, _, body := call("PUT", `{"version":1,"views":[]}`); code != 409 {
		t.Errorf("stale: %d %s", code, body)
	}
	for _, c := range []struct{ body, want string }{
		{`{"views":[{"id":"A b","name":"x"}]}`, "id"},
		{`{"views":[{"id":"a","name":""}]}`, "name"},
		{`{"views":[{"id":"a","name":"x\ny"}]}`, "name"},
		{`{"views":[{"id":"a","name":"x"},{"id":"a","name":"y"}]}`, "twice"},
		{`{"views":[{"id":"a","name":"x"},{"id":"b","name":"X"}]}`, "twice"},
		{`{"views":[{"id":"a","name":"x","columns":["secret"]}]}`, "column"},
		{`{"views":[{"id":"a","name":"x","sort":"env"}]}`, "sort"},
		{`{"views":[{"id":"a","name":"x","group":"label:Bad Key"}]}`, "group"},
		{`{"views":[{"id":"a","name":"x","group":"node"}]}`, "group"},
		{`{"views":[{"id":"a","name":"x","scope":"cluster"}]}`, "scope"},
		{`{"views":[{"id":"a","name":"x","filter":"` + strings.Repeat("y", 101) + `"}]}`, "filter"},
	} {
		if code, _, body := call("PUT", c.body); code != 422 || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s, want 422 %q", c.body, code, body, c.want)
		}
	}
	var many []string
	for i := 0; i <= store.UserViewsMax; i++ {
		many = append(many, fmt.Sprintf(`{"id":"v%d","name":"View %d"}`, i, i))
	}
	if code, _, body := call("PUT", `{"views":[`+strings.Join(many, ",")+`]}`); code != 422 || !strings.Contains(body, "at most") {
		t.Errorf("too many: %d %s", code, body)
	}
	// Removing the pins keeps the record while views are left; removing
	// both removes it.
	if code, v, _ := call("PUT", `{"pins":[]}`); code != 200 || v.Version == 0 || len(v.Views) != 2 {
		t.Errorf("views left: %d %+v", code, v)
	}
	if code, v, _ := call("PUT", `{"views":[]}`); code != 200 || v.Version != 0 {
		t.Errorf("nothing left: %d %+v", code, v)
	}
}

func TestUserPrefsAppearance(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	ana := identity{Name: "ana", Via: "session", Role: auth.Viewer, base: auth.Viewer, baseAll: true, need: auth.Viewer}
	call := func(method, body string) (int, userPrefsView, string) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/me/prefs", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, ana))
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			s.getUserPrefs(w, r)
		} else {
			s.putUserPrefs(w, r)
		}
		var v userPrefsView
		json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v, w.Body.String()
	}

	if _, v, body := call("GET", ""); v.Appearance != nil || strings.Contains(body, "appearance") {
		t.Fatalf("nothing stored: %s", body)
	}
	for _, bad := range []string{`{"theme":"blue"}`, `{"contrast":"more"}`, `{"motion":"full"}`} {
		if code, _, body := call("PUT", `{"appearance":`+bad+`}`); code != 422 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	// The appearance alone makes a record; "system" is stored as empty.
	code, v, body := call("PUT", `{"appearance":{"theme":"system","contrast":"high","motion":"reduce"}}`)
	if code != 200 || v.Version == 0 || v.Appearance == nil || *v.Appearance != (store.Appearance{Contrast: "high", Motion: "reduce"}) {
		t.Fatalf("put: %d %s", code, body)
	}
	// Pins keep it; it keeps pins.
	code, v, body = call("PUT", `{"pins":[{"type":"project","id":"shop"}]}`)
	if code != 200 || v.Appearance == nil || v.Appearance.Contrast != "high" || len(v.Pins) != 1 {
		t.Fatalf("pins next to appearance: %d %s", code, body)
	}
	code, v, body = call("PUT", `{"appearance":{"theme":"dark"}}`)
	if code != 200 || len(v.Pins) != 1 || *v.Appearance != (store.Appearance{Theme: "dark"}) {
		t.Fatalf("replace: %d %s", code, body)
	}
	// Back to the browser's defaults and no pins: the record goes away.
	call("PUT", `{"pins":[]}`)
	code, v, body = call("PUT", `{"appearance":{"theme":"system","contrast":"system","motion":"system"}}`)
	if code != 200 || v.Version != 0 || v.Appearance != nil {
		t.Fatalf("defaults: %d %s", code, body)
	}
}

func TestUserPrefsDesktop(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	ana := identity{Name: "ana", Via: "session", Role: auth.Viewer, base: auth.Viewer, baseAll: true, need: auth.Viewer}
	call := func(body string) (int, userPrefsView, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPut, "/api/me/prefs", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, ana))
		w := httptest.NewRecorder()
		s.putUserPrefs(w, r)
		var v userPrefsView
		json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v, w.Body.String()
	}
	if code, _, body := call(`{"desktop":{"enabled":true,"off":["alerts"]}}`); code != 422 {
		t.Fatalf("unknown kind: %d %s", code, body)
	}
	// Kinds once, sorted; the opt-in alone makes a record.
	code, v, body := call(`{"desktop":{"enabled":true,"off":["run","build","run"]}}`)
	if code != 200 || v.Version == 0 || v.Desktop == nil || !v.Desktop.Enabled || strings.Join(v.Desktop.Off, ",") != "build,run" {
		t.Fatalf("put: %d %s", code, body)
	}
	// Other fields keep it.
	code, v, body = call(`{"appearance":{"theme":"dark"}}`)
	if code != 200 || v.Desktop == nil || !v.Desktop.Enabled {
		t.Fatalf("kept: %d %s", code, body)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/me/prefs", nil)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, ana))
	w := httptest.NewRecorder()
	s.getUserPrefs(w, r)
	if !strings.Contains(w.Body.String(), `"desktop":{"enabled":true,"off":["build","run"]}`) {
		t.Fatalf("get: %s", w.Body.String())
	}
	// Off and nothing turned off: removed, with the rest the record goes.
	call(`{"appearance":{"theme":"system"}}`)
	code, v, body = call(`{"desktop":{"enabled":false}}`)
	if code != 200 || v.Desktop != nil || v.Version != 0 {
		t.Fatalf("off: %d %s", code, body)
	}
}
