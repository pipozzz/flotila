// Package metrics is a small Prometheus registry: counters, gauges and
// histograms with fixed buckets, with labels, written in the Prometheus
// text exposition format (version 0.0.4). It covers what the control plane
// exports about itself, without a client library.
package metrics

import (
	"bufio"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// ContentType is the media type of WriteText's output.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Registry holds metric families in the order they were made.
type Registry struct {
	mu       sync.Mutex
	families []collector
}

type collector interface {
	write(w *bufio.Writer)
}

// NewRegistry makes an empty registry.
func NewRegistry() *Registry { return &Registry{} }

func (r *Registry) add(c collector) {
	r.mu.Lock()
	r.families = append(r.families, c)
	r.mu.Unlock()
}

// WriteText writes every family in the text format.
func (r *Registry) WriteText(w io.Writer) error {
	r.mu.Lock()
	fs := slices.Clone(r.families)
	r.mu.Unlock()
	bw := bufio.NewWriter(w)
	for _, f := range fs {
		f.write(bw)
	}
	return bw.Flush()
}

// vec is the series of one family by their label values.
type vec[T any] struct {
	name, help, typ string
	labels          []string
	mu              sync.Mutex
	series          map[string]*entry[T]
	mk              func() *T
}

type entry[T any] struct {
	values []string
	v      *T
}

func newVec[T any](name, help, typ string, labels []string, mk func() *T) *vec[T] {
	return &vec[T]{name: name, help: help, typ: typ, labels: labels, series: map[string]*entry[T]{}, mk: mk}
}

// get returns the series of the label values, made on first use. Missing
// values are empty, extra ones dropped.
func (v *vec[T]) get(values []string) *T {
	vals := make([]string, len(v.labels))
	copy(vals, values)
	key := strings.Join(vals, "\xff")
	v.mu.Lock()
	defer v.mu.Unlock()
	e, ok := v.series[key]
	if !ok {
		e = &entry[T]{values: vals, v: v.mk()}
		v.series[key] = e
	}
	return e.v
}

// sorted is a snapshot of the series by label values.
func (v *vec[T]) sorted() []*entry[T] {
	v.mu.Lock()
	out := make([]*entry[T], 0, len(v.series))
	for _, e := range v.series {
		out = append(out, e)
	}
	v.mu.Unlock()
	slices.SortFunc(out, func(a, b *entry[T]) int { return slices.Compare(a.values, b.values) })
	return out
}

func (v *vec[T]) header(w *bufio.Writer) {
	w.WriteString("# HELP " + v.name + " " + escapeHelp(v.help) + "\n")
	w.WriteString("# TYPE " + v.name + " " + v.typ + "\n")
}

// value is a float64 updated atomically enough for metrics (a mutex).
type value struct {
	mu sync.Mutex
	v  float64
}

func (x *value) add(d float64) { x.mu.Lock(); x.v += d; x.mu.Unlock() }
func (x *value) set(d float64) { x.mu.Lock(); x.v = d; x.mu.Unlock() }
func (x *value) get() float64  { x.mu.Lock(); defer x.mu.Unlock(); return x.v }

// CounterVec is a counter per label values.
type CounterVec struct{ v *vec[value] }

// Counter makes a counter family.
func (r *Registry) Counter(name, help string, labels ...string) *CounterVec {
	c := &CounterVec{newVec(name, help, "counter", labels, func() *value { return &value{} })}
	r.add(c)
	return c
}

// Inc adds one to the series of the label values.
func (c *CounterVec) Inc(values ...string) { c.Add(1, values...) }

// Add adds d (negative values are ignored: counters only go up).
func (c *CounterVec) Add(d float64, values ...string) {
	if d < 0 {
		return
	}
	c.v.get(values).add(d)
}

// Get is the value of the series of the label values (0 when none).
func (c *CounterVec) Get(values ...string) float64 { return c.v.get(values).get() }

// Each calls f with each series' label values and value, sorted.
func (c *CounterVec) Each(f func(values []string, v float64)) {
	for _, e := range c.v.sorted() {
		f(e.values, e.v.get())
	}
}

func (c *CounterVec) write(w *bufio.Writer) {
	es := c.v.sorted()
	if len(es) == 0 {
		return
	}
	c.v.header(w)
	for _, e := range es {
		sample(w, c.v.name, c.v.labels, e.values, "", "", e.v.get())
	}
}

// GaugeVec is a gauge per label values.
type GaugeVec struct{ v *vec[value] }

// Gauge makes a gauge family.
func (r *Registry) Gauge(name, help string, labels ...string) *GaugeVec {
	g := &GaugeVec{newVec(name, help, "gauge", labels, func() *value { return &value{} })}
	r.add(g)
	return g
}

// Set sets the series of the label values.
func (g *GaugeVec) Set(v float64, values ...string) { g.v.get(values).set(v) }

// Add adds d to the series of the label values.
func (g *GaugeVec) Add(d float64, values ...string) { g.v.get(values).add(d) }

// Get is the value of the series of the label values (0 when none).
func (g *GaugeVec) Get(values ...string) float64 { return g.v.get(values).get() }

// Delete removes the series of the label values (it is no longer
// written).
func (g *GaugeVec) Delete(values ...string) {
	vals := make([]string, len(g.v.labels))
	copy(vals, values)
	g.v.mu.Lock()
	delete(g.v.series, strings.Join(vals, "\xff"))
	g.v.mu.Unlock()
}

// Each calls f with each series' label values and value, sorted.
func (g *GaugeVec) Each(f func(values []string, v float64)) {
	for _, e := range g.v.sorted() {
		f(e.values, e.v.get())
	}
}

func (g *GaugeVec) write(w *bufio.Writer) {
	es := g.v.sorted()
	if len(es) == 0 {
		return
	}
	g.v.header(w)
	for _, e := range es {
		sample(w, g.v.name, g.v.labels, e.values, "", "", e.v.get())
	}
}

// gaugeFunc is a gauge read when written.
type gaugeFunc struct {
	name, help string
	f          func() float64
}

// GaugeFunc makes a gauge without labels whose value f gives at each
// scrape.
func (r *Registry) GaugeFunc(name, help string, f func() float64) {
	r.add(&gaugeFunc{name, help, f})
}

func (g *gaugeFunc) write(w *bufio.Writer) {
	w.WriteString("# HELP " + g.name + " " + escapeHelp(g.help) + "\n")
	w.WriteString("# TYPE " + g.name + " gauge\n")
	sample(w, g.name, nil, nil, "", "", g.f())
}

// histogram is one series: counts per bucket (not cumulative), sum, count.
type histogram struct {
	mu     sync.Mutex
	counts []uint64
	sum    float64
	count  uint64
}

// HistogramVec is a histogram with fixed upper bounds per label values.
type HistogramVec struct {
	v       *vec[histogram]
	buckets []float64
}

// DefBuckets are request latencies in seconds, 5 ms to 30 s.
var DefBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30}

// Histogram makes a histogram family with the upper bounds buckets
// (sorted; +Inf is implied).
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	bs := slices.Clone(buckets)
	slices.Sort(bs)
	h := &HistogramVec{buckets: bs}
	h.v = newVec(name, help, "histogram", labels, func() *histogram { return &histogram{counts: make([]uint64, len(bs))} })
	r.add(h)
	return h
}

// Observe records v in the series of the label values.
func (h *HistogramVec) Observe(v float64, values ...string) {
	x := h.v.get(values)
	i, _ := slices.BinarySearch(h.buckets, v) // first bound >= v
	x.mu.Lock()
	if i < len(x.counts) {
		x.counts[i]++
	}
	x.sum += v
	x.count++
	x.mu.Unlock()
}

// Each calls f with each series' label values, count and sum, sorted.
func (h *HistogramVec) Each(f func(values []string, count uint64, sum float64)) {
	for _, e := range h.v.sorted() {
		e.v.mu.Lock()
		c, s := e.v.count, e.v.sum
		e.v.mu.Unlock()
		f(e.values, c, s)
	}
}

func (h *HistogramVec) write(w *bufio.Writer) {
	es := h.v.sorted()
	if len(es) == 0 {
		return
	}
	h.v.header(w)
	for _, e := range es {
		e.v.mu.Lock()
		counts, sum, count := slices.Clone(e.v.counts), e.v.sum, e.v.count
		e.v.mu.Unlock()
		var cum uint64
		for i, b := range h.buckets {
			cum += counts[i]
			sample(w, h.v.name+"_bucket", h.v.labels, e.values, "le", formatFloat(b), float64(cum))
		}
		sample(w, h.v.name+"_bucket", h.v.labels, e.values, "le", "+Inf", float64(count))
		sample(w, h.v.name+"_sum", h.v.labels, e.values, "", "", sum)
		sample(w, h.v.name+"_count", h.v.labels, e.values, "", "", float64(count))
	}
}

// sample writes one line: name{labels[,extra]} value.
func sample(w *bufio.Writer, name string, labels, values []string, extraName, extraValue string, v float64) {
	w.WriteString(name)
	n := 0
	for i, l := range labels {
		if n == 0 {
			w.WriteByte('{')
		} else {
			w.WriteByte(',')
		}
		w.WriteString(l + `="` + EscapeLabel(values[i]) + `"`)
		n++
	}
	if extraName != "" {
		if n == 0 {
			w.WriteByte('{')
		} else {
			w.WriteByte(',')
		}
		w.WriteString(extraName + `="` + EscapeLabel(extraValue) + `"`)
		n++
	}
	if n > 0 {
		w.WriteByte('}')
	}
	w.WriteByte(' ')
	w.WriteString(formatFloat(v))
	w.WriteByte('\n')
}

// EscapeLabel escapes a label value: backslash, double quote and newline.
func EscapeLabel(s string) string {
	if !strings.ContainsAny(s, "\\\"\n") {
		return s
	}
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

// escapeHelp escapes a HELP text: backslash and newline.
func escapeHelp(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(s)
}

func formatFloat(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}
