package deploy

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// bootstrap.sh's --admin-allow check lets only real addresses and ranges
// through: a malformed one would make the edge's Caddyfile invalid.
func TestBootstrapAdminAllow(t *testing.T) {
	src, err := os.ReadFile("bootstrap.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^valid_admin_allow\(\) \{.*?^\}\n`).Find(src)
	if fn == nil {
		t.Fatal("valid_admin_allow not found in bootstrap.sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = "10.0.0." + string(rune('1'+i%9))
	}
	for v, want := range map[string]bool{
		"off": true, "private": true, "203.0.113.7": true, "203.0.113.0/24,198.51.100.7": true,
		"2001:db8::/32": true, "::1": true, "::ffff:1.2.3.4": true, "1:2:3:4:5:6:7:8": true, strings.Join(many[:20], ","): true,
		"999.1.1.1": false, "010.0.0.1": false, "1.2.3": false, "...": false, ":::": false,
		"1:2": false, "2001:db8::1::2": false, "10.0.0.0/33": false, "10.0.0.0/0": false, "::/0": false,
		"1.2.3.4,": false, "1.2.3.4/8/9": false, "1.2.3.4\n}": false, "1.2.3.4 evil": false,
		strings.Join(many, ","): false, "": false,
	} {
		cmd := exec.Command("sh", "-c", string(fn)+`valid_admin_allow "$1"`, "sh", v)
		if got := cmd.Run() == nil; got != want {
			t.Errorf("valid_admin_allow(%q) = %v, want %v", v, got, want)
		}
	}
}
