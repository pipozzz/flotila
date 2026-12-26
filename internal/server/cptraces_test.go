package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/cptrace"
	"github.com/pipozzz/flotila/internal/store"
)

// fakeOTLP keeps the spans posted to /v1/traces, flattened with the
// resource's attributes.
type fakeOTLP struct {
	mu    sync.Mutex
	raw   []string
	spans []map[string]any
}

func (f *fakeOTLP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body struct {
		ResourceSpans []struct {
			ScopeSpans []struct {
				Spans []map[string]any `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	if r.URL.Path != "/v1/traces" || json.Unmarshal(b, &body) != nil {
		http.Error(w, "bad", 400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.raw = append(f.raw, string(b))
	for _, rs := range body.ResourceSpans {
		for _, ss := range rs.ScopeSpans {
			f.spans = append(f.spans, ss.Spans...)
		}
	}
}

func (f *fakeOTLP) find(name string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, sp := range f.spans {
		if sp["name"] == name {
			out = append(out, sp)
		}
	}
	return out
}

func spanAttrs(sp map[string]any) map[string]string {
	out := map[string]string{}
	as, _ := sp["attributes"].([]any)
	for _, a := range as {
		m := a.(map[string]any)
		for _, v := range m["value"].(map[string]any) {
			out[m["key"].(string)] = strings.Trim(otlpJSON(v), `"`)
		}
	}
	return out
}

func otlpJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestControlPlaneTraces(t *testing.T) {
	s := writableNomad(t)
	// The Nomad client as main.go makes it: spans for its calls.
	cfg := &api.Config{Address: s.nomad.Address()}
	if err := NomadClient(cfg); err != nil {
		t.Fatal(err)
	}
	nc, err := api.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.nomad, s.store = nc, store.New(nc)
	s.store.OnLease(cp.noteLease)
	toks := map[string]string{}
	for name, role := range map[string]auth.Role{"ann": auth.Admin, "carl": auth.Viewer} {
		if err := s.store.PutUser(&auth.User{Name: name, Role: role, Created: time.Now()}); err != nil {
			t.Fatal(err)
		}
		secret, rec := auth.NewToken(name, "t")
		if err := s.store.PutToken(name, rec); err != nil {
			t.Fatal(err)
		}
		toks[name] = secret
	}
	h := s.Handler()

	col := &fakeOTLP{}
	sink := httptest.NewServer(col)
	defer sink.Close()
	tr := cptrace.Default
	tr.FlushEvery = 20 * time.Millisecond
	tr.SetRate(1)
	tr.SetResource(map[string]string{"service.name": "flotila", "flotila.component": cpComponent})
	tr.Configure(sink.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); tr.Configure(""); tr.SetRate(0.1) }()
	go tr.Run(ctx)

	const parent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	call := func(user string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/me?secret=q", nil)
		r.Header.Set("Authorization", "Bearer "+toks[user])
		r.Header.Set("traceparent", parent)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", user, w.Code, w.Body)
		}
		return w
	}
	// An admin's traceparent is continued, the trace ID returned.
	if got := call("ann").Header().Get("X-Flotila-Trace"); got != "0af7651916cd43dd8448eb211c80319c" {
		t.Fatalf("admin's X-Flotila-Trace: %q", got)
	}
	// Anybody else: no header, the traceparent ignored.
	if got := call("carl").Header().Get("X-Flotila-Trace"); got != "" {
		t.Fatalf("viewer got X-Flotila-Trace %q", got)
	}
	// Probes are not traced.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/healthz", nil))
	// A loop run with its lease.
	s.loopRun("notify", func() {
		_, _ = s.store.TakeFailoverLease("me", time.Now(), time.Now().Add(time.Minute))
		_, _ = s.store.GetUser("ann")
	})

	var roots []map[string]any
	for i := 0; i < 200; i++ {
		if roots = col.find("GET /api/me"); len(roots) == 2 && len(col.find("loop notify")) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(roots) != 2 {
		t.Fatalf("request spans: %d", len(roots))
	}
	var adopted, own map[string]any
	for _, r := range roots {
		if r["traceId"] == "0af7651916cd43dd8448eb211c80319c" {
			adopted = r
		} else {
			own = r
		}
	}
	if adopted == nil || own == nil || adopted["parentSpanId"] != "b7ad6b7169203331" || own["parentSpanId"] != nil {
		t.Fatalf("traceparent: adopted %v own %v", adopted, own)
	}
	if a := spanAttrs(own); a["http.route"] != "GET /api/me" || a["flotila.user_kind"] != "token" || a["http.response.status_code"] != "200" {
		t.Errorf("request span attributes: %v", a)
	}
	// Its Nomad calls are children, by path template.
	col.mu.Lock()
	var nomadKids int
	for _, sp := range col.spans {
		if sp["traceId"] == own["traceId"] && sp["parentSpanId"] == own["spanId"] && strings.HasPrefix(sp["name"].(string), "GET /v1/var/flotila/") {
			nomadKids++
		}
	}
	raw := strings.Join(col.raw, "\n")
	col.mu.Unlock()
	if nomadKids == 0 {
		t.Error("no Nomad child spans under the request")
	}
	loop := col.find("loop notify")
	if len(loop) != 1 {
		t.Fatalf("loop spans: %d", len(loop))
	}
	if a := spanAttrs(loop[0]); a["flotila.loop"] != "notify" || a["flotila.lease"] != "dbfailover" || a["flotila.leases_held"] != "1" {
		t.Errorf("loop span attributes: %v", a)
	}
	// No identities, secrets, query strings or probes.
	for _, bad := range []string{"ann", "carl", toks["ann"], toks["carl"], "secret", "/healthz"} {
		if strings.Contains(raw, bad) {
			t.Errorf("spans contain %q", bad)
		}
	}
}

func TestTraceScopeControlPlane(t *testing.T) {
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	viewer := identity{Name: "v", Role: auth.Viewer, base: auth.Viewer, baseAll: true}
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	if f, _ := traceFilter(viewer, q("")); !strings.Contains(f, `-"resource_attr:flotila.component":="control-plane"`) {
		t.Errorf("viewer sees the control plane: %s", f)
	}
	if _, err := traceFilter(viewer, q("control_plane=true")); err == nil {
		t.Error("viewer filtered the control plane")
	}
	f, err := traceFilter(admin, q("control_plane=true"))
	if err != nil || !strings.Contains(f, `"resource_attr:flotila.component":="control-plane"`) || strings.Contains(f, "-\"resource_attr") {
		t.Errorf("admin: %s %v", f, err)
	}
	if _, err := traceFilter(admin, q("control_plane=yes")); err == nil {
		t.Error("control_plane=yes accepted")
	}
	// A token limited to projects is no admin here.
	lim := admin
	lim.tokenLimited = true
	if cpTraceAdmin(lim) {
		t.Error("project-limited token reads the control plane")
	}
}

func TestUserKindAndGateway(t *testing.T) {
	for via, want := range map[string]string{"session": "session", "token+mcp": "token", "ci:shop/deploy": "ci", "hook:p--e--a/ci": "hook",
		"scheduled deploy 1": "scheduled", "alice": "other", "": "other"} {
		if got := userKind(via); got != want {
			t.Errorf("%q: %q, want %q", via, got, want)
		}
	}
	p := filepath.Join(t.TempDir(), "route")
	os.WriteFile(p, []byte("Iface\tDestination\tGateway \tFlags\neth0\t0011A8C0\t00000000\t0001\neth0\t00000000\t010011AC\t0003\n"), 0o644)
	if got := defaultGateway(p); got != "172.17.0.1" {
		t.Errorf("gateway: %q", got)
	}
	if defaultGateway(filepath.Join(t.TempDir(), "none")) != "" {
		t.Error("gateway without a table")
	}
}
