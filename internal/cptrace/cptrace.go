// Package cptrace traces the control plane itself: one trace per API
// request and per background loop run, with child spans for its Nomad API
// calls and outbound HTTP requests, sent as OTLP/HTTP JSON (written by
// hand, like the demo app's) to the node's trace collector.
//
// Cost when off: Start returns nil after one atomic load, every method is
// nil-safe, and the transports check the same flag. When on, a trace is
// kept in memory until its root ends, then sampled (a share of the runs;
// failures and slow ones always) and handed to a bounded queue: a full
// queue drops it, so a request never waits for the export. One goroutine
// (Run) batches the queue and posts it.
//
// What goes into a span is chosen here and by the callers in the server:
// route patterns, method, status and the kind of caller, Nomad paths as
// templates and outbound hosts; never identities, bodies, query strings,
// header values or error texts (an error can quote a URL).
package cptrace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Span kinds (OTLP's numbers).
const (
	KindInternal = 1
	KindServer   = 2
	KindClient   = 3
)

// Slow: a root at least this long is always kept.
const Slow = time.Second

// MaxChildren caps the child spans one trace keeps.
const MaxChildren = 200

// Tracer holds the switch, the sampling rate, the queue and the exporter.
type Tracer struct {
	on       atomic.Bool
	endpoint atomic.Pointer[string]
	rate     atomic.Uint64 // math.Float64bits
	queue    chan *Trace
	exported atomic.Int64
	dropped  atomic.Int64
	failed   atomic.Int64
	client   *http.Client
	gids     sync.Map // goroutine ID -> *Trace (Bind)
	bound    atomic.Int64
	resMu    sync.Mutex
	resource []kv
	lastLog  atomic.Int64
	// FlushEvery: how often Run sends what it has (tests shorten it).
	FlushEvery time.Duration
}

// Default is the control plane's tracer.
var Default = New()

// New makes a tracer, off, with a 10 % sampling rate.
func New() *Tracer {
	t := &Tracer{
		queue: make(chan *Trace, 512),
		// Its own transport: the exporter's requests are never traced and
		// never go through a proxy from the environment.
		client:     &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConns: 2, IdleConnTimeout: time.Minute}},
		FlushEvery: 5 * time.Second,
	}
	t.SetRate(0.1)
	return t
}

// Configure turns tracing on with an OTLP/HTTP endpoint ("http://host:4318"),
// or off with "".
func (t *Tracer) Configure(endpoint string) {
	endpoint = strings.TrimRight(endpoint, "/")
	t.endpoint.Store(&endpoint)
	t.on.Store(endpoint != "")
}

// Enabled reports whether new traces are recorded.
func (t *Tracer) Enabled() bool { return t.on.Load() }

// Endpoint is the configured endpoint ("" = off).
func (t *Tracer) Endpoint() string {
	if p := t.endpoint.Load(); p != nil {
		return *p
	}
	return ""
}

// SetRate sets the share of ordinary traces kept, 0 to 1.
func (t *Tracer) SetRate(r float64) {
	if math.IsNaN(r) || r < 0 {
		r = 0
	}
	t.rate.Store(math.Float64bits(min(r, 1)))
}

// Rate is the sampling rate.
func (t *Tracer) Rate() float64 { return math.Float64frombits(t.rate.Load()) }

// SetResource sets the resource attributes of every span (service name,
// version, instance).
func (t *Tracer) SetResource(attrs map[string]string) {
	kvs := make([]kv, 0, len(attrs))
	for k, v := range attrs {
		kvs = append(kvs, kv{k, v})
	}
	t.resMu.Lock()
	t.resource = kvs
	t.resMu.Unlock()
}

// Stats is what the tracer did since the start.
type Stats struct {
	Enabled  bool    `json:"enabled"`
	Endpoint string  `json:"endpoint,omitempty"`
	Rate     float64 `json:"sample_rate"`
	Exported int64   `json:"exported"` // traces sent
	Dropped  int64   `json:"dropped"`  // traces lost to a full queue or a failed send
}

func (t *Tracer) Stats() Stats {
	return Stats{Enabled: t.Enabled(), Endpoint: t.Endpoint(), Rate: t.Rate(), Exported: t.exported.Load(), Dropped: t.dropped.Load() + t.failed.Load()}
}

// ---------- traces and spans ----------

type kv struct {
	k string
	v any
}

type span struct {
	id, parent [8]byte
	name       string
	kind       int
	start, end time.Time
	attrs      []kv
	failed     bool
	msg        string
}

func (s *span) set(k string, v any) {
	for i := range s.attrs {
		if s.attrs[i].k == k {
			s.attrs[i].v = v
			return
		}
	}
	s.attrs = append(s.attrs, kv{k, v})
}

// Trace is one root span (a request or a loop run) and its children.
type Trace struct {
	tr        *Tracer
	mu        sync.Mutex
	id        [16]byte
	remote    [8]byte // the caller's span (Adopt)
	root      span
	children  []span
	lost      int
	keep      bool
	trusted   bool
	streaming bool
	done      bool
}

// Start begins a trace (nil while tracing is off).
func (t *Tracer) Start(name string, kind int) *Trace {
	if t == nil || !t.on.Load() {
		return nil
	}
	tr := &Trace{tr: t, root: span{name: name, kind: kind, start: time.Now()}}
	_, _ = rand.Read(tr.id[:])
	_, _ = rand.Read(tr.root.id[:])
	return tr
}

// ID is the trace ID in hex ("" for nil).
func (tr *Trace) ID() string {
	if tr == nil {
		return ""
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return hex.EncodeToString(tr.id[:])
}

// SetName renames the root span.
func (tr *Trace) SetName(name string) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.root.name = name
	tr.mu.Unlock()
}

// Set sets an attribute of the root span (string, int, int64, bool).
func (tr *Trace) Set(k string, v any) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.root.set(k, v)
	tr.mu.Unlock()
}

// SetOnce sets an attribute of the root span unless it is set.
func (tr *Trace) SetOnce(k string, v any) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, a := range tr.root.attrs {
		if a.k == k {
			return
		}
	}
	tr.root.attrs = append(tr.root.attrs, kv{k, v})
}

// Add adds n to an int attribute of the root span.
func (tr *Trace) Add(k string, n int) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for i, a := range tr.root.attrs {
		if a.k == k {
			v, _ := a.v.(int)
			tr.root.attrs[i].v = v + n
			return
		}
	}
	tr.root.attrs = append(tr.root.attrs, kv{k, n})
}

// Trust marks the caller as trusted (an admin): its traceparent, when
// valid, is continued (Adopt).
func (tr *Trace) Trust(traceparent string) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.trusted = true
	tr.mu.Unlock()
	if traceparent != "" {
		tr.Adopt(traceparent)
	}
}

// Trusted reports whether Trust was called.
func (tr *Trace) Trusted() bool {
	if tr == nil {
		return false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.trusted
}

// Keep makes the trace kept whatever the sampling says.
func (tr *Trace) Keep() {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.keep = true
	tr.mu.Unlock()
}

// Streaming marks a root whose length is not its latency (a websocket, a
// streamed response): it is not kept for being slow.
func (tr *Trace) Streaming() {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.streaming = true
	tr.mu.Unlock()
}

// Adopt continues the caller's trace from a W3C traceparent header: the
// trace takes its trace ID and parent span, and a sampled flag keeps it.
// Only for trusted callers. It reports whether the header was valid.
func (tr *Trace) Adopt(traceparent string) bool {
	if tr == nil {
		return false
	}
	tid, pid, sampled, ok := ParseTraceparent(traceparent)
	if !ok {
		return false
	}
	tr.mu.Lock()
	tr.id, tr.remote = tid, pid
	tr.root.parent = pid
	if sampled {
		tr.keep = true
	}
	tr.mu.Unlock()
	return true
}

// ParseTraceparent reads "00-<32 hex>-<16 hex>-<2 hex>" (version 00; IDs
// of all zeros refused).
func ParseTraceparent(h string) (tid [16]byte, pid [8]byte, sampled, ok bool) {
	h = strings.TrimSpace(h)
	if len(h) != 55 || h[2] != '-' || h[35] != '-' || h[52] != '-' || h[:2] != "00" {
		return tid, pid, false, false
	}
	for _, c := range h {
		if c != '-' && !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return tid, pid, false, false
		}
	}
	if _, err := hex.Decode(tid[:], []byte(h[3:35])); err != nil {
		return tid, pid, false, false
	}
	if _, err := hex.Decode(pid[:], []byte(h[36:52])); err != nil {
		return tid, pid, false, false
	}
	if tid == [16]byte{} || pid == [8]byte{} {
		return tid, pid, false, false
	}
	flags, err := strconv.ParseUint(h[53:], 16, 8)
	if err != nil {
		return tid, pid, false, false
	}
	return tid, pid, flags&1 == 1, true
}

// Finish ends the root span: failed marks it as an error (status
// message msg, a fixed text), then the trace is sampled and queued.
func (tr *Trace) Finish(failed bool, msg string) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	if tr.done {
		tr.mu.Unlock()
		return
	}
	tr.done = true
	tr.root.end = time.Now()
	tr.root.failed, tr.root.msg = failed, msg
	if tr.lost > 0 {
		tr.root.set("flotila.spans_dropped", tr.lost)
	}
	keep := tr.keep || failed || (!tr.streaming && tr.root.end.Sub(tr.root.start) >= Slow)
	tr.mu.Unlock()
	if !keep && mrand.Float64() >= tr.tr.Rate() {
		return
	}
	select {
	case tr.tr.queue <- tr:
	default:
		tr.tr.dropped.Add(1)
	}
}

// Child is a span under a trace's root, ended by End.
type Child struct {
	tr *Trace
	s  span
}

// Child starts a child span (nil for a nil trace).
func (tr *Trace) Child(name string, kind int) *Child {
	if tr == nil {
		return nil
	}
	c := &Child{tr: tr, s: span{name: name, kind: kind, start: time.Now(), parent: tr.root.id}}
	_, _ = rand.Read(c.s.id[:])
	return c
}

// Set sets an attribute of the child span.
func (c *Child) Set(k string, v any) {
	if c != nil {
		c.s.set(k, v)
	}
}

// End ends the child span and adds it to its trace (dropped once the
// root has ended or the trace has MaxChildren).
func (c *Child) End(failed bool, msg string) {
	if c == nil {
		return
	}
	c.s.end, c.s.failed, c.s.msg = time.Now(), failed, msg
	tr := c.tr
	tr.mu.Lock()
	switch {
	case tr.done:
	case len(tr.children) >= MaxChildren:
		tr.lost++
	default:
		tr.children = append(tr.children, c.s)
	}
	tr.mu.Unlock()
}

// ---------- where the current trace is ----------

type ctxKey struct{}

// NewContext puts the trace into the context.
func NewContext(ctx context.Context, tr *Trace) context.Context {
	if tr == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, tr)
}

// FromContext is the context's trace (nil without one).
func FromContext(ctx context.Context) *Trace {
	if ctx == nil {
		return nil
	}
	tr, _ := ctx.Value(ctxKey{}).(*Trace)
	return tr
}

// Bind makes tr the current trace of this goroutine until the returned
// function runs. Most of the control plane's Nomad calls carry no
// context, so the transports find the request or loop run they belong to
// through the goroutine that makes them (calls from goroutines a handler
// starts are not traced).
func (t *Tracer) Bind(tr *Trace) func() {
	if tr == nil {
		return func() {}
	}
	id := goid()
	t.gids.Store(id, tr)
	t.bound.Add(1)
	return func() {
		t.gids.Delete(id)
		t.bound.Add(-1)
	}
}

// Current is the trace a call belongs to: the context's, else the one
// bound to this goroutine (nil while off or without one).
func (t *Tracer) Current(ctx context.Context) *Trace {
	if !t.on.Load() {
		return nil
	}
	if tr := FromContext(ctx); tr != nil {
		return tr
	}
	if t.bound.Load() == 0 {
		return nil
	}
	if v, ok := t.gids.Load(goid()); ok {
		return v.(*Trace)
	}
	return nil
}

// goid reads this goroutine's ID from the first line of its stack
// ("goroutine 42 [running]:").
func goid() uint64 {
	var buf [64]byte
	b := buf[:runtime.Stack(buf[:], false)]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + uint64(c-'0')
	}
	return n
}

// ---------- export ----------

// Run sends the queued traces until ctx ends: every FlushEvery, or as soon
// as 64 are waiting. A failed send drops the batch.
func (t *Tracer) Run(ctx context.Context) {
	tick := time.NewTicker(t.FlushEvery)
	defer tick.Stop()
	var batch []*Trace
	flush := func() {
		if len(batch) > 0 {
			t.send(ctx, batch)
			batch = nil
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case tr := <-t.queue:
			batch = append(batch, tr)
			if len(batch) >= 64 {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func (t *Tracer) send(ctx context.Context, batch []*Trace) {
	ep := t.Endpoint()
	if ep == "" {
		t.dropped.Add(int64(len(batch)))
		return
	}
	body, err := json.Marshal(t.payload(batch))
	if err != nil {
		t.failed.Add(int64(len(batch)))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", ep+"/v1/traces", bytes.NewReader(body))
	if err != nil {
		t.failed.Add(int64(len(batch)))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			err = &statusError{resp.StatusCode}
		}
	}
	if err != nil {
		t.failed.Add(int64(len(batch)))
		// At most one line a minute.
		if now := time.Now().Unix(); now-t.lastLog.Load() >= 60 {
			t.lastLog.Store(now)
			slog.Warn("cptrace: sending spans failed", "endpoint", ep, "err", err)
		}
		return
	}
	t.exported.Add(int64(len(batch)))
}

type statusError struct{ code int }

func (e *statusError) Error() string { return "HTTP " + strconv.Itoa(e.code) }

func attrJSON(kvs []kv) []map[string]any {
	out := make([]map[string]any, 0, len(kvs))
	for _, a := range kvs {
		var v map[string]any
		switch x := a.v.(type) {
		case int:
			v = map[string]any{"intValue": strconv.Itoa(x)}
		case int64:
			v = map[string]any{"intValue": strconv.FormatInt(x, 10)}
		case bool:
			v = map[string]any{"boolValue": x}
		case float64:
			v = map[string]any{"doubleValue": x}
		case string:
			v = map[string]any{"stringValue": x}
		default:
			continue
		}
		out = append(out, map[string]any{"key": a.k, "value": v})
	}
	return out
}

func spanJSON(tid string, s span) map[string]any {
	m := map[string]any{
		"traceId":           tid,
		"spanId":            hex.EncodeToString(s.id[:]),
		"name":              s.name,
		"kind":              s.kind,
		"startTimeUnixNano": strconv.FormatInt(s.start.UnixNano(), 10),
		"endTimeUnixNano":   strconv.FormatInt(s.end.UnixNano(), 10),
		"attributes":        attrJSON(s.attrs),
	}
	if s.parent != ([8]byte{}) {
		m["parentSpanId"] = hex.EncodeToString(s.parent[:])
	}
	if s.failed {
		m["status"] = map[string]any{"code": 2, "message": s.msg}
	}
	return m
}

func (t *Tracer) payload(batch []*Trace) map[string]any {
	var spans []map[string]any
	for _, tr := range batch {
		tr.mu.Lock()
		tid := hex.EncodeToString(tr.id[:])
		spans = append(spans, spanJSON(tid, tr.root))
		for _, c := range tr.children {
			spans = append(spans, spanJSON(tid, c))
		}
		tr.mu.Unlock()
	}
	t.resMu.Lock()
	res := attrJSON(t.resource)
	t.resMu.Unlock()
	return map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": res},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "flotila"}, "spans": spans}},
	}}}
}
