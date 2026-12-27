package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
)

// flotila exec -- CMD in a script: the words as they are, stdin and its
// end, stderr apart, the exit status.
func TestExecCommand(t *testing.T) {
	var old, drop atomic.Bool
	up := websocket.Upgrader{Subprotocols: []string{"flotila"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/exec") {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("alloc") != "abcdef12" || q.Get("tty") != "false" || !slices.Equal(q["cmd"], []string{"node", "a.js", "x y"}) {
			t.Errorf("query %v", q)
		}
		h := http.Header{"X-Flotila-Command": {"1"}}
		if old.Load() {
			h = nil
		}
		c, err := up.Upgrade(w, r, h)
		if err != nil {
			return
		}
		defer c.Close()
		var in strings.Builder
		for {
			typ, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			if typ == websocket.BinaryMessage {
				in.Write(b)
				if old.Load() {
					t.Errorf("input sent to an older server: %q", b)
				}
			} else if string(b) == `{"eof":true}` {
				break
			}
		}
		c.WriteMessage(websocket.BinaryMessage, []byte("got "+in.String()))
		c.WriteMessage(websocket.TextMessage, []byte(`{"stderr":"b29wcwo="}`)) // oops
		if !drop.Load() {
			c.WriteMessage(websocket.TextMessage, []byte(`{"exit":3}`))
		}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "t")
	t.Setenv("HOME", t.TempDir())

	run := func() (string, string, error) {
		dir := t.TempDir()
		std := []*os.File{os.Stdin, os.Stdout, os.Stderr}
		defer func() { os.Stdin, os.Stdout, os.Stderr = std[0], std[1], std[2] }()
		var fs [3]*os.File
		for i := range fs {
			f, err := os.Create(dir + "/" + string(rune('0'+i)))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			fs[i] = f
		}
		fs[0].WriteString("input")
		fs[0].Seek(0, io.SeekStart)
		os.Stdin, os.Stdout, os.Stderr = fs[0], fs[1], fs[2]
		err := cmdExec([]string{"-a", "shop/prod/web", "-i", "abcdef12", "--", "node", "a.js", "x y"})
		out, _ := os.ReadFile(dir + "/1")
		errOut, _ := os.ReadFile(dir + "/2")
		return string(out), string(errOut), err
	}
	out, errOut, err := run()
	var code exitCode
	if !errors.As(err, &code) || code != 3 || out != "got input" || errOut != "oops\n" {
		t.Errorf("out %q, stderr %q, err %v", out, errOut, err)
	}
	drop.Store(true)
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "closed before") {
		t.Errorf("dropped connection: %v", err)
	}
	old.Store(true)
	drop.Store(false)
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "upgrade it") {
		t.Errorf("older server: %v", err)
	}
}
