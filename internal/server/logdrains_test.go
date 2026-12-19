package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSendDrainTest(t *testing.T) {
	var got []*http.Request
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, bodies = append(got, r), append(bodies, string(b))
		if r.Header.Get("Authorization") == "Bearer bad" {
			w.WriteHeader(401)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	line := map[string]any{"message": "flotila log drain test", "project": "shop", "timestamp": "2026-01-01T00:00:00Z"}
	now := time.Now()
	for _, d := range []*app.LogDrain{
		{Project: "shop", Name: "h", Kind: app.DrainHTTP, URL: srv.URL + "/in", Token: "tok"},
		{Project: "shop", Name: "l", Kind: app.DrainLoki, URL: srv.URL + "/", User: "u", Password: "p", Tenant: "t1"},
		{Project: "shop", Name: "d", Kind: app.DrainDatadog, URL: srv.URL + "/api/v2/logs", Token: "key"},
		{Project: "shop", Name: "b", Kind: app.DrainBetterStack, URL: srv.URL, Token: "src"},
	} {
		if err := sendDrainTest(ctx, d, maps.Clone(line), now); err != nil {
			t.Fatalf("%s: %v", d.Kind, err)
		}
	}
	if got[0].URL.Path != "/in" || got[0].Header.Get("Authorization") != "Bearer tok" || !strings.HasSuffix(bodies[0], "}\n") {
		t.Fatalf("http: %v %q", got[0].Header, bodies[0])
	}
	if u, p, _ := got[1].BasicAuth(); got[1].URL.Path != "/loki/api/v1/push" || u != "u" || p != "p" || got[1].Header.Get("X-Scope-OrgID") != "t1" || !strings.Contains(bodies[1], `"streams"`) {
		t.Fatalf("loki: %v %s", got[1].URL, bodies[1])
	}
	if got[2].Header.Get("DD-API-KEY") != "key" || got[2].Header.Get("Authorization") != "" {
		t.Fatalf("datadog: %v", got[2].Header)
	}
	var bs map[string]any
	if json.Unmarshal([]byte(bodies[3]), &bs); bs["dt"] == nil {
		t.Fatalf("betterstack: %s", bodies[3])
	}
	err := sendDrainTest(ctx, &app.LogDrain{Kind: app.DrainHTTP, URL: srv.URL, Token: "bad"}, maps.Clone(line), now)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("401: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	recv := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		l, _ := bufio.NewReader(c).ReadString('\n')
		recv <- l
	}()
	if err := sendDrainTest(ctx, &app.LogDrain{Project: "shop", Kind: app.DrainSyslog, URL: "tcp://" + ln.Addr().String()}, maps.Clone(line), now); err != nil {
		t.Fatal(err)
	}
	if l := <-recv; !strings.HasPrefix(l, "<134>1 ") || !strings.Contains(l, "flotila log drain test") {
		t.Fatalf("syslog %q", l)
	}
}
