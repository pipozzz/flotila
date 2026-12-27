package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A fake API whose proxy endpoint echoes the bytes upper-cased.
func TestProxy(t *testing.T) {
	var paths []string
	up := websocket.Upgrader{Subprotocols: []string{"flotila"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		paths = append(paths, r.URL.RequestURI())
		switch r.URL.Path {
		case "/api/addons/shop--prod--pg":
			io.WriteString(w, `{"kind":"postgres"}`)
		case "/api/addons/shop--prod--pg/proxy":
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			for {
				typ, b, err := c.ReadMessage()
				if err != nil {
					return
				}
				c.WriteMessage(typ, bytes.ToUpper(b))
			}
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")

	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- runProxy(ctx, []string{"shop/prod/pg", "-p", "0", "-member", "1"}, func(a net.Addr) { addr <- a })
	}()
	var a net.Addr
	select {
	case a = <-addr:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	for range 2 { // two local connections, each its own tunnel
		c, err := net.Dial("tcp", a.String())
		if err != nil {
			t.Fatal(err)
		}
		c.Write([]byte("select 1"))
		buf := make([]byte, 8)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "SELECT 1" {
			t.Fatalf("echo %q %v", buf, err)
		}
		c.Close()
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(paths, " "), "/api/addons/shop--prod--pg/proxy?member=1") {
		t.Fatalf("paths %v", paths)
	}
	// An unknown target.
	if err := runProxy(context.Background(), []string{"shop/prod/nope"}, nil); err == nil || !strings.Contains(err.Error(), "no such") {
		t.Fatalf("unknown: %v", err)
	}
}

// A redpanda tunnel listens on 9092 only: the broker advertises
// 127.0.0.1:9092 to clients of the proxy. The kind comes from the API's
// nested record.
func TestProxyRedpandaPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/addons/shop--prod--events" {
			io.WriteString(w, `{"addon":{"kind":"redpanda"}}`)
			return
		}
		w.WriteHeader(404)
		io.WriteString(w, `{"error":"not found"}`)
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	err := runProxy(context.Background(), []string{"shop/prod/events", "-p", "19092"}, nil)
	if err == nil || !strings.Contains(err.Error(), "must be 9092") {
		t.Fatalf("other port: %v", err)
	}
}
