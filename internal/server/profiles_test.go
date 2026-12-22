package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestProfileSelector(t *testing.T) {
	a := &app.App{ID: "shop--prod--api"}
	sel, err := profileSelector(a, "web")
	if err != nil || sel != `{service_name="shop--prod--api--web"}` {
		t.Fatalf("%s %v", sel, err)
	}
	// Nothing that could leave the quotes or widen the match.
	for _, bad := range []string{`web"}`, `web",x="`, "WEB", "web.*", "", "web space", `w\b`} {
		if _, err := profileSelector(a, bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
	if _, err := profileSelector(&app.App{ID: `x"}`}, "web"); err == nil {
		t.Error("a bad app ID was accepted")
	}
}

func TestProfileParams(t *testing.T) {
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	f, to, err := profileWindow(q(""), "", now)
	if err != nil || to != now || now.Sub(f) != time.Hour {
		t.Fatalf("default: %v %v %v", f, to, err)
	}
	f, to, err = profileWindow(q("left_from=2026-12-22T10:00:00Z&left_to=2026-12-22T11:00:00Z"), "left_", now)
	if err != nil || f.Hour() != 10 || to.Hour() != 11 {
		t.Fatalf("explicit: %v %v %v", f, to, err)
	}
	for _, bad := range []string{"range=2h", "from=yesterday", "from=2026-12-22T11:00:00Z&to=2026-12-22T10:00:00Z",
		"from=2026-10-01T00:00:00Z&to=2026-12-22T00:00:00Z", "from=2026-12-22T11:00:00Z&to=2026-12-23T11:00:00Z"} {
		if _, _, err := profileWindow(q(bad), "", now); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}

	for _, ok := range []string{"process_cpu:cpu:nanoseconds:cpu:nanoseconds", "memory:alloc_space:bytes:space:bytes", "goroutines:goroutine:count::"} {
		if _, err := profileTypeParam(q("type=" + url.QueryEscape(ok))); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "cpu", "a:b:c:d", "a:b:c:d:e:f", `a"}:b:c:d:e`, "a b:c:d:e:f", strings.Repeat("a", 65) + ":b:c:d:e"} {
		if _, err := profileTypeParam(q("type=" + url.QueryEscape(bad))); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
	if pt, _ := parseProfileType("memory:inuse_space:bytes:space:bytes"); pt.Name != "memory" || pt.SampleType != "inuse_space" || pt.Unit != "bytes" {
		t.Errorf("parsed %+v", pt)
	}

	if n, err := profileMaxNodes(q("")); n != 8192 || err != nil {
		t.Errorf("default max_nodes %d %v", n, err)
	}
	for _, bad := range []string{"max_nodes=99", "max_nodes=16385", "max_nodes=x"} {
		if _, err := profileMaxNodes(q(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

// pyroscope() against a fake Pyroscope: the request it sends, int64s as
// strings, the layout check, errors, the size limit and the timeout.
func TestPyroscopeCall(t *testing.T) {
	var got struct {
		path string
		body map[string]any
	}
	answer := `{"flamegraph":{"names":["total","main","work"],"levels":[{"values":["0","100","0","0"]},{"values":["0","100","10","1"]},{"values":["0","90","90","2"]}],"total":"100","maxSelf":"90"}}`
	slow := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		got.body = nil
		_ = json.Unmarshal(b, &got.body)
		if slow {
			time.Sleep(300 * time.Millisecond)
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer ts.Close()
	defer func(a string) { ProfilesAddr = a }(ProfilesAddr)
	ProfilesAddr = strings.TrimPrefix(ts.URL, "http://")
	s := &Server{}

	pt, _ := parseProfileType("process_cpu:cpu:nanoseconds:cpu:nanoseconds")
	from := time.UnixMilli(1_700_000_000_000)
	var out struct {
		Flamegraph pyroFlamegraph `json:"flamegraph"`
	}
	if err := s.pyroscope(context.Background(), "SelectMergeStacktraces", mergeRequest(`{service_name="a--b--c--web"}`, pt, from, from.Add(time.Hour), 500), &out); err != nil {
		t.Fatal(err)
	}
	if got.path != "/querier.v1.QuerierService/SelectMergeStacktraces" || got.body["labelSelector"] != `{service_name="a--b--c--web"}` ||
		got.body["profileTypeID"] != pt.ID || got.body["start"] != 1.7e12 || got.body["end"] != 1.7e12+3.6e6 || got.body["maxNodes"] != 500.0 {
		t.Fatalf("request %s %v", got.path, got.body)
	}
	g, err := out.Flamegraph.convert(4)
	if err != nil || g.Total != 100 || g.MaxSelf != 90 || len(g.Levels) != 3 || g.Levels[2][1] != 90 || g.Names[2] != "work" {
		t.Fatalf("converted %+v %v", g, err)
	}
	// A node pointing past the names, a partial node.
	bad := pyroFlamegraph{Names: []string{"total"}}
	bad.Levels = append(bad.Levels, struct {
		Values []i64 `json:"values"`
	}{Values: []i64{0, 1, 1, 3}})
	if _, err := bad.convert(4); err == nil {
		t.Error("name index out of range accepted")
	}
	if _, err := bad.convert(7); err == nil {
		t.Error("partial node accepted")
	}

	// Pyroscope's error is passed on, briefly.
	answer = "nope"
	if err := s.pyroscope(context.Background(), "Diff", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "unexpected answer") {
		t.Errorf("bad JSON: %v", err)
	}
	// Too large.
	defer func(n int64) { profileMaxBytes = n }(profileMaxBytes)
	profileMaxBytes = 64
	answer = `{"flamegraph":{"names":["` + strings.Repeat("x", 200) + `"]}}`
	if err := s.pyroscope(context.Background(), "Diff", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("size limit: %v", err)
	}
	// Too slow.
	defer func(d time.Duration) { profileTimeout = d }(profileTimeout)
	profileTimeout, slow = 50*time.Millisecond, true
	if err := s.pyroscope(context.Background(), "Diff", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("timeout: %v", err)
	}
}

func TestPyroscopeStatusErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/querier.v1.QuerierService/Series" {
			http.Redirect(w, r, "http://elsewhere.example/", http.StatusFound)
			return
		}
		http.Error(w, `{"code":"invalid_argument","message":"bad selector"}`, 400)
	}))
	defer ts.Close()
	defer func(a string) { ProfilesAddr = a }(ProfilesAddr)
	ProfilesAddr = strings.TrimPrefix(ts.URL, "http://")
	var out map[string]any
	if err := (&Server{}).pyroscope(context.Background(), "Diff", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "bad selector") {
		t.Errorf("error passed on: %v", err)
	}
	// A redirect is not followed.
	if err := (&Server{}).pyroscope(context.Background(), "Series", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("redirect: %v", err)
	}
	rec := httptest.NewRecorder()
	traceErr(rec, errUnavailable{io.EOF})
	if rec.Code != 503 {
		t.Errorf("unavailable: %d", rec.Code)
	}
}

func TestProfileTypeOrder(t *testing.T) {
	var ts []profileType
	for _, id := range []string{"goroutines:goroutine:count:goroutine:count", "memory:alloc_space:bytes:space:bytes", "process_cpu:cpu:nanoseconds:cpu:nanoseconds"} {
		pt, _ := parseProfileType(id)
		ts = append(ts, pt)
	}
	slices.SortFunc(ts, profileTypeOrder)
	if ts[0].Name != "process_cpu" || ts[1].Name != "memory" || ts[2].Name != "goroutines" {
		t.Errorf("order %v", ts)
	}
}
