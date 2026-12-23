package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// runWorker takes jobs from the Redis queue and answers the messages they
// name. flotila can scale this service on the queue's length
// (autoscale.metric.queue), and its /metrics port is scraped like the web's.
func runWorker(ctx context.Context, cfg config, t *tracer) error {
	if cfg.RedisURL == "" {
		return errors.New("REDIS_URL is empty: link a redis or valkey database to the app")
	}
	rc, err := newRedis(cfg.RedisURL)
	if err != nil {
		return err
	}
	db, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	m := newMetrics()
	m.Help("hello_jobs_total", "Jobs the worker finished, by result.")
	m.Help("hello_job_duration_seconds", "Time spent on a job.")
	m.Help("hello_queue_depth", "Jobs waiting in the Redis queue.")
	m.Set("hello_info", 1, "version", cfg.Version, "instance", cfg.Instance)
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	srv := &http.Server{Addr: ":" + cfg.Port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.ListenAndServe()
	defer srv.Close()

	slog.Info("worker started", "queue", cfg.Queue, "work_time", cfg.WorkTime.String())
	lastDepth := time.Time{}
	for ctx.Err() == nil {
		if time.Since(lastDepth) > 5*time.Second {
			if n, err := rc.Int(ctx, "LLEN", cfg.Queue); err == nil {
				m.Set("hello_queue_depth", float64(n))
			}
			lastDepth = time.Now()
		}
		raw, err := rc.Pop(ctx, cfg.Queue, 5*time.Second)
		if errors.Is(err, errNil) {
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("reading the queue", "err", err)
				sleep(ctx, 2*time.Second)
			}
			continue
		}
		// A job taken is finished even while shutting down: flotila's
		// graceful shutdown (shutdown.timeout) gives it the time.
		start := time.Now()
		err = handleJob(context.WithoutCancel(ctx), cfg, t, pgStore{db}, raw)
		result := "ok"
		if err != nil {
			result = "error"
		}
		m.Add("hello_jobs_total", 1, "result", result)
		m.Observe("hello_job_duration_seconds", time.Since(start).Seconds())
	}
	slog.Info("worker stopping")
	return nil
}

func handleJob(ctx context.Context, cfg config, t *tracer, db dbConn, raw string) error {
	var j job
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		slog.Warn("dropping a bad job", "job", raw, "err", err)
		return err
	}
	ctx, sp := t.Continue(ctx, j.Traceparent, "process job", kindConsumer)
	defer sp.Finish()
	sp.Set("messaging.system", "redis")
	sp.Set("messaging.destination.name", cfg.Queue)
	sp.Set("hello.message_id", j.ID)
	time.Sleep(cfg.WorkTime) // the "work"
	if j.ID == 0 {
		return nil // a filler job from the page's flood button
	}
	m, err := db.getMessage(ctx, j.ID)
	if err != nil {
		sp.Fail(err)
		slog.ErrorContext(ctx, "reading a message", "id", j.ID, "err", err)
		return err
	}
	reply := answer(m, cfg)
	if err := db.markProcessed(ctx, j.ID, cfg.Instance, reply); err != nil {
		sp.Fail(err)
		slog.ErrorContext(ctx, "answering a message", "id", j.ID, "err", err)
		return err
	}
	slog.InfoContext(ctx, "message answered", "id", j.ID, "waited_ms", time.Since(m.CreatedAt).Milliseconds())
	return nil
}

// answer is the worker's reply to a message.
func answer(m message, cfg config) string {
	words := len(strings.Fields(m.Body))
	unit := "words"
	if words == 1 {
		unit = "word"
	}
	return fmt.Sprintf("Thanks, %s! %d %s, read by worker %s (version %s).", m.Name, words, unit, cfg.Instance, cfg.Version)
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
