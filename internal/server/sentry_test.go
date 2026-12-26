package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/sentry"
	"github.com/pipozzz/flotila/internal/store"
)

func TestSentryIngest(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "nginx:1",
		Services: []app.Service{{Name: "web", Port: 80}}}
	a.Defaults()
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/apps/{name}/sentry", s.postSentryKey)
	mux.HandleFunc("GET /api/apps/{name}/sentry", s.getSentryKey)
	mux.HandleFunc("DELETE /api/apps/{name}/sentry", s.deleteSentryKey)
	mux.HandleFunc("POST /api/sentry/api/{id}/envelope/", s.sentryEnvelope)
	do := func(method, path string, body []byte, h map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Host = "flotila.example.com"
		r.Header.Set("X-Forwarded-Proto", "https")
		for k, v := range h {
			r.Header.Set(k, v)
		}
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "ann"}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	// Make a key: the DSN once, never the key afterwards.
	w := do("POST", "/api/apps/shop--prod--web/sentry", nil, nil)
	var made struct {
		DSN string `json:"dsn"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &made) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	u, err := url.Parse(made.DSN)
	if err != nil || u.Host != "flotila.example.com" || u.Scheme != "https" || !strings.HasPrefix(u.Path, "/api/sentry/") {
		t.Fatalf("dsn %q", made.DSN)
	}
	key, pid := u.User.Username(), strings.TrimPrefix(u.Path, "/api/sentry/")
	if g := do("GET", "/api/apps/shop--prod--web/sentry", nil, nil); g.Code != 200 || strings.Contains(g.Body.String(), key) ||
		!strings.Contains(g.Body.String(), `"enabled":true`) {
		t.Fatalf("%d %s", g.Code, g.Body)
	}
	endpoint := "/api/sentry/api/" + pid + "/envelope/"

	// A Python-style envelope, gzipped, the key in X-Sentry-Auth.
	ev := `{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","platform":"python","release":"shop@1.4.2",
"user":{"email":"ann@example.com"},"request":{"headers":{"Cookie":"s=1"}},
"exception":{"values":[{"type":"ValueError","value":"bad cart for ann@example.com","stacktrace":{"frames":[
 {"filename":"shop/views.py","module":"shop.views","function":"checkout","lineno":42,"in_app":true}]}}]}}`
	ev = strings.ReplaceAll(ev, "\n", "")
	env := `{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc"}` + "\n" + `{"type":"event","length":` + itoa(len(ev)) + "}\n" + ev + "\n"
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(env))
	zw.Close()
	w = do("POST", endpoint, gz.Bytes(), map[string]string{"Content-Encoding": "gzip",
		"X-Sentry-Auth": "Sentry sentry_version=7, sentry_client=sentry.python/2.19.0, sentry_key=" + key})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "9ec79c33ec9942ab8353589fcb2e04dc") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	gs, err := s.store.AppErrorGroups(a.ID)
	if err != nil || len(gs) != 1 {
		t.Fatalf("%v %+v", err, gs)
	}
	g := gs[0]
	if g.Source != "sdk" || g.Title != "ValueError: bad cart for <email>" || g.Culprit != "shop.views in checkout" ||
		len(g.Frames) != 1 || g.Frames[0] != "shop/views.py:42 in checkout" || g.Release != "shop@1.4.2" || g.Count != 1 {
		t.Fatalf("%+v", g)
	}
	if strings.Contains(g.Sample, "ann@") || strings.Contains(g.Sample, "Cookie") {
		t.Fatalf("sample %q", g.Sample)
	}
	if rs, _ := s.store.SDKErrorRecent(true); len(rs) != 1 || rs[0].Group != g.ID {
		t.Fatalf("recent %+v", rs)
	}

	// A JS-style one (no lengths, the key in the query): the same group
	// counts on.
	w = do("POST", endpoint+"?sentry_key="+key+"&sentry_version=7", []byte(env), nil)
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if gs, _ := s.store.AppErrorGroups(a.ID); len(gs) != 1 || gs[0].Count != 2 {
		t.Fatalf("%+v", gs)
	}

	// Refused: no key, a wrong key, another project ID, too large.
	for name, c := range map[string]struct {
		path string
		h    map[string]string
		body []byte
		code int
	}{
		"no key":    {endpoint, nil, []byte(env), 401},
		"wrong key": {endpoint + "?sentry_key=" + strings.Repeat("0", 32), nil, []byte(env), 401},
		"other id":  {"/api/sentry/api/99" + pid + "/envelope/?sentry_key=" + key, nil, []byte(env), 401},
		"too large": {endpoint + "?sentry_key=" + key, nil, bytes.Repeat([]byte(" "), sentry.MaxEnvelope+1), 413},
		"encoding":  {endpoint + "?sentry_key=" + key, map[string]string{"Content-Encoding": "br"}, []byte(env), 415},
		"not json":  {endpoint + "?sentry_key=" + key, nil, []byte("nope"), 400},
	} {
		if w := do("POST", c.path, c.body, c.h); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	// A gzip bomb stops at the limit.
	var bomb bytes.Buffer
	zw = gzip.NewWriter(&bomb)
	zw.Write(bytes.Repeat([]byte(" "), sentry.MaxEnvelope+10))
	zw.Close()
	if w := do("POST", endpoint+"?sentry_key="+key, bomb.Bytes(), map[string]string{"Content-Encoding": "gzip"}); w.Code != 413 {
		t.Errorf("bomb: %d", w.Code)
	}

	// Rotate: the old key stops, the project ID stays.
	w = do("POST", "/api/apps/shop--prod--web/sentry", nil, nil)
	json.Unmarshal(w.Body.Bytes(), &made)
	u2, _ := url.Parse(made.DSN)
	if u2.Path != u.Path || u2.User.Username() == key {
		t.Fatalf("rotated %q", made.DSN)
	}
	if w := do("POST", endpoint+"?sentry_key="+key, []byte(env), nil); w.Code != 401 {
		t.Errorf("old key: %d", w.Code)
	}
	if w := do("POST", endpoint+"?sentry_key="+u2.User.Username(), []byte(env), nil); w.Code != 200 {
		t.Errorf("new key: %d %s", w.Code, w.Body)
	}
	// Revoke.
	do("DELETE", "/api/apps/shop--prod--web/sentry", nil, nil)
	if w := do("POST", endpoint+"?sentry_key="+u2.User.Username(), []byte(env), nil); w.Code != 401 {
		t.Errorf("revoked: %d", w.Code)
	}
}

// SDK events never push groups from the logs out: at the cap, a new SDK
// group takes an older SDK group's place or is not kept.
func TestSentryEvictsOnlySDK(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	const id = "shop--prod--web"
	now := time.Now().UTC()
	for i := range store.ErrorGroupsMax {
		fp := fmt.Sprintf("%016x", i)
		s.store.UpdateErrorGroup(id, fp, func(*store.ErrorGroup) (*store.ErrorGroup, error) {
			return &store.ErrorGroup{ID: fp, App: id, Status: "resolved", LastSeen: now.Add(-time.Hour)}, nil
		})
	}
	ev := func(typ string) *sentry.Event {
		e, _ := sentry.ParseEvent([]byte(`{"exception":{"values":[{"type":"`+typ+`","value":"x"}]}}`), now)
		return e
	}
	s.ingestSentryEvents(id, []*sentry.Event{ev("A")}, now)
	if ids, _ := s.store.ErrorGroupIDs(id); len(ids) != store.ErrorGroupsMax {
		t.Fatalf("%d groups", len(ids))
	}
	gs, _ := s.store.AppErrorGroups(id)
	for _, g := range gs {
		if g.Source == "sdk" {
			t.Fatal("an SDK group pushed a log group out")
		}
	}
	// One SDK group in the set: the next new SDK group replaces it.
	s.store.DeleteErrorGroup(id, fmt.Sprintf("%016x", 0))
	s.ingestSentryEvents(id, []*sentry.Event{ev("B")}, now)
	s.ingestSentryEvents(id, []*sentry.Event{ev("C")}, now.Add(time.Second))
	gs, _ = s.store.AppErrorGroups(id)
	var sdk []string
	for _, g := range gs {
		if g.Source == "sdk" {
			sdk = append(sdk, g.Type)
		}
	}
	if len(gs) != store.ErrorGroupsMax || len(sdk) != 1 || sdk[0] != "C" {
		t.Fatalf("%d groups, sdk %v", len(gs), sdk)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
