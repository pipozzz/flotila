package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestHistoryWindow(t *testing.T) {
	for q, want := range map[string][2]time.Duration{
		"":    {15 * time.Second, time.Minute},
		"6h":  {90 * time.Second, 90 * time.Second},
		"15d": {90 * time.Minute, 90 * time.Minute},
	} {
		r := httptest.NewRequest("GET", "/x?range="+q, nil)
		_, _, step, win, ok := historyWindow(r)
		if !ok || step != want[0] || win != want[1] {
			t.Errorf("range %q: step %s win %s ok %v", q, step, win, ok)
		}
	}
	if _, _, _, _, ok := historyWindow(httptest.NewRequest("GET", "/x?range=1y", nil)); ok {
		t.Error("1y accepted")
	}
}

func TestEdgeCharts(t *testing.T) {
	a := &app.App{ID: "p--e--shop", Services: []app.Service{
		{Name: "web", Domains: []string{"Shop.example.com", "www.shop.example.com"}},
		{Name: "worker"},
	}}
	cs := edgeCharts(a, time.Minute)
	if len(cs) != 5 || len(cs[0].queries) != 1 || cs[0].queries[0].name != "web" {
		t.Fatalf("charts %+v", cs)
	}
	if q := cs[0].queries[0].promQL; !strings.Contains(q, `host=~"shop\\.example\\.com|www\\.shop\\.example\\.com"`) || !strings.Contains(q, "[60s]") {
		t.Fatalf("query %s", q)
	}
	if edgeCharts(&app.App{Services: []app.Service{{Name: "worker"}}}, time.Minute) != nil {
		t.Fatal("charts without domains")
	}
}

// The cluster charts against a fake Prometheus: series named by host, NaN
// points dropped, a failing query marks only its chart.
func TestClusterHistory(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		switch {
		case strings.Contains(q, "disk"):
			json.NewEncoder(w).Encode(map[string]any{"status": "error", "error": "bad query"})
		case strings.Contains(q, "host_cpu"):
			w.Write([]byte(`{"status":"success","data":{"result":[
				{"metric":{"host":"n2"},"values":[[100,"5"],[115,"NaN"],[130,"7.5"]]},
				{"metric":{"host":"n1"},"values":[[100,"1"]]}]}}`))
		default:
			w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
		}
	}))
	defer prom.Close()
	PrometheusAddr = strings.TrimPrefix(prom.URL, "http://")
	defer func() { PrometheusAddr = "" }()

	rec := httptest.NewRecorder()
	(&Server{}).clusterHistory(rec, httptest.NewRequest("GET", "/api/cluster/metrics?range=24h", nil))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var h history
	json.NewDecoder(rec.Body).Decode(&h)
	if h.Step != 360 || h.End-h.Start != 86400 || len(h.Charts) != 5 {
		t.Fatalf("history %+v", h)
	}
	cpu := h.Charts[0]
	if cpu.Key != "node_cpu" || len(cpu.Series) != 2 || cpu.Series[0].Name != "n1" || len(cpu.Series[1].Points) != 2 || cpu.Series[1].Points[1][1] != 7.5 {
		t.Fatalf("cpu %+v", cpu)
	}
	if h.Charts[2].Error == "" || h.Charts[1].Error != "" {
		t.Fatalf("errors %q %q", h.Charts[1].Error, h.Charts[2].Error)
	}
	if len(queries) != 7 {
		t.Fatalf("%d queries", len(queries))
	}

	rec = httptest.NewRecorder()
	(&Server{}).clusterHistory(rec, httptest.NewRequest("GET", "/api/cluster/metrics?range=2h", nil))
	if rec.Code != 422 {
		t.Fatalf("range 2h: %d", rec.Code)
	}
}
