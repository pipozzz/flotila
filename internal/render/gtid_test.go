package render

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every mysqldump the app's user runs leaves the GTIDs out, or it fails on
// a database with replicas.
func TestMysqldumpWithoutGTID(t *testing.T) {
	// (a replica's copy, ha.go, runs as root and wants the GTIDs)
	call := regexp.MustCompile(`mysqldump["\s]`)
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "ha.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if code, _, _ := strings.Cut(line, "// "); !call.MatchString(code) {
				continue
			}
			n++
			if !strings.Contains(line, "noGTID") && !strings.Contains(line, "--set-gtid-purged=OFF") {
				t.Errorf("%s:%d: mysqldump without noGTID", f, i+1)
			}
		}
	}
	if n < 5 {
		t.Fatalf("%d calls found", n)
	}
}
