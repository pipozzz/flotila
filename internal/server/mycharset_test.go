package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every call of the mysql and mariadb clients names the character set.
func TestMyCharset(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, `"MYSQL_PWD="`) {
				n++
				if !strings.Contains(line, "myCharset") {
					t.Errorf("%s:%d: the client runs without myCharset", f, i+1)
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("no client calls found")
	}
}
