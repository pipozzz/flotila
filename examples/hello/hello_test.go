package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMetricsRender(t *testing.T) {
	m := newMetrics()
	m.Help("hello_http_requests_total", "Requests.")
	m.Add("hello_http_requests_total", 1, "route", "GET /", "code", "200")
	m.Add("hello_http_requests_total", 2, "route", "GET /", "code", "200")
	m.Set("hello_queue_depth", 7)
	m.Observe("hello_http_request_duration_seconds", 0.03, "route", `a"b`)
	m.Observe("hello_http_request_duration_seconds", 9, "route", `a"b`)
	var b strings.Builder
	m.Render(&b)
	out := b.String()
	for _, want := range []string{
		"# HELP hello_http_requests_total Requests.\n# TYPE hello_http_requests_total counter\n",
		`hello_http_requests_total{route="GET /",code="200"} 3`,
		"hello_queue_depth 7\n",
		`hello_http_request_duration_seconds_bucket{route="a\"b",le="0.025"} 0`,
		`hello_http_request_duration_seconds_bucket{route="a\"b",le="0.05"} 1`,
		`hello_http_request_duration_seconds_bucket{route="a\"b",le="5"} 1`,
		`hello_http_request_duration_seconds_bucket{route="a\"b",le="+Inf"} 2`,
		`hello_http_request_duration_seconds_count{route="a\"b"} 2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestVersionColor(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
		c := versionColor(v, "")
		if seen[c] {
			t.Errorf("version %s repeats %s", v, c)
		}
		seen[c] = true
	}
	if versionColor("v2", "") != versionColor("2", "") || versionColor("1.4.0", "") == "" {
		t.Error("v-prefix or other versions")
	}
	if versionColor("1", "") != versionColor("1", "") {
		t.Error("colour not stable")
	}
	if got := versionColor("1", "#ff8800"); got != "#ff8800" {
		t.Errorf("override: %s", got)
	}
	if got := versionColor("1", "red;}body{x"); strings.Contains(got, ";") {
		t.Errorf("unsafe override kept: %s", got)
	}
}

func TestClean(t *testing.T) {
	if got := clean("  hi\x00 there\x1b ", 40); got != "hi there" {
		t.Errorf("%q", got)
	}
	if got := clean(strings.Repeat("ž", 50), 40); got != strings.Repeat("ž", 40) {
		t.Errorf("not cut on a rune: %q", got)
	}
}

func TestNewRedis(t *testing.T) {
	for raw, want := range map[string]redisClient{
		"redis://:pw@db:6380/2":       {addr: "db:6380", pass: "pw", db: 2},
		"redis://default:pw@db:6379":  {addr: "db:6379", user: "default", pass: "pw"},
		"redis://pw@db":               {addr: "db:6379", pass: "pw"},
		"redis://user:p%40ss@db:6379": {addr: "db:6379", user: "user", pass: "p@ss"},
	} {
		rc, err := newRedis(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if rc.addr != want.addr || rc.user != want.user || rc.pass != want.pass || rc.db != want.db {
			t.Errorf("%s: got %+v", raw, *rc)
		}
	}
	for _, bad := range []string{"http://x", "rediss://:p@x:1", "redis://x/abc", ""} {
		if _, err := newRedis(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestReadReply(t *testing.T) {
	in := "+OK\r\n-ERR bad\r\n:42\r\n$5\r\nhello\r\n$-1\r\n*2\r\n$4\r\nq:jb\r\n$2\r\n{}\r\n*-1\r\n"
	r := bufio.NewReader(strings.NewReader(in))
	want := []any{"OK", redisError("ERR bad"), int64(42), "hello", errNil, []any{"q:jb", "{}"}, errNil}
	for i, w := range want {
		v, err := readReply(r)
		switch w := w.(type) {
		case error:
			if !errors.Is(err, w) && err != w {
				t.Errorf("%d: err %v, want %v", i, err, w)
			}
		case []any:
			got, _ := v.([]any)
			if len(got) != 2 || got[0] != w[0] || got[1] != w[1] {
				t.Errorf("%d: %v", i, v)
			}
		default:
			if err != nil || v != w {
				t.Errorf("%d: %v %v, want %v", i, v, err, w)
			}
		}
	}
}

// fakeRedis answers the few commands the demo sends.
func fakeRedis(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	data := map[string][]string{}
	keys := map[string]string{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					v, err := readCommand(r)
					if err != nil {
						return
					}
					var out string
					switch strings.ToUpper(v[0]) {
					case "AUTH":
						out = "+OK\r\n"
						if v[len(v)-1] != "pw" {
							out = "-WRONGPASS\r\n"
						}
					case "LPUSH":
						for _, x := range v[2:] {
							data[v[1]] = append([]string{x}, data[v[1]]...)
						}
						out = ":" + itoa(len(data[v[1]])) + "\r\n"
					case "LLEN":
						out = ":" + itoa(len(data[v[1]])) + "\r\n"
					case "BRPOP":
						q := data[v[1]]
						if len(q) == 0 {
							out = "*-1\r\n"
							break
						}
						last := q[len(q)-1]
						data[v[1]] = q[:len(q)-1]
						out = "*2\r\n$" + itoa(len(v[1])) + "\r\n" + v[1] + "\r\n$" + itoa(len(last)) + "\r\n" + last + "\r\n"
					case "SET":
						keys[v[1]] = v[2]
						out = "+OK\r\n"
					case "GET":
						if s, ok := keys[v[1]]; ok {
							out = "$" + itoa(len(s)) + "\r\n" + s + "\r\n"
						} else {
							out = "$-1\r\n"
						}
					case "TTL":
						out = ":120\r\n"
					case "DEL":
						delete(keys, v[1])
						out = ":1\r\n"
					default:
						out = "-ERR unknown\r\n"
					}
					io.WriteString(c, out)
				}
			}()
		}
	}()
	return "redis://:pw@" + ln.Addr().String()
}

func itoa(n int) string { return strconv.Itoa(n) }

func readCommand(r *bufio.Reader) ([]string, error) {
	v, err := readReply(r)
	if err != nil {
		return nil, err
	}
	arr, _ := v.([]any)
	out := make([]string, len(arr))
	for i, a := range arr {
		out[i], _ = a.(string)
	}
	return out, nil
}

func TestRedisQueueAndChaos(t *testing.T) {
	rc, err := newRedis(fakeRedis(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := rc.Do(ctx, 0, "LPUSH", "q", "a", "b"); err != nil {
		t.Fatal(err)
	}
	if n, err := rc.Int(ctx, "LLEN", "q"); err != nil || n != 2 {
		t.Fatalf("LLEN %d %v", n, err)
	}
	if s, err := rc.Pop(ctx, "q", time.Second); err != nil || s != "a" {
		t.Fatalf("Pop %q %v", s, err)
	}
	rc.Pop(ctx, "q", time.Second)
	if _, err := rc.Pop(ctx, "q", time.Second); !errors.Is(err, errNil) {
		t.Fatalf("empty Pop: %v", err)
	}

	c := &chaos{redis: rc}
	if m, _ := c.State(ctx); m != "off" {
		t.Fatalf("chaos starts %q", m)
	}
	if err := c.Set(ctx, "boom", time.Minute); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := c.Set(ctx, "errors", time.Minute); err != nil {
		t.Fatal(err)
	}
	c.checked = time.Time{} // read it back from redis
	if m, left := c.State(ctx); m != "errors" || left == "" {
		t.Fatalf("chaos %q %q", m, left)
	}
	c.Set(ctx, "off", time.Minute)
	c.checked = time.Time{}
	if m, _ := c.State(ctx); m != "off" {
		t.Fatalf("chaos after off: %q", m)
	}

	bad, _ := newRedis(strings.Replace(fakeRedis(t), ":pw@", ":nope@", 1))
	if _, err := bad.Int(ctx, "LLEN", "q"); err == nil {
		t.Fatal("wrong password accepted")
	}
}

func TestTracerExport(t *testing.T) {
	got := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.URL.Path, r.Header.Get("Content-Type"))
		}
		var v map[string]any
		json.NewDecoder(r.Body).Decode(&v)
		got <- v
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_SERVICE_NAME", "shop-web")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "flotila.app=shop,flotila.project=p")
	tr := newTracer(config{Role: "web", Version: "3", Instance: "abc"})

	parent := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	ctx, sp := tr.Continue(context.Background(), parent, "GET /", kindServer)
	_, child := tr.Start(ctx, "SELECT", kindClient)
	child.Fail(errors.New("boom"))
	child.Finish()
	sp.Set("http.response.status_code", 200)
	sp.Finish()
	tr.Shutdown(context.Background())

	var v map[string]any
	select {
	case v = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing exported")
	}
	b, _ := json.Marshal(v)
	s := string(b)
	for _, want := range []string{`"stringValue":"shop-web"`, `"key":"flotila.app"`, `"traceId":"0123456789abcdef0123456789abcdef"`,
		`"parentSpanId":"0123456789abcdef"`, `"parentSpanId":"` + sp.SpanID + `"`, `"message":"boom"`, `"intValue":"200"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
}

func TestTraceparentIgnoresJunk(t *testing.T) {
	tr := newTracer(config{})
	_, sp := tr.Continue(context.Background(), "00-00000000000000000000000000000000-0123456789abcdef-01", "x", kindServer)
	if sp.ParentID != "" || len(sp.TraceID) != 32 {
		t.Errorf("zero trace kept: %+v", sp)
	}
	_, sp = tr.Continue(context.Background(), "garbage", "x", kindServer)
	if sp.ParentID != "" {
		t.Error("garbage parent")
	}
}

type fakeDB struct {
	msgs    map[int64]message
	replies map[int64]string
}

func (f *fakeDB) getMessage(_ context.Context, id int64) (message, error) {
	m, ok := f.msgs[id]
	if !ok {
		return m, errors.New("no rows")
	}
	return m, nil
}

func (f *fakeDB) markProcessed(_ context.Context, id int64, by, reply string) error {
	f.replies[id] = by + ": " + reply
	return nil
}

func TestHandleJob(t *testing.T) {
	db := &fakeDB{msgs: map[int64]message{7: {ID: 7, Name: "Ana", Body: "hello there", CreatedAt: time.Now()}}, replies: map[int64]string{}}
	cfg := config{Instance: "w1", Version: "2", Queue: "q"}
	tr := newTracer(cfg)
	if err := handleJob(context.Background(), cfg, tr, db, `{"id":7,"traceparent":"00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"}`); err != nil {
		t.Fatal(err)
	}
	if got := db.replies[7]; got != "w1: Thanks, Ana! 2 words, read by worker w1 (version 2)." {
		t.Errorf("reply %q", got)
	}
	if err := handleJob(context.Background(), cfg, tr, db, `{"id":0}`); err != nil {
		t.Errorf("filler job: %v", err)
	}
	if err := handleJob(context.Background(), cfg, tr, db, `{"id":99}`); err == nil {
		t.Error("missing message not reported")
	}
	if err := handleJob(context.Background(), cfg, tr, db, `not json`); err == nil {
		t.Error("bad job not reported")
	}
}

func TestWebWithoutDatabases(t *testing.T) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cfg := config{Role: "web", Version: "1.2", Instance: "i1", Started: time.Now(), Queue: "q"}
	w := &web{cfg: cfg, tracer: newTracer(cfg), metrics: newMetrics(), chaos: &chaos{}}
	h := w.routes()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	rec := get("/")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "No postgres database is linked") || !strings.Contains(body, "--accent: hsl(") {
		t.Fatalf("%d\n%s", rec.Code, body)
	}
	if rec.Header().Get("X-Version") != "1.2" {
		t.Error("no X-Version")
	}
	var in info
	json.Unmarshal(get("/api/info").Body.Bytes(), &in)
	if in.Version != "1.2" || in.Instance != "i1" || in.Chaos != "off" || in.Queue != -1 {
		t.Errorf("%+v", in)
	}
	if get("/healthz").Code != 200 || get("/nope").Code != 404 {
		t.Error("healthz or 404")
	}
	if !strings.Contains(get("/metrics").Body.String(), `hello_http_requests_total{route="GET /api/info",code="200"} 1`) {
		t.Error("requests not counted")
	}

	// The chaos switch (on this instance only without redis).
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/chaos", strings.NewReader(url.Values{"mode": {"errors"}, "minutes": {"1"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("chaos: %d %s", rec.Code, rec.Body)
	}
	fails := 0
	for range 40 {
		if get("/api/info").Code == 500 {
			fails++
		}
	}
	if fails == 0 || fails == 40 {
		t.Errorf("errors mode failed %d of 40", fails)
	}
	if get("/healthz").Code != 200 {
		t.Error("healthz failed under chaos")
	}
}
