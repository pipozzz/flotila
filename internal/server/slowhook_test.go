package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAnswerSoon(t *testing.T) {
	call := func(ctx context.Context, h http.HandlerFunc) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		answerSoon(50*time.Millisecond, h)(w, httptest.NewRequestWithContext(ctx, "POST", "/hooks/x", strings.NewReader("payload")))
		return w
	}
	// In time: the handler's own answer.
	w := call(t.Context(), func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(503)
		w.Write(b)
	})
	if w.Code != 503 || w.Body.String() != "payload" || w.Header().Get("Retry-After") != "30" {
		t.Fatalf("quick: %d %s %v", w.Code, w.Body, w.Header())
	}
	// Too slow: 202, and the work ends although the caller is gone.
	ctx, cancel := context.WithCancel(t.Context())
	release, ended := make(chan struct{}), make(chan error, 1)
	w = call(ctx, func(w http.ResponseWriter, r *http.Request) {
		<-release
		ended <- r.Context().Err()
	})
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"working"`) {
		t.Fatalf("slow: %d %s", w.Code, w.Body)
	}
	cancel()
	close(release)
	if err := <-ended; err != nil {
		t.Fatalf("the work was cancelled: %v", err)
	}
	if w := call(t.Context(), func(http.ResponseWriter, *http.Request) { panic("x") }); w.Code != 500 {
		t.Fatalf("panic: %d", w.Code)
	}
}
