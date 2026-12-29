package render

import (
	"io"
	"os/exec"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestSetCommand(t *testing.T) {
	for _, c := range []struct {
		shell          bool
		entry, command []string
		want           map[string]any
	}{
		{false, nil, []string{"node", "a.js"}, map[string]any{"command": "node", "args": []string{"a.js"}}},
		{false, []string{"sh", "-c"}, []string{"a\nb\n"}, map[string]any{"entrypoint": []string{"sh", "-c"}, "args": []string{"a\nb\n"}}},
		{true, nil, []string{"npm run x"}, map[string]any{"command": "npm run x"}},
		{true, nil, []string{"node", "-e", "it's ${X}"}, map[string]any{"command": `exec node -e 'it'\''s $${X}'`}},
		{true, []string{"/bin/tini"}, []string{"node", "a.js"}, map[string]any{"entrypoint": []string{"/bin/tini"}, "command": "node", "args": []string{"a.js"}}},
	} {
		task := api.NewTask("app", "docker")
		setCommand(task, c.shell, c.entry, c.command)
		if !reflect.DeepEqual(task.Config, c.want) {
			t.Errorf("%v %v: %v, want %v", c.shell, c.command, task.Config, c.want)
		}
	}
	// The words arrive as given.
	out, err := exec.Command("sh", "-c", "exec "+shellJoin([]string{"printf", "[%s]", "a b", "it's", "$HOME", "", "*"})).Output()
	if err != nil || string(out) != "[a b][it's][$HOME][][*]" {
		t.Errorf("read back: %q %v", out, err)
	}
}

// Batch scripts and shell commands end a second after their last output
// with their own exit code, and a stop signal reaches the command.
func TestBatchLingers(t *testing.T) {
	run := func(line string) (string, int, time.Duration) {
		t.Helper()
		start := time.Now()
		cmd := exec.Command("sh", "-c", line)
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode(), time.Since(start)
	}
	out, code, d := run(batchScript("set -e; trap 'echo bye' EXIT; echo a; (exit 3); echo never # comment")[0])
	if out != "a\nbye\n" || code != 3 || d < time.Second {
		t.Errorf("script: %q, exit %d after %s", out, code, d)
	}
	config := func(shell bool, entry []string, command ...string) map[string]any {
		task := api.NewTask("app", "docker")
		setBatchCommand(task, shell, entry, command)
		return task.Config
	}
	line := config(false, nil, "/bin/sh", "-c", "echo $0-ran; exit 4")["args"].([]string)[1]
	if out, code, d = run(line); !strings.HasSuffix(out, "-ran\n") || code != 4 || d < time.Second {
		t.Errorf("sh -c: %q, exit %d after %s", out, code, d)
	}
	if l := config(false, []string{"/bin/sh", "-c"}, "echo x")["command"].(string); !strings.Contains(l, "echo x\n") || !strings.Contains(l, "sleep 1") {
		t.Errorf("entrypoint sh -c: %s", l)
	}
	// Railpack's images: the command replaces its shell.
	if out, code, _ = run(config(true, nil, "printf", "%s", "a b")["command"].(string)); out != "a b" || code != 0 {
		t.Errorf("shell entrypoint: %q, exit %d", out, code)
	}
	// No shell, or arguments of the shell's own: as given.
	for _, c := range [][]string{{"node", "a.js"}, {"sh", "-c", "echo $1", "sh", "x"}, {"sh", "a.sh"}} {
		if got := config(false, nil, c...); !reflect.DeepEqual(got, map[string]any{"command": c[0], "args": c[1:]}) {
			t.Errorf("%v: %v", c, got)
		}
	}
	cmd := exec.Command("sh", "-c", lingering(`trap 'echo stopping; exit 7' TERM; echo up; while :; do sleep 0.1; done`))
	pipe, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 3)
	io.ReadFull(pipe, b)
	cmd.Process.Signal(syscall.SIGTERM)
	rest, _ := io.ReadAll(pipe)
	cmd.Wait()
	if string(b)+string(rest) != "up\nstopping\n" || cmd.ProcessState.ExitCode() != 7 {
		t.Errorf("stopped: %q, exit %d", rest, cmd.ProcessState.ExitCode())
	}
}
