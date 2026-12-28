package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/netiso"
)

// agentFuncs returns the node agent's network isolation code from
// bootstrap.sh: the grammar and the functions a test can run.
func agentFuncs(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("bootstrap.sh")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, name := range []string{"NETISO_RULE_RE", "NETISO_GROUP_RE", "NETISO_LINE_RE"} {
		l := regexp.MustCompile(`(?m)^` + name + `='[^'\n]*'$`).Find(src)
		if l == nil {
			t.Fatalf("%s not found in bootstrap.sh", name)
		}
		b.Write(l)
		b.WriteString("\n")
	}
	for _, fn := range []string{"netiso_valid", "netiso_render", "netiso_first"} {
		f := regexp.MustCompile(`(?ms)^` + fn + `\(\) \{.*?^\}\n`).Find(src)
		if f == nil {
			t.Fatalf("%s not found in bootstrap.sh", fn)
		}
		b.Write(f)
	}
	return b.String()
}

// The agent applies only lines of the grammar internal/netiso writes.
func TestNetisoGrammarMatches(t *testing.T) {
	src, _ := os.ReadFile("bootstrap.sh")
	m := regexp.MustCompile(`(?m)^NETISO_RULE_RE='([^'\n]*)'$`).FindSubmatch(src)
	if m == nil || string(m[1]) != netiso.RuleRe {
		t.Fatalf("NETISO_RULE_RE in bootstrap.sh differs from netiso.RuleRe:\n%s\n%s", m, netiso.RuleRe)
	}
}

func netisoSample() netiso.Input {
	return netiso.Input{
		Mode:     netiso.ModeEnforce,
		Projects: []string{"shop", "blog"},
		Jobs: []netiso.Job{
			{Namespace: "default", ID: "shop--prod--web", Name: "shop--prod--web", Meta: map[string]string{"flotila.project": "shop"}},
			{Namespace: "default", ID: "blog--prod--web", Name: "blog--prod--web", Meta: map[string]string{"flotila.project": "blog"}},
			{Namespace: "default", ID: "flotila", Name: "flotila"},
			{Namespace: "flotila-system", ID: "flotila-build-shop--prod--web", Name: "flotila-build-shop--prod--web", Meta: map[string]string{"flotila.app": "shop--prod--web"}},
		},
		Allocs: []netiso.Alloc{
			{ID: "11111111-1111-1111-1111-111111111111", Namespace: "default", JobID: "shop--prod--web", NodeID: "n1", Ports: []netiso.Port{{HostIP: "10.0.0.1", Value: 23001}}},
			{ID: "33333333-3333-3333-3333-333333333333", Namespace: "default", JobID: "blog--prod--web", NodeID: "n2", Ports: []netiso.Port{{HostIP: "10.0.0.2", Value: 23002}}},
		},
	}
}

func TestNetisoAgentRender(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	fns := agentFuncs(t)
	dir := t.TempDir()
	rs := netiso.Build(netisoSample())
	doc := filepath.Join(dir, "doc")
	os.WriteFile(doc, []byte(rs.Text()), 0o600)
	ctr := filepath.Join(dir, "ctr")
	os.WriteFile(ctr, []byte(strings.Join([]string{
		"11111111-1111-1111-1111-111111111111|default|shop--prod--web|172.17.0.2 ", // by allocation
		"|default|blog--prod--web/periodic-1|172.17.0.3 ",                          // by job (a child)
		"|flotila-system|flotila-backup-x/periodic-9|172.17.0.4 ",                  // a platform job not listed yet
		"|default|shop--prod--new|172.17.0.5 ",                                     // a new job of a known project
		"|flotila-system|flotila-build-blog--prod--new|172.17.0.8 ",                // a new build: unknown, never platform
		"|other|thing|172.17.0.6 ",                                                 // unknown
		"|default|shop--prod--web|",                                                // no address of its own
		"|default|flotila|172.17.0.7 172.18.0.2 ",                                  // two networks
		"|default|evil--x|1.2.3.4/0 ",                                              // not an address
	}, "\n")+"\n"), 0o600)
	stats := filepath.Join(dir, "stats")
	run := func(script string, args ...string) (string, error) {
		out, err := exec.Command("sh", append([]string{"-c", fns + script, "sh"}, args...)...).CombinedOutput()
		return string(out), err
	}
	if out, err := run(`netiso_valid "$1"`, doc); err != nil {
		t.Fatalf("netiso_valid refused the document: %v %s", err, out)
	}
	out, err := run(`netiso_render "$1" "$2" "$3"`, doc, ctr, stats)
	if err != nil {
		t.Fatalf("netiso_render: %v %s", err, out)
	}
	shop, blog := netiso.Chain("p:shop"), netiso.Chain("p:blog")
	want := []string{
		"*filter",
		":FLOTILA-ISO - [0:0]",
		":" + blog + " - [0:0]",
		":" + shop + " - [0:0]",
		"-A FLOTILA-ISO -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN",
		"-A FLOTILA-ISO -s 172.17.0.4/32 -j RETURN",
		"-A FLOTILA-ISO -s 172.17.0.7/32 -j RETURN",
		"-A FLOTILA-ISO -s 172.18.0.2/32 -j RETURN",
		"-A FLOTILA-ISO -d 172.17.0.3/32 -j " + blog,
		"-A FLOTILA-ISO -d 172.17.0.2/32 -j " + shop,
		"-A FLOTILA-ISO -d 172.17.0.5/32 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p tcp -m tcp --dport 23001 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p udp -m udp --dport 23001 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p tcp -m tcp --dport 23002 -j " + blog,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p udp -m udp --dport 23002 -j " + blog,
		"-A " + blog + " -s 172.17.0.3/32 -j RETURN",
		"-A " + blog + " -j DROP",
		"-A " + shop + " -s 172.17.0.2/32 -j RETURN",
		"-A " + shop + " -s 172.17.0.5/32 -j RETURN",
		"-A " + shop + " -j DROP",
		"COMMIT",
	}
	if got := strings.Split(strings.TrimSpace(out), "\n"); !slices.Equal(got, want) {
		t.Errorf("rules\n%s\nwant\n%s", out, strings.Join(want, "\n"))
	}
	if b, _ := os.ReadFile(stats); string(b) != "containers 8 unknown 3\n" {
		t.Errorf("stats %q", b)
	}
	// A document with any line outside the grammar is refused.
	for _, bad := range []string{
		"rule -A FLOTILA-ISO -j ACCEPT",
		"rule -A INPUT -j DROP",
		"rule -A FLOTILA-ISO -d @{p:x} -j DROP -t nat",
		"job default/a b",
		"alloc x platform",
		"chain DOCKER p:x",
		"job default/x root",
		"something else",
		"COMMIT",
	} {
		os.WriteFile(doc, []byte(rs.Text()+bad+"\n"), 0o600)
		if _, err := run(`netiso_valid "$1"`, doc); err == nil {
			t.Errorf("netiso_valid accepted %q", bad)
		}
		if netiso.Validate(rs.Text()+bad+"\n") == nil {
			t.Errorf("netiso.Validate accepted %q", bad)
		}
	}
	os.WriteFile(doc, []byte("flotila-netiso 2\n"), 0o600)
	if _, err := run(`netiso_valid "$1"`, doc); err == nil {
		t.Error("netiso_valid accepted another version")
	}
}

// Connections to a port of the same node pass INPUT (docker-proxy): the
// isolation has to come before the host firewall accepts them.
func TestNetisoFirstInInput(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	fns := agentFuncs(t)
	iso := "-A INPUT -i nomad -j FLOTILA-ISO\n-A INPUT -i br-+ -j FLOTILA-ISO\n-A INPUT -i docker0 -j FLOTILA-ISO\n"
	fw := "-A INPUT -j FLOTILA-IN\n"
	for in, want := range map[string]bool{
		"-P INPUT ACCEPT\n" + iso + fw:                               true,
		"-P INPUT ACCEPT\n" + iso:                                    true,
		"-P INPUT ACCEPT\n" + fw + iso:                               false,
		"-P INPUT ACCEPT\n" + fw:                                     false,
		"-P INPUT ACCEPT\n-A INPUT -i docker0 -j FLOTILA-ISO\n" + fw: false,
	} {
		c := exec.Command("sh", "-c", fns+"netiso_first")
		c.Stdin = strings.NewReader(in)
		if got := c.Run() == nil; got != want {
			t.Errorf("netiso_first = %v, want %v for\n%s", got, want, in)
		}
	}
}
