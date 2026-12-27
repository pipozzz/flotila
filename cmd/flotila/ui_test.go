package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/tui"
)

func TestUINeedsATerminal(t *testing.T) {
	newFakeAPI(t, nil)
	if got := exitStatus(cmdUI(nil)); got != exitUsage { // go test has no terminal
		t.Fatalf("exit %d", got)
	}
	if got := exitStatus(cmdUI([]string{"-e", "prod"})); got != exitUsage {
		t.Fatalf("-e without -p: exit %d", got)
	}
}

func uiFor(t *testing.T) uiClient {
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	return uiClient{c}
}

func TestUIClientReads(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/me":                                   `{"name":"jana","role":"deployer"}`,
		"GET /api/projects":                             `[{"name":"shop","environments":["prod"],"apps":{"prod":2},"addons":{"prod":1}}]`,
		"GET /api/usage":                                `{"rows":[{"kind":"addon","id":"shop--prod--pg","addon_kind":"postgres","status":"running","running":1,"desired":1,"cpu":3}],"metrics_error":"x"}`,
		"GET /api/alerts":                               `{"firing":[{"key":"node_down/n1","kind":"node_down"}],"pending":[{"key":"p"}]}`,
		"GET /api/apps/shop--prod--web":                 `{"app":{"image":"r/web:3","source":{"repo":"https://g/x","ref":"main"},"services":[{"name":"web","domains":["shop.example.com"]}]}}`,
		"GET /api/apps/shop--prod--fol":                 `{"app":{"image":"r/web:3","source":{"from_app":"shop--prod--web"}}}`,
		"GET /api/apps/shop--prod--web/status":          `[{"id":"a1","service":"web","status":"running","healthy":true,"version":3}]`,
		"GET /api/apps/shop--prod--web/deploys":         `[{"seq":4,"by":"jana","current":true}]`,
		"GET /api/addons/shop--prod--pg/status":         `[{"id":"b1","service":"db","status":"running"}]`,
		"GET /api/apps/shop--prod--web/session-access":  `{"require_reason":true}`,
		"GET /api/addons/shop--prod--pg/session-access": `{"require_approval":true,"request":{"id":"r1"}}`,
		"GET /api/apps/shop--prod--web/builds":          `[]`,
	})
	u, ctx := uiFor(t), context.Background()
	if me, err := u.Me(ctx); err != nil || me != (tui.User{Name: "jana", Role: "deployer"}) {
		t.Fatal(me, err)
	}
	if ps, err := u.Projects(ctx); err != nil || len(ps) != 1 || ps[0].Count["prod"] != 3 {
		t.Fatal(ps, err)
	}
	if l, err := u.Usage(ctx, "shop", "prod"); err != nil || len(l.Rows) != 1 || l.Rows[0].AddonKind != "postgres" || *l.Rows[0].CPU != 3 || l.MetricsError != "x" {
		t.Fatal(l, err)
	}
	if as, err := u.Alerts(ctx); err != nil || len(as) != 1 || as[0].Rule != "node_down" {
		t.Fatal(as, err)
	}
	web, pg := tui.Target{Kind: tui.KindApp, ID: "shop--prod--web"}, tui.Target{Kind: tui.KindAddon, ID: "shop--prod--pg"}
	if d, err := u.Detail(ctx, web); err != nil || d.Instances[0].Health != "healthy" || d.Deploys[0].Seq != 4 || d.App.Domain != "https://shop.example.com" || !d.App.Build {
		t.Fatal(d, err)
	}
	if d, err := u.Detail(ctx, pg); err != nil || len(d.Instances) != 1 {
		t.Fatal(d, err)
	}
	if a, err := u.App(ctx, "shop--prod--fol"); err != nil || a.Build {
		t.Fatal("an app that follows another one's builds is redeployed", a, err)
	}
	if need, err := u.ShellNeedsReason(ctx, web); err != nil || !need {
		t.Fatal(need, err)
	}
	if need, err := u.ShellNeedsReason(ctx, pg); err != nil || need {
		t.Fatal("a request waits already", need, err)
	}
	if _, err := u.RollbackTarget(ctx, web.ID); err == nil || !strings.Contains(err.Error(), "no earlier successful build") {
		t.Fatal(err)
	}
}

// statusAPI answers every request with one status and body.
func statusAPI(t *testing.T, code int, body string) *http.Request {
	var last http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			last = *r
		}
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	return &last
}

func TestUIDeployRefused(t *testing.T) {
	for _, c := range []struct {
		code      int
		body, msg string
	}{
		{202, `{"message":"waits for approval","approval":{"id":"a1"}}`, "waits for approval; it is applied when approved (flotila approvals)"},
		{403, `{"error":"needs the role deployer"}`, "needs the role deployer"},
		{423, `{"error":"frozen","code":"frozen"}`, "frozen"},
		{428, `{"error":"say why","code":"reason_required"}`, "say why"},
	} {
		last := statusAPI(t, c.code, c.body)
		_, err := uiFor(t).Deploy(context.Background(), "shop--prod--web", false, "hotfix", func(string) {})
		var e *tui.Error
		if !errors.As(err, &e) || e.Code != c.code || e.Msg != c.msg {
			t.Fatalf("%d: %#v", c.code, err)
		}
		if last.Method != "PATCH" || last.Header.Get("X-Flotila-Reason") != "hotfix" {
			t.Fatalf("%d: %s, reason %q", c.code, last.Method, last.Header.Get("X-Flotila-Reason"))
		}
	}
}

// Leaving ends the wait for a build that never finishes.
func TestUIDeployEndsWithItsContext(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/apps/shop--prod--web/build": `{"build_id":"7"}`,
		"GET /api/apps/shop--prod--web/builds": `[{"id":"7","status":"running"}]`,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := uiFor(t).Deploy(ctx, "shop--prod--web", true, "", func(s string) {
		if s != "build 7 is running" {
			t.Error(s)
		}
		time.AfterFunc(50*time.Millisecond, cancel)
	})
	if !errors.Is(err, context.Canceled) || f.body["POST /api/apps/shop--prod--web/build"] != `{"ref":""}` {
		t.Fatal(err, f.body)
	}
}

func TestUILogs(t *testing.T) {
	ended := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			io.WriteString(w, `[{"id":"a1","service":"web","status":"running"},{"id":"a2","service":"web","status":"running"},{"id":"a0","service":"web","status":"complete"}]`)
			return
		}
		io.WriteString(w, "from "+r.URL.Query().Get("alloc")+"\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		ended <- struct{}{}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	for inst, want := range map[string]int{"": 2, "a0": 1} {
		ctx, cancel := context.WithCancel(context.Background())
		var mu sync.Mutex
		var got []string
		err := uiFor(t).Logs(ctx, tui.Target{Kind: tui.KindApp, ID: "shop--prod--web"}, inst, func(l string) {
			mu.Lock()
			defer mu.Unlock()
			if got = append(got, l); len(got) == want {
				cancel()
			}
		})
		cancel()
		if err != nil || len(got) != want || inst == "a0" && got[0] != "from a0" || inst == "" && !strings.HasPrefix(got[0], "web/a") {
			t.Fatal(inst, got, err)
		}
		for range want {
			select {
			case <-ended:
			case <-time.After(3 * time.Second):
				t.Fatal("a stream runs on")
			}
		}
	}
}

// Quitting right after yes still sends the deploy.
func TestUIDeploySentWhenQuitting(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{"PATCH /api/apps/shop--prod--web": `{"eval_id":"e"}`})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := uiFor(t).Deploy(ctx, "shop--prod--web", false, "", func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !strings.Contains(f.body["PATCH /api/apps/shop--prod--web"], "restarted") {
		t.Fatal(f.calls)
	}
}

// Ctrl-C ends a shell that does not connect.
func TestUIShellInterrupted(t *testing.T) {
	asked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	go func() {
		<-asked
		syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	}()
	err := uiFor(t).Shell(context.Background(), tui.Target{Kind: tui.KindApp, ID: "shop--prod--web"}, "", "")
	if err == nil || err.Error() != "the shell was cancelled" {
		t.Fatal(err)
	}
}
