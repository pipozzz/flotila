package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Funcs(template.FuncMap{
	"ago": func(t time.Time) string { return ago(time.Since(t)) },
	// The colour is ours (versionColor) or a checked COLOR.
	"css": func(s string) template.CSS { return template.CSS(s) },
}).Parse(pageHTML))

type web struct {
	cfg     config
	db      *pgxpool.Pool // nil without DATABASE_URL: the page says so
	redis   *redisClient  // nil without REDIS_URL
	tracer  *tracer
	metrics *metrics
	chaos   *chaos
}

func runWeb(ctx context.Context, cfg config, t *tracer) error {
	w := &web{cfg: cfg, tracer: t, metrics: newMetrics()}
	if cfg.DatabaseURL != "" {
		db, err := openDB(ctx, cfg.DatabaseURL)
		if err != nil {
			return err
		}
		defer db.Close()
		w.db = db
	} else {
		slog.Warn("no DATABASE_URL: the guestbook is off")
	}
	if cfg.RedisURL != "" {
		rc, err := newRedis(cfg.RedisURL)
		if err != nil {
			return err
		}
		w.redis = rc
	} else {
		slog.Warn("no REDIS_URL: messages are not queued, chaos stays on this instance")
	}
	w.chaos = &chaos{redis: w.redis}
	w.metrics.Help("hello_http_requests_total", "HTTP requests by route and status code.")
	w.metrics.Help("hello_http_request_duration_seconds", "HTTP request latency.")
	w.metrics.Help("hello_messages_total", "Guestbook messages written.")
	w.metrics.Help("hello_queue_depth", "Jobs waiting in the Redis queue.")
	w.metrics.Help("hello_info", "The version this instance runs.")
	w.metrics.Set("hello_info", 1, "version", cfg.Version, "instance", cfg.Instance)

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: w.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	go w.watchQueue(ctx)
	slog.Info("listening", "port", cfg.Port, "image", cfg.Image)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (w *web) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.index)
	mux.HandleFunc("POST /messages", w.postMessage)
	mux.HandleFunc("GET /api/info", w.info)
	mux.HandleFunc("GET /api/messages", w.messagesJSON)
	mux.HandleFunc("POST /api/flood", w.flood)
	mux.HandleFunc("POST /chaos", w.setChaos)
	mux.HandleFunc("GET /healthz", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("ok\n")) })
	mux.Handle("GET /metrics", w.metrics.Handler())
	return w.observe(mux)
}

// observe wraps every request in a span, a latency measurement, a log
// line and the chaos switch (not for /healthz and /metrics).
func (w *web) observe(next *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, pattern := next.Handler(r)
		if pattern == "" {
			pattern = "unmatched"
		}
		quiet := r.URL.Path == "/healthz" || r.URL.Path == "/metrics"
		if quiet {
			next.ServeHTTP(rw, r)
			return
		}
		start := time.Now()
		ctx, sp := w.tracer.Continue(r.Context(), r.Header.Get("traceparent"), pattern, kindServer)
		sp.Set("http.request.method", r.Method)
		sp.Set("url.path", r.URL.Path)
		sp.Set("http.route", pattern)
		rec := &statusRecorder{ResponseWriter: rw, code: 200}
		rec.Header().Set("X-Instance", w.cfg.Instance)
		rec.Header().Set("X-Version", w.cfg.Version)

		mode := w.chaos.Mode(ctx)
		switch {
		case mode == "slow" && r.Method == http.MethodGet:
			_, csp := w.tracer.Start(ctx, "chaos: slow down", kindInternal)
			time.Sleep(time.Duration(2000+rand.IntN(1500)) * time.Millisecond) // over latency_high's 2 s
			csp.Finish()
			next.ServeHTTP(rec, r.WithContext(ctx))
		case mode == "errors" && r.URL.Path != "/chaos" && rand.IntN(2) == 0:
			sp.Fail(errors.New("chaos: failing on purpose"))
			http.Error(rec, "500: failing on purpose (the chaos switch is on)", http.StatusInternalServerError)
		default:
			next.ServeHTTP(rec, r.WithContext(ctx))
		}

		d := time.Since(start)
		code := strconv.Itoa(rec.code)
		sp.Set("http.response.status_code", rec.code)
		if rec.code >= 500 && sp.Err == "" {
			sp.Fail(fmt.Errorf("status %d", rec.code))
		}
		sp.Finish()
		w.metrics.Add("hello_http_requests_total", 1, "route", pattern, "code", code)
		w.metrics.Observe("hello_http_request_duration_seconds", d.Seconds(), "route", pattern)
		level := slog.LevelInfo
		if rec.code >= 500 {
			level = slog.LevelError
		}
		if pattern != "GET /api/info" || rec.code >= 400 { // the page polls it every second
			slog.Log(ctx, level, "request", "method", r.Method, "path", r.URL.Path, "status", rec.code, "ms", d.Milliseconds())
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.code = code
	s.ResponseWriter.WriteHeader(code)
}

type pageData struct {
	Info     info
	Messages []message
	Total    int64
	DBError  string
	NoDB     bool
	NoRedis  bool
	Posted   bool
	Flooded  string
}

type info struct {
	Version  string `json:"version"`
	Color    string `json:"color"`
	Instance string `json:"instance"`
	Node     string `json:"node,omitempty"`
	Image    string `json:"image,omitempty"`
	Build    string `json:"build,omitempty"`
	Uptime   string `json:"uptime"`
	Queue    int64  `json:"queue"`
	Chaos    string `json:"chaos"`
	ChaosFor string `json:"chaos_for,omitempty"`
}

func (w *web) infoNow(ctx context.Context) info {
	in := info{Version: w.cfg.Version, Color: versionColor(w.cfg.Version, w.cfg.Color), Instance: w.cfg.Instance,
		Node: w.cfg.Node, Image: w.cfg.Image, Build: w.cfg.Build, Uptime: ago(time.Since(w.cfg.Started)), Queue: -1}
	in.Chaos, in.ChaosFor = w.chaos.State(ctx)
	if w.redis != nil {
		if n, err := w.redis.Int(ctx, "LLEN", w.cfg.Queue); err == nil {
			in.Queue = n
		}
	}
	return in
}

func (w *web) index(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := pageData{Info: w.infoNow(ctx), NoDB: w.db == nil, NoRedis: w.redis == nil,
		Posted: r.URL.Query().Has("posted"), Flooded: r.URL.Query().Get("flooded")}
	if w.db != nil {
		qctx, sp := w.tracer.Start(ctx, "SELECT messages", kindClient)
		sp.Set("db.system", "postgresql")
		var err error
		d.Messages, d.Total, err = listMessages(qctx, w.db, 15)
		sp.Fail(err)
		sp.Finish()
		if err != nil {
			slog.ErrorContext(ctx, "listing messages", "err", err)
			d.DBError = err.Error()
		}
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	if err := page.Execute(rw, d); err != nil {
		slog.ErrorContext(ctx, "page", "err", err)
	}
}

func (w *web) info(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	writeJSON(rw, w.infoNow(r.Context()))
}

func (w *web) messagesJSON(rw http.ResponseWriter, r *http.Request) {
	if w.db == nil {
		http.Error(rw, "no database linked", http.StatusServiceUnavailable)
		return
	}
	ms, total, err := listMessages(r.Context(), w.db, 50)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(rw, map[string]any{"total": total, "messages": ms})
}

func (w *web) postMessage(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if w.db == nil {
		http.Error(rw, "no database linked", http.StatusServiceUnavailable)
		return
	}
	name := clean(r.FormValue("name"), 40)
	body := clean(r.FormValue("body"), 280)
	if name == "" {
		name = "anonymous"
	}
	if body == "" {
		http.Redirect(rw, r, "/", http.StatusSeeOther)
		return
	}
	qctx, sp := w.tracer.Start(ctx, "INSERT messages", kindClient)
	sp.Set("db.system", "postgresql")
	id, err := insertMessage(qctx, w.db, w.cfg, name, body)
	sp.Fail(err)
	sp.Finish()
	if err != nil {
		slog.ErrorContext(ctx, "saving a message", "err", err)
		http.Error(rw, "could not save the message: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.metrics.Add("hello_messages_total", 1)
	slog.InfoContext(ctx, "message saved", "id", id, "from", name)
	if w.redis != nil {
		if err := w.enqueue(ctx, job{ID: id}); err != nil {
			slog.ErrorContext(ctx, "queueing a message", "id", id, "err", err)
		}
	}
	http.Redirect(rw, r, "/?posted", http.StatusSeeOther)
}

// job is what goes through the queue; Traceparent lets the worker's span
// join the request's trace.
type job struct {
	ID          int64  `json:"id"` // 0: a filler job (flood) with nothing to answer
	Traceparent string `json:"traceparent,omitempty"`
}

func (w *web) enqueue(ctx context.Context, jobs ...job) error {
	ctx, sp := w.tracer.Start(ctx, "LPUSH "+w.cfg.Queue, kindProducer)
	defer sp.Finish()
	sp.Set("messaging.system", "redis")
	sp.Set("messaging.batch.message_count", len(jobs))
	args := []string{"LPUSH", w.cfg.Queue}
	for _, j := range jobs {
		j.Traceparent = sp.Traceparent()
		b, _ := json.Marshal(j)
		args = append(args, string(b))
	}
	_, err := w.redis.Do(ctx, 0, args...)
	sp.Fail(err)
	return err
}

// flood queues filler jobs so the worker's autoscaling has something to do.
func (w *web) flood(rw http.ResponseWriter, r *http.Request) {
	if w.redis == nil {
		http.Error(rw, "no redis linked", http.StatusServiceUnavailable)
		return
	}
	n, _ := strconv.Atoi(r.FormValue("n"))
	n = max(1, min(n, 2000))
	jobs := make([]job, n)
	if err := w.enqueue(r.Context(), jobs...); err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	slog.InfoContext(r.Context(), "queued filler jobs", "jobs", n)
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(rw, map[string]int{"queued": n})
		return
	}
	http.Redirect(rw, r, "/?flooded="+strconv.Itoa(n), http.StatusSeeOther)
}

func (w *web) setChaos(rw http.ResponseWriter, r *http.Request) {
	mode := r.FormValue("mode")
	minutes, _ := strconv.Atoi(r.FormValue("minutes"))
	minutes = max(1, min(minutes, 60))
	if err := w.chaos.Set(r.Context(), mode, time.Duration(minutes)*time.Minute); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	slog.WarnContext(r.Context(), "chaos switched", "mode", mode, "minutes", minutes)
	http.Redirect(rw, r, "/", http.StatusSeeOther)
}

// watchQueue keeps hello_queue_depth current for the Metrics tab.
func (w *web) watchQueue(ctx context.Context) {
	if w.redis == nil {
		return
	}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if n, err := w.redis.Int(ctx, "LLEN", w.cfg.Queue); err == nil {
			w.metrics.Set("hello_queue_depth", float64(n))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// chaos is the switch behind the page's "slow down" and "fail" buttons:
// a Redis key with a TTL, so every instance follows it and it ends by
// itself. Without Redis it holds on this instance only.
type chaos struct {
	redis *redisClient

	mu      sync.Mutex
	mode    string
	until   time.Time
	checked time.Time
}

var chaosModes = map[string]bool{"slow": true, "errors": true, "off": true}

const chaosKey = "hello:chaos"

func (c *chaos) Set(ctx context.Context, mode string, d time.Duration) error {
	if !chaosModes[mode] {
		return fmt.Errorf("mode: slow, errors or off")
	}
	if c.redis != nil {
		var err error
		if mode == "off" {
			_, err = c.redis.Do(ctx, 0, "DEL", chaosKey)
		} else {
			_, err = c.redis.Do(ctx, 0, "SET", chaosKey, mode, "EX", strconv.Itoa(int(d.Seconds())))
		}
		if err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mode, c.until, c.checked = mode, time.Now().Add(d), time.Now()
	if mode == "off" {
		c.mode = ""
	}
	return nil
}

// Mode is the switch's state, read from Redis at most every 2 seconds.
func (c *chaos) Mode(ctx context.Context) string {
	m, _ := c.State(ctx)
	return m
}

func (c *chaos) State(ctx context.Context) (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.redis != nil && time.Since(c.checked) > 2*time.Second {
		c.checked = time.Now()
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		mode, err := c.redis.String(ctx, "GET", chaosKey)
		switch {
		case errors.Is(err, errNil):
			c.mode = ""
		case err == nil:
			c.mode = mode
			if ttl, err := c.redis.Int(ctx, "TTL", chaosKey); err == nil && ttl > 0 {
				c.until = time.Now().Add(time.Duration(ttl) * time.Second)
			}
		}
	}
	if c.mode == "" || time.Now().After(c.until) {
		return "off", ""
	}
	return c.mode, ago(time.Until(c.until))
}

// versionColor gives each version its own colour, so two versions side
// by side (a canary, blue-green) are easy to tell apart. COLOR overrides it.
func versionColor(version, override string) string {
	if override != "" && validColor(override) {
		return override
	}
	hue := versionHues[0]
	if n, err := strconv.Atoi(strings.TrimPrefix(version, "v")); err == nil && n > 0 {
		hue = versionHues[(n-1)%len(versionHues)] // 1, 2, 3: always different
	} else {
		h := fnv.New32a()
		h.Write([]byte(version))
		hue = versionHues[h.Sum32()%uint32(len(versionHues))]
	}
	return fmt.Sprintf("hsl(%d 60%% 34%%)", hue)
}

// versionHues: far apart, and no red (the page's colour for errors).
var versionHues = []int{215, 150, 275, 30, 185, 320, 95, 245}

// validColor allows a #hex or a CSS colour name, nothing that could break
// out of the style attribute.
func validColor(s string) bool {
	if len(s) > 30 {
		return false
	}
	for _, c := range strings.TrimPrefix(s, "#") {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func clean(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' {
			return -1
		}
		return r
	}, s)
	for utf8.RuneCountInString(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

func ago(d time.Duration) string {
	switch {
	case d < 0:
		d = 0
		fallthrough
	case d < time.Minute:
		return strconv.Itoa(int(d.Seconds())) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	}
	return strconv.Itoa(int(d.Hours()/24)) + "d"
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(v)
}
