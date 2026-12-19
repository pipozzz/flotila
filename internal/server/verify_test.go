package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSameSpec(t *testing.T) {
	base := app.App{ID: "p--e--web", Image: "nginx:1", Services: []app.Service{{Name: "web", Port: 80, Count: 2}}}
	raw := func(f func(a *app.App)) json.RawMessage {
		a := base
		a.Services = append([]app.Service(nil), base.Services...)
		f(&a)
		b, _ := json.Marshal(a)
		return b
	}
	same := raw(func(*app.App) {})
	if !sameSpec(same, raw(func(a *app.App) { a.Services[0].Count = 5; a.Released = "nginx:1" })) {
		t.Fatal("counts and release state are not a new spec")
	}
	if sameSpec(same, raw(func(a *app.App) { a.Image = "nginx:2" })) || sameSpec(same, raw(func(a *app.App) { a.Env = map[string]string{"A": "1"} })) {
		t.Fatal("image and env are")
	}
}

func TestVerifyRequest(t *testing.T) {
	var host, proto string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, proto = r.Host, r.Header.Get("X-Forwarded-Proto")
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("all good"))
		case "/moved":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		default:
			http.Error(w, "nope", 503)
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	sv := func(v app.Verify) *app.Service {
		return &app.Service{Name: "web", Port: 80, Domains: []string{"shop.example.com"}, Verify: &v}
	}
	if err := verifyRequest(context.Background(), addr, sv(app.Verify{Path: "/ok", Body: "good"})); err != nil {
		t.Fatal(err)
	}
	if host != "shop.example.com" || proto != "https" {
		t.Fatalf("host %q proto %q", host, proto)
	}
	if err := verifyRequest(context.Background(), addr, sv(app.Verify{Path: "/moved"})); err != nil {
		t.Fatalf("a redirect is an answer: %v", err)
	}
	if err := verifyRequest(context.Background(), addr, sv(app.Verify{Path: "/down"})); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("503: %v", err)
	}
	if err := verifyRequest(context.Background(), addr, sv(app.Verify{Path: "/ok", Body: "ready"})); err == nil {
		t.Fatal("body check")
	}
	if err := verifyRequest(context.Background(), "127.0.0.1:1", sv(app.Verify{Path: "/ok"})); err == nil {
		t.Fatal("refused")
	}
}
