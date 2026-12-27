package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// screenBuf is a terminal's output.
type screenBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *screenBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *screenBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type panicking struct{ *fake }

func (panicking) App(context.Context, string) (App, error) { panic("boom") }

func TestRun(t *testing.T) {
	run := func(c Client, seen, keys string, then func()) (string, error) {
		t.Helper()
		in, typed := io.Pipe()
		defer typed.Close()
		out := &screenBuf{}
		res := make(chan error, 1)
		go func() {
			res <- Run(context.Background(), c, "x", "", "", tea.WithInput(in), tea.WithOutput(out), tea.WithWindowSize(100, 30),
				tea.WithEnvironment([]string{"TERM=xterm", "SSH_TTY=x", "TERM_PROGRAM=x"}))
		}()
		for end := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), seen); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("no %q in %q", seen, out.String())
			}
		}
		if keys != "" {
			typed.Write([]byte(keys))
		}
		then()
		select {
		case err := <-res:
			return out.String(), err
		case <-time.After(5 * time.Second):
			t.Fatal("the UI does not end")
			return "", nil
		}
	}
	restored := func(s string) {
		t.Helper()
		if on, off := strings.LastIndex(s, "\x1b[?1049h"), strings.LastIndex(s, "\x1b[?1049l"); on < 0 || off < on {
			t.Fatalf("the alternate screen is left on: %q", s)
		}
		if strings.LastIndex(s, "\x1b[?25h") < strings.LastIndex(s, "\x1b[?25l") {
			t.Fatal("the cursor is left hidden")
		}
	}
	before := runtime.NumGoroutine()

	f := newFake()
	s, err := run(f, "ghost", "l", func() { time.Sleep(100 * time.Millisecond); syscall.Kill(syscall.Getpid(), syscall.SIGTERM) })
	if restored(s); !errors.Is(err, ErrTerminated) {
		t.Fatal(err)
	}
	select {
	case <-f.logsEnded:
	default:
		t.Fatal("the log stream runs on after the end")
	}
	s, err = run(newFake(), "ghost", "q", func() {})
	if restored(s); err != nil {
		t.Fatal(err)
	}
	s, err = run(panicking{newFake()}, "ghost", "d", func() {})
	if restored(s); !errors.Is(err, tea.ErrProgramPanic) {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); runtime.NumGoroutine() > before+1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) { // +1: os/signal's own
			b := make([]byte, 1<<16)
			t.Fatalf("%d goroutines, %d before:\n%s", runtime.NumGoroutine(), before, b[:runtime.Stack(b, true)])
		}
	}
}
