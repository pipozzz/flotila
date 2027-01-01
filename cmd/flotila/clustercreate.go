package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// flotila cluster create: bootstrap.sh on each server over SSH. The first
// host becomes the cluster, the others join it with the command it prints.
// The CLI keeps nothing: run it again after a failure, or with one host
// more; bootstrap.sh changes only what differs.

const bootstrapURL = "https://flotila.dev/bootstrap.sh"

var (
	sshHostRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]*@)?[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	// What the first node prints with --join-command.
	joinRe   = regexp.MustCompile(`curl -fsSL (https://[A-Za-z0-9./_-]+) \| sudo sh -s -- \\\s+--join ([0-9.]+) --join-token ([0-9A-Za-z._-]+) \\\s+--pin '(sha256//[A-Za-z0-9+/=]+)'`)
	inviteRe = regexp.MustCompile(`https?://[A-Za-z0-9.:-]+/invite/[A-Za-z0-9_-]+`)
)

// clusterHost is HOST or HOST=PRIVATE-IP of the command line.
type clusterHost struct{ ssh, private string }

func parseClusterHost(s string) (clusterHost, error) {
	h := clusterHost{}
	h.ssh, h.private, _ = strings.Cut(s, "=")
	if !sshHostRe.MatchString(h.ssh) {
		return h, usagef("%q: give [USER@]HOST, or [USER@]HOST=PRIVATE-IP", s)
	}
	if ip := net.ParseIP(h.private); strings.Contains(s, "=") && (ip == nil || ip.To4() == nil) {
		return h, usagef("%q: %q is not an IPv4 address", s, h.private)
	}
	return h, nil
}

// shQuote quotes a word for sh.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// bootstrapScript runs bootstrap.sh from url with args, as root. It goes to
// sh on the server through stdin, so a join token is in no local argument.
func bootstrapScript(url string, args []string) string {
	var q strings.Builder
	for _, a := range args {
		q.WriteString(" " + shQuote(a))
	}
	return `set -e
export LC_ALL=C.UTF-8
S=
if [ "$(id -u)" != 0 ]; then
	S=sudo
	sudo -n true 2>/dev/null || { echo "$(id -un) needs sudo without a password here (or connect as root)" >&2; exit 1; }
fi
command -v curl >/dev/null || { $S apt-get update -qq && $S apt-get install -y -qq curl ca-certificates >/dev/null; }
f=$(mktemp)
trap 'rm -f "$f"' EXIT
curl -fsSL ` + shQuote(url) + ` -o "$f"
$S sh "$f"` + q.String() + ` </dev/null
`
}

// sshRunner runs scripts on hosts over one connection each (a password or
// passphrase is asked for once).
type sshRunner struct{ dir string }

func (r sshRunner) run(host, script string, out io.Writer) error {
	cmd := exec.Command("ssh", "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=30",
		"-o", "ControlMaster=auto", "-o", "ControlPath="+filepath.Join(r.dir, "%C"), "-o", "ControlPersist=60",
		"--", host, "sh -s")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), out, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 255 {
			return fmt.Errorf("%s: no SSH connection", host)
		}
		return fmt.Errorf("%s: %w", host, err)
	}
	return nil
}

// close ends the shared connections.
func (r sshRunner) close(hosts []clusterHost) {
	for _, h := range hosts {
		exec.Command("ssh", "-o", "ControlPath="+filepath.Join(r.dir, "%C"), "-O", "exit", "--", h.ssh).Run()
	}
	os.RemoveAll(r.dir)
}

// cmdCluster: flotila cluster create HOST... [flags] [-- BOOTSTRAP FLAGS].
func cmdCluster(args []string) error {
	var extra []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, extra = args[:i], args[i+1:]
	}
	fs := flag.NewFlagSet("cluster", flag.ContinueOnError)
	domain := fs.String("domain", "", "the admin UI's domain, e.g. admin.example.com (default: a temporary one from the first server's address)")
	apps := fs.String("apps-domain", "", "web apps get a name under it, e.g. apps.example.com")
	email := fs.String("email", "", "contact for the TLS certificates")
	version := fs.String("version", "", "flotila release to install (default: the latest)")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 || pos[0] != "create" {
		return errArgs
	}
	var hosts []clusterHost
	for _, s := range pos[1:] {
		h, err := parseClusterHost(s)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(hosts, func(x clusterHost) bool { return x.ssh == h.ssh }) {
			return usagef("%s is given twice", h.ssh)
		}
		hosts = append(hosts, h)
	}
	script := bootstrapURL
	var first []string
	if *version != "" {
		v := "v" + strings.TrimPrefix(*version, "v")
		if !upgradeVersionPat.MatchString(v) {
			return usagef("-version %q: a release, e.g. 0.107.0", *version)
		}
		script = "https://flotila.dev/" + v + "/bootstrap.sh"
		first = append(first, "--version", strings.TrimPrefix(v, "v"))
	}
	for _, f := range [][2]string{{"--domain", *domain}, {"--apps-domain", *apps}, {"--email", *email}, {"--private-ip", hosts[0].private}} {
		if f[1] != "" {
			first = append(first, f[0], f[1])
		}
	}
	first = append(first, extra...)
	if _, err := exec.LookPath("ssh"); err != nil {
		return errors.New("the ssh command is not installed here")
	}
	// A short path: a control socket's has at most about 100 characters.
	dir, err := os.MkdirTemp("", "flssh")
	if err != nil {
		return err
	}
	r := sshRunner{dir}
	defer r.close(hosts)
	return createCluster(r.run, hosts, script, first, *domain, os.Stdout)
}

func createCluster(run func(host, script string, out io.Writer) error, hosts []clusterHost, url string, first []string, domain string, w io.Writer) error {
	step := func(i int, what string) { fmt.Fprintf(w, "\n==> %d/%d %s: %s\n", i+1, len(hosts), hosts[i].ssh, what) }
	if len(hosts) > 1 {
		// Every server answers before anything is installed, and the first
		// one has an address the others can reach.
		for _, h := range hosts {
			if err := run(h.ssh, "true\n", io.Discard); err != nil {
				return err
			}
		}
		step(0, "checking")
		var out bytes.Buffer
		if err := run(hosts[0].ssh, bootstrapScript(url, append(slices.Clone(first), "--preflight")), &out); err != nil && !slices.Contains(first, "--skip-preflight") {
			w.Write(out.Bytes())
			return err
		}
		if strings.Contains(out.String(), "no private address") {
			return fmt.Errorf("%s has no private address, so other servers cannot join it: put them on a private network (the provider's, or WireGuard), or create a cluster of one server", hosts[0].ssh)
		}
	}
	step(0, "installing flotila (a few minutes)")
	var out bytes.Buffer
	if err := run(hosts[0].ssh, bootstrapScript(url, first), io.MultiWriter(w, &out)); err != nil {
		return err
	}
	signin := inviteRe.FindString(out.String())
	if len(hosts) == 1 {
		return nil
	}

	out.Reset()
	if err := run(hosts[0].ssh, bootstrapScript(url, []string{"--join-command"}), &out); err != nil {
		return err
	}
	m := joinRe.FindStringSubmatch(out.String())
	if m == nil {
		return fmt.Errorf("%s printed no join command: add the other servers with Add node on the Cluster page", hosts[0].ssh)
	}
	join := []string{"--join", m[2], "--join-token", m[3], "--pin", m[4]}
	if slices.Contains(first, "--skip-preflight") {
		join = append(join, "--skip-preflight")
	}
	var failed []string
	for i := 1; i < len(hosts); i++ {
		step(i, "joining")
		a := slices.Clone(join)
		if hosts[i].private != "" {
			a = append(a, "--private-ip", hosts[i].private)
		}
		if err := run(hosts[i].ssh, bootstrapScript(m[1], a), w); err != nil {
			fmt.Fprintln(w, err)
			failed = append(failed, hosts[i].ssh)
		}
	}
	fmt.Fprintf(w, "\nThe cluster has %d of %d servers.\n", len(hosts)-len(failed), len(hosts))
	if domain != "" && domain != "off" && len(hosts)-len(failed) > 1 {
		fmt.Fprintf(w, "DNS: give %s an A record for each server's public address (or set up Edge DNS on the Edge page).\n", domain)
	}
	if signin != "" {
		fmt.Fprintf(w, "Make your admin account (once, within 24 hours): %s\n", signin)
	}
	if len(failed) > 0 {
		return fmt.Errorf("did not join: %s. Fix what it says above and run the same command again", strings.Join(failed, ", "))
	}
	return nil
}
