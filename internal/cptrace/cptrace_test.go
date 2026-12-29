package cptrace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// collector is a fake OTLP/HTTP endpoint keeping the spans it got.
type collector struct {
	mu    sync.Mutex
	spans []map[string]any
	res   []map[string]any
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "bad", 400)
		return
	}
	var body struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []map[string]any `json:"attributes"`
			} `json:"resource"`
			ScopeSpans []struct {
				Spans []map[string]any `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rs := range body.ResourceSpans {
		c.res = rs.Resource.Attributes
		for _, ss := range rs.ScopeSpans {
			c.spans = append(c.spans, ss.Spans...)
		}
	}
}

func (c *collector) wait(t *testing.T, n int) []map[string]any {
	t.Helper()
	for range 200 {
		c.mu.Lock()
		got := len(c.spans)
		c.mu.Unlock()
		if got >= n {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.spans) < n {
		t.Fatalf("collector got %d spans, want %d", len(c.spans), n)
	}
	return append([]map[string]any(nil), c.spans...)
}

func attrs(sp map[string]any) map[string]any {
	out := map[string]any{}
	as, _ := sp["attributes"].([]any)
	for _, a := range as {
		m := a.(map[string]any)
		v := m["value"].(map[string]any)
		for _, x := range v {
			out[m["key"].(string)] = x
		}
	}
	return out
}

func TestOffIsNil(t *testing.T) {
	tr := New()
	if tr.Start("x", KindServer) != nil || tr.Current(context.Background()) != nil {
		t.Fatal("a trace while off")
	}
	var nilTrace *Trace
	nilTrace.Set("a", 1)
	nilTrace.Finish(true, "x")
	nilTrace.Child("c", KindClient).End(false, "")
	if nilTrace.ID() != "" || nilTrace.Adopt("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01") {
		t.Fatal("nil trace")
	}
	tr.Bind(nil)()
	if n := testing.AllocsPerRun(100, func() {
		x := tr.Start("x", KindServer)
		tr.Bind(x)()
		x.Finish(false, "")
	}); n != 0 {
		t.Errorf("%v allocations per request while off", n)
	}
}

func TestExportAndSampling(t *testing.T) {
	col := &collector{}
	srv := httptest.NewServer(col)
	defer srv.Close()
	tr := New()
	tr.FlushEvery = 20 * time.Millisecond
	tr.SetRate(0) // only kept ones
	tr.SetResource(map[string]string{"service.name": "flotila", "flotila.component": "control-plane"})
	tr.Configure(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tr.Run(ctx)

	// Sampled out: an ordinary fast trace at rate 0.
	tr.Start("GET /api/apps", KindServer).Finish(false, "")
	// Kept: a failure with a child span bound to this goroutine.
	x := tr.Start("GET /api/apps/{id}", KindServer)
	x.Set("http.route", "GET /api/apps/{id}")
	unbind := tr.Bind(x)
	if tr.Current(context.Background()) != x {
		t.Fatal("bound trace not current")
	}
	c := tr.Current(context.Background()).Child("GET /v1/job/{id}", KindClient)
	c.Set("http.response.status_code", 200)
	c.End(false, "")
	unbind()
	if tr.Current(context.Background()) != nil {
		t.Fatal("still bound")
	}
	x.Finish(true, "HTTP 500")
	// A late child is dropped.
	x.Child("late", KindClient).End(false, "")

	spans := col.wait(t, 2)
	if len(spans) != 2 {
		t.Fatalf("spans: %v", spans)
	}
	root, child := spans[0], spans[1]
	if root["name"] != "GET /api/apps/{id}" || root["kind"].(float64) != KindServer || root["parentSpanId"] != nil {
		t.Errorf("root: %v", root)
	}
	if st, _ := root["status"].(map[string]any); st["code"].(float64) != 2 || st["message"] != "HTTP 500" {
		t.Errorf("root status: %v", root["status"])
	}
	if child["parentSpanId"] != root["spanId"] || child["traceId"] != root["traceId"] || child["traceId"] != x.ID() {
		t.Errorf("child: %v root %v", child, root)
	}
	if a := attrs(child); a["http.response.status_code"] != "200" {
		t.Errorf("child attrs: %v", a)
	}
	if len(col.res) != 2 {
		t.Errorf("resource: %v", col.res)
	}
	// Counted once the collector's answer is read, just after it has the spans.
	for i := 0; i < 100 && tr.Stats().Exported == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if st := tr.Stats(); st.Exported != 1 || !st.Enabled {
		t.Errorf("stats: %+v", st)
	}
}

func TestQueueNeverBlocks(t *testing.T) {
	tr := New()
	tr.Configure("http://127.0.0.1:1")
	tr.SetRate(1)
	done := make(chan struct{})
	go func() {
		for range cap(tr.queue) + 10 {
			tr.Start("x", KindServer).Finish(false, "")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Finish blocked on a full queue")
	}
	if tr.Stats().Dropped != 10 {
		t.Errorf("dropped: %+v", tr.Stats())
	}
}

func TestChildCap(t *testing.T) {
	tr := New()
	tr.Configure("http://x")
	x := tr.Start("x", KindInternal)
	for range MaxChildren + 5 {
		x.Child("c", KindClient).End(false, "")
	}
	if len(x.children) != MaxChildren || x.lost != 5 {
		t.Errorf("children %d lost %d", len(x.children), x.lost)
	}
}

func TestTraceparent(t *testing.T) {
	tr := New()
	tr.Configure("http://x")
	x := tr.Start("x", KindServer)
	if !x.Adopt("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01") || x.ID() != "0af7651916cd43dd8448eb211c80319c" || !x.keep {
		t.Errorf("adopt: %s keep %v", x.ID(), x.keep)
	}
	for _, bad := range []string{"", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331", "01-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
		"00-00000000000000000000000000000000-b7ad6b7169203331-01", "00-0AF7651916CD43DD8448EB211C80319C-b7ad6b7169203331-01",
		"00-0af7651916cd43dd8448eb211c80319c-0000000000000000-01", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-zz"} {
		if _, _, _, ok := ParseTraceparent(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, _, sampled, ok := ParseTraceparent("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00"); !ok || sampled {
		t.Error("unsampled flag")
	}
}

func TestOutboundHostOnly(t *testing.T) {
	col := &collector{}
	sink := httptest.NewServer(col)
	defer sink.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer target.Close()
	tr := New()
	tr.FlushEvery = 20 * time.Millisecond
	tr.Configure(sink.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tr.Run(ctx)
	hc := &http.Client{Transport: tr.Outbound(http.DefaultTransport)}
	x := tr.Start("loop uptime", KindInternal)
	req, _ := http.NewRequestWithContext(NewContext(context.Background(), x), "GET", target.URL+"/secret/path?token=abc", nil)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// Outside a trace: nothing recorded.
	if resp, err := hc.Get(target.URL); err == nil {
		resp.Body.Close()
	}
	x.Keep()
	x.Finish(false, "")
	spans := col.wait(t, 2)
	b, _ := json.Marshal(spans)
	if strings.Contains(string(b), "secret") || strings.Contains(string(b), "token") {
		t.Errorf("path or query in spans: %s", b)
	}
	var c map[string]any
	for _, sp := range spans {
		if sp["kind"].(float64) == KindClient {
			c = sp
		}
	}
	if c == nil || c["name"] != "GET 127.0.0.1" || c["status"].(map[string]any)["code"].(float64) != 2 {
		t.Errorf("client span: %v", c)
	}
}

func TestNomadRoute(t *testing.T) {
	for in, want := range map[string]string{
		"/v1/job/flotila/allocations":            "/v1/job/{id}/allocations",
		"/v1/jobs":                               "/v1/jobs",
		"/v1/var/flotila/apps/shop--prod--api":   "/v1/var/flotila/apps/{path}",
		"/v1/var/flotila/sessions/alice":         "/v1/var/flotila/sessions/{path}",
		"/v1/var/nomad/jobs/shop--prod--api":     "/v1/var/nomad/jobs/{path}",
		"/v1/var/other/x":                        "/v1/var/{path}",
		"/v1/vars":                               "/v1/vars",
		"/v1/client/fs/logs/0b5c7f29-aaaa-bbbb":  "/v1/client/fs/logs/{id}",
		"/v1/allocation/0b5c7f29-aaaa/stop":      "/v1/allocation/{id}/stop",
		"/v1/service/flotila-traces":             "/v1/service/{id}",
		"/v1/node/abc/eligibility":               "/v1/node/{id}/eligibility",
		"/v2/x":                                  "/{other}",
		"/":                                      "/{other}",
		"/v1/Weird%20Name":                       "/{other}",
		"/v1/job/alice@example.com/versions":     "/v1/job/{id}/versions",
		"/v1/var/flotila/Users With Spaces/name": "/v1/var/flotila/{path}",
	} {
		if got := NomadRoute(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
