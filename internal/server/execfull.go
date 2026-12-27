package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"strconv"
	"sync/atomic"

	"github.com/hashicorp/nomad/api"
)

// Nomad's exec drops what it has not sent yet when the command ends: the
// last megabyte of a big output, sometimes less (nomad alloc exec does the
// same). execFull therefore keeps the command's shell alive until its whole
// output is here: the shell prints a marker with the exit code at the end
// of stdout and stderr, and ends once both have arrived.

// execHold is the shell's script without stdin: it waits for stdin's end,
// which execFull sends when it has both markers.
const execHold = `m=$1; shift; "$@" </dev/null; c=$?
printf '%s%03d' "$m" "$c"; printf '%s%03d' "$m" "$c" >&2
while read -r _; do :; done; exit $c`

// execLinger is the same for a command that gets the caller's stdin, whose
// end is the command's to see: execFull leaves, the shell ends by itself.
const execLinger = `m=$1; shift; "$@"; c=$?
printf '%s%03d' "$m" "$c"; printf '%s%03d' "$m" "$c" >&2
exec sleep 60 >/dev/null 2>&1`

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
	script := execHold
	if stdin != nil {
		// Checked first: a failed start may have taken some of stdin.
		if code, err := run(ctx, []string{"/bin/sh", "-c", ":"}, bytes.NewReader(nil), io.Discard, io.Discard); err != nil || code != 0 {
			return run(ctx, cmd, stdin, stdout, stderr)
		}
		script = execLinger
	}
	rnd := make([]byte, 12)
	rand.Read(rnd)
	mark := "flotila-end-" + hex.EncodeToString(rnd) + ":"
	ctx, cancel := context.WithCancel(ctx)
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
	out, errOut := &endWriter{w: stdout, mark: []byte(mark), done: done}, &endWriter{w: stderr, mark: []byte(mark), done: done}
	in := stdin
	if in == nil {
		in = hold
	}
	code, err := run(ctx, append([]string{"/bin/sh", "-c", script, "sh", mark}, cmd...), in, out, errOut)
	if ends.Load() == 2 {
		return out.code, nil
	}
	if stdin == nil && !out.any && (code == 126 || code == 127) || stdin == nil && err != nil && ctx.Err() == nil && !out.any && !errOut.any {
		return run(ctx, cmd, bytes.NewReader(nil), stdout, stderr) // no shell in the image
	}
	out.flush()
	errOut.flush()
	return code, err
}

// endWriter passes on what is written up to the marker, and holds back what
// may be the marker's beginning.
type endWriter struct {
	w    io.Writer
	mark []byte
	done func()
	buf  []byte
	any  bool // something was passed on
	seen bool
	code int
}

func (e *endWriter) Write(p []byte) (int, error) {
	if e.seen {
		return len(p), nil
	}
	e.buf = append(e.buf, p...)
	keep := 0
	if i := bytes.Index(e.buf, e.mark); i >= 0 {
		keep = len(e.buf) - i
	} else {
		for keep = min(len(e.mark)-1, len(e.buf)); keep > 0 && !bytes.HasSuffix(e.buf, e.mark[:keep]); keep-- {
		}
	}
	if n := len(e.buf) - keep; n > 0 {
		e.any = true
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
