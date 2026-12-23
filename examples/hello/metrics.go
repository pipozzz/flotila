package main

// Prometheus metrics in the text format, without a client library. A
// service's `metrics` setting in flotila scrapes /metrics, and the app's
// Metrics tab charts these names.

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
)

type metrics struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> labels -> value
	gauges   map[string]map[string]float64
	hists    map[string]map[string]*hist
	help     map[string]string
}

type hist struct {
	counts []uint64 // per bucket, cumulative when written
	sum    float64
	n      uint64
}

// Request latency buckets in seconds.
var buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

func newMetrics() *metrics {
	return &metrics{
		counters: map[string]map[string]float64{},
		gauges:   map[string]map[string]float64{},
		hists:    map[string]map[string]*hist{},
		help:     map[string]string{},
	}
}

// labels formats label pairs ("route", "/") as {route="/"}.
func labels(kv ...string) string {
	if len(kv) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(kv[i+1])
		fmt.Fprintf(&b, `%s="%s"`, kv[i], v)
	}
	b.WriteByte('}')
	return b.String()
}

func (m *metrics) Help(name, text string) {
	m.mu.Lock()
	m.help[name] = text
	m.mu.Unlock()
}

func (m *metrics) Add(name string, v float64, kv ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][labels(kv...)] += v
}

func (m *metrics) Set(name string, v float64, kv ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gauges[name] == nil {
		m.gauges[name] = map[string]float64{}
	}
	m.gauges[name][labels(kv...)] = v
}

func (m *metrics) Observe(name string, v float64, kv ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hists[name] == nil {
		m.hists[name] = map[string]*hist{}
	}
	l := labels(kv...)
	h := m.hists[name][l]
	if h == nil {
		h = &hist{counts: make([]uint64, len(buckets))}
		m.hists[name][l] = h
	}
	for i, b := range buckets {
		if v <= b {
			h.counts[i]++
			break
		}
	}
	h.sum += v
	h.n++
}

func (m *metrics) Render(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	header := func(name, typ string) {
		if h := m.help[name]; h != "" {
			fmt.Fprintf(w, "# HELP %s %s\n", name, h)
		}
		fmt.Fprintf(w, "# TYPE %s %s\n", name, typ)
	}
	for _, name := range sortedKeys(m.counters) {
		header(name, "counter")
		for _, l := range sortedKeys(m.counters[name]) {
			fmt.Fprintf(w, "%s%s %s\n", name, l, num(m.counters[name][l]))
		}
	}
	for _, name := range sortedKeys(m.gauges) {
		header(name, "gauge")
		for _, l := range sortedKeys(m.gauges[name]) {
			fmt.Fprintf(w, "%s%s %s\n", name, l, num(m.gauges[name][l]))
		}
	}
	for _, name := range sortedKeys(m.hists) {
		header(name, "histogram")
		for _, l := range sortedKeys(m.hists[name]) {
			h := m.hists[name][l]
			inner := strings.TrimSuffix(strings.TrimPrefix(l, "{"), "}")
			if inner != "" {
				inner += ","
			}
			var cum uint64
			for i, b := range buckets {
				cum += h.counts[i]
				fmt.Fprintf(w, "%s_bucket{%sle=\"%s\"} %d\n", name, inner, num(b), cum)
			}
			fmt.Fprintf(w, "%s_bucket{%sle=\"+Inf\"} %d\n", name, inner, h.n)
			fmt.Fprintf(w, "%s_sum%s %s\n", name, l, num(h.sum))
			fmt.Fprintf(w, "%s_count%s %d\n", name, l, h.n)
		}
	}
}

func (m *metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		m.Render(w)
	})
}

func num(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%g", v)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
