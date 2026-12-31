package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scripts with a fake rclone: which commands they run, and that a listing
// or a copy that fails fails the run, while a missing directory does not.
func TestStorageCopyScripts(t *testing.T) {
	dir := t.TempDir()
	fake := `#!/bin/sh
echo "$*" >> "$LOG"
case "$*" in
  "lsf --dirs-only"*) [ -z "$DAYS_RC" ] || exit "$DAYS_RC"; printf '1000/\nx1/\n99999999999/\n';;
  "size"*) echo '{"count":1,"bytes":2}';;
  "copy "*deleted/1000*) exit "${COPY_RC:-0}";;
  "lsf --max-depth"*) exit "${PROBE_RC:-0}";;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "rclone"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(script string, env ...string) (string, string, error) {
		log := filepath.Join(dir, "log")
		os.Remove(log)
		// Its files in the test's own directory.
		c := exec.Command("/bin/sh", "-c", "set -e\n"+strings.ReplaceAll(script, "/tmp/", dir+"/"))
		c.Env = append([]string{"PATH=" + dir + ":" + os.Getenv("PATH"), "LOG=" + log, "BUCKET=b", "COPY=c/p", "VOLUMES=v1 v2"}, env...)
		out, err := c.CombinedOutput()
		calls, _ := os.ReadFile(log)
		return string(out), string(calls), err
	}

	out, calls, err := run(storageCopyScript())
	if err != nil || !strings.Contains(out, RepoLine+`{"count":1`) {
		t.Fatalf("%v %s", err, out)
	}
	if !strings.Contains(calls, "purge copy:c/p/deleted/1000\n") || strings.Count(calls, "purge") != 1 {
		t.Errorf("only days past the limit are removed:\n%s", calls)
	}
	out, calls, err = run(storageRestoreScript())
	a, b, c := strings.Index(calls, "copy copy:c/p/current files:b"), strings.Index(calls, "copy copy:c/p/deleted/99999999999 "), strings.Index(calls, "copy copy:c/p/deleted/1000 ")
	if err != nil || a < 0 || b < a || c < b || strings.Contains(calls, "x1") {
		t.Fatalf("the newest first: %v %s\n%s", err, out, calls)
	}

	for _, x := range []struct {
		env string
		ok  bool
	}{{"PROBE_RC=1", false}, {"DAYS_RC=1", false}, {"DAYS_RC=3", true}, {"COPY_RC=1", false}, {"COPY_RC=3", true}} {
		if out, _, err := run(storageRestoreScript(), x.env); (err == nil) != x.ok {
			t.Errorf("restore with %s: %v %s", x.env, err, out)
		}
		if strings.HasPrefix(x.env, "COPY") {
			continue
		}
		if out, _, err := run(storageCopyScript(), x.env); (err == nil) != x.ok {
			t.Errorf("copy with %s: %v %s", x.env, err, out)
		}
	}
}
