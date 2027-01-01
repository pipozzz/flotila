package main

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestParseClusterHost(t *testing.T) {
	for s, ok := range map[string]bool{"root@10.0.0.1": true, "web1": true, "web1=10.0.0.2": true, "ann@h.example.com=10.0.0.2": true,
		"-oProxyCommand=x": false, "a b": false, "h;id": false, "h=": false, "h=x": false, "h=fd00::1": false, "": false, "@h": false} {
		if _, err := parseClusterHost(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestBootstrapScriptQuotes(t *testing.T) {
	s := bootstrapScript("https://x/b.sh", []string{"--domain", "a'; touch /tmp/x; '"})
	if !strings.Contains(s, `--domain' 'a'\''; touch /tmp/x; '\'''`) {
		t.Error(s)
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(s)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, out)
	}
}

const joinOut = `curl -fsSL https://flotila.dev/v0.107.0/bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.1 --join-token 0a1b2c3d-0000-1111-2222-333344445555 \
  --pin 'sha256//abc+/='
`

func TestCreateCluster(t *testing.T) {
	type call struct{ host, script string }
	var calls []call
	single, broken := false, ""
	run := func(host, script string, out io.Writer) error {
		calls = append(calls, call{host, script})
		switch {
		case script == "true\n":
		case strings.Contains(script, "'--preflight'"):
			if single {
				io.WriteString(out, "network: no private address, single node")
			}
		case strings.Contains(script, "'--join-command'"):
			io.WriteString(out, joinOut)
		case strings.Contains(script, "'--join'"):
			if host == broken {
				return errors.New(host + ": exit status 1")
			}
		default:
			io.WriteString(out, "Sign in https://a.example.com/invite/Zk3_x-1\n")
		}
		return nil
	}
	hosts := []clusterHost{{"root@a", ""}, {"root@b", "10.0.0.2"}, {"root@c", ""}}
	var w strings.Builder
	if err := createCluster(run, hosts, bootstrapURL, []string{"--domain", "a.example.com"}, "a.example.com", &w); err != nil {
		t.Fatal(err)
	}
	wants(t, w.String(), "3 of 3", "A record", "24 hours): https://a.example.com/invite/Zk3_x-1")
	b := calls[len(calls)-2]
	if b.host != "root@b" {
		t.Fatalf("%+v", calls)
	}
	wants(t, b.script, "https://flotila.dev/v0.107.0/bootstrap.sh", "'--join' '10.0.0.1' '--join-token' '0a1b2c3d-0000-1111-2222-333344445555' '--pin' 'sha256//abc+/=' '--private-ip' '10.0.0.2'")

	// One that fails does not stop the next, and the command says so.
	broken = "root@b"
	w.Reset()
	if err := createCluster(run, hosts, bootstrapURL, nil, "", &w); err == nil || !strings.Contains(err.Error(), "did not join: root@b.") {
		t.Errorf("%v", err)
	}
	wants(t, w.String(), "2 of 3")

	// Without a private address nothing is installed.
	single, calls = true, nil
	if err := createCluster(run, hosts, bootstrapURL, nil, "", &w); err == nil || !strings.Contains(err.Error(), "private network") || len(calls) != 4 {
		t.Errorf("%v after %d calls", err, len(calls))
	}
	// One server needs none.
	calls = nil
	if err := createCluster(run, hosts[:1], bootstrapURL, nil, "", &w); err != nil || len(calls) != 1 {
		t.Errorf("%v after %d calls", err, len(calls))
	}
}
