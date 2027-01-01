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

// The questions of a run without flags: every one can be skipped, a bad
// answer is asked again, and backups need both keys.
func TestBootstrapQuestions(t *testing.T) {
	src, err := os.ReadFile("bootstrap.sh")
	if err != nil {
		t.Fatal(err)
	}
	var fns string
	for _, n := range []string{"temp_name", "ask", "ask_secret", "questions"} {
		fn := regexp.MustCompile(`(?m)^` + n + `\(\) \{(.*\}\n|(?s:.*?)^\}\n)`).Find(src)
		if fn == nil {
			t.Fatalf("%s not found in bootstrap.sh", n)
		}
		fns += string(fn)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, c := range []struct{ name, ip, in, want, says string }{
		{"all skipped", "203.0.113.7", "\n\n\n", "|||||", "flotila.203-0-113-7.sslip.io"},
		{"no public address", "", "\n\n\n", "|||||", "only through an SSH tunnel"},
		{"end of input", "203.0.113.7", "", "|||||", "Domain of"},
		{"domain", "203.0.113.7", "admin.example.com\n*.Apps.example.com\nme@example.com\n\n", "admin.example.com|apps.example.com|me@example.com|||", "an A record to 203.0.113.7"},
		{"asked again", "203.0.113.7", "https://x\nadmin.example.com\r\n\nme\nme@example.com\n\n", "admin.example.com||me@example.com|||", "not valid, e.g. admin.example.com"},
		{"backups", "", "\n\nhttps://s3.example.com/bucket/flotila\nAKIA1\ns3cr/et+=\n", "|||s3:https://s3.example.com/bucket/flotila|AKIA1|s3cr/et+=", "An S3 bucket"},
		{"backups without a key", "", "\n\ns3:https://s3.example.com/bucket\n\n", "|||||", "backups stay off"},
		{"injection", "", "$(touch x)\n`id`.com\n\n\n\n", "|||||", "not valid"},
	} {
		cmd := exec.Command("sh", "-euc", `O_DOMAIN='' O_EMAIL='' O_APPS_DOMAIN='' O_BREPO='' O_BKEY='' AWS_SECRET_ACCESS_KEY=''
`+fns+`exec 3<&0 4>&2
questions "$1"
printf '%s|%s|%s|%s|%s|%s' "$O_DOMAIN" "$O_APPS_DOMAIN" "$O_EMAIL" "$O_BREPO" "$O_BKEY" "$AWS_SECRET_ACCESS_KEY"`, "sh", c.ip)
		cmd.Stdin = strings.NewReader(c.in)
		var out, said strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &said
		if err := cmd.Run(); err != nil {
			t.Errorf("%s: %v\n%s", c.name, err, said.String())
			continue
		}
		if out.String() != c.want {
			t.Errorf("%s: got %q, want %q\n%s", c.name, out.String(), c.want, said.String())
		}
		if !strings.Contains(said.String(), c.says) {
			t.Errorf("%s: the questions do not say %q:\n%s", c.name, c.says, said.String())
		}
	}
}
