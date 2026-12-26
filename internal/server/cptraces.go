package server

import (
	"bufio"
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/cptrace"
)

// Traces of the control plane itself (internal/cptrace): while the trace
// collector runs (or FLOTILA_OTEL_ENDPOINT names an OTLP/HTTP endpoint),
// every API request and background loop run is a trace with child spans
// for its Nomad API calls and outbound requests, sampled (FLOTILA_TRACE_SAMPLE,
// default 0.1; errors and slow ones always). The spans carry the resource
// attribute flotila.component=control-plane and no flotila.project: only
// admins read them (traceScope).

// OTelEndpoint (FLOTILA_OTEL_ENDPOINT) is an OTLP/HTTP endpoint for the
// control plane's own spans instead of the node's collector; "off" turns
// them off.
var OTelEndpoint string

// OTelHost (FLOTILA_OTEL_HOST) is the node's Docker bridge address, where
// the collector listens; empty: the container's default gateway.
var OTelHost string

// cpComponent marks the control plane's spans (resource attribute
// flotila.component).
const cpComponent = "control-plane"

const fComponent = `"resource_attr:flotila.component"`

// ControlPlaneTracing exports the control plane's spans and turns them on
// and off as the collector comes and goes (checked every 30 s).
func (s *Server) ControlPlaneTracing(ctx context.Context) {
	t := cptrace.Default
	if v := os.Getenv("FLOTILA_TRACE_SAMPLE"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			t.SetRate(f)
		}
	}
	inst := os.Getenv("NOMAD_ALLOC_ID")
	if len(inst) > 8 {
		inst = inst[:8]
	}
	if inst == "" {
		inst, _ = os.Hostname()
	}
	t.SetResource(map[string]string{"service.name": "flotila", "service.version": Version,
		"service.instance.id": inst, "flotila.component": cpComponent})
	go t.Run(ctx)
	for {
		t.Configure(s.cpTraceEndpoint())
		select {
		case <-ctx.Done():
			t.Configure("")
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (s *Server) cpTraceEndpoint() string {
	switch OTelEndpoint {
	case "off":
		return ""
	case "":
	default:
		return OTelEndpoint
	}
	if !s.tracingOn() {
		return ""
	}
	host := OTelHost
	if net.ParseIP(host) == nil { // unset, or an attribute the node lacks
		host = ""
	}
	if host == "" {
		host = defaultGateway("/proc/net/route")
	}
	if host == "" {
		return ""
	}
	return "http://" + net.JoinHostPort(host, "4318")
}

// defaultGateway reads the default route's gateway from a /proc/net/route
// table (inside the container: the Docker bridge's address).
func defaultGateway(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || fs[1] != "00000000" || len(fs[2]) != 8 {
			continue
		}
		b, err := hex.DecodeString(fs[2])
		if err != nil || (b[0]|b[1]|b[2]|b[3]) == 0 {
			continue
		}
		return net.IPv4(b[3], b[2], b[1], b[0]).String() // little-endian
	}
	return ""
}

// untracedPath: requests never traced (probes, scrapes).
func untracedPath(p string) bool { return p == "/healthz" || p == "/metrics" }

// startRequestTrace begins a request's trace (nil while off).
func startRequestTrace(r *http.Request) (*cptrace.Trace, *http.Request) {
	if !cptrace.Default.Enabled() || untracedPath(r.URL.Path) {
		return nil, r
	}
	tr := cptrace.Default.Start(r.Method, cptrace.KindServer)
	tr.Set("http.request.method", r.Method)
	tr.Set("flotila.user_kind", "anonymous")
	return tr, r.WithContext(cptrace.NewContext(r.Context(), tr))
}

// finishRequestTrace names the trace by the route pattern and sends it.
// The UI's files and unmatched paths are not kept.
func finishRequestTrace(tr *cptrace.Trace, r *http.Request, code int, streamed bool) {
	if tr == nil || r.Pattern == "" || r.Pattern == "GET /" {
		return
	}
	tr.SetName(r.Pattern)
	tr.Set("http.route", r.Pattern)
	tr.Set("http.response.status_code", code)
	if streamed {
		tr.Streaming()
	}
	// An admin's failed request is kept: the UI links its trace.
	if tr.Trusted() && code >= 400 {
		tr.Keep()
	}
	msg := ""
	if code >= 500 {
		msg = "HTTP " + strconv.Itoa(code)
	}
	tr.Finish(code >= 500, msg)
}

// userKinds are the kinds of caller a request span names (identity.Via's
// first word); never who.
var userKinds = map[string]bool{"session": true, "token": true, "root": true, "open": true, "ci": true, "hook": true,
	"pipeline": true, "rotation": true, "scheduled": true, "git": true, "notify": true, "calendar": true}

func userKind(via string) string {
	k := via
	if i := strings.IndexAny(k, "+:/ "); i >= 0 {
		k = k[:i]
	}
	if userKinds[k] {
		return k
	}
	return "other"
}

// cpTraceAdmin: the identity may read the control plane's traces and
// continue its own (admin everywhere, not a token limited to projects).
func cpTraceAdmin(id identity) bool {
	return id.baseAll && id.global() == auth.Admin
}

// noteTraceIdentity records the caller's kind on the request's trace; an
// admin's traceparent is continued and the trace ID returned in
// X-Flotila-Trace.
func noteTraceIdentity(w http.ResponseWriter, r *http.Request, id identity) {
	tr := cptrace.FromContext(r.Context())
	if tr == nil || r.Context().Value(internalCtx{}) != nil {
		return // in-process calls (s.internal) leave the caller's trace alone
	}
	if id.Via != "" {
		tr.Set("flotila.user_kind", userKind(id.Via))
	}
	if cpTraceAdmin(id) {
		tr.Trust(r.Header.Get("traceparent"))
		w.Header().Set("X-Flotila-Trace", tr.ID())
	}
}

// startLoopTrace begins a background loop run's trace, bound to this
// goroutine; the returned function ends it.
func startLoopTrace(name string) func(failed bool) {
	tr := cptrace.Default.Start("loop "+name, cptrace.KindInternal)
	if tr == nil {
		return func(bool) {}
	}
	tr.Set("flotila.loop", name)
	unbind := cptrace.Default.Bind(tr)
	return func(failed bool) {
		unbind()
		msg := ""
		if failed {
			msg = "the run logged an error"
		}
		tr.Finish(failed, msg)
	}
}

// noteLeaseTrace records a lease taken or missed on the loop run's trace.
func noteLeaseTrace(path string, held bool) {
	tr := cptrace.Default.Current(context.TODO())
	if tr == nil {
		return
	}
	tr.SetOnce("flotila.lease", leaseName(path))
	if held {
		tr.Add("flotila.leases_held", 1)
	} else {
		tr.Add("flotila.leases_missed", 1)
	}
}

// cpTraceStatus is the control plane's tracing for GET /api/traces/status
// (admins).
func cpTraceStatus() cptrace.Stats {
	st := cptrace.Default.Stats()
	st.Endpoint = "" // a host of the cluster: not needed in the UI
	return st
}
