package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// verify is what a receiver does with X-Flotila-Signature.
func verify(t *testing.T, secret, header string, body []byte) {
	t.Helper()
	var ts, sig string
	for _, p := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(p, "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	if _, err := strconv.ParseInt(ts, 10, 64); err != nil {
		t.Fatalf("signature header %q: no time", header)
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "." + string(body)))
	if want := hex.EncodeToString(m.Sum(nil)); !hmac.Equal([]byte(want), []byte(sig)) {
		t.Fatalf("signature %q does not match %q", sig, want)
	}
}

func TestSendWebhook(t *testing.T) {
	var got struct {
		hdr  http.Header
		body []byte
	}
	code := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.hdr = r.Header.Clone()
		got.body, _ = io.ReadAll(r.Body)
		if code == 302 {
			http.Redirect(w, r, "/elsewhere", 302)
			return
		}
		w.WriteHeader(code)
		w.Write([]byte("  nope  "))
	}))
	defer srv.Close()
	h := &store.Webhook{ID: "shop--ci", Project: "shop", Name: "ci", URL: srv.URL + "/hook", Secret: "whsec_0123456789abcdef"}
	e := store.Event{Seq: 42, Time: time.Now().UTC(), Type: "deploy_succeeded", Project: "shop", Name: "shop--prod--web"}

	d := sendWebhook(context.Background(), h, e)
	if d.Error != "" || d.Status != 204 || d.Seq != 42 || d.Type != "deploy_succeeded" {
		t.Fatalf("delivery: %+v", d)
	}
	verify(t, h.Secret, got.hdr.Get(webhookSignatureHdr), got.body)
	for k, want := range map[string]string{"X-Flotila-Event": "deploy_succeeded", "X-Flotila-Delivery": "42",
		"X-Flotila-Webhook": "shop--ci", "Content-Type": "application/json", "User-Agent": "flotila-webhooks"} {
		if v := got.hdr.Get(k); v != want {
			t.Errorf("%s = %q, want %q", k, v, want)
		}
	}
	var back store.Event
	if err := json.Unmarshal(got.body, &back); err != nil || back.Seq != 42 || back.Name != e.Name {
		t.Fatalf("body %s: %v", got.body, err)
	}

	code = 500
	if d := sendWebhook(context.Background(), h, e); d.Status != 500 || d.Error != "HTTP 500 nope" {
		t.Fatalf("500: %+v", d)
	}
	code = 302 // not followed: a failure
	if d := sendWebhook(context.Background(), h, e); d.Status != 302 || d.Error == "" {
		t.Fatalf("redirect: %+v", d)
	}
	h.URL = "http://127.0.0.1:1/?token=secret"
	if d := sendWebhook(context.Background(), h, e); d.Error == "" || strings.Contains(d.Error, "token") {
		t.Fatalf("unreachable: %+v", d)
	}
}

func TestWebhookBackoff(t *testing.T) {
	prev := time.Duration(0)
	for n := 1; n < webhookMaxAttempts; n++ {
		b := webhookBackoff(n)
		if b < prev {
			t.Fatalf("backoff %d = %s < %s", n, b, prev)
		}
		prev = b
	}
	if webhookBackoff(0) != 10*time.Second || webhookBackoff(100) != time.Hour {
		t.Fatal("backoff bounds")
	}
}

func TestWebhookStateRecent(t *testing.T) {
	st := &store.WebhookState{}
	for i := range store.WebhookRecentMax + 5 {
		st.Add(store.WebhookDelivery{Seq: uint64(i), Error: strings.Repeat("x", 500)})
	}
	if len(st.Recent) != store.WebhookRecentMax || st.Recent[0].Seq != store.WebhookRecentMax+4 {
		t.Fatalf("recent: %d, first %d", len(st.Recent), st.Recent[0].Seq)
	}
	if len(st.Recent[0].Error) > 210 {
		t.Fatalf("error not clipped: %d", len(st.Recent[0].Error))
	}
}

func TestStatusWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rec}
	sw.Write([]byte("x"))
	if sw.code != 200 {
		t.Fatal(sw.code)
	}
	rec = httptest.NewRecorder()
	sw = &statusWriter{ResponseWriter: rec}
	httpErr(sw, 422, io.EOF)
	if sw.code != 422 || rec.Code != 422 {
		t.Fatal(sw.code, rec.Code)
	}
}
