package main

// A small tracer that sends spans to an OpenTelemetry collector over
// OTLP/HTTP with JSON bodies. flotila sets OTEL_EXPORTER_OTLP_ENDPOINT,
// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES while its tracing
// component runs; without them spans are made (logs still carry their
// trace_id) but not sent. A real app would use the OpenTelemetry SDK; this
// keeps the demo free of dependencies and shows what goes over the wire.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	kindInternal = 1
	kindServer   = 2
	kindClient   = 3
	kindProducer = 4
	kindConsumer = 5
)

type span struct {
	TraceID, SpanID, ParentID string
	Name                      string
	Kind                      int
	Start, End                time.Time
	Attrs                     map[string]any
	Err                       string
	tracer                    *tracer
}

type ctxKey struct{}

func spanFrom(ctx context.Context) *span {
	sp, _ := ctx.Value(ctxKey{}).(*span)
	return sp
}

// Set records an attribute.
func (s *span) Set(k string, v any) {
	if s.Attrs == nil {
		s.Attrs = map[string]any{}
	}
	s.Attrs[k] = v
}

// Fail marks the span as an error.
func (s *span) Fail(err error) {
	if err != nil {
		s.Err = err.Error()
	}
}

// End finishes the span and queues it for export.
func (s *span) Finish() {
	s.End = time.Now()
	s.tracer.add(s)
}

// Traceparent is the W3C header value that continues this trace.
func (s *span) Traceparent() string { return "00-" + s.TraceID + "-" + s.SpanID + "-01" }

type tracer struct {
	endpoint string
	resource []kv
	client   *http.Client

	mu    sync.Mutex
	spans []*span
	kick  chan struct{}
	stop  chan struct{}
	done  chan struct{}
}

func newTracer(cfg config) *tracer {
	t := &tracer{client: &http.Client{Timeout: 5 * time.Second}, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	t.endpoint = os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if base := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); t.endpoint == "" && base != "" {
		t.endpoint = strings.TrimSuffix(base, "/") + "/v1/traces"
	}
	name := env("OTEL_SERVICE_NAME", "hello-"+cfg.Role)
	t.resource = []kv{attr("service.name", name), attr("service.version", cfg.Version), attr("service.instance.id", cfg.Instance)}
	for _, p := range strings.Split(os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		if k, v, ok := strings.Cut(p, "="); ok && k != "" {
			t.resource = append(t.resource, attr(strings.TrimSpace(k), strings.TrimSpace(v)))
		}
	}
	if t.endpoint != "" {
		go t.loop()
		slog.Info("tracing on", "endpoint", t.endpoint, "service", name)
	} else {
		close(t.done)
	}
	return t
}

// Start begins a span, a child of the span in ctx if there is one.
func (t *tracer) Start(ctx context.Context, name string, kind int) (context.Context, *span) {
	sp := &span{Name: name, Kind: kind, Start: time.Now(), SpanID: randHex(8), tracer: t}
	if p := spanFrom(ctx); p != nil {
		sp.TraceID, sp.ParentID = p.TraceID, p.SpanID
	} else {
		sp.TraceID = randHex(16)
	}
	return context.WithValue(ctx, ctxKey{}, sp), sp
}

var traceparentRe = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}$`)

// Continue starts a span under a remote parent given as a traceparent
// header (from an HTTP request or a queued job).
func (t *tracer) Continue(ctx context.Context, traceparent, name string, kind int) (context.Context, *span) {
	ctx, sp := t.Start(ctx, name, kind)
	if m := traceparentRe.FindStringSubmatch(traceparent); m != nil && m[1] != strings.Repeat("0", 32) {
		sp.TraceID, sp.ParentID = m[1], m[2]
	}
	return ctx, sp
}

func (t *tracer) add(s *span) {
	if t.endpoint == "" {
		return
	}
	t.mu.Lock()
	if len(t.spans) < 4096 { // drop rather than grow while the collector is away
		t.spans = append(t.spans, s)
	}
	n := len(t.spans)
	t.mu.Unlock()
	if n >= 256 {
		select {
		case t.kick <- struct{}{}:
		default:
		}
	}
}

func (t *tracer) loop() {
	defer close(t.done)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-t.kick:
		case <-t.stop:
			t.flush()
			return
		}
		t.flush()
	}
}

// Shutdown sends what is left.
func (t *tracer) Shutdown(ctx context.Context) {
	if t.endpoint == "" {
		return
	}
	close(t.stop)
	select {
	case <-t.done:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
}

func (t *tracer) flush() {
	t.mu.Lock()
	batch := t.spans
	t.spans = nil
	t.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	body, _ := json.Marshal(t.payload(batch))
	resp, err := t.client.Post(t.endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		slog.Warn("sending spans", "err", err, "spans", len(batch))
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		slog.Warn("sending spans", "status", resp.Status, "spans", len(batch))
	}
}

// OTLP JSON: ids in hex, 64-bit integers as strings.
type kv struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"`
}

func attr(k string, v any) kv {
	switch v := v.(type) {
	case int:
		return kv{k, map[string]any{"intValue": strconv.Itoa(v)}}
	case int64:
		return kv{k, map[string]any{"intValue": strconv.FormatInt(v, 10)}}
	case bool:
		return kv{k, map[string]any{"boolValue": v}}
	case float64:
		return kv{k, map[string]any{"doubleValue": v}}
	case string:
		return kv{k, map[string]any{"stringValue": v}}
	default:
		b, _ := json.Marshal(v)
		return kv{k, map[string]any{"stringValue": string(b)}}
	}
}

func (t *tracer) payload(batch []*span) map[string]any {
	spans := make([]map[string]any, 0, len(batch))
	for _, s := range batch {
		attrs := make([]kv, 0, len(s.Attrs))
		for k, v := range s.Attrs {
			attrs = append(attrs, attr(k, v))
		}
		m := map[string]any{
			"traceId":           s.TraceID,
			"spanId":            s.SpanID,
			"name":              s.Name,
			"kind":              s.Kind,
			"startTimeUnixNano": strconv.FormatInt(s.Start.UnixNano(), 10),
			"endTimeUnixNano":   strconv.FormatInt(s.End.UnixNano(), 10),
			"attributes":        attrs,
		}
		if s.ParentID != "" {
			m["parentSpanId"] = s.ParentID
		}
		if s.Err != "" {
			m["status"] = map[string]any{"code": 2, "message": s.Err}
		}
		spans = append(spans, m)
	}
	return map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": t.resource},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "flotila-hello"}, "spans": spans}},
	}}}
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
