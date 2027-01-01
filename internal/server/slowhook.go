package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"time"
)

// Opening a preview copies a whole environment, which takes longer than
// git hosts wait for an answer: GitHub shows the delivery as failed after
// 10 seconds and GitLab stops sending after a few such deliveries.

// hookAnswerWithin is how long a repository webhook may take before it is
// answered 202 while the work goes on (the integration test waits for the
// whole answer).
var hookAnswerWithin = 7 * time.Second

// answerSoon runs h and answers what it answers, or 202 after the wait
// while h finishes in the background.
func answerSoon(wait time.Duration, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The body is gone once this returns. The handlers' own limits are
		// 25 MB at most.
		body, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		br := r.WithContext(context.WithoutCancel(r.Context()))
		br.Body = io.NopCloser(bytes.NewReader(body))
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if p := recover(); p != nil {
					slog.Error("webhook", "path", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
					rec = httptest.NewRecorder()
					httpErr(rec, 500, errors.New("internal error"))
				}
			}()
			h(rec, br)
		}()
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-done:
			maps.Copy(w.Header(), rec.Header())
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
		case <-t.C:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			writeJSON(w, map[string]string{"status": "working", "reason": "accepted; the work goes on in the background"})
		}
	}
}
