package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// localRun runs the command on this machine; like Nomad's exec it loses
// the end of the output when the command ends (here: what the last write
// held), unless the command waits.
func localRun(ctx context.Context, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	in, err := c.StdinPipe()
	if err != nil {
		return 0, err
	}
	go func() { io.Copy(in, stdin); in.Close() }()
	c.Stdout, c.Stderr = stdout, stderr
	c.WaitDelay = time.Second
	err = c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		return ee.ExitCode(), nil
	}
	return 0, err
}

func TestExecWhole(t *testing.T) {
	big := strings.Repeat("flotila-end-", 100000)
	for name, c := range map[string]struct {
		cmd      []string
		in       io.Reader
		out, err string
		code     int
	}{
		"plain":        {[]string{"echo", "a b", "c"}, nil, "a b c\n", "", 0},
		"stderr, code": {[]string{"sh", "-c", "printf x; printf y >&2; exit 3"}, nil, "x", "y", 3},
		"no input":     {[]string{"cat"}, nil, "", "", 0},
		"input":        {[]string{"cat"}, strings.NewReader(big), big, "", 0},
		"input, code":  {[]string{"sh", "-c", "cat; exit 255"}, strings.NewReader("i"), "i", "", 255},
	} {
		start := time.Now()
		var out, errOut bytes.Buffer
		code, err := execWhole(context.Background(), localRun, c.cmd, c.in, &out, &errOut)
		if err != nil || code != c.code || out.String() != c.out || errOut.String() != c.err {
			t.Errorf("%s: %d %v, %d bytes, stderr %q", name, code, err, out.Len(), errOut.String())
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s took %s", name, d)
		}
	}
	// No shell in the image: the command itself.
	noShell := func(ctx context.Context, cmd []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		if cmd[0] == "/bin/sh" {
			return 127, nil
		}
		return localRun(ctx, cmd, stdin, stdout, stderr)
	}
	for _, in := range []io.Reader{nil, strings.NewReader("")} {
		var out bytes.Buffer
		if code, err := execWhole(context.Background(), noShell, []string{"echo", "x"}, in, &out, io.Discard); code != 0 || err != nil || out.String() != "x\n" {
			t.Errorf("no shell: %d %v %q", code, err, out.String())
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := execWhole(ctx, localRun, []string{"sleep", "30"}, nil, io.Discard, io.Discard); err == nil {
		t.Error("a timeout is an error")
	}
}

func TestEndWriter(t *testing.T) {
	text := "abmarkab" + "mark:007ignored"
	for n := 1; n <= len(text); n++ { // in chunks of n bytes
		var out bytes.Buffer
		ends := 0
		e := &endWriter{w: &out, mark: []byte("mark:"), done: func() { ends++ }}
		for i := 0; i < len(text); i += n {
			e.Write([]byte(text[i:min(i+n, len(text))]))
		}
		if out.String() != "abmarkab" || e.code != 7 || ends != 1 {
			t.Fatalf("chunks of %d: %q code %d ends %d", n, out.String(), e.code, ends)
		}
	}
	var out bytes.Buffer
	e := &endWriter{w: &out, mark: []byte("mark:"), done: func() {}}
	e.Write([]byte("xmar"))
	e.flush()
	if out.String() != "xmar" {
		t.Fatalf("flush: %q", out.String())
	}
}
