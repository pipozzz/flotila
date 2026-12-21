package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestParseExpect(t *testing.T) {
	for in, ok := range map[string]bool{
		"200-399": true, "200": true, "200,204, 301-302": true,
		"": false, "abc": false, "99": false, "300-200": false, "200-600": false, "200,": false,
	} {
		if _, err := parseExpect(in); (err == nil) != ok {
			t.Errorf("parseExpect(%q): err %v, want ok=%v", in, err, ok)
		}
	}
}

func TestValidCheck(t *testing.T) {
	c := &store.Check{Target: "https://example.com/health"}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if c.Type != "http" || c.Interval != 60 || c.Timeout != 10 || c.Expect != "200-399" {
		t.Fatalf("defaults: %+v", c)
	}
	for _, bad := range []store.Check{
		{Target: "ftp://example.com"},
		{Target: "example.com"},
		{Type: "tcp", Target: "db.internal"},
		{Type: "tcp", Target: "db.internal:0"},
		{Type: "tcp", Target: "db.internal:5432", Keyword: "x"},
		{Type: "icmp", Target: "x"},
		{Target: "https://example.com", Interval: 10},
		{Target: "https://example.com", Interval: 30, Timeout: 31},
		{Target: "https://example.com", Expect: "2xx"},
		{Target: "https://example.com", Keyword: strings.Repeat("x", 201)},
	} {
		if err := validCheck(&bad); err == nil {
			t.Errorf("%+v: accepted", bad)
		}
	}
}

func TestProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != checkUserAgent {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("all good"))
		case "/slow":
			time.Sleep(1500 * time.Millisecond)
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	check := func(c store.Check, ok bool, errHas string) {
		t.Helper()
		if c.Timeout == 0 {
			c.Timeout = 5
		}
		r := probe(ctx, &c)
		if r.OK != ok || !strings.Contains(r.Error, errHas) {
			t.Errorf("%s: %+v", c.Target, r)
		}
	}
	check(store.Check{Type: "http", Target: srv.URL + "/ok"}, true, "")
	check(store.Check{Type: "http", Target: srv.URL + "/ok", Keyword: "good"}, true, "")
	check(store.Check{Type: "http", Target: srv.URL + "/ok", Keyword: "bad"}, false, "does not contain")
	check(store.Check{Type: "http", Target: srv.URL + "/fail"}, false, "status 500, expected 200-399")
	check(store.Check{Type: "http", Target: srv.URL + "/fail", Expect: "500"}, true, "")
	check(store.Check{Type: "http", Target: srv.URL + "/slow", Timeout: 1}, false, "deadline")
	check(store.Check{Type: "tcp", Target: srv.Listener.Addr().String()}, true, "")
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().String()
	l.Close()
	check(store.Check{Type: "tcp", Target: closed}, false, "refused")
}

func TestCheckStateAndView(t *testing.T) {
	st := &store.CheckState{}
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// 100 days of one run per hour; the last day fails at 12:00 and 13:00.
	for d := range 100 {
		for h := range 24 {
			at := day.AddDate(0, 0, d).Add(time.Duration(h) * time.Hour)
			st.Add(store.CheckResult{Time: at, OK: !(d == 99 && (h == 12 || h == 13)), MS: 100})
		}
	}
	if len(st.Recent) != store.CheckRecentMax || len(st.Hours) != store.CheckHoursMax || len(st.Days) != store.CheckDaysMax {
		t.Fatalf("kept %d results, %d hours, %d days", len(st.Recent), len(st.Hours), len(st.Days))
	}
	last := day.AddDate(0, 0, 99)
	if st.Failures != 0 || !st.Since.Equal(last.Add(14*time.Hour)) {
		t.Fatalf("failures %d since %s", st.Failures, st.Since)
	}
	v := newCheckView(&store.Check{ID: "p--c"}, map[string]*store.CheckState{locControlPlane: st}, last.Add(23*time.Hour+30*time.Minute), true)
	if v.Status != "up" || v.AvgMS == nil || *v.AvgMS != 100 {
		t.Fatalf("view: %+v", v)
	}
	if got, want := v.Uptime["24h"], 100*23.0/25; got != want { // from the start of the hour 24h ago
		t.Errorf("24h uptime %v, want %v", got, want)
	}
	if got, want := v.Uptime["7d"], 100*(7*24-2.0)/(7*24); got != want {
		t.Errorf("7d uptime %v, want %v", got, want)
	}
	st.Add(store.CheckResult{Time: last.Add(24 * time.Hour), Error: "x"})
	st.Add(store.CheckResult{Time: last.Add(25 * time.Hour), Error: "x"})
	if st.Failures != 2 || !st.Since.Equal(last.Add(24*time.Hour)) {
		t.Fatalf("failures %d since %s", st.Failures, st.Since)
	}
	if v := newCheckView(&store.Check{Paused: true}, map[string]*store.CheckState{locControlPlane: st}, last, false); v.Status != "paused" || v.Recent != nil {
		t.Fatalf("paused view: %+v", v)
	}
}

func TestStatusPageTemplate(t *testing.T) {
	u := 99.5
	v := &publicStatus{Title: "Acme <status>", Status: "degraded", Updated: time.Now(),
		Components: []publicComponent{{Name: "API", Status: "down", Uptime: &u, Days: []publicDay{{Date: "2026-12-14", Uptime: &u}, {Date: "2026-12-13"}}}},
		Incidents: []publicIncident{{Title: "Slow <b>", Impact: "minor", Status: "monitoring", Created: time.Now(),
			Updates: []publicUpdate{{Time: time.Now(), Status: "monitoring", Message: "A fix is out"}}}}}
	var b strings.Builder
	if err := statusTmpl.Execute(&b, statusPageData{publicStatus: v, Action: "/status/x/subscribe", Branding: brandingFor(nil, "/status/x"), Base: "/status/x"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Acme &lt;status&gt;", "Some systems are having problems", `class="warn" title="2026-12-14: 99.50%"`,
		`class="none" title="2026-12-13: no data"`, "Slow &lt;b&gt;", "<b>Monitoring</b>", "A fix is out", "99.50% uptime"} {
		if !strings.Contains(out, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}
