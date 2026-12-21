package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestValidLocations(t *testing.T) {
	c := &store.Check{Target: "https://example.com", Locations: []string{"control-plane", "edge:n1", "edge", "edge"}, DownWhen: "majority"}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Locations, []string{"control-plane", "edge"}) || c.DownWhen != "majority" {
		t.Fatalf("normalised: %v %s", c.Locations, c.DownWhen)
	}
	c = &store.Check{Target: "https://example.com", Locations: []string{"control-plane"}}
	if err := validCheck(c); err != nil || c.Locations != nil || c.DownWhen != "any" {
		t.Fatalf("default: %v %v %s", err, c.Locations, c.DownWhen)
	}
	for _, bad := range []store.Check{
		{Target: "https://x", Locations: []string{"mars"}},
		{Target: "https://x", Locations: []string{"edge:"}},
		{Target: "https://x", Locations: []string{"edge:a b"}},
		{Target: "https://x", DownWhen: "most"},
		{Type: "heartbeat", Locations: []string{"edge"}},
	} {
		if err := validCheck(&bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestJudgeLocations(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Minute)
	ok := func(n int) *store.CheckState {
		st := &store.CheckState{}
		for i := range n {
			st.Add(store.CheckResult{Time: at.Add(time.Duration(i-n) * time.Second), OK: true, MS: 10})
		}
		return st
	}
	bad := func(n int) *store.CheckState {
		st := ok(1)
		for i := range n {
			st.Add(store.CheckResult{Time: at.Add(time.Duration(i) * time.Second), Error: "refused"})
		}
		return st
	}
	c := &store.Check{Interval: 60, Locations: []string{"control-plane", "edge"}}
	ls := map[string]*store.CheckState{locControlPlane: ok(3), "edge:a": bad(4), "edge:b": bad(2)}
	for when, want := range map[string]struct {
		status   string
		failures int
	}{"any": {"down", 4}, "majority": {"down", 2}, "all": {"up", 0}} {
		c.DownWhen = when
		v := judge(c, ls, now)
		if v.status != want.status || v.failures != want.failures || v.counted != 3 {
			t.Errorf("%s: %s %d (counted %d), want %+v", when, v.status, v.failures, v.counted, want)
		}
		if !slices.Equal(v.failing, []string{"edge:a", "edge:b"}) || len(v.locs) != 3 || v.locs[0].Location != locControlPlane {
			t.Errorf("%s: failing %v, locs %+v", when, v.failing, v.locs)
		}
	}
	// A node that stopped reporting is not counted.
	old := bad(5)
	old.Last.Time = now.Add(-time.Hour)
	c.DownWhen = "majority"
	v := judge(c, map[string]*store.CheckState{locControlPlane: ok(1), "edge:a": bad(1), "edge:gone": old}, now)
	if v.status != "up" || v.counted != 2 || v.locs[2].Status != "stale" { // 1 of 2, not 2 of 3
		t.Fatalf("stale: %+v", v)
	}
	// Nothing yet: pending.
	if v := judge(c, map[string]*store.CheckState{locControlPlane: {}}, now); v.status != "pending" {
		t.Fatalf("empty: %+v", v)
	}
	// The view: uptime over every location, merged recent results.
	cv := newCheckView(c, ls, now, true)
	if cv.Status != "down" || cv.Failures != 2 || cv.Uptime["24h"] == 0 || cv.Uptime["24h"] == 100 || len(cv.Results) != 3 || cv.Recent[0].Location == "" {
		t.Fatalf("view: %+v", cv)
	}
}

func TestEdgeResult(t *testing.T) {
	at := time.Now()
	http := &store.Check{Type: "http", Expect: "200-299", Keyword: "pong"}
	for line, want := range map[string]string{
		"c 0 200 0.010 0.0425 1":                                   "",
		"c 0 200 0.010 0.0425 0":                                   `response does not contain "pong"`,
		"c 0 503 0.010 0.0425 -":                                   "status 503, expected 200-299",
		"c 6 000 0 0.001 - curl: (6) Could not resolve host: nope": "Could not resolve host: nope",
		"c 28 000 0 5.0 -":                                         "curl exit code 28",
	} {
		p, err := parseProbeLine(line)
		if err != nil {
			t.Fatal(line, err)
		}
		r := edgeResult(http, p, at)
		if r.Error != want || r.OK != (want == "") {
			t.Errorf("%q: %+v, want %q", line, r, want)
		}
		if want == "" && (r.MS != 43 || r.Code != 200) {
			t.Errorf("%q: %+v", line, r)
		}
	}
	tcp := &store.Check{Type: "tcp"}
	if p, _ := parseProbeLine("c 28 000 0.002 5.0 -"); !edgeResult(tcp, p, at).OK {
		t.Error("tcp: connected, then the timeout")
	}
	if p, _ := parseProbeLine("c 7 000 0 0.001 - curl: (7) Failed to connect"); edgeResult(tcp, p, at).OK {
		t.Error("tcp: refused")
	}
	for _, bad := range []string{"c 0 200", "c x 200 0 0 -", "c 0 200 a 0 -"} {
		if _, err := parseProbeLine(bad); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
	cs := []*store.Check{
		{ID: "p--a", Type: "http", Interval: 30, Timeout: 5, Target: "https://a.example/x", Keyword: "a b", Locations: []string{"edge"}},
		{ID: "p--b", Type: "tcp", Interval: 60, Timeout: 2, Target: "db:5432", Locations: []string{"edge:n2"}},
		{ID: "p--c", Type: "http", Interval: 60, Timeout: 2, Target: "https://c.example"},
		{ID: "p--d", Type: "http", Interval: 60, Timeout: 2, Target: "https://d.example", Locations: []string{"edge"}, Paused: true},
	}
	if got := probeList(cs, "n1", nil); got != "p--a http 30 5 YSBi https://a.example/x\n" {
		t.Fatalf("n1 list %q", got)
	}
	if got := probeList(cs, "n2", map[string]bool{"p--a": true}); got != "p--b tcp 60 2 - db:5432\n" {
		t.Fatalf("n2 list %q", got)
	}
}

// probeScript is the probe's shell script from the edge job file, as Nomad
// renders it (the heredoc dedented, HCL's escapes undone).
func probeScript(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	_, part, _ := strings.Cut(string(src), "# probe.sh begin")
	part, _, _ = strings.Cut(part, "# probe.sh end")
	_, body, ok := strings.Cut(part, "<<-EOT\n")
	if !ok {
		t.Fatal("no heredoc")
	}
	body, _, _ = strings.Cut(body, "\n        EOT\n")
	var out []string
	for l := range strings.SplitSeq(body, "\n") {
		out = append(out, strings.TrimPrefix(l, "        "))
	}
	s := strings.Join(out, "\n") + "\n"
	return strings.NewReplacer("%%{", "%{", "$${", "${").Replace(s)
}

// TestProbeScript runs one round of the edge probe against a fake control
// plane and real targets.
func TestProbeScript(t *testing.T) {
	sh, err1 := exec.LookPath("sh")
	_, err2 := exec.LookPath("curl")
	if err1 != nil || err2 != nil {
		t.Skip("needs sh and curl")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/down" {
			w.WriteHeader(503)
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		io.WriteString(w, "all is pong here")
	}))
	defer target.Close()
	tlsTarget := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsTarget.Close()
	open, _ := net.Listen("tcp", "127.0.0.1:0")
	defer open.Close()
	closedL, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := closedL.Addr().String()
	closedL.Close()
	cs := []*store.Check{
		{ID: "p--up", Type: "http", Interval: 30, Timeout: 5, Target: target.URL + "/redirect", Keyword: "is pong", Expect: "200-399", Locations: []string{"edge"}},
		{ID: "p--kw", Type: "http", Interval: 30, Timeout: 5, Target: target.URL + "/", Keyword: "nope", Expect: "200-399", Locations: []string{"edge"}},
		{ID: "p--down", Type: "http", Interval: 30, Timeout: 5, Target: target.URL + "/down", Expect: "200-399", Locations: []string{"edge"}},
		{ID: "p--tcp", Type: "tcp", Interval: 30, Timeout: 2, Target: open.Addr().String(), Locations: []string{"edge"}},
		{ID: "p--closed", Type: "tcp", Interval: 30, Timeout: 2, Target: closed, Locations: []string{"edge"}},
		{ID: "p--tls", Type: "http", Interval: 30, Timeout: 5, Target: tlsTarget.URL, Expect: "200-399", Locations: []string{"edge"}},
		{ID: "p--tlsk", Type: "http", Interval: 30, Timeout: 5, Target: tlsTarget.URL, Expect: "200-399", Locations: []string{"edge"}, IgnoreTLS: true},
	}
	go func() { // the open port accepts and keeps the connection
		for {
			c, err := open.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	results := make(chan string, 1)
	cp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(probeTokenHdr) != "tok" || r.Header.Get(probeNodeHdr) != "edge-1" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/_flotila/probe/checks":
			io.WriteString(w, probeList(cs, "edge-1", nil))
		case "/_flotila/probe/results":
			b, _ := io.ReadAll(r.Body)
			results <- string(b)
		}
	}))
	defer cp.Close()
	script := filepath.Join(t.TempDir(), "probe.sh")
	os.WriteFile(script, []byte(probeScript(t)), 0o644)
	cmd := exec.Command(sh, script)
	cmd.Env = append(os.Environ(), "FLOTILA_PROBE_TOKEN=tok", "FLOTILA_NODE=edge-1", "FLOTILA_PROBE_ONCE=1", "FLOTILA_PROBE_DIR="+t.TempDir(),
		"FLOTILA_CONTROL_PLANE=", "FLOTILA_CP=nowhere.invalid:1 "+strings.TrimPrefix(cp.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe: %v\n%s", err, out)
	}
	var body string
	select {
	case body = <-results:
	default:
		t.Fatalf("no results posted\n%s", out)
	}
	got := map[string]store.CheckResult{}
	for l := range strings.SplitSeq(strings.TrimSpace(body), "\n") {
		p, err := parseProbeLine(l)
		if err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		for _, c := range cs {
			if c.ID == p.id {
				got[p.id] = edgeResult(c, p, time.Now())
			}
		}
	}
	for id, ok := range map[string]bool{"p--up": true, "p--kw": false, "p--down": false, "p--tcp": true, "p--closed": false, "p--tls": false, "p--tlsk": true} {
		r, seen := got[id]
		if !seen || r.OK != ok {
			t.Errorf("%s: %+v (seen %v), want ok=%v\n%s", id, r, seen, ok, body)
		}
	}
	if r := got["p--tls"]; !strings.HasPrefix(r.Error, "certificate: ") {
		t.Errorf("untrusted certificate: %+v", r)
	}
	if r := got["p--down"]; r.Code != 503 || got["p--up"].Code != 200 || got["p--closed"].Error == "" {
		t.Errorf("results %+v", got)
	}
}
