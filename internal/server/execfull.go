package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/hashicorp/nomad/api"
)

// Nomad's exec drops what it has not sent yet when the command ends: the
// last megabyte of a big output, sometimes less (nomad alloc exec does the
// same). execFull therefore keeps the command's shell alive until its whole
// output is here: the shell prints a marker with the exit code at the end
// of stdout and stderr, and ends once both have arrived.
//
// About one time in a hundred it also answers at once with exit code 0 and
// no output, for a command that has not started. So the shell first says
// that it runs and waits for a line on stdin before it starts the command:
// without that line nothing has run, and execFull tries again.

// execHold is the shell's script without stdin: it waits for stdin's end,
// which execFull sends when it has both markers.
const execHold = `m=$1; shift; printf '%s>' "$m"; read -r _ || exit 1; "$@" </dev/null; c=$?
printf '%s%03d' "$m" "$c"; printf '%s%03d' "$m" "$c" >&2
while read -r _; do :; done; exit $c`

// execLinger is the same for a command that gets the caller's stdin, whose
// end is the command's to see: execFull leaves, the shell ends by itself.
const execLinger = `m=$1; shift; printf '%s>' "$m"; read -r _ || exit 1; "$@"; c=$?
printf '%s%03d' "$m" "$c"; printf '%s%03d' "$m" "$c" >&2
exec sleep 60 >/dev/null 2>&1`

// execTries: how often a command that did not start is tried.
const execTries = 4

var errNotStarted = errors.New("the command did not start: try again")

// execFull runs cmd in a task without a terminal and returns its exit code
// once its whole output is written to stdout and stderr. stdin nil: none.
// An image without a shell runs cmd directly.
func (s *Server) execFull(ctx context.Context, al *api.Allocation, task string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	run := func(ctx context.Context, cmd []string, in io.Reader, out, errOut io.Writer) (int, error) {
		return s.nomad.Allocations().Exec(ctx, al, task, false, cmd, in, out, errOut, nil, nil)
	}
	return execWhole(ctx, run, cmd, stdin, stdout, stderr)
}

type execRun func(ctx context.Context, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)

func execWhole(ctx context.Context, run execRun, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	for try := 1; ; try++ {
		code, err := execShell(ctx, run, cmd, stdin, stdout, stderr)
		if !errors.Is(err, errNotStarted) || try == execTries {
			return code, err
		}
	}
}

func execShell(ctx context.Context, run execRun, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	rnd := make([]byte, 12)
	rand.Read(rnd)
	mark := "flotila-end-" + hex.EncodeToString(rnd) + ":"
	shCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	hold, release := io.Pipe()
	defer release.Close()
	var ends atomic.Int32
	done := func() {
		if ends.Add(1) < 2 {
			return
		}
		if stdin == nil {
			release.Close()
		} else {
			cancel()
		}
	}
	out := &endWriter{w: stdout, mark: []byte(mark), start: []byte(mark + ">"), started: make(chan struct{}), done: done}
	errOut := &endWriter{w: stderr, mark: []byte(mark), done: done}
	script, in := execHold, io.Reader(hold)
	if stdin != nil {
		script, in = execLinger, stdin
	}
	in = &gatedReader{r: io.MultiReader(strings.NewReader("\n"), in), open: out.started, ctx: shCtx}
	code, err := run(shCtx, append([]string{"/bin/sh", "-c", script, "sh", mark}, cmd...), in, out, errOut)
	if ends.Load() == 2 {
		return out.code, nil
	}
	if out.start != nil && ctx.Err() == nil { // the command never ran, stdin is untouched
		cancel()
		if err == nil && code != 126 && code != 127 {
			return 0, errNotStarted
		}
		if stdin == nil {
			stdin = bytes.NewReader(nil)
		}
		return run(ctx, cmd, stdin, stdout, stderr) // no shell in the image
	}
	out.flush()
	errOut.flush()
	return code, err
}

// gatedReader gives nothing, not even its end, before open is closed.
type gatedReader struct {
	r    io.Reader
	open <-chan struct{}
	ctx  context.Context
}

func (g *gatedReader) Read(p []byte) (int, error) {
	select {
	case <-g.open:
		return g.r.Read(p)
	case <-g.ctx.Done():
		return 0, io.EOF
	}
}

// endWriter passes on what is written up to the marker, and holds back what
// may be the marker's beginning. With start, nothing is passed on before it.
type endWriter struct {
	w    io.Writer
	mark []byte
	done func()
	buf  []byte
	seen bool
	code int

	start   []byte // nil once seen
	started chan struct{}
}

func (e *endWriter) Write(p []byte) (int, error) {
	if e.seen {
		return len(p), nil
	}
	e.buf = append(e.buf, p...)
	if e.start != nil {
		i := bytes.Index(e.buf, e.start)
		if i < 0 {
			return len(p), nil
		}
		e.buf = e.buf[i+len(e.start):]
		e.start = nil
		close(e.started)
	}
	keep := 0
	if i := bytes.Index(e.buf, e.mark); i >= 0 {
		keep = len(e.buf) - i
	} else {
		for keep = min(len(e.mark)-1, len(e.buf)); keep > 0 && !bytes.HasSuffix(e.buf, e.mark[:keep]); keep-- {
		}
	}
	if n := len(e.buf) - keep; n > 0 {
		if _, err := e.w.Write(e.buf[:n]); err != nil {
			return 0, err
		}
		e.buf = append(e.buf[:0], e.buf[n:]...)
	}
	if len(e.buf) >= len(e.mark)+3 {
		e.code, _ = strconv.Atoi(string(e.buf[len(e.mark):][:3]))
		e.seen = true
		e.done()
	}
	return len(p), nil
}

func (e *endWriter) flush() {
	if !e.seen && len(e.buf) > 0 {
		e.w.Write(e.buf)
		e.buf = nil
	}
}
