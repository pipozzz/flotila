package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// The build's push is tried again when the registry was away, and only then.
func TestBuildPushAgain(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := BuildJob(buildApp(app.BuilderDockerfile), "b1", "main", BuildOpts{Registry: "reg:5000", Insecure: true}).
		TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	i, j := strings.Index(script, "# up: "), strings.Index(script, "W=$(mktemp -d)")
	if i < 0 || j < i || !strings.Contains(script[i:j], "'http://reg:5000/v2/'") {
		t.Fatalf("no bk in the script:\n%s", script)
	}
	const away = `error: failed to solve: failed to push reg:5000/a:b1: unexpected status from HEAD request to http://reg:5000/v2/a/blobs/x: 503 Service Unavailable`
	for name, c := range map[string]struct {
		msg       string
		fails, rc int
		runs      int
	}{
		"first time":       {"", 0, 0, 1},
		"registry away":    {away, 1, 0, 2},
		"gone for good":    {away, 9, 7, 3},
		"compile error":    {"error: failed to solve: process make: exit code: 2", 9, 7, 1},
		"wrong login":      {"error: failed to solve: failed to push reg:5000/a:b1: 401 Unauthorized", 9, 7, 1},
		"503 of something": {"error: failed to solve: npm: 503 Service Unavailable", 9, 7, 1},
	} {
		d := t.TempDir()
		write := func(f, s string) {
			if err := os.WriteFile(filepath.Join(d, f), []byte("#!/bin/sh\n"+s), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write("buildctl-daemonless.sh", `echo x >> "$W/runs"; echo out; [ "$(wc -l < "$W/runs")" -gt "$FAILS" ] || { echo "$MSG" >&2; exit 7; }`)
		write("rootlesskit", "exit 0")
		write("wget", `echo "wget: server returned error: HTTP/1.1 401 Unauthorized" >&2; exit 1`)
		cmd := exec.Command(sh, "-c", "set -e\n"+script[i:j]+"\nbk build")
		cmd.Env = append(os.Environ(), "PATH="+d+":"+os.Getenv("PATH"), "W="+d, "MSG="+c.msg, "FAILS="+string(rune('0'+c.fails)))
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, _ := cmd.Output()
		runs, _ := os.ReadFile(filepath.Join(d, "runs"))
		if rc, n := cmd.ProcessState.ExitCode(), strings.Count(string(runs), "x"); rc != c.rc || n != c.runs {
			t.Errorf("%s: exit %d after %d runs, want %d after %d\n%s", name, rc, n, c.rc, c.runs, out)
		}
		if strings.Count(string(out), "out\n") != c.runs || c.msg != "" && !strings.Contains(stderr.String(), c.msg) {
			t.Errorf("%s: the log's streams: stdout %q stderr %q", name, out, stderr.String())
		}
	}
}
