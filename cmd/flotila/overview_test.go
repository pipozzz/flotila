package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var overviewNow = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func unjson[T any](t *testing.T, s string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// wants fails unless out has every string and no escape sequence.
func wants(t *testing.T, out string, ss ...string) {
	t.Helper()
	for _, s := range ss {
		if !strings.Contains(out, s) {
			t.Errorf("no %q in:\n%s", s, out)
		}
	}
	if strings.ContainsAny(out, "\x1b\u009b‮") {
		t.Errorf("control characters in %q", out)
	}
}

func TestPlain(t *testing.T) {
	if got := plain("a\x1b[31mb\nc‮\u009b\x07​ž"); got != "ab cž" {
		t.Fatalf("%q", got)
	}
	if cell(" \x1b ") != "-" {
		t.Fatal("empty cell")
	}
}

func TestPrintDeploys(t *testing.T) {
	ds := unjson[[]cliDeploy](t, `[
		{"seq":2,"time":"2026-12-27T10:00:00Z","job_version":7,"image":"shop:2","commit":"0123456789","by":"ada\u001b]0;x","current":true,
		 "changes":[{"path":"image","kind":"changed"},{"path":"env.A","kind":"added"},{"path":"env.B","kind":"added"},{"path":"env.C","kind":"added"},{"path":"env.D","kind":"added"}]},
		{"seq":1,"time":"2026-12-26T10:00:00Z","image":"shop:1","current":false,"failed":true,"changes":null}]`)
	var b bytes.Buffer
	printDeploys(&b, ds, time.UTC)
	wants(t, b.String(), "#2 (current)", "2026-12-27 10:00", "0123456 ", "image, env.A, env.B, and 2 more", "#1 (failed)")
	b.Reset()
	printDeploys(&b, nil, time.UTC)
	wants(t, b.String(), "(no deploys recorded)")
}

func TestDomains(t *testing.T) {
	certs, code := `{"node":"n1","certificates":[
		{"domain":"shop.example.com","status":"expiring","source":"acme","not_after":"2027-01-01T00:00:00Z","days_left":4,"acme_error":"rate\u001b[2J limited"},
		{"domain":"status.example.com","status":"ok","source":"uploaded","not_after":"2027-06-01T00:00:00Z","days_left":155}]}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/apps":
			w.Write([]byte(`[{"id":"shop--prod--web","project":"shop","domains":["shop.example.com"]},{"id":"blog--prod--web","project":"blog","domains":["blog.example.com"]},{"id":"blog--prod--job","project":"blog","domains":null}]`))
		case "/api/edge/certificates":
			w.WriteHeader(code)
			w.Write([]byte(certs))
		}
	}))
	defer srv.Close()
	c := newClientFrom(srv.URL, "t")
	show := func(project string) string {
		t.Helper()
		o, err := c.domains(project)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		printDomains(&b, o)
		return b.String()
	}
	out := show("")
	wants(t, out, "shop/prod/web", "expiring", "2027-01-01 (4d)", "limited", "blog.example.com", "status.example.com", "ok (uploaded)")
	if strings.Contains(out, "no certificate states") {
		t.Error(out)
	}
	if out = show("shop"); strings.Contains(out, "blog") || strings.Contains(out, "status.example.com") {
		t.Errorf("another project's domain:\n%s", out)
	}
	o, _ := c.domains("shop")
	if b, _ := json.Marshal(o); !strings.Contains(string(b), `"certificate":{"domain":"shop.example.com","status":"expiring"`) {
		t.Errorf("json: %s", b)
	}
	wants(t, show("none"), "(no domains)")
	certs, code = `{"error":"role \"viewer\" cannot do this (needs admin)"}`, 403
	wants(t, show(""), "shop.example.com", "no certificate states: only cluster admins see them")
	certs, code = `{"certificates":[],"error":"no healthy edge node to ask"}`, 200
	wants(t, show(""), "shop.example.com", "no certificate states: no healthy edge node to ask")
}

func TestPrintAlerts(t *testing.T) {
	l := unjson[cliAlerts](t, `{"rules":[],"firing":[
		{"key":"memory_high/shop--prod--web/web","rule":"memory_high","kind":"memory_high","name":"shop--prod--web","detail":"95%\nof 512 MB","since":"2026-12-27T11:30:00Z","silenced":true},
		{"key":"node_down/n1","kind":"node_down","since":"2026-12-27T09:00:00Z"}],
		"pending":[{"key":"x","kind":"disk_high","since":"2026-12-27T11:59:00Z"}]}`)
	var b bytes.Buffer
	printAlerts(&b, l, overviewNow)
	wants(t, b.String(), "memory_high (silenced)", "shop/prod/web", "30m ago", "95% of 512 MB", "node_down/n1", "1 pending")
	b.Reset()
	printAlerts(&b, cliAlerts{}, overviewNow)
	wants(t, b.String(), "No alerts firing.")
}

func TestIncidents(t *testing.T) {
	ins := unjson[[]cliIncident](t, `[
		{"id":"shop--inc-01","event":"service_down","name":"shop--prod--web","detail":"\u001b[31mdown","started":"2026-12-27T11:00:00Z"},
		{"id":"shop--inc-02","event":"check_down","detail":"","started":"2026-12-27T10:00:00Z","acked":"2026-12-27T10:05:00Z","acked_by":"ada"}]`)
	var b bytes.Buffer
	printIncidents(&b, ins, overviewNow)
	wants(t, b.String(), "shop--inc-01", "1h ago", "unacknowledged", "shop/prod/web", "acknowledged by ada")

	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.String())
		if strings.HasSuffix(r.URL.Path, "/resolve") {
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"the incident is resolved"}`))
			return
		}
		w.Write([]byte(`{"id":"shop--inc-01","acked":"2026-12-27T10:05:00Z","acked_by":"ada"}`))
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "t")
	if err := cmdIncidents([]string{"ack", "shop--inc-01"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdIncidents([]string{"resolve", "shop--inc-01"}); err == nil || !strings.Contains(err.Error(), "is resolved") {
		t.Fatalf("resolve: %v", err)
	}
	for _, bad := range [][]string{{"ack"}, {"close", "x"}, {"ack", "a", "b"}} {
		if err := cmdIncidents(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if s := strings.Join(got, ", "); s != "POST /api/oncall/incidents/shop--inc-01/ack, POST /api/oncall/incidents/shop--inc-01/resolve" {
		t.Error(s)
	}
}

func TestPrintCosts(t *testing.T) {
	v := unjson[cliCosts](t, `{"project":"shop","pricing":{"currency":"EUR"},"items":[
		{"id":"shop--prod--web","kind":"app","instances":2,"reserved":{"cpu":1000,"memory_mb":512},"cost":{"total":12.5},"running":{"cpu":100,"memory_mb":200},"running_cost":{"total":3}}],
		"total":{"reserved":{"cpu":1000,"memory_mb":512},"cost":{"total":12.5},"running":{"cpu":100,"memory_mb":200},"running_cost":{"total":3}}}`)
	var b bytes.Buffer
	printCosts(&b, v)
	wants(t, b.String(), "EUR/month", "shop/prod/web", "100/1000", "200/512", "12.50", "3.00", "total")
	v = unjson[cliCosts](t, `{"project":"shop","pricing":null,"running_error":"metrics: no prometheus","items":[
		{"id":"shop--prod--db","kind":"addon","instances":1,"reserved":{"cpu":500,"memory_mb":256}}],"total":{"reserved":{"cpu":500,"memory_mb":256}}}`)
	b.Reset()
	printCosts(&b, v)
	wants(t, b.String(), "-/500", "no costs: ", "no usage: metrics: no prometheus")
}

func TestPrintMetrics(t *testing.T) {
	h := unjson[cliHistory](t, `{"range":"1h","start":0,"end":3600,"step":15,"charts":[
		{"key":"cpu","title":"CPU (of reserved)","unit":"percent","series":[{"name":"web","points":[[0,10],[3590,30]]}]},
		{"key":"memory","title":"Memory","unit":"bytes","series":[{"name":"web","points":[[100,104857600]]}]},
		{"key":"restarts","title":"Restarts","unit":"count","series":[{"name":"web","points":[[0,1]]}]},
		{"key":"requests","title":"Requests","unit":"per_second","series":[],"error":"dial tcp: refused"},
		{"key":"latency","title":"Latency (p95)","unit":"seconds","series":[],"error":"dial tcp: refused"}]}`)
	var b bytes.Buffer
	printMetrics(&b, h, false)
	out := b.String()
	wants(t, out, "30%", "20%", "100 MB", "metrics missing: dial tcp: refused")
	if strings.Contains(out, "█") || strings.Contains(out, "Restarts") || strings.Count(out, "refused") != 1 {
		t.Error(out)
	}
	if f := strings.Fields(strings.Split(out, "\n")[2]); f[2] != "-" { // memory: its last sample is old
		t.Errorf("now of an old sample: %v", f)
	}
	b.Reset()
	printMetrics(&b, h, true)
	wants(t, b.String(), "LAST 1H", "█")
	b.Reset()
	printMetrics(&b, cliHistory{Range: "1h"}, true)
	wants(t, b.String(), "(no samples in the last 1h)")
	if s := []rune(sparkline([][2]float64{{0, 1}, {3600, 2}}, 0, 3600)); len(s) != 24 || s[0] != '▄' || s[1] != ' ' || s[23] != '█' {
		t.Errorf("%q", string(s))
	}
}
