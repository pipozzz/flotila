package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParseAlertmanager(t *testing.T) {
	body := `{"version":"4","status":"firing","receiver":"flotila","externalURL":"http://am:9093",
	"commonLabels":{"alertname":"HighLatency"},
	"alerts":[
	 {"status":"firing","labels":{"alertname":"HighLatency","severity":"critical","instance":"web-1"},
	  "annotations":{"summary":"p99 over 2s","description":"for 10 minutes"},"startsAt":"2026-12-20T10:00:00Z",
	  "endsAt":"0001-01-01T00:00:00Z","generatorURL":"http://prom/graph","fingerprint":"abc123"},
	 {"status":"resolved","labels":{"alertname":"DiskFull","instance":"db-1"},"annotations":{},"fingerprint":""}]}`
	as, dropped, err := parseInbound("alertmanager", []byte(body))
	if err != nil || dropped != 0 || len(as) != 2 {
		t.Fatalf("%v %d %d", err, dropped, len(as))
	}
	a := as[0]
	if a.Key != "abc123" || !a.Firing || a.Title != "HighLatency" || a.Severity != "critical" || a.URL != "http://prom/graph" ||
		a.Description != "p99 over 2s\nfor 10 minutes" {
		t.Fatalf("%+v", a)
	}
	d := a.detail("shop--am")
	if !strings.Contains(d, "labels: instance=web-1") || strings.Contains(d, "alertname=") || !strings.HasSuffix(d, "from shop--am") {
		t.Fatalf("detail: %q", d)
	}
	b := as[1]
	if b.Firing || b.Title != "DiskFull" || b.Key == "" || b.URL != "http://am:9093" {
		t.Fatalf("%+v", b)
	}
	// No fingerprint: the key comes from the labels, stable across calls.
	again, _, _ := parseInbound("alertmanager", []byte(body))
	if again[1].Key != b.Key {
		t.Fatal("label key not stable")
	}
	if _, _, err := parseInbound("alertmanager", []byte(`{"title":"x"}`)); err == nil {
		t.Fatal("no alerts accepted")
	}
	if _, _, err := parseInbound("alertmanager", []byte(`nope`)); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestParseGrafana(t *testing.T) {
	body := `{"receiver":"flotila","status":"firing","orgId":1,"title":"[FIRING:1] CPU","state":"alerting",
	"alerts":[{"status":"firing","labels":{"alertname":"CPU","grafana_folder":"infra"},"annotations":{"summary":"cpu high"},
	 "fingerprint":"f00d","dashboardURL":"https://g/d/1","panelURL":"https://g/d/1?viewPanel=2","valueString":"[ var='A' value=97 ]"}]}`
	as, _, err := parseInbound("grafana", []byte(body))
	if err != nil || len(as) != 1 {
		t.Fatal(err)
	}
	if a := as[0]; a.Key != "f00d" || a.URL != "https://g/d/1?viewPanel=2" || !strings.Contains(a.Description, "value=97") {
		t.Fatalf("%+v", a)
	}
}

func TestParseGeneric(t *testing.T) {
	as, _, err := parseInbound("generic", []byte(`{"title":"Queue stuck","severity":"warning","dedup_key":"q1","labels":{"queue":"mail"},"description":"no progress","url":"https://x"}`))
	if err != nil || len(as) != 1 || as[0].Key != "q1" || !as[0].Firing || as[0].Labels["queue"] != "mail" {
		t.Fatalf("%v %+v", err, as)
	}
	as, _, err = parseInbound("generic", []byte(`[{"title":"A","status":"resolved"},{"dedup_key":"k"}]`))
	if err != nil || len(as) != 2 || as[0].Firing || as[0].Key != "title:A" || as[1].Title != "k" {
		t.Fatalf("%v %+v", err, as)
	}
	if as, _, _ := parseInbound("generic", []byte(`{"title":"x","url":"javascript:alert(1)"}`)); as[0].URL != "" {
		t.Fatal("javascript: URL kept")
	}
	for _, bad := range []string{`{"status":"firing"}`, `{"title":"x","status":"open"}`, `[1]`} {
		if _, _, err := parseInbound("generic", []byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestParseInboundLimits(t *testing.T) {
	var list []map[string]any
	for i := range inboundAlertsMax + 7 {
		list = append(list, map[string]any{"title": fmt.Sprint("a", i)})
	}
	b, _ := json.Marshal(list)
	as, dropped, err := parseInbound("generic", b)
	if err != nil || len(as) != inboundAlertsMax || dropped != 7 {
		t.Fatalf("%v %d %d", err, len(as), dropped)
	}
	labels := map[string]string{}
	for i := range 50 {
		labels[fmt.Sprint("k", i)] = strings.Repeat("v", 500)
	}
	b, _ = json.Marshal(map[string]any{"title": strings.Repeat("t", 500), "labels": labels, "description": strings.Repeat("ž", 3000)})
	as, _, _ = parseInbound("generic", b)
	a := as[0]
	if len(a.Labels) != inboundLabelsMax || len(a.Labels["k0"]) > inboundLabelLen+4 || len(a.Title) > 204 || !strings.HasSuffix(a.Description, "…") {
		t.Fatalf("not clipped: %d labels, title %d", len(a.Labels), len(a.Title))
	}
	if !strings.HasPrefix(a.Description, "ž") || strings.ContainsRune(a.Description, '�') {
		t.Fatal("clipped inside a rune")
	}
	if _, _, err := parseInbound("pagerduty", []byte(`{}`)); err == nil {
		t.Fatal("unknown format accepted")
	}
}
