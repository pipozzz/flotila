package server

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pipozzz/flotila/internal/cptrace"
	"github.com/pipozzz/flotila/internal/metrics"
	"github.com/pipozzz/flotila/internal/store"
)

// The control plane's own metrics (GET /metrics, Prometheus text format):
// HTTP requests by route pattern, the background loops, leases, events,
// webhook deliveries, logged warnings, schema and read-only mode. Every
// number is this replica's: Prometheus scrapes each replica and sums.

// cp holds this process's metrics (one control plane per process).
var cp = newCPMetrics()

type cpMetrics struct {
	reg         *metrics.Registry
	started     time.Time
	reqs        *metrics.CounterVec   // pattern, code
	reqSeconds  *metrics.HistogramVec // pattern
	inFlight    *metrics.GaugeVec
	loopRuns    *metrics.CounterVec // loop
	loopErrs    *metrics.CounterVec // loop
	loopDur     *metrics.GaugeVec   // loop
	loopLast    *metrics.GaugeVec   // loop
	leaseHeld   *metrics.GaugeVec   // lease
	events      *metrics.CounterVec // type
	webhooks    *metrics.CounterVec // result
	auditStream *metrics.CounterVec // result
	logs        *metrics.CounterVec // level
	readOnly    *metrics.GaugeVec
	stored      *metrics.GaugeVec
	scrapes     *metrics.CounterVec
	rateLimited *metrics.CounterVec // class

	mu       sync.Mutex
	leases   map[string]leaseState // by lease name
	roReason string
	lastScr  time.Time
	window   [rateSlots]rateSlot // requests over the last minute
}

type leaseState struct {
	held  bool
	until time.Time
}

// rateSlot counts the requests of one rateSlotLen period.
type rateSlot struct {
	at        int64 // unix time / rateSlotLen
	n, errors int64
}

const (
	rateSlots   = 7 // 6 full slots and the current one
	rateSlotLen = 10
)

func newCPMetrics() *cpMetrics {
	r := metrics.NewRegistry()
	m := &cpMetrics{reg: r, started: time.Now(), leases: map[string]leaseState{}}
	r.Gauge("flotila_build_info", "The control plane's version (value 1).", "version", "go_version").
		Set(1, Version, runtime.Version())
	r.GaugeFunc("flotila_schema_version", "The data schema version this build reads and writes.",
		func() float64 { return float64(SchemaVersion) })
	m.stored = r.Gauge("flotila_schema_stored_version", "The data schema version last read from Nomad.")
	m.readOnly = r.Gauge("flotila_read_only", "1 while this replica serves reads only (schema newer or migrating).")
	r.GaugeFunc("flotila_process_start_time_seconds", "When this replica started, unix seconds.",
		func() float64 { return float64(m.started.Unix()) })
	r.GaugeFunc("flotila_goroutines", "Goroutines of this replica.", func() float64 { return float64(runtime.NumGoroutine()) })
	r.GaugeFunc("flotila_heap_bytes", "Heap memory in use, bytes.", func() float64 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return float64(ms.HeapAlloc)
	})
	m.reqs = r.Counter("flotila_http_requests_total", "HTTP requests by route pattern and status code.", "pattern", "code")
	m.reqSeconds = r.Histogram("flotila_http_request_duration_seconds",
		"HTTP request latency by route pattern (streams and websockets excluded).", metrics.DefBuckets, "pattern")
	m.inFlight = r.Gauge("flotila_http_requests_in_flight", "HTTP requests being served.")
	m.inFlight.Set(0)
	m.loopRuns = r.Counter("flotila_loop_runs_total", "Runs of a background loop (each tick, also when another replica holds the lease).", "loop")
	m.loopErrs = r.Counter("flotila_loop_errors_total", "Warnings and errors a background loop logged while running.", "loop")
	m.loopDur = r.Gauge("flotila_loop_last_duration_seconds", "How long a loop's last run took.", "loop")
	m.loopLast = r.Gauge("flotila_loop_last_run_timestamp_seconds", "When a loop's last run ended, unix seconds.", "loop")
	m.leaseHeld = r.Gauge("flotila_lease_held", "1 while this replica holds a loop's lease.", "lease")
	m.events = r.Counter("flotila_events_total", "Events this replica recorded in the event log, by type (deploys, builds, rollouts, alerts, audit).", "type")
	m.webhooks = r.Counter("flotila_webhook_deliveries_total", "Outgoing webhook deliveries by result (ok, failed, gave_up).", "result")
	m.auditStream = r.Counter("flotila_audit_stream_batches_total", "Batches of the event log sent to audit stream sinks, by result (ok, failed).", "result")
	m.logs = r.Counter("flotila_log_messages_total", "Warnings and errors logged.", "level")
	m.rateLimited = r.Counter("flotila_api_rate_limited_total", "API requests refused with 429 by the rate limits, by class (read, write, exec, auth), or with 403 by an address block (class blocked).", "class")
	m.scrapes = r.Counter("flotila_metrics_scrapes_total", "Scrapes of /metrics.")
	return m
}

// ---------- background loops ----------

// cpLoop is a background loop: the prefixes of its log messages (before
// the ':', counted as its errors while it runs) and its lease.
type cpLoop struct {
	prefixes []string
	lease    string
	running  atomic.Int32
}

// cpLoops are the loops started in cmd/flotila/main.go, by the name loopRun
// gets. lease: the store's lease path without "flotila/" and "lease".
var cpLoops = map[string]*cpLoop{
	"reconcile":             {prefixes: []string{"reconcile", "build queue", "release", "pitr", "upgrade", "drill", "runs", "uploads"}},
	"notify":                {prefixes: []string{"notify"}},
	"rollouts":              {prefixes: []string{"rollout", "rollouts"}},
	"verify":                {prefixes: []string{"verify"}},
	"preview-data":          {prefixes: []string{"preview data"}},
	"watches":               {prefixes: []string{"watches", "watch"}},
	"base-updates":          {prefixes: []string{"base updates", "base images"}, lease: "base-checks"},
	"uptime":                {prefixes: []string{"uptime", "edge checks"}, lease: "uptime"},
	"status-subscriptions":  {prefixes: []string{"status page", "status pages"}, lease: "status-subs"},
	"temp-credentials":      {prefixes: []string{"temporary credentials"}, lease: "db-temp"},
	"oncall":                {prefixes: []string{"oncall"}, lease: "oncall"},
	"secret-refresh":        {prefixes: []string{"secret refresh", "env refresh"}, lease: "secretrefresh"},
	"log-drains":            {prefixes: []string{"log drains"}},
	"canary":                {prefixes: []string{"canary weights", "canary auto promote", "canary auto abort", "canary abort"}, lease: "canary"},
	"db-failover":           {prefixes: []string{"failover", "db failover"}, lease: "dbfailover"},
	"db-moves":              {prefixes: []string{"db move"}, lease: "db-moves"},
	"mongo-sets":            {prefixes: []string{"mongodb"}, lease: "mongosets"},
	"rotations":             {prefixes: []string{"rotation"}, lease: "db-rotations"},
	"db-maintenance":        {prefixes: []string{"maintenance"}, lease: "db-maintenance"},
	"db-health":             {prefixes: []string{"db health"}, lease: "db-health"},
	"token-usage":           {prefixes: []string{"token usage"}},
	"gitops":                {prefixes: []string{"gitops"}},
	"ephemeral":             {prefixes: []string{"ephemeral"}},
	"trash":                 {prefixes: []string{"trash"}},
	"digests":               {prefixes: []string{"digest"}, lease: "digest"},
	"cost-reports":          {prefixes: []string{"cost report"}, lease: "cost-report"},
	"idle-apps":             {prefixes: []string{"idle apps"}, lease: "idle"},
	"auto-size":             {prefixes: []string{"auto size"}, lease: "auto-size"},
	"error-tracking":        {prefixes: []string{"error tracking"}, lease: "error-tracking"},
	"shares":                {prefixes: []string{"shares"}, lease: "shares"},
	"template-updates":      {prefixes: []string{"template update", "template origin"}, lease: "template-updates"},
	"dormancy":              {prefixes: []string{"dormancy"}, lease: "dormancy"},
	"health":                {prefixes: []string{"health"}, lease: "health"},
	"update-check":          {prefixes: []string{"update check"}, lease: "update-check"},
	"sleep":                 {prefixes: []string{"sleep", "wake"}, lease: "sleep"},
	"schedules":             {prefixes: []string{"schedule"}, lease: "schedule"},
	"env-schedules":         {prefixes: []string{"env schedule", "env schedule override"}, lease: "env-schedules"},
	"project-archives":      {prefixes: []string{"archive"}, lease: "project-archive"},
	"webhooks":              {prefixes: []string{"webhooks"}, lease: "webhooks"},
	"audit-stream":          {prefixes: []string{"audit stream"}, lease: "audit-stream"},
	"anomalies":             {prefixes: []string{"anomalies"}, lease: "anomalies"},
	"autoscaling":           {prefixes: []string{"autoscaling"}},
	"edge-dns":              {prefixes: []string{"edge dns"}},
	"managed-dns":           {prefixes: []string{"managed dns"}, lease: "dns-records"},
	"domain-expiry":         {prefixes: []string{"domain expiry"}, lease: "domain-expiry"},
	"upgrades":              {prefixes: []string{"upgrade"}},
	"scans":                 {prefixes: []string{"scans"}, lease: "scans"},
	"volume-usage":          {prefixes: []string{"volume usage"}, lease: "volumes"},
	"template-registries":   {prefixes: []string{"template registry refresh", "template registries"}, lease: "template-sync"},
	"metrics-token":         {prefixes: []string{"metrics token"}},
	"rerender":              {prefixes: []string{"rerender"}, lease: "rerender"},
	"backup-repos":          {prefixes: []string{"backup repositories"}, lease: "backup-repos"},
	"job-drift":             {prefixes: []string{"job drift"}, lease: "job-drift"},
	"control-plane-spread":  {prefixes: []string{"control plane spread"}, lease: "cp-spread"},
	"node-maintenance":      {prefixes: []string{"node maintenance"}},
	"geo-db":                {prefixes: []string{"country database"}, lease: "edge/geo-db"},
	"network-isolation":     {prefixes: []string{"network isolation"}, lease: "cluster/netiso"},
	"shared-storage":        {prefixes: []string{"shared storage"}, lease: "cluster/storage"},
	"shared-storage-grants": {prefixes: []string{"shared storage grants"}},
	"scheduled-deploys":     {prefixes: []string{"scheduled deploy"}, lease: "scheduled-deploys"},
	"cron-runs":             {prefixes: []string{"cron runs"}, lease: "cron-record"},
	"backup-stats":          {prefixes: []string{"backup stats"}, lease: "backup-stats"},
	"autoscale-queues":      {prefixes: []string{"autoscale queues"}, lease: "autoscale-queues"},
	"pipelines":             {prefixes: []string{"pipeline", "pipelines", "pipeline promote"}, lease: "pipelines"},
	"idempotency":           {prefixes: []string{"idempotency"}, lease: "idempotency"},
	"secret-rotations":      {prefixes: []string{"secret rotation", "secret rotations"}, lease: "secret-rotations"},
}

// loopByPrefix: the loops a log message prefix belongs to.
var loopByPrefix = func() map[string][]string {
	out := map[string][]string{}
	for name, l := range cpLoops {
		for _, p := range l.prefixes {
			out[p] = append(out[p], name)
		}
	}
	return out
}()

// loopRun runs one tick of the background loop name and records it.
func (s *Server) loopRun(name string, fn func()) {
	l := cpLoops[name]
	if l != nil {
		l.running.Add(1)
		defer l.running.Add(-1)
	}
	start := time.Now()
	if cptrace.Default.Enabled() {
		errs := cp.loopErrs.Get(name)
		finish := startLoopTrace(name)
		defer func() {
			if p := recover(); p != nil {
				finish(true)
				panic(p)
			}
		}()
		fn()
		finish(cp.loopErrs.Get(name) > errs)
	} else {
		fn()
	}
	end := time.Now()
	cp.loopRuns.Inc(name)
	cp.loopDur.Set(end.Sub(start).Seconds(), name)
	cp.loopLast.Set(float64(end.Unix()), name)
}

// leaseName is a lease's label: its path without "flotila/" and "lease".
func leaseName(path string) string {
	n := strings.TrimPrefix(path, "flotila/")
	n = strings.TrimSuffix(strings.TrimSuffix(n, "/lease"), "-lease")
	return n
}

// noteLease records a lease taken or missed (store.OnLease).
func (m *cpMetrics) noteLease(path string, held bool, until time.Time) {
	n := leaseName(path)
	noteLeaseTrace(path, held)
	m.mu.Lock()
	m.leases[n] = leaseState{held: held, until: until}
	m.mu.Unlock()
	m.leaseHeld.Set(b2f(held), n)
}

// leaseHeldNow: whether this replica holds the lease now (a held lease
// that was not renewed has run out).
func (m *cpMetrics) leaseHeldNow(name string, now time.Time) (held, known bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.leases[name]
	return ok && st.held && now.Before(st.until), ok
}

// refresh updates what is read at scrape time.
func (m *cpMetrics) refresh(now time.Time) {
	m.mu.Lock()
	names := make([]string, 0, len(m.leases))
	for n := range m.leases {
		names = append(names, n)
	}
	m.mu.Unlock()
	for _, n := range names {
		held, _ := m.leaseHeldNow(n, now)
		m.leaseHeld.Set(b2f(held), n)
	}
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// noteSchema records the stored schema and the read-only state (writable).
func (m *cpMetrics) noteSchema(sc *store.Schema, ro error) {
	m.stored.Set(float64(sc.Version))
	m.readOnly.Set(b2f(ro != nil))
	m.mu.Lock()
	m.roReason = ""
	if ro != nil {
		m.roReason = ro.Error()
	}
	m.mu.Unlock()
}

// ---------- logged warnings ----------

// CountLogs counts the warnings and errors logged through the log package
// (which slog's default handler writes to) on their way to stderr.
func CountLogs() { log.SetOutput(&logCounter{w: os.Stderr}) }

type logCounter struct{ w io.Writer }

func (c *logCounter) Write(b []byte) (int, error) {
	if level, comp := parseLogLine(string(b)); level == "WARN" || level == "ERROR" {
		cp.logs.Inc(strings.ToLower(level))
		for _, name := range loopByPrefix[comp] {
			if cpLoops[name].running.Load() > 0 {
				cp.loopErrs.Inc(name)
			}
		}
	}
	return c.w.Write(b)
}

// parseLogLine reads the level and the message's prefix (before a ':')
// of a line from slog's default handler: "2006/01/02 15:04:05 WARN
// notify: state err=...".
func parseLogLine(line string) (level, comp string) {
	f := strings.SplitN(line, " ", 4)
	for i := 0; i < len(f) && i < 3; i++ {
		switch f[i] {
		case "DEBUG", "INFO", "WARN", "ERROR":
			level = f[i]
			msg := strings.Join(f[i+1:], " ")
			if j := strings.IndexByte(msg, ':'); j > 0 && j <= 40 && !strings.ContainsAny(msg[:j], "=\"") {
				comp = msg[:j]
			}
			return level, comp
		}
	}
	return "", ""
}

// ---------- HTTP ----------

// instrument counts the requests by the mux's matched pattern (bounded,
// unlike paths), status code and latency.
func instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cp.inFlight.Add(1)
		defer cp.inFlight.Add(-1)
		mw := &metricsWriter{ResponseWriter: w}
		start := time.Now()
		// The request's trace (cptraces.go): nil while tracing is off.
		tr, r := startRequestTrace(r)
		if tr != nil {
			unbind := cptrace.Default.Bind(tr)
			defer func() {
				unbind()
				if p := recover(); p != nil {
					tr.Finish(true, "panic")
					panic(p)
				}
			}()
		}
		next.ServeHTTP(mw, r)
		pattern := r.Pattern
		if pattern == "" {
			pattern = "none"
		}
		code := mw.code
		switch {
		case mw.hijacked:
			code = http.StatusSwitchingProtocols
		case code == 0:
			code = http.StatusOK
		}
		cp.reqs.Inc(pattern, strconv.Itoa(code))
		if !mw.hijacked && !mw.flushed {
			cp.reqSeconds.Observe(time.Since(start).Seconds(), pattern)
		}
		cp.countRate(start, code >= 500)
		finishRequestTrace(tr, r, code, mw.hijacked || mw.flushed)
	})
}

func (m *cpMetrics) countRate(t time.Time, failed bool) {
	at := t.Unix() / rateSlotLen
	m.mu.Lock()
	sl := &m.window[at%rateSlots]
	if sl.at != at {
		*sl = rateSlot{at: at}
	}
	sl.n++
	if failed {
		sl.errors++
	}
	m.mu.Unlock()
}

// lastMinute: requests and 5xx answers of the last minute.
func (m *cpMetrics) lastMinute(now time.Time) (n, errs int64) {
	at := now.Unix() / rateSlotLen
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sl := range m.window {
		if sl.at > at-rateSlots+1 && sl.at <= at {
			n += sl.n
			errs += sl.errors
		}
	}
	return n, errs
}

// metricsWriter remembers the status code, and whether the response was
// streamed or taken over (websockets): those stay out of the latency.
type metricsWriter struct {
	http.ResponseWriter
	code     int
	flushed  bool
	hijacked bool
}

func (w *metricsWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *metricsWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *metricsWriter) Flush() {
	w.flushed = true
	if w.code == 0 {
		w.code = http.StatusOK
	}
	http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *metricsWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.hijacked = true
	}
	return c, rw, err
}

func (w *metricsWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ---------- the scrape token ----------

// SetMetricsToken sets the scrape token from FLOTILA_METRICS_TOKEN ("":
// one generated and stored in Nomad).
func (s *Server) SetMetricsToken(tok string) { s.metricsEnvToken = tok }

const metricsTokenTTL = time.Minute

// metricsTokenNow is the scrape token in force (the stored one cached).
func (s *Server) metricsTokenNow(refresh bool) string {
	if s.metricsEnvToken != "" {
		return s.metricsEnvToken
	}
	s.metricsMu.Lock()
	tok, at := s.metricsTok, s.metricsTokAt
	s.metricsMu.Unlock()
	// A refresh (a token that did not match) reads again at most every 5 s,
	// so wrong tokens cannot make every request a Nomad read.
	if age := time.Since(at); !at.IsZero() && (age < 5*time.Second || !refresh && age < metricsTokenTTL) {
		return tok
	}
	tok, err := s.store.MetricsToken()
	if err != nil {
		slog.Warn("metrics token: read", "err", err)
		return ""
	}
	s.metricsMu.Lock()
	s.metricsTok, s.metricsTokAt = tok, time.Now()
	s.metricsMu.Unlock()
	return tok
}

// MetricsToken makes sure a scrape token exists and that the autoscaler's
// Prometheus can read it, now and every interval (the variable can be
// removed, the token changed in the env).
func (s *Server) MetricsToken(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.loopRun("metrics-token", s.metricsTokenOnce)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) metricsTokenOnce() {
	if s.writable() != nil {
		return
	}
	tok := s.metricsEnvToken
	if tok == "" {
		var err error
		if tok, err = s.store.EnsureMetricsToken(newPingToken() + newPingToken()); err != nil {
			slog.Warn("metrics token: store", "err", err)
			return
		}
		s.metricsMu.Lock()
		s.metricsTok, s.metricsTokAt = tok, time.Now()
		s.metricsMu.Unlock()
	}
	if wrote, err := s.store.MirrorMetricsToken(tok); err != nil {
		// Without the policy's flotila-autoscaler path (an older
		// deploy/acl/flotila-cp.hcl) Prometheus does not scrape us.
		slog.Warn("metrics token: autoscaler variable", "path", store.MetricsScrapeVarPath, "err", err)
	} else if wrote {
		slog.Info("metrics token: written for the autoscaler's Prometheus", "path", store.MetricsScrapeVarPath)
	}
}

// metricsAuth checks the scrape token (Authorization: Bearer).
func (s *Server) metricsAuth(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return false
	}
	match := func(tok string) bool { return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(got)) == 1 }
	return match(s.metricsTokenNow(false)) || s.metricsEnvToken == "" && match(s.metricsTokenNow(true))
}

// metricsHandler: GET /metrics with the scrape token.
func (s *Server) metricsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.metricsAuth(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="flotila metrics"`)
		httpErr(w, http.StatusUnauthorized, errors.New("metrics: a bearer scrape token is needed (FLOTILA_METRICS_TOKEN or the stored one)"))
		return
	}
	now := time.Now()
	cp.refresh(now)
	cp.scrapes.Inc()
	cp.mu.Lock()
	cp.lastScr = now
	cp.mu.Unlock()
	w.Header().Set("Content-Type", metrics.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	cp.reg.WriteText(w)
}

// ---------- the Cluster page's card ----------

type cpRoute struct {
	Pattern  string  `json:"pattern"`
	Requests float64 `json:"requests"`
	Errors   float64 `json:"errors"` // 5xx
	AvgMS    float64 `json:"avg_ms"`
}

type cpLoopView struct {
	Name         string     `json:"name"`
	Runs         float64    `json:"runs"`
	Errors       float64    `json:"errors"`
	LastDuration float64    `json:"last_duration_s"`
	LastRun      *time.Time `json:"last_run,omitempty"`
	Running      bool       `json:"running,omitempty"`
	Lease        string     `json:"lease,omitempty"`
	LeaseHeld    bool       `json:"lease_held,omitempty"`
}

type cpView struct {
	Replica        string             `json:"replica"`
	Version        string             `json:"version"`
	Started        time.Time          `json:"started"`
	SchemaVersion  int                `json:"schema_version"`
	StoredSchema   int                `json:"stored_schema_version"`
	ReadOnly       bool               `json:"read_only"`
	ReadOnlyReason string             `json:"read_only_reason,omitempty"`
	Goroutines     int                `json:"goroutines"`
	HeapBytes      uint64             `json:"heap_bytes"`
	Requests       float64            `json:"requests"`
	Errors5xx      float64            `json:"errors_5xx"`
	Errors4xx      float64            `json:"errors_4xx"`
	RequestRate    float64            `json:"request_rate"` // per second, last minute
	ErrorRate      float64            `json:"error_rate"`   // 5xx per second, last minute
	InFlight       float64            `json:"in_flight"`
	Warnings       float64            `json:"warnings"`
	ErrorsLogged   float64            `json:"errors_logged"`
	Events         float64            `json:"events"`
	Webhooks       map[string]float64 `json:"webhook_deliveries"`
	TokenSource    string             `json:"metrics_token"` // env, stored, none
	LastScrape     *time.Time         `json:"last_scrape,omitempty"`
	Routes         []cpRoute          `json:"routes"` // the busiest, at most 10
	Loops          []cpLoopView       `json:"loops"`
}

// controlPlane: GET /api/cluster/control-plane, this replica's numbers.
func (s *Server) controlPlane(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.controlPlaneView(time.Now()))
}

func (s *Server) controlPlaneView(now time.Time) cpView {
	if sc, err := s.store.GetSchema(); err == nil {
		cp.noteSchema(sc, readOnlyReason(sc, replicaID))
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	v := cpView{Replica: replicaID, Version: Version, Started: cp.started, SchemaVersion: SchemaVersion,
		StoredSchema: int(cp.stored.Get()), ReadOnly: cp.readOnly.Get() == 1, Goroutines: runtime.NumGoroutine(),
		HeapBytes: ms.HeapAlloc, InFlight: cp.inFlight.Get(), Warnings: cp.logs.Get("warn"), ErrorsLogged: cp.logs.Get("error"),
		Webhooks: map[string]float64{}, Routes: []cpRoute{}, Loops: []cpLoopView{}}
	cp.mu.Lock()
	v.ReadOnlyReason = cp.roReason
	if !cp.lastScr.IsZero() {
		t := cp.lastScr.UTC()
		v.LastScrape = &t
	}
	cp.mu.Unlock()
	n, errs := cp.lastMinute(now)
	v.RequestRate, v.ErrorRate = float64(n)/60, float64(errs)/60
	routes := map[string]*cpRoute{}
	cp.reqs.Each(func(l []string, c float64) {
		rt := routes[l[0]]
		if rt == nil {
			rt = &cpRoute{Pattern: l[0]}
			routes[l[0]] = rt
		}
		rt.Requests += c
		v.Requests += c
		switch {
		case strings.HasPrefix(l[1], "5"):
			rt.Errors += c
			v.Errors5xx += c
		case strings.HasPrefix(l[1], "4"):
			v.Errors4xx += c
		}
	})
	cp.reqSeconds.Each(func(l []string, count uint64, sum float64) {
		if rt := routes[l[0]]; rt != nil && count > 0 {
			rt.AvgMS = sum / float64(count) * 1000
		}
	})
	for _, rt := range routes {
		v.Routes = append(v.Routes, *rt)
	}
	slices.SortFunc(v.Routes, func(a, b cpRoute) int {
		if a.Requests != b.Requests {
			if a.Requests > b.Requests {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Pattern, b.Pattern)
	})
	if len(v.Routes) > 10 {
		v.Routes = v.Routes[:10]
	}
	cp.events.Each(func(_ []string, c float64) { v.Events += c })
	cp.webhooks.Each(func(l []string, c float64) { v.Webhooks[l[0]] = c })
	switch {
	case s.metricsEnvToken != "":
		v.TokenSource = "env"
	case s.metricsTokenNow(false) != "":
		v.TokenSource = "stored"
	default:
		v.TokenSource = "none"
	}
	names := make([]string, 0, len(cpLoops))
	for name := range cpLoops {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		l := cpLoops[name]
		lv := cpLoopView{Name: name, Runs: cp.loopRuns.Get(name), Errors: cp.loopErrs.Get(name),
			LastDuration: cp.loopDur.Get(name), Running: l.running.Load() > 0, Lease: l.lease}
		if ts := cp.loopLast.Get(name); ts > 0 {
			t := time.Unix(int64(ts), 0).UTC()
			lv.LastRun = &t
		}
		if l.lease != "" {
			lv.LeaseHeld, _ = cp.leaseHeldNow(l.lease, now)
		}
		v.Loops = append(v.Loops, lv)
	}
	return v
}
