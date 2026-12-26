package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseShareTTL(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 24 * time.Hour, "1h": time.Hour, "90m": 90 * time.Minute, "3d": 72 * time.Hour, "7d": 168 * time.Hour, "168h": 168 * time.Hour} {
		if d, err := parseShareTTL(in); err != nil || d != want {
			t.Errorf("%q: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"59m", "8d", "169h", "x", "1.5d", "-1h", "0"} {
		if _, err := parseShareTTL(in); err == nil {
			t.Errorf("%q: accepted", in)
		}
	}
}

func TestShareTitle(t *testing.T) {
	if validShareTitle("Logs of shop/prod/web (1h)") != nil || validShareTitle("") != nil {
		t.Fatal("plain titles refused")
	}
	for _, bad := range []string{"a\nb", "x‮y", strings.Repeat("w", shareTitleMax+1)} {
		if validShareTitle(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestShareDataRoundTrip(t *testing.T) {
	// Noise compresses badly: several chunks.
	var b bytes.Buffer
	x := uint64(1)
	for b.Len() < 150<<10 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		fmt.Fprintf(&b, "%x", x)
	}
	chunks, err := store.EncodeShareData(b.Bytes())
	if err != nil || len(chunks) < 3 {
		t.Fatalf("%d chunks, %v", len(chunks), err)
	}
	for _, c := range chunks {
		if len(c) > store.ShareChunk {
			t.Fatalf("chunk of %d", len(c))
		}
	}
	back, err := store.DecodeShareData(chunks)
	if err != nil || !bytes.Equal(back, b.Bytes()) {
		t.Fatalf("round trip: %v", err)
	}
	b.Reset()
	for b.Len() < 1<<20 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		fmt.Fprintf(&b, "%x", x)
	}
	if _, err := store.EncodeShareData(b.Bytes()); !errors.Is(err, store.ErrShareTooLarge) {
		t.Fatalf("1 MiB of noise: %v", err)
	}
}

func TestEncodeSnapshotTrims(t *testing.T) {
	snap := &shareSnapshot{Kind: store.ShareLogs}
	x := uint64(7)
	for i := range 1000 {
		var b strings.Builder
		for b.Len() < 1500 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			fmt.Fprintf(&b, "%x", x)
		}
		snap.Logs = append(snap.Logs, logEntry{Time: fmt.Sprint(i), Message: b.String()})
	}
	data, err := encodeSnapshot(snap)
	if err != nil || !snap.Truncated || len(snap.Logs) >= 1000 || len(snap.Logs) == 0 {
		t.Fatalf("%v truncated=%v lines=%d", err, snap.Truncated, len(snap.Logs))
	}
	if snap.Logs[0].Time != "0" { // the newest (first) lines stay
		t.Fatalf("kept from %s", snap.Logs[0].Time)
	}
	if _, err := store.EncodeShareData(data); err != nil {
		t.Fatal(err)
	}
}

func TestTraceRows(t *testing.T) {
	tr := &shareTrace{DurationMS: 100, Spans: []span{
		{SpanID: "a", Name: "GET /", OffsetMS: 0, DurationMS: 100},
		{SpanID: "c", ParentID: "b", Name: "SELECT", OffsetMS: 20, DurationMS: 10},
		{SpanID: "b", ParentID: "a", Name: "db", OffsetMS: 10, DurationMS: 50},
		{SpanID: "d", ParentID: "gone", Name: "orphan", OffsetMS: 90, DurationMS: 50},
	}}
	rows := traceRows(tr)
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s/%d", r.Name, r.Depth))
	}
	if strings.Join(got, " ") != "GET //0 db/1 SELECT/2 orphan/0" {
		t.Fatalf("rows: %v", got)
	}
	if last := rows[3]; last.Left != 90 || last.Width != 10 {
		t.Fatalf("clamped: %+v", last)
	}
}

// shareServer is a server on a fake Nomad with a project, an app with two
// deploys and an error group.
func shareServer(t *testing.T) (*Server, *app.App) {
	t.Helper()
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	t.Cleanup(done)
	s := &Server{nomad: nc, store: store.New(nc), token: "root-token"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "other", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	a := &app.App{ID: app.MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "a:2"}
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-time.Hour).UTC()
	for i, img := range []string{"a:1", "a:2"} {
		d := &store.Deploy{Seq: i + 1, Time: t0.Add(time.Duration(i) * time.Minute), Image: img, By: "ann",
			Spec: json.RawMessage(fmt.Sprintf(`{"image":%q}`, img))}
		if err := s.store.AddDeploy(a.ID, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.UpdateErrorGroup(a.ID, "0123456789abcdef", func(*store.ErrorGroup) (*store.ErrorGroup, error) {
		return &store.ErrorGroup{ID: "0123456789abcdef", App: a.ID, Service: "web", Title: "panic: <boom>", Count: 3, Status: "open",
			FirstSeen: t0, LastSeen: t0, Sample: "panic: <boom>\n\tat main.go:1", SampleAlloc: "alloc-1"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return s, a
}

func asUser(r *http.Request, name string, role auth.Role, projects ...string) *http.Request {
	id := identity{Name: name, Role: role, Via: "session", base: role, baseAll: len(projects) == 0, baseIn: projects, Projects: projects, need: auth.Deployer}
	return r.WithContext(context.WithValue(r.Context(), idKey{}, id))
}

func postShare(t *testing.T, s *Server, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.createShare(w, r)
	return w
}

func TestShareDeployAndError(t *testing.T) {
	s, a := shareServer(t)
	body := func(v any) *strings.Reader { b, _ := json.Marshal(v); return strings.NewReader(string(b)) }

	// A deployer of another project only: refused.
	w := postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "deploy", "app": a.ID})), "eve", auth.Deployer, "other"))
	if w.Code != 403 {
		t.Fatalf("another project's deployer: %d %s", w.Code, w.Body)
	}
	// A public share while the setting is off.
	w = postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "deploy", "app": a.ID, "members_only": false})), "ann", auth.Deployer))
	if w.Code != 422 || !strings.Contains(w.Body.String(), "public_shares_off") {
		t.Fatalf("public while off: %d %s", w.Code, w.Body)
	}
	// Unknown filters of a logs share are refused before any read.
	w = postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "logs", "project": "shop", "query": map[string]string{"scope": "all"}})), "ann", auth.Deployer))
	if w.Code != 422 {
		t.Fatalf("logs scope: %d %s", w.Code, w.Body)
	}

	// A lockdown of the project: no new links (423).
	s.setLockdownCache(store.Lockdown{On: true, Scope: "shop", At: time.Now()})
	w = postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "deploy", "app": a.ID})), "ann", auth.Deployer))
	if w.Code != 423 {
		t.Fatalf("lockdown: %d %s", w.Code, w.Body)
	}
	s.setLockdownCache(store.Lockdown{})

	w = postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "deploy", "app": a.ID, "expires_in": "2h"})), "ann", auth.Deployer))
	if w.Code != 200 {
		t.Fatalf("deploy share: %d %s", w.Code, w.Body)
	}
	var res struct {
		Share shareView `json:"share"`
		Path  string    `json:"path"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	token := strings.TrimPrefix(res.Path, "/s/")
	if !shareTokenRe.MatchString(token) || res.Share.Title != "Deploy #2 of shop/prod/web" || !res.Share.MembersOnly || res.Share.Public {
		t.Fatalf("share: %+v %s", res.Share, res.Path)
	}
	// The token itself is stored nowhere.
	shs, _ := s.store.Shares()
	if len(shs) != 1 || shs[0].Hash != store.HookHash(token) || strings.Contains(fmt.Sprint(*shs[0]), token) {
		t.Fatalf("stored: %+v", shs)
	}

	view := func(r *http.Request) *httptest.ResponseRecorder {
		r.SetPathValue("token", token)
		w := httptest.NewRecorder()
		s.serveShare(w, r)
		return w
	}
	// Without a sign-in: to the sign-in, then back.
	if w := view(httptest.NewRequest("GET", "/s/"+token, nil)); w.Code != 302 || !strings.Contains(w.Header().Get("Location"), "next=%2Fs%2F"+token) {
		t.Fatalf("anonymous: %d %s", w.Code, w.Header().Get("Location"))
	}
	// A member (the root token here) sees the page.
	r := httptest.NewRequest("GET", "/s/"+token, nil)
	r.Header.Set("Authorization", "Bearer root-token")
	w = view(r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "a:1") || !strings.Contains(w.Body.String(), "a:2") ||
		w.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
		w.Header().Get("Content-Security-Policy") != pageCSP {
		t.Fatalf("member: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if strings.Contains(w.Body.String(), "<script") {
		t.Fatal("a script on the page")
	}
	// Public shares allowed: a members-only share still needs a sign-in.
	s.store.SetVarItems("default", hardeningPath, map[string]string{publicSharesItem: "true"}, false)
	s.forgetPublicShares()
	if w := view(httptest.NewRequest("GET", "/s/"+token, nil)); w.Code != 302 {
		t.Fatalf("members only with public allowed: %d", w.Code)
	}

	// An error group, public: open without a sign-in, escaped, no alloc.
	w = postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", body(map[string]any{"kind": "error", "app": a.ID, "group": "0123456789abcdef", "members_only": false})), "ann", auth.Deployer))
	if w.Code != 200 {
		t.Fatalf("error share: %d %s", w.Code, w.Body)
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	token = strings.TrimPrefix(res.Path, "/s/")
	if !res.Share.Public {
		t.Fatalf("not public: %+v", res.Share)
	}
	w = view(httptest.NewRequest("GET", "/s/"+token, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "panic: &lt;boom&gt;") || strings.Contains(w.Body.String(), "<boom>") || strings.Contains(w.Body.String(), "alloc-1") {
		t.Fatalf("public error page: %d %s", w.Code, w.Body)
	}
	w = view(httptest.NewRequest("GET", "/s/"+token+"?format=json", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"snapshot"`) {
		t.Fatalf("json: %d %s", w.Code, w.Body)
	}
	// Public shares switched off: a sign-in again.
	s.store.SetVarItems("default", hardeningPath, map[string]string{publicSharesItem: "false"}, false)
	s.forgetPublicShares()
	if w := view(httptest.NewRequest("GET", "/s/"+token, nil)); w.Code != 302 {
		t.Fatalf("public after off: %d", w.Code)
	}

	// Own list, revoke by another deployer refused, by the maker done.
	lw := httptest.NewRecorder()
	s.listShares(lw, asUser(httptest.NewRequest("GET", "/api/shares", nil), "ann", auth.Deployer))
	if !strings.Contains(lw.Body.String(), res.Share.ID) {
		t.Fatalf("own list: %s", lw.Body)
	}
	del := func(r *http.Request) int {
		r.SetPathValue("id", res.Share.ID)
		w := httptest.NewRecorder()
		s.deleteShare(w, r)
		return w.Code
	}
	if c := del(asUser(httptest.NewRequest("DELETE", "/", nil), "bob", auth.Deployer)); c != 404 {
		t.Fatalf("someone else's: %d", c)
	}
	if c := del(asUser(httptest.NewRequest("DELETE", "/", nil), "ann", auth.Deployer)); c != 204 {
		t.Fatalf("own: %d", c)
	}
	if w := view(httptest.NewRequest("GET", "/s/"+token, nil)); w.Code != 404 {
		t.Fatalf("revoked: %d", w.Code)
	}
	// An unknown token looks the same.
	r = httptest.NewRequest("GET", "/s/fsh_x", nil)
	r.SetPathValue("token", "fsh_x")
	w = httptest.NewRecorder()
	s.serveShare(w, r)
	if w.Code != 404 {
		t.Fatalf("malformed: %d", w.Code)
	}
}

func TestScrubDeployChanges(t *testing.T) {
	cs := []specChange{
		{Path: "services[web].cpu", Kind: "changed", From: "100", To: "200"},
		{Path: "services[web].basic_auth", Kind: "added", To: `[{"user":"a","hash":"$2a$10$abc"}]`},
		{Path: "services[web].headers.set.X-Api", Kind: "added", To: "k"},
		{Path: "services[web].files[/etc/app.conf].hash", Kind: "changed", From: "1", To: "2"},
		{Path: "services[web].other", Kind: "added", To: `{"password":"p"}`},
	}
	scrubDeployChanges(cs)
	if cs[0].From != "100" || cs[0].To != "200" {
		t.Fatalf("plain setting blanked: %+v", cs[0])
	}
	for _, c := range cs[1:] {
		if c.From != "" || c.To != "" {
			t.Fatalf("secret kept: %+v", c)
		}
	}
}

func TestShareViewsDebounced(t *testing.T) {
	s, a := shareServer(t)
	sh := &store.Share{Hash: store.HookHash("fsh_views"), ID: "v1", Kind: store.ShareDeploy, Project: "shop", App: a.ID,
		Created: time.Now(), Expires: time.Now().Add(time.Hour)}
	if err := s.store.PutShare(sh, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	views := func() int {
		got, _ := s.store.ShareByToken("fsh_views")
		return got.Views
	}
	now := time.Now()
	for i := range 5 {
		s.countShareView(sh.Hash, now.Add(time.Duration(i)*time.Second))
	}
	// The first view is written at once (in the background), the rest wait.
	for i := 0; i < 100 && views() != 1; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if v := views(); v != 1 {
		t.Fatalf("after 5 views in a minute: %d written", v)
	}
	s.flushShareViews(now.Add(2 * time.Minute))
	if v := views(); v != 5 {
		t.Fatalf("after the flush: %d", v)
	}
}

func TestSharesPurge(t *testing.T) {
	s, a := shareServer(t)
	now := time.Now().UTC()
	old := &store.Share{Hash: store.HookHash("fsh_old"), ID: "old", Kind: store.ShareDeploy, Project: "shop", App: a.ID,
		Created: now.Add(-48 * time.Hour), Expires: now.Add(-time.Hour)}
	live := &store.Share{Hash: store.HookHash("fsh_live"), ID: "live", Kind: store.ShareDeploy, Project: "shop", App: a.ID,
		Created: now, Expires: now.Add(time.Hour)}
	for _, sh := range []*store.Share{old, live} {
		if err := s.store.PutShare(sh, []byte(`{"kind":"deploy"}`)); err != nil {
			t.Fatal(err)
		}
	}
	s.sharesOnce(now)
	shs, _ := s.store.Shares()
	if len(shs) != 1 || shs[0].ID != "live" {
		t.Fatalf("after purge: %+v", shs)
	}
	if d, err := s.store.ShareData(shs[0]); err != nil || string(d) != `{"kind":"deploy"}` {
		t.Fatalf("data: %s %v", d, err)
	}
	s.store.DeleteSharesOf("shop", a.ID)
	if shs, _ := s.store.Shares(); len(shs) != 0 {
		t.Fatalf("app removed: %+v", shs)
	}
}

func TestShareLogs(t *testing.T) {
	s, _ := shareServer(t)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		query = r.Form.Get("query")
		for _, m := range []map[string]string{
			{"_time": "2026-12-26T10:00:01Z", "_msg": "GET / 500", "level": "error", "project": "shop", "environment": "prod", "app": "web", "alloc": "a1", "node": "n1"},
			{"_time": "2026-12-26T10:00:00Z", "_msg": "not ours", "project": "other"},
		} {
			b, _ := json.Marshal(m)
			w.Write(append(b, '\n'))
		}
	}))
	defer srv.Close()
	old := LogsAddr
	LogsAddr = strings.TrimPrefix(srv.URL, "http://")
	defer func() { LogsAddr = old }()

	b, _ := json.Marshal(map[string]any{"kind": "logs", "project": "shop", "query": map[string]string{"environment": "prod", "app": "web", "level": "error", "range": "6h"}})
	w := postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", strings.NewReader(string(b))), "ann", auth.Deployer, "shop"))
	if w.Code != 200 {
		t.Fatalf("logs share: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(query, `project:="shop"`) || !strings.Contains(query, `namespace:="default"`) || !strings.Contains(query, "limit 500") {
		t.Fatalf("query: %s", query)
	}
	shs, _ := s.store.Shares()
	if len(shs) != 1 || shs[0].App != "shop--prod--web" || shs[0].Title != "Logs of shop/prod/web (6h)" {
		t.Fatalf("share: %+v", shs[0])
	}
	data, _ := s.store.ShareData(shs[0])
	var snap shareSnapshot
	json.Unmarshal(data, &snap)
	if len(snap.Logs) != 1 || snap.Logs[0].Message != "GET / 500" || snap.Logs[0].Alloc != "" || snap.Logs[0].Node != "" || snap.Filters["level"] != "error" {
		t.Fatalf("snapshot: %+v", snap)
	}
	// More than 1000 lines: refused.
	b, _ = json.Marshal(map[string]any{"kind": "logs", "project": "shop", "query": map[string]string{"limit": "1001"}})
	if w := postShare(t, s, asUser(httptest.NewRequest("POST", "/api/shares", strings.NewReader(string(b))), "ann", auth.Deployer)); w.Code != 422 {
		t.Fatalf("limit: %d", w.Code)
	}
}
