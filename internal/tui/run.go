package tui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
)

// ErrTerminated: a signal ended the UI, not the user.
var ErrTerminated = errors.New("terminated")

// Run shows the UI until the user quits. Everything it started has ended
// when it returns, and the terminal is as it was, also after a signal or
// a panic (Bubble Tea recovers and restores it).
func Run(ctx context.Context, c Client, server, project, env string, opts ...tea.ProgramOption) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, c, server, project, env)
	p := tea.NewProgram(m, append([]tea.ProgramOption{tea.WithoutSignalHandler()}, opts...)...)

	// Bubble Tea's own handler ignores signals while a shell has the
	// terminal; ending ctx ends the shell first, then the UI (Init).
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(sigs)
	terminated := false
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case s := <-sigs:
				if s == syscall.SIGINT && m.shells.Load() > 0 {
					continue // the session's own business
				}
				terminated = true
				cancel()
				return
			case <-done:
				return
			}
		}
	}()
	_, err := p.Run()
	cancel()
	close(done)
	<-stopped
	// A deploy just confirmed still has to reach the server; all else ends
	// with ctx.
	for end := time.Now().Add(15 * time.Second); m.busy.Load() > 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if terminated && err == nil {
		return ErrTerminated
	}
	return err
}
