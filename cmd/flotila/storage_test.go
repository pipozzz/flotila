package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStorageConfig(t *testing.T) {
	f := filepath.Join(t.TempDir(), "node.json")
	for in, want := range map[string]string{
		`{"node_id":"n","servers":["10.0.0.1"],"role":"node_a","password":"p"}`:                        "",
		`{"node_id":"n","servers":["db.example"],"role":"node_a","password":"p"}`:                      "not an IP address",
		`{"node_id":"n","servers":["10.0.0.1"],"role":"node_a"}`:                                       "required",
		`{"node_id":"n","servers":["10.0.0.1"],"role":"node_a","password":"p","local":"0.0.0.0:6432"}`: "loopback",
	} {
		os.WriteFile(f, []byte(in), 0o600)
		c, err := readStorageConfig(f)
		if want == "" && (err != nil || c.Database != "shared") || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", in, err)
		}
	}
	dir := filepath.Join(t.TempDir(), "state")
	if len(learntServers(dir)) != 0 {
		t.Error("servers from nowhere")
	}
	writeServers(dir, []string{"10.0.0.1", "10.0.0.3"})
	if l := learntServers(dir); !slices.Equal(l, []string{"10.0.0.1", "10.0.0.3"}) {
		t.Error(l)
	}
}

func TestStorageCSI(t *testing.T) {
	dir, err := os.MkdirTemp("", "csi") // a short path: a socket's is limited
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", dir+"/node")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- storageCSI(ctx, dir+"/csi", dir+"/node") }()
	var c net.Conn
	for range 50 {
		if c, err = net.Dial("unix", dir+"/csi"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("hi"))
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hi" {
		t.Fatal(string(b), err)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}
