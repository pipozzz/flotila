package main

import (
	"context"
	"log/slog"
	"os"
)

// setupLogging writes JSON lines to stdout. flotila's central logs keep
// the fields, and a line with trace_id links to its trace.
func setupLogging(cfg config) {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(traceHandler{h}).With("role", cfg.Role, "version", cfg.Version, "instance", cfg.Instance))
}

// traceHandler adds the trace_id and span_id of the span in the context.
type traceHandler struct{ slog.Handler }

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sp := spanFrom(ctx); sp != nil {
		r.AddAttrs(slog.String("trace_id", sp.TraceID), slog.String("span_id", sp.SpanID))
	}
	return h.Handler.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return traceHandler{h.Handler.WithAttrs(a)}
}

func (h traceHandler) WithGroup(n string) slog.Handler { return traceHandler{h.Handler.WithGroup(n)} }
