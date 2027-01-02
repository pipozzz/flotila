package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestParseLogLine(t *testing.T) {
	for line, want := range map[string][2]string{
		"2026/12/21 10:00:00 WARN notify: state err=boom\n":          {"WARN", "notify"},
		"2026/12/21 10:00:00 ERROR canary weights: put err=x: y\n":   {"ERROR", "canary weights"},
		"2026/12/21 10:00:00 INFO flotila listening addr=:8080\n":    {"INFO", ""},
		"2026/12/21 10:00:00 WARN rollout failed id=a detail=\"b:\"": {"WARN", ""},
		"plain log.Printf line\n":                                    {"", ""},
		"WARN health: x\n":                                           {"WARN", "health"},
	} {
		level, comp := parseLogLine(line)
		if level != want[0] || comp != want[1] {
			t.Errorf("parseLogLine(%q) = %q, %q; want %q, %q", line, level, comp, want[0], want[1])
		}
	}
}

func TestLoopErrorsCountedWhileRunning(t *testing.T) {
	s := &Server{}
	lc := &logCounter{w: &strings.Builder{}}
	before := cp.loopErrs.Get("notify")
	lc.Write([]byte("2026/12/21 10:00:00 WARN notify: outside a run\n"))
	s.loopRun("notify", func() {
		lc.Write([]byte("2026/12/21 10:00:00 WARN notify: state err=x\n"))
		lc.Write([]byte("2026/12/21 10:00:00 INFO notify: fine\n"))
	})
	if got := cp.loopErrs.Get("notify") - before; got != 1 {
		t.Fatalf("notify errors +%v, want +1", got)
	}
	if cp.loopRuns.Get("notify") < 1 || cp.loopLast.Get("notify") == 0 {
		t.Fatal("run not recorded")
	}
}

// Every lease the store takes belongs to a loop, and every loop's lease
// exists.
func TestLoopLeases(t *testing.T) {
	files, _ := filepath.Glob("../store/*.go")
	re := regexp.MustCompile(`"(flotila/[a-z0-9/_-]*lease)"`)
	paths := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			paths[leaseName(m[1])] = true
		}
	}
	claimed := map[string]bool{}
	for name, l := range cpLoops {
		if l.lease == "" {
			continue
		}
		if !paths[l.lease] {
			t.Errorf("loop %s: lease %q is not one the store takes", name, l.lease)
		}
		claimed[l.lease] = true
	}
	// Leases of things other than the loops started in main.go.
	other := map[string]bool{"db-maintenance/runs": true, "build-queue": true} // build-queue: a part of reconcile, which runs on every replica
	for p := range paths {
		if !claimed[p] && !other[p] && !strings.Contains(p, "/") {
			t.Errorf("lease %q has no loop in cpLoops", p)
		}
	}
	if n := leaseName("flotila/cost-report-lease"); n != "cost-report" {
		t.Fatalf("leaseName = %q", n)
	}
}

func TestLeaseHeld(t *testing.T) {
	now := time.Now()
	cp.noteLease("flotila/test-x-lease", true, now.Add(time.Minute))
	if held, _ := cp.leaseHeldNow("test-x", now); !held {
		t.Fatal("not held")
	}
	if held, _ := cp.leaseHeldNow("test-x", now.Add(2*time.Minute)); held {
		t.Fatal("held after it ran out")
	}
	cp.refresh(now.Add(2 * time.Minute))
	if cp.leaseHeld.Get("test-x") != 0 {
		t.Fatal("gauge not cleared")
	}
}

func TestInstrumentAndMetricsEndpoint(t *testing.T) {
	s := &Server{metricsEnvToken: "scrape-me"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", s.metricsHandler)
	mux.HandleFunc("GET /api/things/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "bad" {
			http.Error(w, "no", 500)
			return
		}
		w.Write([]byte("ok"))
	})
	h := instrument(mux)
	do := func(path, auth string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		h.ServeHTTP(rec, req)
		return rec
	}
	before := cp.reqs.Get("GET /api/things/{id}", "200")
	do("/api/things/a", "")
	do("/api/things/b", "")
	do("/api/things/bad", "")
	if got := cp.reqs.Get("GET /api/things/{id}", "200") - before; got != 2 {
		t.Fatalf("200s +%v, want +2 under the pattern", got)
	}
	if cp.reqs.Get("GET /api/things/{id}", "500") < 1 {
		t.Fatal("500 not counted")
	}
	if rec := do("/metrics", ""); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := do("/metrics", "Bearer wrong"); rec.Code != 401 {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	rec := do("/metrics", "Bearer scrape-me")
	if rec.Code != 200 {
		t.Fatalf("token: %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`flotila_http_requests_total{pattern="GET /api/things/{id}",code="200"}`,
		`flotila_http_request_duration_seconds_bucket{pattern="GET /api/things/{id}",le="+Inf"}`,
		"# TYPE flotila_build_info gauge",
		"flotila_schema_version ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("content type %q", rec.Header().Get("Content-Type"))
	}
	// Unmatched paths share one label.
	m2 := instrument(http.NewServeMux())
	m2.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x/y/z", nil))
	if cp.reqs.Get("none", "404") < 1 {
		t.Fatal("unmatched request not under pattern none")
	}
	if n, _ := cp.lastMinute(time.Now()); n < 3 {
		t.Fatalf("last minute: %d requests", n)
	}
}

// Websockets and streams still work through the middleware, counted
// without latency.
func TestInstrumentHijackAndFlush(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws-test", func(w http.ResponseWriter, r *http.Request) {
		c, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: close\r\n\r\n")
		rw.Flush()
		c.Close()
	})
	mux.HandleFunc("GET /stream-test", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("a"))
		w.(http.Flusher).Flush()
	})
	hs := httptest.NewServer(instrument(mux))
	defer hs.Close()
	for _, p := range []string{"/ws-test", "/stream-test"} {
		res, err := http.Get(hs.URL + p)
		if err == nil {
			res.Body.Close()
		}
	}
	// The middleware counts after the handler returns, maybe after the client read.
	for i := 0; cp.reqs.Get("GET /ws-test", "101") != 1 || cp.reqs.Get("GET /stream-test", "200") != 1; i++ {
		if i == 100 {
			t.Fatal("not counted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cp.reqSeconds.Each(func(l []string, _ uint64, _ float64) {
		if l[0] == "GET /ws-test" || l[0] == "GET /stream-test" {
			t.Errorf("%s in the latency histogram", l[0])
		}
	})
}
