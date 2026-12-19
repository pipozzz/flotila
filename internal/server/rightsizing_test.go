package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// FLOTILA_PROM=127.0.0.1:9090: the queries are also run against a real
// Prometheus (no data needed: it checks they parse).
func TestRightsizeQueriesParse(t *testing.T) {
	addr := os.Getenv("FLOTILA_PROM")
	if addr == "" {
		t.Skip("FLOTILA_PROM not set")
	}
	for k, q := range rightsizeQueries("shop--production--web", 7*24*time.Hour) {
		if _, err := promQuery(context.Background(), addr, q); err != nil {
			t.Errorf("%s: %v\n%s", k, err, q)
		}
	}
}

func TestAppSizes(t *testing.T) {
	// A fake Prometheus: a value per task group for each query kind.
	vals := map[string]map[string]float64{
		"cpu_p95": {"web": 40, "worker": 90},
		"cpu_max": {"web": 200, "worker": 300},
		"mem_p95": {"web": 100, "worker": 240},
		"mem_max": {"web": 120, "worker": 250},
		"hours":   {"web": 168, "worker": 168},
		"oom":     {"worker": 2},
	}
	kind := func(q string) string {
		mem := strings.Contains(q, "memory_usage")
		switch {
		case strings.HasPrefix(q, "quantile_over_time") && mem:
			return "mem_p95"
		case strings.HasPrefix(q, "quantile_over_time"):
			return "cpu_p95"
		case strings.HasPrefix(q, "max_over_time") && mem:
			return "mem_max"
		case strings.HasPrefix(q, "max_over_time"):
			return "cpu_max"
		case strings.HasPrefix(q, "count_over_time"):
			return "hours"
		case strings.Contains(q, "oom_killed"):
			return "oom"
		}
		return "throttled"
	}
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		if !strings.Contains(q, `job="shop--production--web"`) {
			t.Errorf("query without the job: %s", q)
		}
		out := []map[string]any{}
		for g, v := range vals[kind(q)] {
			out = append(out, map[string]any{"metric": map[string]string{"task_group": g}, "value": []any{1.0, strconv.FormatFloat(v, 'f', -1, 64)}})
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": out}})
	}))
	defer prom.Close()
	a := &app.App{ID: "shop--production--web", Services: []app.Service{
		{Name: "web", Count: 2, CPU: 1000, MemoryMB: 1024},
		{Name: "worker", Count: 1, CPU: 500, MemoryMB: 256},
	}}
	s := &Server{}
	sizes, err := s.appSizes(context.Background(), strings.TrimPrefix(prom.URL, "http://"), a, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(sizes) != 2 || sizes[0].Verdict != app.SizeOver || sizes[0].CPU.Suggested != 60 || sizes[0].Memory.Suggested != 160 {
		t.Fatalf("web: %+v", sizes[0])
	}
	if sizes[1].Verdict != app.SizeUnder || sizes[1].OOMKills != 2 || sizes[1].Memory.Suggested != 384 {
		t.Fatalf("worker: %+v", sizes[1])
	}
	sv := savingsOf(sizes)
	// web: (1000-60)*2 CPU, (1024-160)*2 MB; worker: CPU over (500→120), memory under (256→384).
	if sv.CPU != 940*2+380 || sv.MemoryMB != 864*2-128 {
		t.Fatalf("savings %+v", sv)
	}
}
