package app

import (
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Git over SSH (#832): a git source's repo may be an SSH address,
// scp-like (git@host:org/repo.git) or a URL (ssh://git@host[:port]/path).
// Builds clone it with the app's own deploy key (an ed25519 key flotila
// generates; the private half lives only in the build job's variable)
// and a pinned host key: source.known_hosts when given, else the key the
// control plane saw at the first fetch (trust on first use). Host key
// checking is always strict.

// SSHRepo is a parsed SSH repository address.
type SSHRepo struct {
	User string // "git" by default
	Host string // a DNS name or an IP address
	Port int    // 22 by default
	Path string // as git sends it to git-upload-pack: "org/repo.git" or "/srv/git/repo.git"
}

// Addr is host:port for dialing.
func (r SSHRepo) Addr() string { return net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) }

// KnownHostsName is the host's name in known_hosts lines: "host", or
// "[host]:port" on another port than 22.
func (r SSHRepo) KnownHostsName() string {
	if r.Port == 22 {
		return r.Host
	}
	return "[" + r.Host + "]:" + strconv.Itoa(r.Port)
}

var (
	sshUserRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	sshHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$`)
	sshPathRe = regexp.MustCompile(`^/?[A-Za-z0-9._~+-]+(/[A-Za-z0-9._~+-]+)*/?$`)
	scpLikeRe = regexp.MustCompile(`^([^@/:]+)@([^/:\[\]]+):([^/].*|/.*)$`)
)

// IsSSHRepo reports whether repo looks like an SSH address (valid or not).
func IsSSHRepo(repo string) bool {
	return strings.HasPrefix(repo, "ssh://") || (!strings.Contains(repo, "://") && scpLikeRe.MatchString(repo))
}

// ParseSSHRepo parses an SSH repository address. Only plain characters
// are allowed (the address goes into the build script and known_hosts):
// no password, query, fragment or option-like host.
func ParseSSHRepo(repo string) (SSHRepo, error) {
	r := SSHRepo{User: "git", Port: 22}
	bad := errors.New("source.repo: an SSH address is git@host:org/repo.git or ssh://git@host[:port]/org/repo.git")
	if rest, ok := strings.CutPrefix(repo, "ssh://"); ok {
		hostPart, path, found := strings.Cut(rest, "/")
		if !found || path == "" {
			return r, bad
		}
		if u, h, ok := strings.Cut(hostPart, "@"); ok {
			r.User, hostPart = u, h
		}
		if h, p, err := net.SplitHostPort(hostPart); err == nil {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return r, fmt.Errorf("source.repo: invalid SSH port %q", p)
			}
			r.Host, r.Port = h, n
		} else {
			r.Host = hostPart
		}
		r.Path = "/" + path
	} else {
		m := scpLikeRe.FindStringSubmatch(repo)
		if m == nil || strings.Contains(repo, "://") {
			return r, bad
		}
		r.User, r.Host, r.Path = m[1], m[2], m[3]
	}
	switch {
	case strings.HasPrefix(r.User, "-") || strings.HasPrefix(strings.TrimPrefix(r.Path, "/"), "-"):
		return r, errors.New("source.repo: the SSH user and path may not start with -")
	case !sshUserRe.MatchString(r.User):
		return r, errors.New("source.repo: invalid SSH user (letters, digits, . _ -)")
	case !sshHostRe.MatchString(strings.Trim(r.Host, "[]")) && net.ParseIP(strings.Trim(r.Host, "[]")) == nil:
		return r, errors.New("source.repo: invalid SSH host")
	case !sshPathRe.MatchString(r.Path) || strings.Contains(r.Path, ".."):
		return r, errors.New("source.repo: invalid repository path (letters, digits, . _ ~ + - and /)")
	}
	r.Host = strings.Trim(r.Host, "[]")
	return r, nil
}

// SSH reports whether the source clones over SSH with a deploy key.
func (g *GitSource) SSH() bool { return g != nil && g.FromApp == "" && !g.Upload && IsSSHRepo(g.Repo) }

// MaxKnownHosts bounds source.known_hosts.
const MaxKnownHosts = 16 << 10

// HostKey is one key of a known_hosts text, for display.
type HostKey struct {
	Hosts       []string `json:"hosts"`
	Type        string   `json:"type"`
	Fingerprint string   `json:"fingerprint"` // SHA256:..., like ssh-keygen -l
}

// ParseKnownHosts parses known_hosts lines (comments and empty lines
// allowed; no markers like @revoked, no hashed names).
func ParseKnownHosts(text string) ([]HostKey, error) {
	var out []HostKey
	rest := []byte(text)
	for len(rest) > 0 {
		marker, hosts, key, _, next, err := ssh.ParseKnownHosts(rest)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("known_hosts: %v", err)
		}
		rest = next
		if marker != "" {
			return nil, fmt.Errorf("known_hosts: markers like @%s are not supported", marker)
		}
		for _, h := range hosts {
			if strings.HasPrefix(h, "|") {
				return nil, errors.New("known_hosts: hashed host names are not supported (ssh-keyscan without -H)")
			}
		}
		out = append(out, HostKey{Hosts: hosts, Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)})
	}
	return out, nil
}

// validateSSH checks an SSH source: a parsable address, no token or
// connection (the deploy key authenticates), known_hosts that parse and
// name the repository's host.
func (g *GitSource) validateSSH() []error {
	if !g.SSH() {
		if g.KnownHosts != "" {
			return []error{errors.New("source.known_hosts: only for an SSH repository (git@host:org/repo.git)")}
		}
		return nil
	}
	var errs []error
	r, err := ParseSSHRepo(g.Repo)
	if err != nil {
		return []error{err}
	}
	if g.Token != "" || g.GitHub != "" || g.Git != "" {
		errs = append(errs, errors.New("source: an SSH repository clones with the app's deploy key; no token, github or git connection"))
	}
	if g.KnownHosts != "" {
		if len(g.KnownHosts) > MaxKnownHosts {
			errs = append(errs, fmt.Errorf("source.known_hosts: at most %d KiB", MaxKnownHosts>>10))
		} else if keys, err := ParseKnownHosts(g.KnownHosts); err != nil {
			errs = append(errs, fmt.Errorf("source.%v", err))
		} else if !knownHostsName(keys, r.KnownHostsName()) {
			errs = append(errs, fmt.Errorf("source.known_hosts: no key for %s (the repository's host; ssh-keyscan%s %s)", r.KnownHostsName(), portFlag(r.Port), r.Host))
		}
	}
	return errs
}

func portFlag(p int) string {
	if p == 22 {
		return ""
	}
	return " -p " + strconv.Itoa(p)
}

func knownHostsName(keys []HostKey, name string) bool {
	for _, k := range keys {
		for _, h := range k.Hosts {
			if h == name {
				return true
			}
		}
	}
	return false
}
