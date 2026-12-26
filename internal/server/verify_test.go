package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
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

func TestVerifyAlertHit(t *testing.T) {
	deployed := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	healthy := deployed.Add(2 * time.Minute)
	until := healthy.Add(10 * time.Minute)
	id := "p--e--shop"
	st := func(firing map[string]store.Alert, pending map[string]time.Time) []dbHealthAlert {
		return alertsAbout(&store.NotifyState{Firing: firing, Pending: pending}, id, func(string) bool { return true })
	}
	va := &app.VerifyAlerts{}
	hit := func(alerts []dbHealthAlert) string {
		if h := verifyAlertHit(alerts, id, "web", va, healthy, until); h != nil {
			return h.Kind + "/" + h.Rule
		}
		return ""
	}
	at := func(d time.Duration) time.Time { return healthy.Add(d) }
	for _, c := range []struct {
		name    string
		firing  map[string]store.Alert
		pending map[string]time.Time
		want    string
	}{
		{"none", nil, nil, ""},
		{"error rate in the window", map[string]store.Alert{"error_rate/" + id + "/web": {Since: at(3 * time.Minute)}}, nil, "error_rate/error_rate"},
		{"firing before the deploy", map[string]store.Alert{"error_rate/" + id + "/web": {Since: deployed.Add(-time.Hour)}}, nil, ""},
		{"started when healthy", map[string]store.Alert{"crash_loop/" + id + "/web": {Since: healthy}}, nil, ""},
		{"from the rollout", map[string]store.Alert{"service_down/" + id + "/web": {Since: deployed.Add(time.Second)}}, nil, ""},
		{"just after healthy", map[string]store.Alert{"crash_loop/" + id + "/web": {Since: healthy.Add(time.Second)}}, nil, "crash_loop/crash_loop"},
		{"at the window's end", map[string]store.Alert{"service_down/" + id + "/web": {Since: until}}, nil, "service_down/service_down"},
		{"after the window", map[string]store.Alert{"service_down/" + id + "/web": {Since: until.Add(time.Second)}}, nil, ""},
		{"pending only", nil, map[string]time.Time{"error_rate/" + id + "/web": at(time.Minute)}, ""},
		{"silenced", map[string]store.Alert{"error_rate/" + id + "/web": {Since: at(time.Minute), Silenced: true}}, nil, ""},
		{"not watched", map[string]store.Alert{"memory_high/" + id + "/web": {Since: at(time.Minute)}}, nil, ""},
		{"another service", map[string]store.Alert{"error_rate/" + id + "/api": {Since: at(time.Minute)}}, nil, ""},
		{"another app", map[string]store.Alert{"error_rate/p--e--shop2/web": {Since: at(time.Minute)}}, nil, ""},
		{"named rule", map[string]store.Alert{"latency_high/" + id + "/web#slow": {Since: at(time.Minute)}}, nil, "latency_high/slow"},
	} {
		if got := hit(st(c.firing, c.pending)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	va = &app.VerifyAlerts{Kinds: []string{"slow"}}
	if got := hit(st(map[string]store.Alert{"latency_high/" + id + "/web#slow": {Since: at(time.Minute)}, "error_rate/" + id + "/web": {Since: at(time.Minute)}}, nil)); got != "latency_high/slow" {
		t.Errorf("by rule name: %q", got)
	}
}

func TestShortDur(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Minute: "10m", time.Hour: "1h", 90 * time.Minute: "1h30m", 45 * time.Second: "45s", 2*time.Hour + 10*time.Second: "2h0m10s"} {
		if got := shortDur(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
